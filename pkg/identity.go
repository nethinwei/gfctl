package main

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/grafana/grafana-plugin-sdk-go/config"
)

// errUserGone means Grafana no longer has a user with the login, or no longer lets it in.
var errUserGone = errors.New("user not found")

// grafanaUser is what the plugin needs to know about a user, as Grafana tells it.
type grafanaUser struct {
	UID            string `json:"uid"`
	IsGrafanaAdmin bool   `json:"isGrafanaAdmin"`
}

// identityChecker tells which Grafana user a login stands for now. Grafana finds users of JWTs by
// login, and a login can come to mean another person (a user deleted and created again), so a
// grant is bound to the user's UID and checked on every refresh. It also tells server admins,
// who may sign out anyone's devices.
type identityChecker interface {
	lookup(ctx context.Context, login string) (grafanaUser, error)
}

// grafanaIdentity asks Grafana itself: GET /api/user with a one-minute token for the login. This
// also proves, when a device is approved, that Grafana accepts the plugin's tokens.
type grafanaIdentity struct {
	cfg    *Config
	key    *rsa.PrivateKey
	client *http.Client
	now    func() time.Time
}

func (g *grafanaIdentity) lookup(ctx context.Context, login string) (grafanaUser, error) {
	var u grafanaUser
	token, err := signAccessToken(g.key, g.cfg, login, "identity-check", time.Minute, g.now())
	if err != nil {
		return u, err
	}
	base, err := g.baseURL(ctx)
	if err != nil {
		return u, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/user", nil)
	if err != nil {
		return u, err
	}
	req.Header.Set(g.cfg.JWTHeader, token)
	resp, err := g.client.Do(req)
	if err != nil {
		return u, fmt.Errorf("reach Grafana at %s (set grafana_url): %w", base, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		// Also a misconfigured [auth.jwt]; the approval check catches that case first.
		return u, fmt.Errorf("%w: %s", errUserGone, body)
	default:
		return u, fmt.Errorf("GET %s/api/user: HTTP %d: %s", base, resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &u); err != nil || u.UID == "" {
		return u, fmt.Errorf("unexpected answer of %s/api/user", base)
	}
	return u, nil
}

// baseURL is grafana_url, or else Grafana's root_url, which Grafana sends with every request.
func (g *grafanaIdentity) baseURL(ctx context.Context) (string, error) {
	if g.cfg.GrafanaURL != "" {
		return g.cfg.GrafanaURL, nil
	}
	u, err := config.GrafanaConfigFromContext(ctx).AppURL()
	if err != nil {
		return "", fmt.Errorf("set grafana_url: %w", err)
	}
	return strings.TrimRight(u, "/"), nil
}
