package main

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/grafana/grafana-plugin-sdk-go/backend"
)

type harness struct {
	t    *testing.T
	svc  *Service
	now  time.Time
	user *backend.User // the signed-in caller; nil means none
}

func newHarness(t *testing.T) *harness {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &Config{DataDir: t.TempDir(), JWTHeader: "X-JWT-Assertion", Issuer: "gfctl", Audience: "gfctl",
		AccessTTL: time.Hour, RefreshTTL: 24 * time.Hour, CodeTTL: 10 * time.Minute}
	store, err := openStore(cfg.DataDir, cfg.CodeTTL, cfg.RefreshTTL)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, now: time.Unix(1_800_000_000, 0)}
	store.now = func() time.Time { return h.now }
	h.svc = &Service{cfg: cfg, key: key, store: store, now: func() time.Time { return h.now },
		user: func(*http.Request) *backend.User { return h.user }}
	return h
}

func (h *harness) call(method, path string, body any) (int, map[string]any) {
	h.t.Helper()
	var r *http.Request
	if body != nil {
		b, _ := json.Marshal(body)
		r = httptest.NewRequest(method, path, strings.NewReader(string(b)))
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	w := httptest.NewRecorder()
	h.svc.routes().ServeHTTP(w, r)
	var out map[string]any
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func (h *harness) as(login string) { h.user = &backend.User{Login: login} }

func claims(t *testing.T, jwt string) map[string]any {
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("not a JWT: %q", jwt)
	}
	b, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var c map[string]any
	json.Unmarshal(b, &c)
	return c
}

func TestDeviceFlow(t *testing.T) {
	h := newHarness(t)
	code, start := h.call("POST", "/device/start", map[string]string{"hostname": "build-01", "client": "gfctl/0.1"})
	if code != 200 || start["jwt_header"] != "X-JWT-Assertion" {
		t.Fatalf("start: %d %v", code, start)
	}
	device, user := start["device_code"].(string), start["user_code"].(string)
	if !strings.HasSuffix(start["verification_uri"].(string), user) {
		t.Fatalf("verification_uri: %v", start)
	}

	if code, out := h.call("POST", "/device/token", map[string]string{"device_code": device}); code != 400 || out["error"] != "authorization_pending" {
		t.Fatalf("poll before approval: %d %v", code, out)
	}
	// The approval page needs a signed-in person, never a service account.
	h.user = nil
	if code, _ := h.call("POST", "/device/approve", map[string]string{"userCode": user}); code != 401 {
		t.Fatalf("anonymous approve: %d", code)
	}
	h.as("sa-1-pairing")
	if code, _ := h.call("POST", "/device/approve", map[string]string{"userCode": user}); code != 403 {
		t.Fatalf("service account approve: %d", code)
	}

	h.as("alice")
	if code, out := h.call("GET", "/device?code="+strings.ToLower(strings.ReplaceAll(user, "-", "")), nil); code != 200 || out["hostname"] != "build-01" {
		t.Fatalf("lookup: %d %v", code, out)
	}
	if code, _ := h.call("POST", "/device/approve", map[string]string{"userCode": user}); code != 200 {
		t.Fatalf("approve: %d", code)
	}
	if code, _ := h.call("POST", "/device/deny", map[string]string{"userCode": user}); code != 409 {
		t.Fatalf("second decision: %d", code)
	}

	code, tok := h.call("POST", "/device/token", map[string]string{"device_code": device})
	if code != 200 || tok["login"] != "alice" {
		t.Fatalf("poll after approval: %d %v", code, tok)
	}
	c := claims(t, tok["access_token"].(string))
	if c["sub"] != "alice" || c["aud"] != "gfctl" || c["iss"] != "gfctl" || c["exp"].(float64) != float64(h.now.Add(time.Hour).Unix()) {
		t.Fatalf("claims: %v", c)
	}
	if _, ok := c["name"]; ok {
		t.Fatal("the token must not carry name: Grafana would overwrite the profile with it")
	}
	// The device code works once.
	if code, out := h.call("POST", "/device/token", map[string]string{"device_code": device}); code != 400 || out["error"] != "expired_token" {
		t.Fatalf("reused device code: %d %v", code, out)
	}

	// Refresh rotates the token; the old one keeps working for the grace period only.
	r1 := tok["refresh_token"].(string)
	code, t2 := h.call("POST", "/token/refresh", map[string]string{"refresh_token": r1})
	if code != 200 || t2["refresh_token"] == r1 {
		t.Fatalf("refresh: %d %v", code, t2)
	}
	if code, _ := h.call("POST", "/token/refresh", map[string]string{"refresh_token": r1}); code != 200 {
		t.Fatalf("old refresh token within grace: %d", code)
	}
	h.now = h.now.Add(2 * time.Minute)
	if code, out := h.call("POST", "/token/refresh", map[string]string{"refresh_token": r1}); code != 400 || out["error"] != "invalid_grant" {
		t.Fatalf("old refresh token after grace: %d %v", code, out)
	}

	// Grants survive a restart, and only their owner sees and revokes them.
	store2, err := openStore(h.svc.cfg.DataDir, time.Minute, 24*time.Hour)
	if err != nil || len(store2.grants) != 1 {
		t.Fatalf("reload: %v %d", err, len(store2.grants))
	}
	h.as("bob")
	if _, out := h.call("GET", "/grants", nil); len(out) != 0 {
		t.Fatalf("bob sees alice's grants")
	}
	h.as("alice")
	w := httptest.NewRecorder()
	h.svc.routes().ServeHTTP(w, httptest.NewRequest("GET", "/grants", nil))
	var grants []map[string]any
	json.Unmarshal(w.Body.Bytes(), &grants)
	if len(grants) != 1 || grants[0]["hostname"] != "build-01" || strings.Contains(w.Body.String(), "Hash") {
		t.Fatalf("grants: %s", w.Body.String())
	}
	id := grants[0]["id"].(string)
	h.as("bob")
	if code, _ := h.call("DELETE", "/grants/"+id, nil); code != 404 {
		t.Fatalf("bob revokes alice's grant: %d", code)
	}
	h.as("alice")
	if code, _ := h.call("DELETE", "/grants/"+id, nil); code != 200 {
		t.Fatalf("revoke: %d", code)
	}
	if code, _ := h.call("POST", "/token/refresh", map[string]string{"refresh_token": t2["refresh_token"].(string)}); code != 400 {
		t.Fatalf("refresh after revoke: %d", code)
	}
}

func TestDenyAndExpiry(t *testing.T) {
	h := newHarness(t)
	_, s1 := h.call("POST", "/device/start", map[string]string{"hostname": "a"})
	h.as("alice")
	h.call("POST", "/device/deny", map[string]string{"userCode": s1["user_code"].(string)})
	if code, out := h.call("POST", "/device/token", map[string]string{"device_code": s1["device_code"].(string)}); code != 400 || out["error"] != "access_denied" {
		t.Fatalf("denied: %d %v", code, out)
	}

	_, s2 := h.call("POST", "/device/start", map[string]string{"hostname": "b"})
	h.now = h.now.Add(11 * time.Minute)
	if code, _ := h.call("POST", "/device/approve", map[string]string{"userCode": s2["user_code"].(string)}); code != 404 {
		t.Fatalf("approve expired: %d", code)
	}
	if code, out := h.call("POST", "/device/token", map[string]string{"device_code": s2["device_code"].(string)}); code != 400 || out["error"] != "expired_token" {
		t.Fatalf("poll expired: %d %v", code, out)
	}
}

func TestIdleGrantExpires(t *testing.T) {
	h := newHarness(t)
	_, s := h.call("POST", "/device/start", map[string]string{})
	h.as("alice")
	h.call("POST", "/device/approve", map[string]string{"userCode": s["user_code"].(string)})
	_, tok := h.call("POST", "/device/token", map[string]string{"device_code": s["device_code"].(string)})
	h.now = h.now.Add(25 * time.Hour) // refresh_token_ttl is 24h
	if code, _ := h.call("POST", "/token/refresh", map[string]string{"refresh_token": tok["refresh_token"].(string)}); code != 400 {
		t.Fatalf("idle grant: %d", code)
	}
}

func TestUserCode(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		c := newUserCode()
		if len(c) != 9 || c[4] != '-' || strings.Trim(strings.ReplaceAll(c, "-", ""), userCodeAlphabet) != "" {
			t.Fatalf("bad code %q", c)
		}
		seen[c] = true
	}
	if len(seen) < 199 {
		t.Fatal("codes repeat")
	}
	if normalizeUserCode("wdjb mjht") != "WDJB-MJHT" || normalizeUserCode("abc") != "" {
		t.Fatal("normalize")
	}
}

func TestNotConfigured(t *testing.T) {
	svc := &Service{err: errNotFound}
	w := httptest.NewRecorder()
	svc.routes().ServeHTTP(w, httptest.NewRequest("POST", "/device/start", strings.NewReader("{}")))
	if w.Code != 503 || !strings.Contains(w.Body.String(), "not_configured") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}
