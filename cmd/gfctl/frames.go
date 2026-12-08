package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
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
		Name   string `json:"name"`
		Fields []struct {
			Name   string            `json:"name"`
			Type   string            `json:"type"`
			Labels map[string]string `json:"labels"`
			Config struct {
				DisplayNameFromDS string `json:"displayNameFromDS"`
			} `json:"config"`
		} `json:"fields"`
	} `json:"schema"`
	Data struct {
		Values [][]any `json:"values"`
	} `json:"data"`
}

// A table is one frame as rows, for output.
type table struct {
	RefID     string   `json:"refId"`
	Name      string   `json:"name,omitempty"`
	Columns   []string `json:"columns"`
	Rows      [][]any  `json:"rows"`
	TotalRows int      `json:"totalRows"`
	Truncated bool     `json:"truncated,omitempty"`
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
		for _, f := range r.Frames {
			out.Tables = append(out.Tables, toTable(id, f, maxRows))
		}
	}
	return out, nil
}

func toTable(refID string, f frame, maxRows int) table {
	t := table{RefID: refID, Name: f.Schema.Name}
	isTime := make([]bool, len(f.Schema.Fields))
	for i, fd := range f.Schema.Fields {
		name := fd.Name
		if fd.Config.DisplayNameFromDS != "" {
			name = fd.Config.DisplayNameFromDS
		}
		if len(fd.Labels) > 0 {
			keys := make([]string, 0, len(fd.Labels))
			for k := range fd.Labels {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			parts := make([]string, len(keys))
			for j, k := range keys {
				parts[j] = fmt.Sprintf("%s=%q", k, fd.Labels[k])
			}
			name += "{" + strings.Join(parts, ",") + "}"
		}
		t.Columns = append(t.Columns, name)
		isTime[i] = fd.Type == "time"
	}
	if len(f.Data.Values) > 0 {
		t.TotalRows = len(f.Data.Values[0])
	}
	n := t.TotalRows
	if maxRows > 0 && n > maxRows {
		n, t.Truncated = maxRows, true
	}
	t.Rows = make([][]any, n)
	for r := 0; r < n; r++ {
		row := make([]any, len(f.Data.Values))
		for c, col := range f.Data.Values {
			if r >= len(col) {
				continue
			}
			v := col[r]
			if num, ok := v.(json.Number); ok && c < len(isTime) && isTime[c] {
				if ms, err := num.Int64(); err == nil {
					v = time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
				}
			}
			row[c] = v
		}
		t.Rows[r] = row
	}
	return t
}

func writeTSV(w io.Writer, res *queryResult) {
	if len(res.Tables) == 0 && len(res.Errors) == 0 {
		fmt.Fprintln(w, "# no data")
		return
	}
	for id, msg := range res.Errors {
		fmt.Fprintf(w, "# %s error: %s\n", id, msg)
	}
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
		fmt.Fprintln(w, strings.Join(escapeAll(t.Columns), "\t"))
		for _, row := range t.Rows {
			cells := make([]string, len(row))
			for i, v := range row {
				cells[i] = cell(v)
			}
			fmt.Fprintln(w, strings.Join(escapeAll(cells), "\t"))
		}
	}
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
	w.Write(t.Columns)
	for _, row := range t.Rows {
		cells := make([]string, len(row))
		for i, v := range row {
			cells[i] = cell(v)
		}
		w.Write(cells)
	}
	w.Flush()
	if err := w.Error(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
