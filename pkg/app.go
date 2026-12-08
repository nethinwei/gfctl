package main

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/grafana/grafana-plugin-sdk-go/backend"
	"github.com/grafana/grafana-plugin-sdk-go/backend/instancemgmt"
	"github.com/grafana/grafana-plugin-sdk-go/backend/log"
	"github.com/grafana/grafana-plugin-sdk-go/backend/resource/httpadapter"

	"github.com/nethinwei/gfctl/internal/protocol"
)

// Service holds the state shared by every organization: Grafana makes one app instance per
// organization, but grants and keys belong to the server.
type Service struct {
	cfg      *Config
	key      *rsa.PrivateKey
	devices  *deviceStore
	grants   *grantStore
	identity identityChecker
	now      func() time.Time
	user     func(*http.Request) *backend.User
	err      error // configuration error; reported by the health check and logged
}

var (
	sharedOnce sync.Once
	shared     *Service
)

func sharedService() *Service {
	sharedOnce.Do(func() {
		shared = newService()
		if shared.err != nil {
			log.DefaultLogger.Error("gfctl is not configured", "error", shared.err)
		}
	})
	return shared
}

func newService() *Service {
	s := &Service{now: time.Now, user: userFromRequest}
	cfg, err := configFromEnv()
	if err != nil {
		s.err = err
		return s
	}
	s.cfg = cfg
	if s.key, err = loadPrivateKey(cfg.PrivateKeyFile); err != nil {
		s.err = err
		return s
	}
	if s.grants, err = openGrantStore(cfg.DataDir, cfg.RefreshTTL, s.clock); err != nil {
		s.err = err
		return s
	}
	s.devices = newDeviceStore(cfg.CodeTTL, s.clock)
	s.identity = &grafanaIdentity{cfg: cfg, key: s.key, client: &http.Client{Timeout: 10 * time.Second}, now: s.clock}
	return s
}

// clock lets tests replace s.now after the stores are made.
func (s *Service) clock() time.Time { return s.now() }

func userFromRequest(r *http.Request) *backend.User {
	return backend.PluginConfigFromContext(r.Context()).User
}

// App is the per-organization instance; it forwards to the shared service.
type App struct {
	backend.CallResourceHandler
	svc *Service
}

func newApp(_ context.Context, _ backend.AppInstanceSettings) (instancemgmt.Instance, error) {
	svc := sharedService()
	return &App{CallResourceHandler: httpadapter.New(svc.routes()), svc: svc}, nil
}

func (a *App) CheckHealth(_ context.Context, _ *backend.CheckHealthRequest) (*backend.CheckHealthResult, error) {
	if a.svc.err != nil {
		return &backend.CheckHealthResult{Status: backend.HealthStatusError, Message: a.svc.err.Error()}, nil
	}
	if w := keyFileWarning(a.svc.cfg.PrivateKeyFile); w != "" {
		return &backend.CheckHealthResult{Status: backend.HealthStatusError, Message: w}, nil
	}
	return &backend.CheckHealthResult{Status: backend.HealthStatusOk, Message: "gfctl is configured"}, nil
}

func (s *Service) routes() http.Handler {
	mux := http.NewServeMux()
	// Called by the CLI, authenticated as the pairing service account.
	mux.HandleFunc("POST "+protocol.PathStart, s.handleStart)
	mux.HandleFunc("POST "+protocol.PathPoll, s.handlePoll)
	mux.HandleFunc("POST "+protocol.PathRefresh, s.handleRefresh)
	mux.HandleFunc("POST "+protocol.PathRevoke, s.handleRevoke)
	// Called by the plugin pages, as the signed-in person.
	mux.HandleFunc("GET /device", s.handleLookup)
	mux.HandleFunc("POST /device/approve", s.handleDecide(true))
	mux.HandleFunc("POST /device/deny", s.handleDecide(false))
	mux.HandleFunc("GET /grants", s.handleGrants)
	mux.HandleFunc("DELETE /grants/{id}", s.handleRevokeGrant)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.err != nil {
			// The cause can name files on the server: only the health check and the log show it.
			writeError(w, http.StatusServiceUnavailable, protocol.ErrNotConfigured,
				"the gfctl plugin is not configured; an administrator can see why in its health check")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v) // the client is gone if this fails
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, protocol.Error{Code: code, Description: msg})
}

func serverError(w http.ResponseWriter, msg string, err error) {
	log.DefaultLogger.Error(msg, "error", err)
	writeError(w, http.StatusInternalServerError, protocol.ErrServerError, msg)
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, protocol.ErrInvalidRequest, "body is not valid JSON")
		return false
	}
	return true
}

