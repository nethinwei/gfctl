package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const pluginBase = "/api/plugins/nethinwei-gfctl-app/resources"

var errSessionExpired = errors.New("the login expired or was revoked: run gfctl login again")

// pluginError is an error answer of the plugin, in the OAuth style.
type pluginError struct {
	Status      int
	Code        string `json:"error"`
	Description string `json:"error_description"`
}

func (e *pluginError) Error() string {
	if e.Description != "" {
		return e.Description
	}
	if e.Code != "" {
		return e.Code
	}
	return fmt.Sprintf("HTTP %d", e.Status)
}

type Client struct {
	sess *Session
	path string // session file; empty while logging in
	org  string
	http *http.Client
	now  func() time.Time
}

func newClient(sess *Session, path, org string) *Client {
	return &Client{sess: sess, path: path, org: org, now: time.Now, http: &http.Client{
		Timeout: 120 * time.Second,
		// The API does not redirect; following one would return the login page as a result.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (c *Client) url(path string) string { return strings.TrimRight(c.sess.URL, "/") + path }

func (c *Client) send(req *http.Request) (int, []byte, error) {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "gfctl/"+version)
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return 0, nil, fmt.Errorf("%s %s was redirected to %s: wrong URL?", req.Method, req.URL.Path, resp.Header.Get("Location"))
	}
	return resp.StatusCode, b, err
}

// plugin calls the gfctl plugin as the pairing service account.
func (c *Client) plugin(path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, c.url(pluginBase+path), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.sess.PairingToken)
	req.Header.Set("Content-Type", "application/json")
	status, b, err := c.send(req)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		pe := &pluginError{Status: status}
		json.Unmarshal(b, pe)
		switch {
		case status == http.StatusUnauthorized:
			pe.Description = "Grafana rejected the pairing token"
		case status == http.StatusNotFound && pe.Code == "":
			pe.Description = "the gfctl plugin is not installed or not enabled on this Grafana"
		}
		return pe
	}
	return json.Unmarshal(b, out)
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	JWTHeader    string `json:"jwt_header"`
	Login        string `json:"login"`
}

func (c *Client) apply(t *tokenResponse) {
	c.sess.AccessToken, c.sess.RefreshToken = t.AccessToken, t.RefreshToken
	c.sess.AccessExpires = c.now().Unix() + t.ExpiresIn
	if t.JWTHeader != "" {
		c.sess.JWTHeader = t.JWTHeader
	}
	if t.Login != "" {
		c.sess.Login = t.Login
	}
}

// refresh renews the access token, under the session lock. stale is the access token that
// Grafana rejected or that expired: another process may have replaced it already.
func (c *Client) refresh(stale string) error {
	if c.path == "" {
		return errSessionExpired
	}
	unlock, err := lockSession(c.path)
	if err != nil {
		return err
	}
	defer unlock()
	if latest, err := loadSession(c.path); err == nil {
		c.sess = latest
	}
	if c.sess.AccessToken != stale && c.fresh() {
		return nil
	}
	var t tokenResponse
	err = c.plugin("/token/refresh", map[string]string{"refresh_token": c.sess.RefreshToken}, &t)
	var pe *pluginError
	if errors.As(err, &pe) && pe.Code == "invalid_grant" {
		return errSessionExpired
	}
	if err != nil {
		return fmt.Errorf("refresh the login: %w", err)
	}
	c.apply(&t)
	return saveSession(c.path, c.sess)
}

func (c *Client) fresh() bool {
	return c.sess.AccessToken != "" && c.now().Unix() < c.sess.AccessExpires-60
}

// Do calls the Grafana API as the user. It renews the access token before it expires, and once
// more if Grafana rejects it.
func (c *Client) Do(method, path string, body []byte) (int, []byte, error) {
	if !c.fresh() {
		if err := c.refresh(c.sess.AccessToken); err != nil {
			return 0, nil, err
		}
	}
	status, resp, err := c.once(method, path, body)
	if err != nil || status != http.StatusUnauthorized {
		return status, resp, err
	}
	if err := c.refresh(c.sess.AccessToken); err != nil {
		return 0, nil, err
	}
	status, resp, err = c.once(method, path, body)
	if err == nil && status == http.StatusUnauthorized {
		return 0, nil, fmt.Errorf("Grafana rejected the access token, check [auth.jwt] in grafana.ini: %s", strings.TrimSpace(string(resp)))
	}
	return status, resp, err
}

func (c *Client) once(method, path string, body []byte) (int, []byte, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, c.url(path), r)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set(c.sess.JWTHeader, c.sess.AccessToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.org != "" {
		req.Header.Set("X-Grafana-Org-Id", c.org)
	}
	return c.send(req)
}
