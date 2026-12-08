package main

// Handlers of the admin part of the Devices page: Grafana server admins see every device and can
// sign out any of them. Grafana cannot disable a user who used gfctl (it counts as an external
// user), so this is how an admin cuts such a user off.

import (
	"errors"
	"net/http"

	"github.com/grafana/grafana-plugin-sdk-go/backend/log"

	"github.com/nethinwei/gfctl/internal/protocol"
)

// admin returns the signed-in server admin's login, or writes an error. Grafana tells the plugin
// only the organization role, so the plugin asks Grafana itself whether the person is a server admin.
func (s *Service) admin(w http.ResponseWriter, r *http.Request) (string, bool) {
	u := s.person(w, r)
	if u == nil {
		return "", false
	}
	user, ok := s.lookupCaller(w, r, u.Login)
	if !ok {
		return "", false
	}
	if !user.IsGrafanaAdmin {
		writeError(w, http.StatusForbidden, protocol.ErrForbidden,
			"only Grafana server admins manage other users' devices")
		return "", false
	}
	return u.Login, true
}

func (s *Service) handleAdminGrants(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.admin(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.deviceViews(""))
}

func (s *Service) handleAdminRevokeGrant(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.admin(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	err := s.grants.revoke(id, "")
	if errors.Is(err, errNotFound) {
		writeError(w, http.StatusNotFound, protocol.ErrNotFound, "no such device")
		return
	}
	if err != nil {
		serverError(w, "cannot revoke the grant", err)
		return
	}
	log.DefaultLogger.Info("gfctl device signed out by an admin", "admin", admin, "grant", id)
	writeJSON(w, http.StatusOK, struct{}{})
}

func (s *Service) handleAdminRevokeUser(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.admin(w, r)
	if !ok {
		return
	}
	login := r.PathValue("login")
	n, err := s.grants.revokeLogin(login)
	if err != nil {
		serverError(w, "cannot revoke the grants", err)
		return
	}
	log.DefaultLogger.Info("gfctl devices of a user signed out by an admin",
		"admin", admin, "login", login, "devices", n)
	writeJSON(w, http.StatusOK, map[string]int{"signedOut": n})
}