// person returns the signed-in user, or writes an error.
func (s *Service) person(w http.ResponseWriter, r *http.Request) *backend.User {
	u := s.user(r)
	if u == nil || u.Login == "" {
		writeError(w, http.StatusUnauthorized, protocol.ErrUnauthorized, "sign in to Grafana first")
		return nil
	}
	// Service accounts have logins "sa-<org>-<name>". Refusing them keeps the pairing account from
	// approving logins; any other service account would only get its own permissions anyway.
	if strings.HasPrefix(u.Login, "sa-") {
		writeError(w, http.StatusForbidden, protocol.ErrForbidden, "service accounts cannot approve devices")
		return nil
	}
	return u
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func (s *Service) handleStart(w http.ResponseWriter, r *http.Request) {
	var in protocol.StartRequest
	if !readJSON(w, r, &in) {
		return
	}
	deviceCode, d, err := s.devices.start(clip(in.Hostname, 128), clip(in.Client, 64))
	if errors.Is(err, errTooMany) {
		log.DefaultLogger.Warn("too many pending gfctl logins; is someone flooding with the pairing token?")
		writeError(w, http.StatusTooManyRequests, protocol.ErrSlowDown, "too many pending logins, try again later")
		return
	}
	if err != nil {
		serverError(w, "cannot start the login", err)
		return
	}
	writeJSON(w, http.StatusOK, protocol.StartResponse{
		DeviceCode:      deviceCode,
		UserCode:        d.UserCode,
		VerificationURI: "/a/" + protocol.PluginID + "/device?code=" + d.UserCode,
		ExpiresIn:       int(d.ExpiresAt.Sub(s.now()).Seconds()),
		Interval:        2,
	})
}

func (s *Service) issue(w http.ResponseWriter, g Grant, refresh string) {
	access, err := signAccessToken(s.key, s.cfg, g.Login, g.ID, s.cfg.AccessTTL, s.now())
	if err != nil {
		serverError(w, "cannot sign the access token", err)
		return
	}
	writeJSON(w, http.StatusOK, protocol.TokenResponse{
		AccessToken:  access,
		TokenType:    "JWT",
		ExpiresIn:    int(s.cfg.AccessTTL.Seconds()),
		RefreshToken: refresh,
		JWTHeader:    s.cfg.JWTHeader,
		Login:        g.Login,
	})
}

func (s *Service) handlePoll(w http.ResponseWriter, r *http.Request) {
	var in protocol.PollRequest
	if !readJSON(w, r, &in) {
		return
	}
	d, err := s.devices.take(in.DeviceCode)
	switch {
	case errors.Is(err, errPending):
		writeError(w, http.StatusBadRequest, protocol.ErrAuthorizationPending, "waiting for approval")
	case err != nil:
		writeError(w, http.StatusBadRequest, protocol.ErrExpiredToken, "the login request expired, start again")
	case d.Status == statusDenied:
		writeError(w, http.StatusBadRequest, protocol.ErrAccessDenied, "the login request was denied")
	default:
		g, refresh, err := s.grants.create(d)
		if err != nil {
			serverError(w, "cannot save the grant", err)
			return
		}
		s.issue(w, g, refresh)
	}
}

func (s *Service) handleRefresh(w http.ResponseWriter, r *http.Request) {
	var in protocol.RefreshRequest
	if !readJSON(w, r, &in) {
		return
	}
	expired := func() {
		writeError(w, http.StatusBadRequest, protocol.ErrInvalidGrant, "the login expired or was revoked, log in again")
	}
	g, err := s.grants.find(in.RefreshToken)
	if errors.Is(err, errReused) {
		log.DefaultLogger.Warn("a rotated gfctl refresh token was used again; the device is signed out",
			"login", g.Login)
		expired()
		return
	}
	if err != nil {
		expired()
		return
	}
	// The login must still mean the person who approved the device.
	uid, err := s.identity.userUID(r.Context(), g.Login)
	if errors.Is(err, errUserGone) || (err == nil && uid != g.UserUID) {
		log.DefaultLogger.Warn("gfctl grant no longer matches its user; the device is signed out",
			"login", g.Login, "grant", g.ID)
		if err := s.grants.revoke(g.ID, ""); err != nil && !errors.Is(err, errNotFound) {
			log.DefaultLogger.Error("cannot revoke the grant", "grant", g.ID, "error", err)
		}
		expired()
		return
	}
	if err != nil {
		serverError(w, "cannot check the user with Grafana", err)
		return
	}
	g, refresh, err := s.grants.rotate(in.RefreshToken)
	if err != nil {
		expired()
		return
	}
	s.issue(w, g, refresh)
}

func (s *Service) handleRevoke(w http.ResponseWriter, r *http.Request) {
	var in protocol.RefreshRequest
	if !readJSON(w, r, &in) {
		return
	}
	if err := s.grants.revokeToken(in.RefreshToken); err != nil && !errors.Is(err, errNotFound) {
		serverError(w, "cannot revoke the grant", err)
		return
	}
	writeJSON(w, http.StatusOK, struct{}{})
}

const noSuchLogin = "no pending login with this code: it is wrong, expired or already used"

func (s *Service) handleLookup(w http.ResponseWriter, r *http.Request) {
	if s.person(w, r) == nil {
		return
	}
	d, err := s.devices.lookup(normalizeUserCode(r.URL.Query().Get("code")))
	if err != nil {
		writeError(w, http.StatusNotFound, protocol.ErrNotFound, noSuchLogin)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"userCode": d.UserCode, "hostname": d.Hostname, "client": d.Client,
		"createdAt": d.CreatedAt, "expiresAt": d.ExpiresAt, "status": d.Status,
	})
}

