package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/grafana/grafana-plugin-sdk-go/backend"
)

// fakeIdentity plays Grafana's /api/user: login → UID and server-admin flag, or an error.
type fakeIdentity struct {
	uids   map[string]string
	admins map[string]bool
	err    error
}

func (f *fakeIdentity) lookup(_ context.Context, login string) (grafanaUser, error) {
	if f.err != nil {
		return grafanaUser{}, f.err
	}
	uid, ok := f.uids[login]
	if !ok {
		return grafanaUser{}, errUserGone
	}
	return grafanaUser{UID: uid, IsGrafanaAdmin: f.admins[login]}, nil
}

type harness struct {
	t        *testing.T
	svc      *Service
	now      time.Time
	user     *backend.User // the signed-in caller; nil means none
	identity *fakeIdentity
}

func newHarness(t *testing.T) *harness {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &Config{DataDir: t.TempDir(), JWTHeader: "X-JWT-Assertion", Issuer: "gfctl", Audience: "gfctl",
		AccessTTL: 15 * time.Minute, RefreshTTL: 24 * time.Hour, CodeTTL: 10 * time.Minute}
	identity := &fakeIdentity{
		uids:   map[string]string{"alice": "u-alice", "bob": "u-bob", "root": "u-root"},
		admins: map[string]bool{"root": true},
	}
	h := &harness{t: t, now: time.Unix(1_800_000_000, 0), identity: identity}
	s := &Service{cfg: cfg, key: key, identity: h.identity, user: func(*http.Request) *backend.User { return h.user }}
	s.now = func() time.Time { return h.now }
	if s.grants, err = openGrantStore(cfg.DataDir, cfg.RefreshTTL, s.clock); err != nil {
		t.Fatal(err)
	}
	s.devices = newDeviceStore(cfg.CodeTTL, s.clock)
	h.svc = s
	return h
}

func (h *harness) call(method, path string, body any) (int, map[string]any) {
	h.t.Helper()
	code, raw := h.raw(method, path, body)
	var out map[string]any
	json.Unmarshal(raw, &out)
	return code, out
}

func (h *harness) raw(method, path string, body any) (int, []byte) {
	var r *http.Request
	if body != nil {
		b, _ := json.Marshal(body)
		r = httptest.NewRequest(method, path, strings.NewReader(string(b)))
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	w := httptest.NewRecorder()
	h.svc.routes().ServeHTTP(w, r)
	return w.Code, w.Body.Bytes()
}

func (h *harness) as(login string) { h.user = &backend.User{Login: login} }

// expect calls the plugin and checks the status and, when given, the error code.
func (h *harness) expect(method, path string, body any, status int, errCode string) map[string]any {
	h.t.Helper()
	code, out := h.call(method, path, body)
	if code != status || (errCode != "" && out["error"] != errCode) {
		h.t.Fatalf("%s %s: got %d %v, want %d %s", method, path, code, out, status, errCode)
	}
	return out
}

func (h *harness) poll(deviceCode string, status int, errCode string) map[string]any {
	h.t.Helper()
	return h.expect("POST", "/device/token", map[string]string{"device_code": deviceCode}, status, errCode)
}

func (h *harness) decide(action, userCode string, status int) {
	h.t.Helper()
	h.expect("POST", "/device/"+action, map[string]string{"userCode": userCode}, status, "")
}

// login runs the whole device flow for a user and returns the token answer.
func (h *harness) login(login string) map[string]any {
	h.t.Helper()
	_, s := h.call("POST", "/device/start", map[string]string{"hostname": "build-01", "client": "gfctl/test"})
	h.as(login)
	h.decide("approve", s["user_code"].(string), 200)
	return h.poll(s["device_code"].(string), 200, "")
}

func (h *harness) refresh(token string) (int, map[string]any) {
	return h.call("POST", "/token/refresh", map[string]string{"refresh_token": token})
}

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
	if code != 200 || start["expires_in"].(float64) != 600 {
		t.Fatalf("start: %d %v", code, start)
	}
	device, user := start["device_code"].(string), start["user_code"].(string)
	if !strings.HasSuffix(start["verification_uri"].(string), user) {
		t.Fatalf("verification_uri: %v", start)
	}
	h.poll(device, 400, "authorization_pending")

	// Only a signed-in person approves, never a service account.
	h.user = nil
	if code, _ := h.call("POST", "/device/approve", map[string]string{"userCode": user}); code != 401 {
		t.Fatalf("anonymous approve: %d", code)
	}
	h.as("sa-1-pairing")
	if code, _ := h.call("POST", "/device/approve", map[string]string{"userCode": user}); code != 403 {
		t.Fatalf("service account approve: %d", code)
	}
	// Approval fails, and is not recorded, when Grafana does not accept the plugin's tokens.
	h.as("alice")
	h.identity.err = errUserGone
	if code, _ := h.call("POST", "/device/approve", map[string]string{"userCode": user}); code != 502 {
		t.Fatalf("approve without working [auth.jwt]: %d", code)
	}
	h.identity.err = nil

	typed := strings.ToLower(strings.ReplaceAll(user, "-", "")) // as a person might type it
	if out := h.expect("GET", "/device?code="+typed, nil, 200, ""); out["hostname"] != "build-01" {
		t.Fatalf("lookup: %v", out)
	}
	if code, _ := h.call("POST", "/device/approve", map[string]string{"userCode": user}); code != 200 {
		t.Fatalf("approve: %d", code)
	}
	if code, _ := h.call("POST", "/device/deny", map[string]string{"userCode": user}); code != 409 {
		t.Fatalf("second decision: %d", code)
	}

	code, tok := h.call("POST", "/device/token", map[string]string{"device_code": device})
	if code != 200 || tok["login"] != "alice" || tok["jwt_header"] != "X-JWT-Assertion" {
		t.Fatalf("poll after approval: %d %v", code, tok)
	}
	c := claims(t, tok["access_token"].(string))
	exp := float64(h.now.Add(15 * time.Minute).Unix())
	if c["sub"] != "alice" || c["aud"] != "gfctl" || c["iss"] != "gfctl" || c["exp"].(float64) != exp {
		t.Fatalf("claims: %v", c)
	}
	if _, ok := c["name"]; ok {
		t.Fatal("the token must not carry name: Grafana would overwrite the profile with it")
	}
	h.poll(device, 400, "expired_token") // a device code works once
}

