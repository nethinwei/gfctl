// Command gfctl uses Grafana from the command line as the signed-in person: it logs in with the
// gfctl Grafana plugin (device login, like gh auth login) and then calls the Grafana API with that
// person's permissions. It is meant for people and for AI agents that cannot use a browser.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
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
      Plain http:// is refused except for localhost; --insecure allows it.
  gfctl logout                       sign this machine out and delete the local login

Commands (options may come before or after the arguments):
  gfctl whoami                       the current user, organizations and roles
  gfctl ds                           data sources: uid, type, name
  gfctl query <ds-uid> -q <text> [-p key=value ...] [options]
  gfctl query <ds-uid> <query JSON> [options]
      Runs queries like Explore does (POST /api/ds/query).
      -q <text>  the query text (PromQL, SQL, LogQL, TraceQL, …); gfctl puts it in the field that
                 the data source type takes it in (expr, rawSql, query). For other types add
                 --query-field <name>.
      -p k=v     another field of the query, e.g. -p format=table; may repeat. A value that is
                 valid JSON is taken as JSON (-p limit=20, -p 'filters=[…]'), else as a string.
      <query>    the whole query as a JSON object or array, for anything -q and -p cannot say.
      Text and JSON: "-" reads stdin, "@file" reads a file. refId defaults to A, B, …;
      datasource is set to <ds-uid>.
      --from now-1h --to now         time range: now, now-15m/-6h/-7d, epoch ms or RFC 3339
      --max-rows 200                 rows printed per table (0: no limit)
      --columns a,b                  keep only these columns of every table, in this order
      --format tsv|json|raw          default tsv; raw is Grafana's response
      Data source remarks print as "# <refId> warning: …"; a warning about incomplete results
      means the numbers are partial: run again or narrow the range.
      --out file.csv                 write every row to CSV (no --max-rows limit) and print only
                                     the file name, row count and 5 sample rows. Use it for big
                                     results, to keep them out of an agent's context.
  gfctl api <METHOD> <path> [body]   any Grafana API; prints the response
      Only GET and POST /api/ds/query run by default; add --write for other changes.

Agent skill (teaches an AI agent to use gfctl):
  gfctl skill                        print the skill (SKILL.md)
  gfctl skill install [--dir D]      write it to D/gfctl/SKILL.md; D defaults to ~/.claude/skills

--org N (ds, query, api): the organization (header X-Grafana-Org-Id); default: the user's
current one.

Examples (the targets of a dashboard panel show each data source's fields:
gfctl api GET /api/dashboards/uid/<uid>):
  gfctl query <prometheus-uid> -q 'sum(rate(http_requests_total[5m]))' --from now-6h
  gfctl query <loki-uid> -q '{job="api"} |= "error"' -p queryType=range
  gfctl query <tempo-uid> -q '{ resource.service.name = "api" }' -p limit=20
  gfctl query <mysql-uid> -q 'select now()'          (SQL types default to format=table)
  gfctl query <uid> '{"expr":"up","range":true}'     (the same as JSON)

Files: the login is kept in $GFCTL_SESSION_FILE, by default gfctl/session.json in the user config
directory (mode 600). Exit codes: 0 ok; 1 error; 3 not logged in or login expired.
`

var commands = map[string]func([]string) error{
	"login":  cmdLogin,
	"logout": cmdLogout,
	"whoami": cmdWhoami,
	"ds":     cmdDS,
	"query":  cmdQuery,
	"api":    cmdAPI,
	"skill":  cmdSkill,
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(1)
	}
	var err error
	switch cmd := os.Args[1]; cmd {
	case "version", "--version":
		fmt.Println(version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		run, ok := commands[cmd]
		if !ok {
			err = fmt.Errorf("unknown command %q; see gfctl help", cmd)
			break
		}
		err = run(os.Args[2:])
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

// client opens the saved login.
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

// call runs a Grafana API request and turns an error status into an error.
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

// readArg reads an argument that may be "-" (standard input) or "@file".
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
