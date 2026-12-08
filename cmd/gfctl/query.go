package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

type queryOptions struct {
	uid, query, org, from, to, format, out, columns string
	// text is the query text of -q; queryField the field it goes in.
	text, queryField string
	params           params
	maxRows          int
}

func parseQueryArgs(args []string) (*queryOptions, error) {
	o := &queryOptions{params: params{}}
	fs := flag.NewFlagSet("query", flag.ContinueOnError)
	fs.StringVar(&o.text, "q", "", "query text, put in the field the data source type takes it in")
	fs.StringVar(&o.queryField, "query-field", "", "the query field that -q goes in")
	fs.Var(o.params, "p", "query field key=value, may repeat")
	fs.StringVar(&o.org, "org", "", "organization ID")
	fs.StringVar(&o.from, "from", "now-1h", "start of the time range")
	fs.StringVar(&o.to, "to", "now", "end of the time range")
	fs.IntVar(&o.maxRows, "max-rows", 200, "rows printed per table")
	fs.StringVar(&o.format, "format", "tsv", "tsv|json|raw")
	fs.StringVar(&o.out, "out", "", "write every row to this CSV file")
	fs.StringVar(&o.columns, "columns", "", "comma-separated columns to keep, in this order")
	fs.StringVar(&o.text, "query", "", "same as -q")
	pos, err := parse(fs, args)
	switch {
	case err != nil:
		return nil, err
	case o.text == "" && len(pos) != 2, o.text != "" && len(pos) != 1:
		return nil, errors.New("usage: gfctl query <ds-uid> <query JSON | - | @file> [options], " +
			"or gfctl query <ds-uid> -q <query text | - | @file> [-p key=value ...] [options]")
	case o.queryField != "" && o.text == "":
		return nil, errors.New("--query-field goes with -q")
	case o.format != "tsv" && o.format != "json" && o.format != "raw":
		return nil, errors.New("--format must be tsv, json or raw")
	case o.format == "raw" && (o.out != "" || o.columns != ""):
		return nil, errors.New("--out and --columns do not go with --format raw")
	}
	o.uid = pos[0]
	if len(pos) == 2 {
		o.query = pos[1]
	}
	return o, nil
}

func cmdQuery(args []string) error {
	o, err := parseQueryArgs(args)
	if err != nil {
		return err
	}
	c, err := client(o.org)
	if err != nil {
		return err
	}
	queries, err := o.queries(c)
	if err != nil {
		return err
	}
	body, err := buildDSQuery(o.uid, queries, o.from, o.to, time.Now())
	if err != nil {
		return err
	}
	status, resp, err := c.Do(http.MethodPost, "/api/ds/query", body)
	if err != nil {
		return err
	}
	if o.format == "raw" {
		if _, err := fmt.Println(string(resp)); err != nil {
			return err
		}
		if status != http.StatusOK {
			return fmt.Errorf("HTTP %d", status)
		}
		return nil
	}
	return printQueryResult(o, status, resp)
}

// queries reads the query JSON, or makes a query of the -q text; -p fields go in every query.
func (o *queryOptions) queries(c *Client) ([]map[string]any, error) {
	arg := o.query
	if o.text != "" {
		arg = o.text
	}
	raw, err := readArg(arg)
	if err != nil {
		return nil, err
	}
	var queries []map[string]any
	if o.text == "" {
		queries, err = decodeQueries(raw)
	} else {
		var q map[string]any
		q, err = textQuery(c, o.uid, strings.TrimSpace(string(raw)), o.queryField)
		queries = []map[string]any{q}
	}
	if err != nil {
		return nil, err
	}
	for _, q := range queries {
		maps.Copy(q, o.params)
	}
	return queries, nil
}

// printQueryResult prints the tables as TSV or JSON, or writes them to CSV files with --out.
func printQueryResult(o *queryOptions, status int, resp []byte) error {
	// When some queries fail, Grafana answers with an error status but still sends every result.
	limit := o.maxRows
	if o.out != "" {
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
	if o.columns != "" {
		if err := res.keepColumns(strings.Split(o.columns, ",")); err != nil {
			return err
		}
	}
	switch {
	case o.out != "":
		paths, err := writeCSVFiles(o.out, res)
		if err != nil {
			return err
		}
		writeCSVSummary(os.Stdout, res, paths)
	case o.format == "json":
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(res); err != nil {
			return err
		}
	default:
		writeTSV(os.Stdout, res)
	}
	if len(res.Errors) > 0 && len(res.Tables) == 0 {
		return errors.New("every query failed")
	}
	return nil
}

const defaultMaxDataPoints = 1000

// buildDSQuery makes the body of /api/ds/query: it fills refId, datasource and an intervalMs that
// fits the time range. Without intervalMs, Prometheus steps by one second and long ranges fail.
func buildDSQuery(uid string, queries []map[string]any, from, to string, now time.Time) ([]byte, error) {
	rangeMs := rangeMillis(from, to, now)
	for i, q := range queries {
		setDefault(q, "refId", string(rune('A'+i%26)))
		setDefault(q, "datasource", map[string]any{"uid": uid})
		setDefault(q, "maxDataPoints", defaultMaxDataPoints)
		if rangeMs > 0 {
			setDefault(q, "intervalMs", max(rangeMs/defaultMaxDataPoints, 1000))
		}
	}
	return json.Marshal(map[string]any{"queries": queries, "from": from, "to": to})
}

// decodeQueries accepts one query object or an array of them.
func decodeQueries(raw []byte) ([]map[string]any, error) {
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
	return queries, nil
}

func setDefault(q map[string]any, key string, v any) {
	if _, ok := q[key]; !ok {
		q[key] = v
	}
}

// rangeMillis estimates the length of the time range; 0 when it cannot.
func rangeMillis(from, to string, now time.Time) int64 {
	f, err := parseTime(from, now)
	if err != nil {
		return 0
	}
	t, err := parseTime(to, now)
	if err != nil || !t.After(f) {
		return 0
	}
	return t.Sub(f).Milliseconds()
}

var timeUnits = map[byte]time.Duration{
	's': time.Second, 'm': time.Minute, 'h': time.Hour, 'd': 24 * time.Hour, 'w': 7 * 24 * time.Hour,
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
		unit := timeUnits[rest[len(rest)-1]]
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
