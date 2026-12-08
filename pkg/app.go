package main

import (
	"context"
	"crypto/rsa"
	"encoding/json"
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
	// Called by the plugin pages, as a Grafana server admin.
	mux.HandleFunc("GET /admin/grants", s.handleAdminGrants)
	mux.HandleFunc("DELETE /admin/grants/{id}", s.handleAdminRevokeGrant)
	mux.HandleFunc("DELETE /admin/users/{login}/grants", s.handleAdminRevokeUser)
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
