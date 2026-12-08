package main

// Handlers called by the gfctl CLI, authenticated as the pairing service account.

import (
	"errors"
	"net/http"

	"github.com/grafana/grafana-plugin-sdk-go/backend/log"

	"github.com/nethinwei/gfctl/internal/protocol"
)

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
	user, err := s.identity.lookup(r.Context(), g.Login)
	if errors.Is(err, errUserGone) || (err == nil && user.UID != g.UserUID) {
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
