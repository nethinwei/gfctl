package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const framesBody = `{"results":{"A":{"status":200,"frames":[{"schema":{"name":"s","fields":[{"name":"time","type":"time"},{"name":"order_id","type":"number"},{"name":"v","type":"number","labels":{"b":"2","a":"1"}}]},"data":{"values":[[1700000000000,1700000060000],[1234567890123456789,2],[1.5,null]]}}]},"B":{"status":400,"error":"bad query"}}}`

// fakeGrafana plays Grafana with the gfctl plugin: the plugin issues tokens to the pairing
// account, and the API accepts only the latest access token.
type fakeGrafana struct {
	*httptest.Server
	mu        sync.Mutex
	n         int
	access    string
	refresh   string
	refreshes int
	revoked   bool
}

func newFake(t *testing.T) *fakeGrafana {
	f := &fakeGrafana{access: "acc-0", refresh: "ref-0"}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeGrafana) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.HasPrefix(r.URL.Path, pluginBase) {
		if r.Header.Get("Authorization") != "Bearer pair" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var in map[string]string
		json.NewDecoder(r.Body).Decode(&in)
		switch strings.TrimPrefix(r.URL.Path, pluginBase) {
		case "/token/refresh":
			if f.revoked || in["refresh_token"] != f.refresh {
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"error":"invalid_grant","error_description":"log in again"}`)
				return
			}
			f.n++
			f.refreshes++
			f.access, f.refresh = fmt.Sprintf("acc-%d", f.n), fmt.Sprintf("ref-%d", f.n)
			json.NewEncoder(w).Encode(map[string]any{"access_token": f.access, "expires_in": 900, "refresh_token": f.refresh, "jwt_header": "X-JWT-Assertion", "login": "alice"})
		case "/token/revoke":
			f.revoked = true
			fmt.Fprint(w, `{}`)
		}
		return
	}
	if r.Header.Get("X-JWT-Assertion") != f.access || f.revoked {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.Header.Get("Origin") != "" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if r.URL.Path == "/api/ds/query" {
		fmt.Fprint(w, framesBody)
		return
	}
	fmt.Fprint(w, `{"login":"alice","name":"Alice"}`)
}

func (f *fakeGrafana) session(access string, expires time.Time) *Session {
	return &Session{URL: f.URL, PairingToken: "pair", JWTHeader: "X-JWT-Assertion", AccessToken: access, AccessExpires: expires.Unix(), RefreshToken: f.refresh}
}

func saved(t *testing.T, path string, s *Session) string {
	if err := saveSession(path, s); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRefreshBeforeExpiry(t *testing.T) {
	f := newFake(t)
	path := saved(t, filepath.Join(t.TempDir(), "s.json"), f.session("acc-0", time.Now().Add(30*time.Second)))
	c, _ := clientAt(path)
	if status, _, err := c.Do("GET", "/api/user", nil); err != nil || status != 200 {
		t.Fatalf("%d %v", status, err)
	}
	s, _ := loadSession(path)
	if f.refreshes != 1 || s.AccessToken != "acc-1" || s.RefreshToken != "ref-1" {
		t.Fatalf("refreshes=%d session=%+v", f.refreshes, s)
	}
}

func TestRefreshOnRejection(t *testing.T) {
	f := newFake(t)
	f.access = "acc-server" // Grafana no longer accepts the token the session has
	path := saved(t, filepath.Join(t.TempDir(), "s.json"), f.session("acc-old", time.Now().Add(time.Hour)))
	c, _ := clientAt(path)
	if status, _, err := c.Do("GET", "/api/user", nil); err != nil || status != 200 || f.refreshes != 1 {
		t.Fatalf("%d %v refreshes=%d", status, err, f.refreshes)
	}
}

func TestSharedSessionRefreshesOnce(t *testing.T) {
	f := newFake(t)
	path := saved(t, filepath.Join(t.TempDir(), "s.json"), f.session("acc-0", time.Now().Add(-time.Minute)))
	a, _ := clientAt(path)
	b, _ := clientAt(path) // loaded the same expired session before a refreshed it
	a.Do("GET", "/api/user", nil)
	if status, _, err := b.Do("GET", "/api/user", nil); err != nil || status != 200 {
		t.Fatalf("%d %v", status, err)
	}
	if f.refreshes != 1 {
		t.Fatalf("the second process should reuse the first one's token; refreshes=%d", f.refreshes)
	}
}

func TestRevoked(t *testing.T) {
	f := newFake(t)
	path := saved(t, filepath.Join(t.TempDir(), "s.json"), f.session("acc-0", time.Now().Add(time.Hour)))
	f.revoked = true
	c, _ := clientAt(path)
	if _, _, err := c.Do("GET", "/api/user", nil); err != errSessionExpired {
		t.Fatalf("want errSessionExpired, got %v", err)
	}
}

func clientAt(path string) (*Client, error) {
	s, err := loadSession(path)
	if err != nil {
		return nil, err
	}
	return newClient(s, path, ""), nil
}

func TestBuildDSQuery(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	b, err := buildDSQuery("U1", []byte(`[{"expr":"up"},{"refId":"X","expr":"up","intervalMs":5}]`), "now-6h", "now", now)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Queries  []map[string]any
		From, To string
	}
	json.Unmarshal(b, &got)
	q0, q1 := got.Queries[0], got.Queries[1]
	if q0["refId"] != "A" || q0["datasource"].(map[string]any)["uid"] != "U1" || q0["intervalMs"].(float64) != 21600 {
		t.Fatalf("first query: %v", q0)
	}
	if q1["refId"] != "X" || q1["intervalMs"].(float64) != 5 {
		t.Fatalf("second query keeps its fields: %v", q1)
	}
	if got.From != "now-6h" || got.To != "now" {
		t.Fatalf("from/to go to Grafana unchanged: %v", got)
	}
	if _, err := buildDSQuery("U1", []byte(`{bad`), "now-1h", "now", now); err == nil {
		t.Fatal("invalid JSON must fail")
	}
}

func TestDecodeAndOutputs(t *testing.T) {
	res, err := decodeDS([]byte(framesBody), 1)
	if err != nil {
		t.Fatal(err)
	}
	if res.Errors["B"] != "bad query" || len(res.Tables) != 1 {
		t.Fatalf("%+v", res)
	}
	tb := res.Tables[0]
	if !tb.Truncated || tb.TotalRows != 2 || len(tb.Rows) != 1 {
		t.Fatalf("truncation: %+v", tb)
	}
	if tb.Columns[2] != `v{a="1",b="2"}` {
		t.Fatalf("columns: %v", tb.Columns)
	}
	if cell(tb.Rows[0][0]) != "2023-11-14T22:13:20.000Z" || cell(tb.Rows[0][1]) != "1234567890123456789" {
		t.Fatalf("time or large integer: %v", tb.Rows[0])
	}

	full, _ := decodeDS([]byte(framesBody), 0)
	dir := t.TempDir()
	full.Tables = append(full.Tables, full.Tables[0])
	paths, err := writeCSVFiles(filepath.Join(dir, "r.csv"), full)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(paths[0]) != "r-A-1.csv" || filepath.Base(paths[1]) != "r-A-2.csv" {
		t.Fatalf("file names: %v", paths)
	}
	b, _ := os.ReadFile(paths[0])
	want := "time,order_id,\"v{a=\"\"1\"\",b=\"\"2\"\"}\"\n2023-11-14T22:13:20.000Z,1234567890123456789,1.5\n2023-11-14T22:14:20.000Z,2,\n"
	if string(b) != want {
		t.Fatalf("CSV:\n%s", b)
	}
	var sb strings.Builder
	printCSVSummary(&sb, full, paths)
	if !strings.Contains(sb.String(), "(2 rows, 3 columns)") || !strings.Contains(sb.String(), "B error: bad query") {
		t.Fatalf("summary:\n%s", sb.String())
	}
}
