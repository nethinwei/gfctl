// Command gfctl uses Grafana from the command line as the signed-in person: it logs in with the
// gfctl Grafana plugin (device login, like gh auth login) and then calls the Grafana API with that
// person's permissions. It is meant for people and for AI agents that cannot use a browser.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"
)

var version = "dev"

const usage = `gfctl: use Grafana from the command line as yourself.

Requests run with your own Grafana permissions. Logging in needs the gfctl plugin on the Grafana
server (see https://github.com/nethinwei/gfctl).

Log in (once per machine; the login renews itself while it is used):
  gfctl login --url https://grafana.example.com
      Prints a link and a code. Open the link in a browser where you are signed in to Grafana,
      check the code and approve. The command waits for the approval.
      The pairing token comes from $GFCTL_PAIRING_TOKEN, --pairing-token-file, or a prompt.
  gfctl logout                       sign this machine out and delete the local login

Commands (options may come before or after the arguments):
  gfctl whoami                       the current user, organizations and roles
  gfctl ds [--org N]                 data sources: uid, type, name
  gfctl query <ds-uid> <query> [options]
      Runs queries like Explore does (POST /api/ds/query).
      <query>  a JSON object or array; "-" reads stdin, "@file" reads a file.
               refId defaults to A, B, …; datasource is set to <ds-uid>.
      --from now-1h --to now         time range: now, now-15m/-6h/-7d, epoch ms or RFC 3339
      --max-rows 200                 rows printed per table (0: no limit)
      --format tsv|json|raw          default tsv; raw is Grafana's response
      --out file.csv                 write every row to CSV (no --max-rows limit) and print only
                                     the file name, row count and 5 sample rows. Use it for big
                                     results, to keep them out of an agent's context.
  gfctl api <METHOD> <path> [body]   any Grafana API; prints the response
      Only GET and POST /api/ds/query run by default; add --write for other changes.

Common options:
  --org N        organization ID (header X-Grafana-Org-Id); default: the user's current one

Query fields by data source (the targets of a dashboard panel show the same fields):
  Prometheus     {"expr":"sum(rate(http_requests_total[5m]))","range":true}
  Loki           {"expr":"{job=\"api\"} |= \"error\"","queryType":"range"}
  Tempo          {"queryType":"traceql","query":"{ resource.service.name = \"api\" }","limit":20}
  MySQL          {"rawSql":"select ...","format":"table"}
  PostgreSQL     {"rawSql":"select ...","format":"table","rawQuery":true}
  Panel targets: gfctl api GET /api/dashboards/uid/<uid>

Files: the login is kept in $GFCTL_SESSION_FILE, by default gfctl/session.json in the user config
directory (mode 600). Exit codes: 0 ok; 1 error; 3 not logged in or login expired.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(1)
	}
	var err error
	switch cmd, args := os.Args[1], os.Args[2:]; cmd {
	case "login":
		err = cmdLogin(args)
	case "logout":
		err = cmdLogout(args)
	case "whoami":
		err = cmdWhoami(args)
	case "ds":
		err = cmdDS(args)
	case "query":
		err = cmdQuery(args)
	case "api":
		err = cmdAPI(args)
	case "version", "--version":
		fmt.Println(version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		err = fmt.Errorf("unknown command %q; see gfctl help", cmd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "gfctl:", err)
		if errors.Is(err, errSessionExpired) || errors.Is(err, errNoSession) {
			os.Exit(3)
		}
		os.Exit(1)
	}
}

// parse allows options between arguments, e.g. gfctl query UID '{...}' --from now-6h.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	fs.SetOutput(io.Discard)
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos, args = append(pos, args[0]), args[1:]
	}
}

func client(org string) (*Client, error) {
	path, err := sessionPath()
	if err != nil {
		return nil, err
	}
	sess, err := loadSession(path)
	if err != nil {
		return nil, err
	}
	return newClient(sess, path, org), nil
}

func call(c *Client, method, path string, body []byte) ([]byte, error) {
	status, resp, err := c.Do(method, path, body)
	if err != nil {
		return nil, err
	}
	if status < 200 || status > 299 {
		return resp, fmt.Errorf("%s %s: HTTP %d: %s", method, path, status, strings.TrimSpace(string(resp)))
	}
	return resp, nil
}

func cmdLogin(args []string) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	u := fs.String("url", os.Getenv("GFCTL_URL"), "Grafana URL")
	pairingFile := fs.String("pairing-token-file", "", "file with the pairing token")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	path, err := sessionPath()
	if err != nil {
		return err
	}
	old, _ := loadSession(path)
	if *u == "" && old != nil {
		*u = old.URL
	}
	if *u == "" {
		return errors.New("missing --url (or $GFCTL_URL)")
	}
	if p, err := url.Parse(*u); err != nil || p.Scheme == "" || p.Host == "" {
		return fmt.Errorf("--url is not a full URL: %s", *u)
	}
	base := strings.TrimRight(*u, "/")

	pairing := os.Getenv("GFCTL_PAIRING_TOKEN")
	if *pairingFile != "" {
		b, err := os.ReadFile(*pairingFile)
		if err != nil {
			return err
		}
		pairing = strings.TrimSpace(string(b))
	}
	if pairing == "" && old != nil && old.URL == base {
		pairing = old.PairingToken
	}
	if pairing == "" {
		if pairing, err = readSecret("Pairing token (ask your Grafana admin; input is hidden): "); err != nil {
			return err
		}
	}
	if pairing == "" {
		return errors.New("no pairing token: set $GFCTL_PAIRING_TOKEN or use --pairing-token-file")
	}

	sess := &Session{URL: base, PairingToken: pairing}
	c := newClient(sess, "", "")
	hostname, _ := os.Hostname()
	var start struct {
		DeviceCode      string `json:"device_code"`
		UserCode        string `json:"user_code"`
		VerificationURI string `json:"verification_uri"`
		ExpiresIn       int    `json:"expires_in"`
		Interval        int    `json:"interval"`
	}
	if err := c.plugin("/device/start", map[string]string{"hostname": hostname, "client": "gfctl/" + version}, &start); err != nil {
		return fmt.Errorf("start login: %w", err)
	}
	fmt.Fprintf(os.Stderr, "Open this link in a browser where you are signed in to Grafana, check the code and approve:\n\n  %s%s\n\n  Code: %s (expires in %d minutes)\n\nWaiting for approval…\n",
		base, start.VerificationURI, start.UserCode, (start.ExpiresIn+59)/60)

	interval := time.Duration(max(start.Interval, 1)) * time.Second
	deadline := time.Now().Add(time.Duration(start.ExpiresIn) * time.Second)
	for {
		time.Sleep(interval)
		var t tokenResponse
		err := c.plugin("/device/token", map[string]string{"device_code": start.DeviceCode}, &t)
		var pe *pluginError
		if errors.As(err, &pe) {
			switch pe.Code {
			case "authorization_pending":
				if time.Now().After(deadline) {
					return errors.New("the login request expired, run gfctl login again")
				}
				continue
			case "slow_down":
				interval += 2 * time.Second
				continue
			}
		}
		if err != nil {
			return err
		}
		c.apply(&t)
		break
	}
	if err := saveSession(path, sess); err != nil {
		return err
	}
	c.path = path
	b, err := call(c, http.MethodGet, "/api/user", nil)
	if err != nil {
		return err
	}
	var user struct{ Login, Name string }
	json.Unmarshal(b, &user)
	fmt.Printf("Logged in to %s as %s (%s)\n", base, user.Name, user.Login)
	return nil
}

func readSecret(prompt string) (string, error) {
	if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprint(os.Stderr, prompt)
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		return strings.TrimSpace(string(b)), err
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func cmdLogout(args []string) error {
	path, err := sessionPath()
	if err != nil {
		return err
	}
	if c, err := client(""); err == nil {
		var out struct{}
		if err := c.plugin("/token/revoke", map[string]string{"refresh_token": c.sess.RefreshToken}, &out); err != nil {
			fmt.Fprintln(os.Stderr, "gfctl: could not revoke the login on the server:", err)
		}
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	fmt.Println("Logged out")
	return nil
}

func cmdWhoami(args []string) error {
	fs := flag.NewFlagSet("whoami", flag.ContinueOnError)
	if _, err := parse(fs, args); err != nil {
		return err
	}
	c, err := client("")
	if err != nil {
		return err
	}
	b, err := call(c, http.MethodGet, "/api/user", nil)
	if err != nil {
		return err
	}
	var user struct {
		Login, Name, Email string
		OrgID              int  `json:"orgId"`
		IsGrafanaAdmin     bool `json:"isGrafanaAdmin"`
	}
	if err := json.Unmarshal(b, &user); err != nil {
		return err
	}
	fmt.Printf("%s (%s) %s\ncurrent org %d, server admin %v, %s\n", user.Name, user.Login, user.Email, user.OrgID, user.IsGrafanaAdmin, c.sess.URL)
	b, err = call(c, http.MethodGet, "/api/user/orgs", nil)
	if err != nil {
		return err
	}
	var orgs []struct {
		OrgID      int `json:"orgId"`
		Name, Role string
	}
	json.Unmarshal(b, &orgs)
	fmt.Println("orgId\trole\torganization")
	for _, o := range orgs {
		fmt.Printf("%d\t%s\t%s\n", o.OrgID, o.Role, o.Name)
	}
	return nil
}

func cmdDS(args []string) error {
	fs := flag.NewFlagSet("ds", flag.ContinueOnError)
	org := fs.String("org", "", "organization ID")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	c, err := client(*org)
	if err != nil {
		return err
	}
	// frontend/settings rather than /api/datasources: Viewers can read it, and it lists exactly the
	// data sources the user can use.
	b, err := call(c, http.MethodGet, "/api/frontend/settings", nil)
	if err != nil {
		return err
	}
	var settings struct {
		Datasources map[string]struct {
			UID, Type, Name string
			IsDefault       bool `json:"isDefault"`
			Meta            struct {
				BuiltIn bool `json:"builtIn"`
			} `json:"meta"`
		} `json:"datasources"`
	}
	if err := json.Unmarshal(b, &settings); err != nil {
		return err
	}
	type row struct{ uid, typ, name string }
	var rows []row
	for _, d := range settings.Datasources {
		if d.Meta.BuiltIn {
			continue
		}
		name := d.Name
		if d.IsDefault {
			name += " (default)"
		}
		rows = append(rows, row{d.UID, d.Type, name})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].typ+rows[i].name < rows[j].typ+rows[j].name })
	fmt.Println("uid\ttype\tname")
	for _, r := range rows {
		fmt.Printf("%s\t%s\t%s\n", r.uid, r.typ, r.name)
	}
	return nil
}

func readArg(s string) ([]byte, error) {
	switch {
	case s == "-":
		return io.ReadAll(os.Stdin)
	case strings.HasPrefix(s, "@"):
		return os.ReadFile(s[1:])
	default:
		return []byte(s), nil
	}
}

func cmdQuery(args []string) error {
	fs := flag.NewFlagSet("query", flag.ContinueOnError)
	org := fs.String("org", "", "organization ID")
	from := fs.String("from", "now-1h", "start of the time range")
	to := fs.String("to", "now", "end of the time range")
	maxRows := fs.Int("max-rows", 200, "rows printed per table")
	format := fs.String("format", "tsv", "tsv|json|raw")
	out := fs.String("out", "", "write every row to this CSV file")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return errors.New("usage: gfctl query <ds-uid> <query JSON | - | @file> [options]")
	}
	if *format != "tsv" && *format != "json" && *format != "raw" {
		return errors.New("--format must be tsv, json or raw")
	}
	if *out != "" && *format == "raw" {
		return errors.New("--out does not go with --format raw")
	}
	raw, err := readArg(pos[1])
	if err != nil {
		return err
	}
	body, err := buildDSQuery(pos[0], raw, *from, *to, time.Now())
	if err != nil {
		return err
	}
	c, err := client(*org)
	if err != nil {
		return err
	}
	status, resp, err := c.Do(http.MethodPost, "/api/ds/query", body)
	if err != nil {
		return err
	}
	if *format == "raw" {
		os.Stdout.Write(resp)
		fmt.Println()
		if status != http.StatusOK {
			return fmt.Errorf("HTTP %d", status)
		}
		return nil
	}
	// When some queries fail, Grafana answers with an error status but still sends every result.
	limit := *maxRows
	if *out != "" {
		limit = 0
	}
	res, decErr := decodeDS(resp, limit)
	// An error status without per-query results (for example an unknown data source) is a plain error.
	if status != http.StatusOK && (decErr != nil || len(res.Tables)+len(res.Errors) == 0) {
		return fmt.Errorf("HTTP %d: %s", status, strings.TrimSpace(string(resp)))
	}
	if decErr != nil {
		return decErr
	}
	if *out != "" {
		paths, err := writeCSVFiles(*out, res)
		if err != nil {
			return err
		}
		printCSVSummary(os.Stdout, res, paths)
	} else if *format == "json" {
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		enc.Encode(res)
	} else {
		writeTSV(os.Stdout, res)
	}
	if len(res.Errors) > 0 && len(res.Tables) == 0 {
		return errors.New("every query failed")
	}
	return nil
}

func printCSVSummary(w io.Writer, res *queryResult, paths []string) {
	for id, msg := range res.Errors {
		fmt.Fprintf(w, "# %s error: %s\n", id, msg)
	}
	if len(res.Tables) == 0 {
		fmt.Fprintln(w, "no data, no file written")
		return
	}
	for i, t := range res.Tables {
		fmt.Fprintf(w, "# %s -> %s (%d rows, %d columns)\n", t.RefID, paths[i], t.TotalRows, len(t.Columns))
		sample := t
		if len(sample.Rows) > 5 {
			sample.Rows = sample.Rows[:5]
		}
		fmt.Fprintln(w, strings.Join(escapeAll(sample.Columns), "\t"))
		for _, row := range sample.Rows {
			cells := make([]string, len(row))
			for j, v := range row {
				cells[j] = cell(v)
			}
			fmt.Fprintln(w, strings.Join(escapeAll(cells), "\t"))
		}
	}
}

const defaultMaxDataPoints = 1000

// buildDSQuery makes the body of /api/ds/query: it fills refId, datasource and an intervalMs that
// fits the time range. Without intervalMs, Prometheus steps by one second and long ranges fail.
func buildDSQuery(uid string, raw []byte, from, to string, now time.Time) ([]byte, error) {
	raw = []byte(strings.TrimSpace(string(raw)))
	var queries []map[string]any
	if len(raw) > 0 && raw[0] == '[' {
		if err := json.Unmarshal(raw, &queries); err != nil {
			return nil, fmt.Errorf("the query is not a valid JSON array: %w", err)
		}
	} else {
		var q map[string]any
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, fmt.Errorf("the query is not a valid JSON object: %w", err)
		}
		queries = []map[string]any{q}
	}
	if len(queries) == 0 {
		return nil, errors.New("no query")
	}
	var rangeMs int64
	if f, err := parseTime(from, now); err == nil {
		if t, err := parseTime(to, now); err == nil && t.After(f) {
			rangeMs = t.Sub(f).Milliseconds()
		}
	}
	for i, q := range queries {
		if _, ok := q["refId"]; !ok {
			q["refId"] = string(rune('A' + i%26))
		}
		if _, ok := q["datasource"]; !ok {
			q["datasource"] = map[string]any{"uid": uid}
		}
		if _, ok := q["maxDataPoints"]; !ok {
			q["maxDataPoints"] = defaultMaxDataPoints
		}
		if _, ok := q["intervalMs"]; !ok && rangeMs > 0 {
			q["intervalMs"] = max(rangeMs/defaultMaxDataPoints, 1000)
		}
	}
	return json.Marshal(map[string]any{"queries": queries, "from": from, "to": to})
}

// parseTime only estimates the range; from and to go to Grafana unchanged.
func parseTime(s string, now time.Time) (time.Time, error) {
	if s == "now" {
		return now, nil
	}
	if rest, ok := strings.CutPrefix(s, "now-"); ok && len(rest) > 1 {
		n, err := strconv.Atoi(rest[:len(rest)-1])
		if err != nil {
			return time.Time{}, err
		}
		unit := map[byte]time.Duration{'s': time.Second, 'm': time.Minute, 'h': time.Hour, 'd': 24 * time.Hour, 'w': 7 * 24 * time.Hour}[rest[len(rest)-1]]
		if unit == 0 {
			return time.Time{}, fmt.Errorf("unknown time unit: %s", s)
		}
		return now.Add(-time.Duration(n) * unit), nil
	}
	if ms, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.UnixMilli(ms), nil
	}
	return time.Parse(time.RFC3339, s)
}

func cmdAPI(args []string) error {
	fs := flag.NewFlagSet("api", flag.ContinueOnError)
	org := fs.String("org", "", "organization ID")
	write := fs.Bool("write", false, "allow requests that change things")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 2 || len(pos) > 3 {
		return errors.New("usage: gfctl api <METHOD> <path> [body | - | @file]")
	}
	method, path := strings.ToUpper(pos[0]), pos[1]
	if !strings.HasPrefix(path, "/") {
		return errors.New("the path must start with /, e.g. /api/search")
	}
	readOnly := method == http.MethodGet || (method == http.MethodPost && strings.SplitN(path, "?", 2)[0] == "/api/ds/query")
	if !readOnly && !*write {
		return fmt.Errorf("%s %s may change data; add --write to run it", method, path)
	}
	var body []byte
	if len(pos) == 3 {
		if body, err = readArg(pos[2]); err != nil {
			return err
		}
	}
	c, err := client(*org)
	if err != nil {
		return err
	}
	resp, err := call(c, method, path, body)
	os.Stdout.Write(resp)
	if len(resp) > 0 && resp[len(resp)-1] != '\n' {
		fmt.Println()
	}
	return err
}
