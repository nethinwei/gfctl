package main

import (
	"bytes"
	"cmp"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// The response of /api/ds/query: data frames per refId, stored by column.
type dsResponse struct {
	Results map[string]struct {
		Status int     `json:"status"`
		Error  string  `json:"error"`
		Frames []frame `json:"frames"`
	} `json:"results"`
}

type frame struct {
	Schema struct {
		Name string `json:"name"`
		// Meta.Notices are the data source's remarks on the result, such as "incomplete results".
		Meta struct {
			// Type is the data plane frame type, e.g. timeseries-multi: one frame per series.
			Type    string `json:"type"`
			Notices []struct {
				Severity string `json:"severity"`
				Text     string `json:"text"`
			} `json:"notices"`
		} `json:"meta"`
		Fields []field `json:"fields"`
	} `json:"schema"`
	Data struct {
		Values [][]any `json:"values"`
	} `json:"data"`
}

type field struct {
	Name   string            `json:"name"`
	Type   string            `json:"type"`
	Labels map[string]string `json:"labels"`
	Config struct {
		DisplayNameFromDS string `json:"displayNameFromDS"`
	} `json:"config"`
}

func (f frame) rows() int {
	if len(f.Data.Values) == 0 {
		return 0
	}
	return len(f.Data.Values[0])
}

// A table is one frame as rows, for output.
type table struct {
	RefID     string   `json:"refId"`
	Name      string   `json:"name,omitempty"`
	Columns   []string `json:"columns"`
	Rows      [][]any  `json:"rows"`
	TotalRows int      `json:"totalRows"`
	Truncated bool     `json:"truncated,omitempty"`
	// Notices are "severity: text" remarks of the data source; a warning can mean the rows are not
	// the whole answer (for example SLS "incomplete results").
	Notices []string `json:"notices,omitempty"`
}

type queryResult struct {
	Tables []table           `json:"tables"`
	Errors map[string]string `json:"errors,omitempty"`
}

func decodeDS(body []byte, maxRows int) (*queryResult, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber() // large integers such as IDs must not become floats
	var resp dsResponse
	if err := dec.Decode(&resp); err != nil {
		return nil, fmt.Errorf("read the response of /api/ds/query: %w", err)
	}
	out := &queryResult{Errors: map[string]string{}}
	refIDs := make([]string, 0, len(resp.Results))
	for id := range resp.Results {
		refIDs = append(refIDs, id)
	}
	sort.Strings(refIDs)
	for _, id := range refIDs {
		r := resp.Results[id]
		if r.Error != "" {
			out.Errors[id] = r.Error
		}
		for _, f := range mergeFrames(r.Frames) {
			// A failed query often comes with an empty frame; it is not a result.
			if r.Error != "" && f.rows() == 0 {
				continue
			}
			out.Tables = append(out.Tables, toTable(id, f, maxRows))
		}
	}
	return out, nil
}

func toTable(refID string, f frame, maxRows int) table {
	t := table{RefID: refID, Name: f.Schema.Name}
	for _, n := range f.Schema.Meta.Notices {
		t.Notices = append(t.Notices, cmp.Or(n.Severity, "info")+": "+n.Text)
	}
	isTime := make([]bool, len(f.Schema.Fields))
	for i, fd := range f.Schema.Fields {
		// The data source's display name already says which series it is (Prometheus puts the
		// labels in it); without one, the labels tell series of the same name apart.
		name := fd.Config.DisplayNameFromDS
		if name == "" {
			name = fd.Name + labelSuffix(fd.Labels)
		}
		t.Columns = append(t.Columns, name)
		isTime[i] = fd.Type == "time"
	}
	t.TotalRows = f.rows()
	n := t.TotalRows
	if maxRows > 0 && n > maxRows {
		n, t.Truncated = maxRows, true
	}
	t.Rows = make([][]any, n)
	for r := range t.Rows {
		t.Rows[r] = rowAt(f.Data.Values, isTime, r)
	}
	return t
}

// keepColumns keeps the named columns of every table, in the order given.
func (res *queryResult) keepColumns(names []string) error {
	for i := range res.Tables {
		t := &res.Tables[i]
		idx := make([]int, len(names))
		for j, n := range names {
			if idx[j] = slices.Index(t.Columns, n); idx[j] < 0 {
				return fmt.Errorf("--columns: table %s has no column %q; its columns: %s",
					t.RefID, n, strings.Join(t.Columns, ", "))
			}
		}
		t.Columns = slices.Clone(names)
		for r, row := range t.Rows {
			picked := make([]any, len(idx))
			for j, c := range idx {
				picked[j] = row[c]
			}
			t.Rows[r] = picked
		}
	}
	return nil
}

// labelSuffix renders series labels like Prometheus does: {a="1",b="2"}.
func labelSuffix(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s=%q", k, labels[k])
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// rowAt picks row r out of column-stored values; time columns become RFC 3339 in UTC.
func rowAt(columns [][]any, isTime []bool, r int) []any {
	row := make([]any, len(columns))
	for c, col := range columns {
		if r >= len(col) {
			continue
		}
		row[c] = col[r]
		if c < len(isTime) && isTime[c] {
			row[c] = formatTime(col[r])
		}
	}
	return row
}

func formatTime(v any) any {
	num, ok := v.(json.Number)
	if !ok {
		return v
	}
	ms, err := num.Int64()
	if err != nil {
		return v
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}

// writeNotices prints the data source's remarks on a table, e.g. "# A warning: incomplete results".
func writeNotices(w io.Writer, t table) {
	for _, n := range t.Notices {
		fmt.Fprintf(w, "# %s %s\n", t.RefID, tsvEscaper.Replace(n))
	}
}

// writeErrors prints the failed queries in refId order.
func writeErrors(w io.Writer, res *queryResult) {
	ids := make([]string, 0, len(res.Errors))
	for id := range res.Errors {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		fmt.Fprintf(w, "# %s error: %s\n", id, res.Errors[id])
	}
}

func writeRows(w io.Writer, columns []string, rows [][]any) {
	fmt.Fprintln(w, strings.Join(escapeAll(columns), "\t"))
	for _, row := range rows {
		fmt.Fprintln(w, strings.Join(escapeAll(cells(row)), "\t"))
	}
}

func writeTSV(w io.Writer, res *queryResult) {
	if len(res.Tables) == 0 && len(res.Errors) == 0 {
		fmt.Fprintln(w, "# no data")
		return
	}
	writeErrors(w, res)
	for i, t := range res.Tables {
		if i > 0 {
			fmt.Fprintln(w)
		}
		head := "# " + t.RefID
		if t.Name != "" {
			head += " " + t.Name
		}
		head += fmt.Sprintf(" (%d rows", t.TotalRows)
		if t.Truncated {
			head += fmt.Sprintf(", showing the first %d; see --max-rows", len(t.Rows))
		}
		fmt.Fprintln(w, head+")")
		writeNotices(w, t)
		writeRows(w, t.Columns, t.Rows)
	}
}

// writeCSVSummary tells where --out put each table, with a sample of 5 rows.
func writeCSVSummary(w io.Writer, res *queryResult, paths []string) {
	writeErrors(w, res)
	if len(res.Tables) == 0 {
		fmt.Fprintln(w, "# no data, no file written")
		return
	}
	// writeCSVFiles returns one path per table, in table order.
	for i, path := range paths[:min(len(paths), len(res.Tables))] {
		t := res.Tables[i]
		fmt.Fprintf(w, "# %s -> %s (%d rows, %d columns)\n", t.RefID, path, t.TotalRows, len(t.Columns))
		writeNotices(w, t)
		writeRows(w, t.Columns, t.Rows[:min(len(t.Rows), 5)])
	}
}

func cells(row []any) []string {
	out := make([]string, len(row))
	for i, v := range row {
		out[i] = cell(v)
	}
	return out
}

func cell(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		if x {
			return "true"
		}
		return "false"
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}

var tsvEscaper = strings.NewReplacer("\\", "\\\\", "\t", "\\t", "\n", "\\n", "\r", "\\r")

func escapeAll(s []string) []string {
	out := make([]string, len(s))
	for i, v := range s {
		out[i] = tsvEscaper.Replace(v)
	}
	return out
}

// writeCSVFiles writes every table in full. One table goes to out itself; several get a suffix of refId and number.
func writeCSVFiles(out string, res *queryResult) ([]string, error) {
	paths := make([]string, len(res.Tables))
	ext := filepath.Ext(out)
	base := strings.TrimSuffix(out, ext)
	if ext == "" {
		ext = ".csv"
	}
	for i, t := range res.Tables {
		p := out
		if len(res.Tables) > 1 {
			p = fmt.Sprintf("%s-%s-%d%s", base, t.RefID, i+1, ext)
		}
		if err := writeCSV(p, t); err != nil {
			return nil, err
		}
		paths[i] = p
	}
	return paths, nil
}

func writeCSV(path string, t table) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	records := make([][]string, 0, len(t.Rows)+1)
	records = append(records, t.Columns)
	for _, row := range t.Rows {
		records = append(records, cells(row))
	}
	if err := w.WriteAll(records); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
