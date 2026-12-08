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
)

const pluginID = "nethinwei-gfctl-app"

// Service holds the state shared by every organization: Grafana makes one app instance per
// organization, but grants and keys belong to the server.
type Service struct {
	cfg   *Config
	key   *rsa.PrivateKey
	store *Store
	err   error // configuration error; every endpoint reports it
	now   func() time.Time
	user  func(*http.Request) *backend.User
}

var (
	sharedOnce sync.Once
	shared     *Service
)

func sharedService() *Service {
	sharedOnce.Do(func() {
		shared = &Service{now: time.Now, user: userFromRequest}
		cfg, err := configFromEnv()
		if err == nil {
			shared.cfg = cfg
			if shared.key, err = loadPrivateKey(cfg.PrivateKeyFile); err == nil {
				shared.store, err = openStore(cfg.DataDir, cfg.CodeTTL, cfg.RefreshTTL)
			}
		}
		if err != nil {
			log.DefaultLogger.Error("gfctl is not configured", "error", err)
			shared.err = err
		}
	})
	return shared
}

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
	return &backend.CheckHealthResult{Status: backend.HealthStatusOk, Message: "gfctl is configured"}, nil
}

func (s *Service) routes() http.Handler {
	mux := http.NewServeMux()
	// Called by the CLI, authenticated as the pairing service account.
	mux.HandleFunc("POST /device/start", s.handleStart)
	mux.HandleFunc("POST /device/token", s.handlePoll)
	mux.HandleFunc("POST /token/refresh", s.handleRefresh)
	mux.HandleFunc("POST /token/revoke", s.handleRevoke)
	// Called by the approval page, as the signed-in person.
	mux.HandleFunc("GET /device", s.handleLookup)
	mux.HandleFunc("POST /device/approve", s.handleDecide(true))
	mux.HandleFunc("POST /device/deny", s.handleDecide(false))
	mux.HandleFunc("GET /grants", s.handleGrants)
	mux.HandleFunc("DELETE /grants/{id}", s.handleRevokeGrant)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.err != nil {
			writeError(w, http.StatusServiceUnavailable, "not_configured", s.err.Error())
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// writeError uses the error names of OAuth 2.0 (RFC 6749 and RFC 8628), which the CLI understands.
func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": msg})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "body is not valid JSON")
		return false
	}
	return true
}

// person returns the signed-in user, or writes an error. A service account cannot approve devices
// or own grants: the pairing account would otherwise be able to grant itself.
func (s *Service) person(w http.ResponseWriter, r *http.Request) *backend.User {
	u := s.user(r)
	if u == nil || u.Login == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "sign in to Grafana first")
		return nil
	}
	if strings.HasPrefix(u.Login, "sa-") {
		writeError(w, http.StatusForbidden, "forbidden", "service accounts cannot approve devices")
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
	var in struct {
		Hostname string `json:"hostname"`
		Client   string `json:"client"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	deviceCode, userCode, expires, err := s.store.StartDevice(clip(in.Hostname, 128), clip(in.Client, 64))
	if errors.Is(err, errTooMany) {
		writeError(w, http.StatusTooManyRequests, "slow_down", "too many pending requests, try again later")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "server_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"device_code":      deviceCode,
		"user_code":        userCode,
		"verification_uri": "/a/" + pluginID + "/device?code=" + userCode,
		"expires_in":       int(time.Until(expires).Seconds()),
		"interval":         2,
		"jwt_header":       s.cfg.JWTHeader,
	})
}

// tokenResponse is what the CLI keeps: a short-lived access token for Grafana and a refresh token.
func (s *Service) tokenResponse(w http.ResponseWriter, g *Grant, refresh string) {
	access, err := signAccessToken(s.key, s.cfg, g.Login, g.ID, s.now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "server_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  access,
		"token_type":    "JWT",
		"expires_in":    int(s.cfg.AccessTTL.Seconds()),
		"refresh_token": refresh,
		"jwt_header":    s.cfg.JWTHeader,
		"login":         g.Login,
	})
}

func (s *Service) handlePoll(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DeviceCode string `json:"device_code"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	status, g, refresh, err := s.store.PollDevice(in.DeviceCode)
	switch {
	case errors.Is(err, errNotFound), errors.Is(err, errExpired):
		writeError(w, http.StatusBadRequest, "expired_token", "the login request expired, start again")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "server_error", err.Error())
	case status == statusPending:
		writeError(w, http.StatusBadRequest, "authorization_pending", "waiting for approval")
	case status == statusDenied:
		writeError(w, http.StatusBadRequest, "access_denied", "the login request was denied")
	default:
		s.tokenResponse(w, g, refresh)
	}
}

func (s *Service) handleRefresh(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RefreshToken string `json:"refresh_token"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	g, refresh, err := s.store.Refresh(in.RefreshToken)
	if errors.Is(err, errNotFound) {
		writeError(w, http.StatusBadRequest, "invalid_grant", "the login expired or was revoked, log in again")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "server_error", err.Error())
		return
	}
	s.tokenResponse(w, g, refresh)
}

func (s *Service) handleRevoke(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RefreshToken string `json:"refresh_token"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := s.store.RevokeByRefresh(in.RefreshToken); err != nil && !errors.Is(err, errNotFound) {
		writeError(w, http.StatusInternalServerError, "server_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (s *Service) handleLookup(w http.ResponseWriter, r *http.Request) {
	if s.person(w, r) == nil {
		return
	}
	code := normalizeUserCode(r.URL.Query().Get("code"))
	d, err := s.store.LookupDevice(code)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "no pending login with this code: it is wrong, expired or already used")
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
		err := s.store.Decide(normalizeUserCode(in.UserCode), u.Login, approve)
		switch {
		case errors.Is(err, errNotFound):
			writeError(w, http.StatusNotFound, "not_found", "no pending login with this code: it is wrong, expired or already used")
		case errors.Is(err, errAlreadyDecided):
			writeError(w, http.StatusConflict, "already_decided", "this login request was already approved or denied")
		case err != nil:
			writeError(w, http.StatusInternalServerError, "server_error", err.Error())
		default:
			log.DefaultLogger.Info("device login decided", "login", u.Login, "approved", approve)
			writeJSON(w, http.StatusOK, map[string]any{"approved": approve})
		}
	}
}

func (s *Service) handleGrants(w http.ResponseWriter, r *http.Request) {
	u := s.person(w, r)
	if u == nil {
		return
	}
	type item struct {
		ID         string    `json:"id"`
		Hostname   string    `json:"hostname"`
		Client     string    `json:"client"`
		CreatedAt  time.Time `json:"createdAt"`
		LastUsedAt time.Time `json:"lastUsedAt"`
		ExpiresAt  time.Time `json:"expiresAt"`
	}
	out := []item{}
	for _, g := range s.store.Grants(u.Login) {
		out = append(out, item{g.ID, g.Hostname, g.Client, g.CreatedAt, g.LastUsedAt, g.LastUsedAt.Add(s.cfg.RefreshTTL)})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Service) handleRevokeGrant(w http.ResponseWriter, r *http.Request) {
	u := s.person(w, r)
	if u == nil {
		return
	}
	err := s.store.RevokeGrant(r.PathValue("id"), u.Login)
	if errors.Is(err, errNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "no such device")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "server_error", err.Error())
		return
	}
	log.DefaultLogger.Info("device revoked", "login", u.Login, "grant", r.PathValue("id"))
	writeJSON(w, http.StatusOK, map[string]any{})
}
