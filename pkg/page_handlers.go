package main

// Handlers called by the plugin pages, as the signed-in person.

import (
	"errors"
	"net/http"
	"time"

	"github.com/grafana/grafana-plugin-sdk-go/backend/log"

	"github.com/nethinwei/gfctl/internal/protocol"
)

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
			user, ok := s.lookupCaller(w, r, u.Login)
			if !ok {
				return
			}
			uid = user.UID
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

// lookupCaller asks Grafana about the signed-in person. At approval this binds the grant to the
// person and proves that Grafana accepts the plugin's tokens; for admin pages it tells server admins.
func (s *Service) lookupCaller(w http.ResponseWriter, r *http.Request, login string) (grafanaUser, bool) {
	user, err := s.identity.lookup(r.Context(), login)
	if err != nil {
		log.DefaultLogger.Error("Grafana does not accept gfctl tokens", "login", login, "error", err)
		writeError(w, http.StatusBadGateway, protocol.ErrServerError, "Grafana did not accept a gfctl token "+
			"for you; an administrator should check [auth.jwt] and grafana_url")
		return grafanaUser{}, false
	}
	return user, true
}

// deviceView is a grant as the devices page shows it, without secrets.
type deviceView struct {
	ID         string    `json:"id"`
	Login      string    `json:"login"`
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
	writeJSON(w, http.StatusOK, s.deviceViews(u.Login))
}

// deviceViews lists the grants of a user, or of everyone when login is empty, for the pages.
func (s *Service) deviceViews(login string) []deviceView {
	out := []deviceView{}
	for _, g := range s.grants.list(login) {
		out = append(out, deviceView{
			ID: g.ID, Login: g.Login, Hostname: g.Hostname, Client: g.Client,
			CreatedAt: g.CreatedAt, LastUsedAt: g.LastUsedAt, ExpiresAt: g.LastUsedAt.Add(s.cfg.RefreshTTL),
		})
	}
	return out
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