func (s *Service) handleDecide(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := s.person(w, r)
		if u == nil {
			return
		}
		var in struct {
			UserCode string `json:"userCode"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		code := normalizeUserCode(in.UserCode)
		if _, err := s.devices.lookup(code); err != nil {
			writeError(w, http.StatusNotFound, protocol.ErrNotFound, noSuchLogin)
			return
		}
		var uid string
		if approve {
			// Bind the grant to the person, and check that Grafana accepts the plugin's tokens.
			var err error
			if uid, err = s.identity.userUID(r.Context(), u.Login); err != nil {
				log.DefaultLogger.Error("Grafana does not accept gfctl tokens", "login", u.Login, "error", err)
				writeError(w, http.StatusBadGateway, protocol.ErrServerError, "Grafana did not accept a gfctl token "+
					"for you; an administrator should check [auth.jwt] and grafana_url")
				return
			}
		}
		err := s.devices.decide(code, u.Login, uid, approve)
		switch {
		case errors.Is(err, errNotFound):
			writeError(w, http.StatusNotFound, protocol.ErrNotFound, noSuchLogin)
		case errors.Is(err, errAlreadyDecided):
			writeError(w, http.StatusConflict, protocol.ErrAlreadyDecided,
				"this login request was already approved or denied")
		case err != nil:
			serverError(w, "cannot record the decision", err)
		default:
			log.DefaultLogger.Info("gfctl login decided", "login", u.Login, "approved", approve)
			writeJSON(w, http.StatusOK, map[string]bool{"approved": approve})
		}
	}
}

// deviceView is a grant as the devices page shows it, without secrets.
type deviceView struct {
	ID         string    `json:"id"`
	Hostname   string    `json:"hostname"`
	Client     string    `json:"client"`
	CreatedAt  time.Time `json:"createdAt"`
	LastUsedAt time.Time `json:"lastUsedAt"`
	ExpiresAt  time.Time `json:"expiresAt"`
}

func (s *Service) handleGrants(w http.ResponseWriter, r *http.Request) {
	u := s.person(w, r)
	if u == nil {
		return
	}
	out := []deviceView{}
	for _, g := range s.grants.list(u.Login) {
		out = append(out, deviceView{
			ID: g.ID, Hostname: g.Hostname, Client: g.Client,
			CreatedAt: g.CreatedAt, LastUsedAt: g.LastUsedAt, ExpiresAt: g.LastUsedAt.Add(s.cfg.RefreshTTL),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Service) handleRevokeGrant(w http.ResponseWriter, r *http.Request) {
	u := s.person(w, r)
	if u == nil {
		return
	}
	err := s.grants.revoke(r.PathValue("id"), u.Login)
	if errors.Is(err, errNotFound) {
		writeError(w, http.StatusNotFound, protocol.ErrNotFound, "no such device")
		return
	}
	if err != nil {
		serverError(w, "cannot revoke the grant", err)
		return
	}
	log.DefaultLogger.Info("gfctl device signed out", "login", u.Login, "grant", r.PathValue("id"))
	writeJSON(w, http.StatusOK, struct{}{})
}