func TestRefreshRotationAndReuse(t *testing.T) {
	h := newHarness(t)
	r1 := h.login("alice")["refresh_token"].(string)

	code, t2 := h.refresh(r1)
	if code != 200 || t2["refresh_token"] == r1 {
		t.Fatalf("refresh: %d %v", code, t2)
	}
	r2 := t2["refresh_token"].(string)
	// Within the grace period the previous token still works (a lost answer can be retried).
	code, t3 := h.refresh(r1)
	if code != 200 {
		t.Fatalf("previous token within grace: %d", code)
	}
	r3 := t3["refresh_token"].(string)
	// r2 is now the previous token; after the grace period, its use means a copy is around:
	// the whole grant goes, the newest token included.
	h.now = h.now.Add(2 * time.Minute)
	if code, out := h.refresh(r2); code != 400 || out["error"] != "invalid_grant" {
		t.Fatalf("reused token: %d %v", code, out)
	}
	if code, _ := h.refresh(r3); code != 400 {
		t.Fatalf("grant should be revoked after reuse: %d", code)
	}
	if code, _ := h.refresh(r1); code != 400 {
		t.Fatalf("an older token must not work: %d", code)
	}
}

func TestRefreshChecksTheUser(t *testing.T) {
	h := newHarness(t)
	r := h.login("alice")["refresh_token"].(string)

	// Grafana unreachable: a server error, and the grant stays.
	h.identity.err = errors.New("connection refused")
	if code, out := h.refresh(r); code != 500 || out["error"] != "server_error" {
		t.Fatalf("unreachable Grafana: %d %v", code, out)
	}
	h.identity.err = nil
	code, tok := h.refresh(r)
	if code != 200 {
		t.Fatalf("refresh after outage: %d", code)
	}

	// alice was deleted and someone else got her login: the grant goes.
	h.identity.uids["alice"] = "u-someone-else"
	if code, _ := h.refresh(tok["refresh_token"].(string)); code != 400 {
		t.Fatalf("login now means another user: %d", code)
	}
	if len(h.svc.grants.list("alice")) != 0 {
		t.Fatal("the grant should be revoked")
	}

	// A deleted user: the grant goes too.
	h2 := newHarness(t)
	r = h2.login("bob")["refresh_token"].(string)
	delete(h2.identity.uids, "bob")
	if code, _ := h2.refresh(r); code != 400 || len(h2.svc.grants.list("bob")) != 0 {
		t.Fatalf("deleted user: %d", code)
	}
}

func TestGrantsPersistAndBelongToTheirOwner(t *testing.T) {
	h := newHarness(t)
	tok := h.login("alice")
	_, t2 := h.refresh(tok["refresh_token"].(string))

	reopened, err := openGrantStore(h.svc.cfg.DataDir, 24*time.Hour, h.svc.clock)
	if err != nil {
		t.Fatal(err)
	}
	h.svc.grants = reopened
	if code, _ := h.refresh(t2["refresh_token"].(string)); code != 200 {
		t.Fatalf("refresh after restart: %d", code)
	}
	b, _ := os.ReadFile(filepath.Join(h.svc.cfg.DataDir, "grants.json"))
	if strings.Contains(string(b), t2["refresh_token"].(string)) {
		t.Fatal("refresh tokens must be stored hashed")
	}

	h.as("bob")
	if _, raw := h.raw("GET", "/grants", nil); string(raw) != "[]\n" {
		t.Fatalf("bob sees alice's devices: %s", raw)
	}
	h.as("alice")
	_, raw := h.raw("GET", "/grants", nil)
	var devices []map[string]any
	json.Unmarshal(raw, &devices)
	if len(devices) != 1 || devices[0]["hostname"] != "build-01" || strings.Contains(string(raw), "Hash") {
		t.Fatalf("devices: %s", raw)
	}
	id := devices[0]["id"].(string)
	h.as("bob")
	if code, _ := h.call("DELETE", "/grants/"+id, nil); code != 404 {
		t.Fatalf("bob signs out alice's device: %d", code)
	}
	h.as("alice")
	if code, _ := h.call("DELETE", "/grants/"+id, nil); code != 200 {
		t.Fatalf("sign out: %d", code)
	}
}

