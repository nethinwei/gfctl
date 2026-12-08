package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nethinwei/gfctl/internal/protocol"
)

const framesBody = `{"results": {
  "A": {"status": 200, "frames": [{
    "schema": {"name": "s", "fields": [
      {"name": "time", "type": "time"},
      {"name": "order_id", "type": "number"},
      {"name": "v", "type": "number", "labels": {"b": "2", "a": "1"}}]},
    "data": {"values": [[1700000000000, 1700000060000], [1234567890123456789, 2], [1.5, null]]}}]},
  "B": {"status": 400, "error": "bad query"}}}`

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
	if strings.HasPrefix(r.URL.Path, protocol.ResourceBase) {
		if r.Header.Get("Authorization") != "Bearer pair" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var in map[string]string
		json.NewDecoder(r.Body).Decode(&in)
		switch strings.TrimPrefix(r.URL.Path, protocol.ResourceBase) {
		case "/token/refresh":
			if f.revoked || in["refresh_token"] != f.refresh {
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"error":"invalid_grant","error_description":"log in again"}`)
				return
			}
			f.n++
			f.refreshes++
			f.access, f.refresh = fmt.Sprintf("acc-%d", f.n), fmt.Sprintf("ref-%d", f.n)
			_ = json.NewEncoder(w).Encode(protocol.TokenResponse{AccessToken: f.access, ExpiresIn: 900,
				RefreshToken: f.refresh, JWTHeader: "X-JWT-Assertion", Login: "alice"})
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
	if r.URL.Path == "/api/frontend/settings" {
		fmt.Fprint(w, `{"datasources":{"Hologres":{"uid":"pg","type":"grafana-postgresql-datasource"},
			"Custom":{"uid":"cu","type":"acme-datasource"},"-- Grafana --":{"uid":"grafana","meta":{"builtIn":true}}}}`)
		return
	}
	if r.URL.Path == "/api/ds/query" {
		fmt.Fprint(w, framesBody)
		return
	}
	fmt.Fprint(w, `{"login":"alice","name":"Alice"}`)
}

func (f *fakeGrafana) session(access string, expires time.Time) *Session {
	return &Session{URL: f.URL, PairingToken: "pair", JWTHeader: "X-JWT-Assertion",
		AccessToken: access, AccessExpires: expires.Unix(), RefreshToken: f.refresh}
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
	if _, _, err := c.Do("GET", "/api/user", nil); !errors.Is(err, errSessionExpired) {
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
	queries := `[{"expr":"up"},{"refId":"X","expr":"up","intervalMs":5}]`
	qs, err := decodeQueries([]byte(queries))
	if err != nil {
		t.Fatal(err)
	}
	b, err := buildDSQuery("U1", qs, "now-6h", "now", now)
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
	if _, err := decodeQueries([]byte(`{bad`)); err == nil {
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
	want := "time,order_id,\"v{a=\"\"1\"\",b=\"\"2\"\"}\"\n" +
		"2023-11-14T22:13:20.000Z,1234567890123456789,1.5\n" +
		"2023-11-14T22:14:20.000Z,2,\n"
	if string(b) != want {
		t.Fatalf("CSV:\n%s", b)
	}
	var sb strings.Builder
	writeCSVSummary(&sb, full, paths)
	if !strings.Contains(sb.String(), "(2 rows, 3 columns)") || !strings.Contains(sb.String(), "B error: bad query") {
		t.Fatalf("summary:\n%s", sb.String())
	}
}

func TestCheckURL(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://grafana.example.com/": true,
		"http://localhost:3000":        true,
		"http://127.0.0.1:3000":        true,
		"http://[::1]:3000":            true,
		"http://grafana.example.com":   false,
		"grafana.example.com":          false,
		"ftp://grafana.example.com":    false,
	} {
		if _, err := checkURL(raw, false); (err == nil) != ok {
			t.Errorf("%s: err=%v", raw, err)
		}
	}
	if u, err := checkURL("http://grafana.example.com/", true); err != nil || u != "http://grafana.example.com" {
		t.Fatalf("--insecure: %q %v", u, err)
	}
}

func TestReadOnly(t *testing.T) {
	for _, c := range []struct {
		method, path string
		want         bool
	}{
		{"GET", "/api/search", true},
		{"POST", "/api/ds/query", true},
		{"POST", "/api/ds/query?ds_type=x", true},
		{"POST", "/api/ds/query/x", false},
		{"POST", "/api/folders", false},
		{"DELETE", "/api/dashboards/uid/x", false},
	} {
		if readOnly(c.method, c.path) != c.want {
			t.Errorf("%s %s", c.method, c.path)
		}
	}
}

func TestErrorsInRefIDOrder(t *testing.T) {
	res := &queryResult{Errors: map[string]string{"C": "c", "A": "a", "B": "b"}}
	var sb strings.Builder
	writeTSV(&sb, res)
	if sb.String() != "# A error: a\n# B error: b\n# C error: c\n" {
		t.Fatalf("%q", sb.String())
	}
}

func TestSkillInstall(t *testing.T) {
	dir := t.TempDir()
	if err := cmdSkill([]string{"install", "--dir", dir}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "gfctl", "SKILL.md"))
	if err != nil || !strings.HasPrefix(string(b), "---\nname: gfctl\n") {
		t.Fatalf("skill: %v %q", err, b[:min(len(b), 40)])
	}
	if err := cmdSkill([]string{"bogus"}); err == nil {
		t.Fatal("an unknown subcommand must fail")
	}
}

func TestDisplayNameIsNotRepeated(t *testing.T) {
	body := `{"results":{"A":{"frames":[{"schema":{"fields":[
	  {"name":"Time","type":"time"},
	  {"name":"Value","type":"number","labels":{"job":"api"},"config":{"displayNameFromDS":"{job=\"api\"}"}}]},
	  "data":{"values":[[1700000000000],[1]]}}]}}}`
	res, err := decodeDS([]byte(body), 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Tables[0].Columns[1]; got != `{job="api"}` {
		t.Fatalf("column: %q", got)
	}
}

func TestNoticesAreShown(t *testing.T) {
	body := `{"results":{"A":{"frames":[{"schema":{"meta":{"notices":[
	  {"severity":"warning","text":"SLS returned incomplete results (progress: Incomplete)."}]},
	  "fields":[{"name":"n","type":"number"}]},"data":{"values":[[42]]}}]}}}`
	res, err := decodeDS([]byte(body), 0)
	if err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	writeTSV(&sb, res)
	if !strings.Contains(sb.String(), "# A warning: SLS returned incomplete results (progress: Incomplete).\n") {
		t.Fatalf("TSV:\n%s", sb.String())
	}
	b, _ := json.Marshal(res)
	if !strings.Contains(string(b), `"notices":["warning: SLS returned incomplete results`) {
		t.Fatalf("JSON: %s", b)
	}
	sb.Reset()
	writeCSVSummary(&sb, res, []string{"x.csv"})
	if !strings.Contains(sb.String(), "# A warning:") {
		t.Fatalf("CSV summary:\n%s", sb.String())
	}
}

func TestParams(t *testing.T) {
	p := params{}
	for _, s := range []string{"logstore=app-log", "maxLines=1000", "rawQuery=true", "id=\"123\"",
		`filters=[{"tag":"service.name"}]`, "where=a=b", "empty="} {
		if err := p.Set(s); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := json.Marshal(p)
	want := `{"empty":"","filters":[{"tag":"service.name"}],"id":"123","logstore":"app-log",` +
		`"maxLines":1000,"rawQuery":true,"where":"a=b"}`
	if string(got) != want {
		t.Fatalf("got %s", got)
	}
	if err := p.Set("novalue"); err == nil {
		t.Fatal("a param without = must fail")
	}
}

func TestTextQuery(t *testing.T) {
	f := newFake(t)
	c := newClient(f.session(f.access, time.Now().Add(time.Hour)), filepath.Join(t.TempDir(), "s.json"), "")
	q, err := textQuery(c, "pg", "select 1", "")
	if err != nil {
		t.Fatal(err)
	}
	if q["rawSql"] != "select 1" || q["format"] != "table" || q["rawQuery"] != true {
		t.Fatalf("SQL query: %v", q)
	}
	if _, err := textQuery(c, "cu", "x", ""); err == nil || !strings.Contains(err.Error(), "--query-field") {
		t.Fatalf("unknown type must ask for --query-field: %v", err)
	}
	if q, err = textQuery(c, "cu", "x", "search"); err != nil || len(q) != 1 || q["search"] != "x" {
		t.Fatalf("--query-field: %v %v", q, err)
	}
	if _, err := textQuery(c, "nope", "x", ""); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("unknown uid: %v", err)
	}
}

func TestQueryArgs(t *testing.T) {
	o, err := parseQueryArgs([]string{"U", "-q", "up", "-p", "a=1", "--from", "now-6h"})
	if err != nil || o.uid != "U" || o.text != "up" || o.params["a"] != json.Number("1") {
		t.Fatalf("%+v %v", o, err)
	}
	for _, args := range [][]string{{"U", "-q", "up", "extra"}, {"U"}, {"U", "{}", "--query-field", "x"}} {
		if _, err := parseQueryArgs(args); err == nil {
			t.Fatalf("%v must fail", args)
		}
	}
}

func TestMergeTimeSeries(t *testing.T) {
	body := `{"results":{"A":{"frames":[
	  {"schema":{"meta":{"type":"timeseries-multi"},"fields":[{"name":"Time","type":"time"},
	    {"name":"Value","type":"number","labels":{"job":"a"}}]},"data":{"values":[[2000,1000],[2,1]]}},
	  {"schema":{"meta":{"type":"timeseries-multi"},"fields":[{"name":"Time","type":"time"},
	    {"name":"Value","type":"number","labels":{"job":"b"}}]},"data":{"values":[[2000,3000],[20,30]]}}]}}}`
	res, err := decodeDS([]byte(body), 0)
	if err != nil || len(res.Tables) != 1 {
		t.Fatalf("one table expected: %+v %v", res, err)
	}
	got, _ := json.Marshal(res.Tables[0])
	want := `{"refId":"A","columns":["Time","Value{job=\"a\"}","Value{job=\"b\"}"],"rows":[` +
		`["1970-01-01T00:00:01.000Z",1,null],["1970-01-01T00:00:02.000Z",2,20],["1970-01-01T00:00:03.000Z",null,30]],` +
		`"totalRows":3}`
	if string(got) != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestMergeNumbers(t *testing.T) {
	body := `{"results":{"A":{"frames":[
	  {"schema":{"meta":{"type":"numeric-multi"},"fields":[
	    {"name":"Value","type":"number","labels":{"job":"a"}}]},"data":{"values":[[1]]}},
	  {"schema":{"meta":{"type":"numeric-multi"},"fields":[
	    {"name":"Value","type":"number","labels":{"job":"b","env":"x"}}]},"data":{"values":[[2]]}}]}}}`
	res, _ := decodeDS([]byte(body), 0)
	got, _ := json.Marshal(res.Tables)
	want := `[{"refId":"A","columns":["env","job","Value"],"rows":[[null,"a",1],["x","b",2]],"totalRows":2}]`
	if string(got) != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestOtherFramesAreNotMerged(t *testing.T) {
	body := `{"results":{"A":{"frames":[
	  {"schema":{"fields":[{"name":"n","type":"number"}]},"data":{"values":[[1]]}},
	  {"schema":{"fields":[{"name":"n","type":"number"}]},"data":{"values":[[2]]}}]}}}`
	if res, _ := decodeDS([]byte(body), 0); len(res.Tables) != 2 {
		t.Fatalf("frames without a multi type stay apart: %+v", res.Tables)
	}
}

func TestFailedQueryIsNotAnEmptyResult(t *testing.T) {
	body := `{"results":{"A":{"error":"division by zero","status":500,
	  "frames":[{"schema":{"fields":[]},"data":{"values":[]}}]}}}`
	res, _ := decodeDS([]byte(body), 0)
	if len(res.Tables) != 0 || res.Errors["A"] == "" {
		t.Fatalf("the empty frame of a failed query is dropped: %+v", res)
	}
	err := printQueryResult(&queryOptions{format: "tsv"}, http.StatusInternalServerError, []byte(body))
	if err == nil {
		t.Fatal("a failed query must end with an error")
	}
}

func TestKeepColumns(t *testing.T) {
	res, _ := decodeDS([]byte(framesBody), 0)
	if err := res.keepColumns([]string{"v{a=\"1\",b=\"2\"}", "time"}); err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(res.Tables[0].Rows[0])
	if string(got) != `[1.5,"2023-11-14T22:13:20.000Z"]` || res.Tables[0].Columns[1] != "time" {
		t.Fatalf("got %s %v", got, res.Tables[0].Columns)
	}
	if err := res.keepColumns([]string{"nope"}); err == nil || !strings.Contains(err.Error(), "its columns") {
		t.Fatalf("an unknown column must list the columns: %v", err)
	}
}