func TestDenyExpiryAndIdleGrants(t *testing.T) {
	h := newHarness(t)
	_, s1 := h.call("POST", "/device/start", map[string]string{})
	h.as("alice")
	h.call("POST", "/device/deny", map[string]string{"userCode": s1["user_code"].(string)})
	h.poll(s1["device_code"].(string), 400, "access_denied")

	_, s2 := h.call("POST", "/device/start", map[string]string{})
	h.now = h.now.Add(11 * time.Minute)
	h.decide("approve", s2["user_code"].(string), 404)
	h.poll(s2["device_code"].(string), 400, "expired_token")

	r := h.login("alice")["refresh_token"].(string)
	h.now = h.now.Add(25 * time.Hour) // refresh_token_ttl is 24h
	if code, _ := h.refresh(r); code != 400 {
		t.Fatalf("idle grant: %d", code)
	}
}

func TestLogout(t *testing.T) {
	h := newHarness(t)
	r := h.login("alice")["refresh_token"].(string)
	if code, _ := h.call("POST", "/token/revoke", map[string]string{"refresh_token": r}); code != 200 {
		t.Fatalf("revoke: %d", code)
	}
	if code, _ := h.refresh(r); code != 400 {
		t.Fatalf("refresh after logout: %d", code)
	}
}

func TestNotConfiguredHidesTheCause(t *testing.T) {
	svc := &Service{err: errors.New("open /etc/secret/path: permission denied")}
	w := httptest.NewRecorder()
	svc.routes().ServeHTTP(w, httptest.NewRequest("POST", "/device/start", strings.NewReader("{}")))
	body := w.Body.String()
	if w.Code != 503 || !strings.Contains(body, "not_configured") || strings.Contains(body, "/etc/secret") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

func TestLoadPrivateKey(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, bits int, pkcs8 bool) string {
		k, _ := rsa.GenerateKey(rand.Reader, bits)
		var blk *pem.Block
		if pkcs8 {
			b, _ := x509.MarshalPKCS8PrivateKey(k)
			blk = &pem.Block{Type: "PRIVATE KEY", Bytes: b}
		} else {
			blk = &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}
		}
		p := filepath.Join(dir, name)
		os.WriteFile(p, pem.EncodeToMemory(blk), 0o600)
		return p
	}
	if _, err := loadPrivateKey(write("ok1", 2048, false)); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPrivateKey(write("ok8", 2048, true)); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{write("small1", 1024, false), write("small8", 1024, true)} {
		if _, err := loadPrivateKey(p); err == nil {
			t.Fatalf("%s: a 1024-bit key must be refused", p)
		}
	}
	p := write("open", 2048, true)
	if keyFileWarning(p) != "" {
		t.Fatal("mode 600 needs no warning")
	}
	os.Chmod(p, 0o644)
	if keyFileWarning(p) == "" {
		t.Fatal("mode 644 needs a warning")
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

func TestAdminSignsOutAnyDevice(t *testing.T) {
	h := newHarness(t)
	aliceToken := h.login("alice")["refresh_token"].(string)
	h.login("alice")
	bobToken := h.login("bob")["refresh_token"].(string)

	// Only server admins, as Grafana reports them, see and sign out other users' devices.
	h.as("bob")
	h.expect("GET", "/admin/grants", nil, 403, "forbidden")
	h.expect("DELETE", "/admin/users/alice/grants", nil, 403, "forbidden")
	h.identity.err = errors.New("connection refused")
	h.as("root")
	h.expect("GET", "/admin/grants", nil, 502, "server_error")
	h.identity.err = nil

	_, raw := h.raw("GET", "/admin/grants", nil)
	var devices []map[string]any
	if err := json.Unmarshal(raw, &devices); err != nil || len(devices) != 3 {
		t.Fatalf("all devices: %s", raw)
	}
	var bobsID string
	for _, d := range devices {
		if d["login"] == "bob" {
			bobsID = d["id"].(string)
		}
	}
	h.expect("DELETE", "/admin/grants/"+bobsID, nil, 200, "")
	h.expect("DELETE", "/admin/grants/"+bobsID, nil, 404, "not_found")
	if code, _ := h.refresh(bobToken); code != 400 {
		t.Fatalf("bob's device should be signed out: %d", code)
	}

	if out := h.expect("DELETE", "/admin/users/alice/grants", nil, 200, ""); out["signedOut"] != 2.0 {
		t.Fatalf("sign out alice: %v", out)
	}
	if code, _ := h.refresh(aliceToken); code != 400 {
		t.Fatalf("alice's device should be signed out: %d", code)
	}
}
