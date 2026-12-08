package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
)

// A textField says where a data source type takes the query text (gfctl query -q), and the
// fields a query written by hand needs besides it.
type textField struct {
	field    string
	defaults map[string]any
}

var sqlDefaults = map[string]any{"format": "table", "rawQuery": true, "editorMode": "code"}

// textFields are the query editors' own fields; other types need --query-field.
var textFields = map[string]textField{
	"prometheus":                    {field: "expr"},
	"loki":                          {field: "expr"},
	"tempo":                         {field: "query", defaults: map[string]any{"queryType": "traceql"}},
	"elasticsearch":                 {field: "query"},
	"mysql":                         {field: "rawSql", defaults: sqlDefaults},
	"grafana-postgresql-datasource": {field: "rawSql", defaults: sqlDefaults},
	"postgres":                      {field: "rawSql", defaults: sqlDefaults},
	"mssql":                         {field: "rawSql", defaults: sqlDefaults},
	"nethinwei-sls-datasource":      {field: "query"},
}

// textQuery makes a query from text: it goes into field, or, without one, into the field that
// the data source type takes it in.
func textQuery(c *Client, uid, text, field string) (map[string]any, error) {
	q := map[string]any{}
	if field == "" {
		typ, err := dataSourceType(c, uid)
		if err != nil {
			return nil, err
		}
		tf, ok := textFields[typ]
		if !ok {
			return nil, fmt.Errorf("gfctl does not know which field of a %s query takes the text; "+
				"add --query-field <name> (a dashboard panel's targets show the fields)", typ)
		}
		maps.Copy(q, tf.defaults)
		field = tf.field
	}
	q[field] = text
	return q, nil
}

func dataSourceType(c *Client, uid string) (string, error) {
	sources, err := dataSources(c)
	if err != nil {
		return "", err
	}
	for _, d := range sources {
		if d.UID == uid {
			return d.Type, nil
		}
	}
	return "", fmt.Errorf("data source %s not found in this organization; see gfctl ds, or pick one with --org", uid)
}

// params are the -p key=value options: query fields besides the query text.
type params map[string]any

func (p params) String() string { return "" }

// Set reads key=value; a value that is valid JSON (a number, true, an object) is taken as JSON,
// anything else as a string.
func (p params) Set(s string) error {
	k, v, ok := strings.Cut(s, "=")
	if !ok || k == "" {
		return fmt.Errorf("-p wants key=value, got %q", s)
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(v)))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil || dec.More() {
		val = v
	}
	p[k] = val
	return nil
}

// dsInfo is a data source the user can use, as /api/frontend/settings lists it.
type dsInfo struct {
	UID, Type, Name string
	IsDefault       bool `json:"isDefault"`
	Meta            struct {
		BuiltIn bool `json:"builtIn"`
	} `json:"meta"`
}

// dataSources reads /api/frontend/settings rather than /api/datasources: Viewers can read it,
// and it lists exactly the data sources the user can use.
func dataSources(c *Client) ([]dsInfo, error) {
	b, err := call(c, http.MethodGet, "/api/frontend/settings", nil)
	if err != nil {
		return nil, err
	}
	var settings struct {
		Datasources map[string]dsInfo `json:"datasources"`
	}
	if err := json.Unmarshal(b, &settings); err != nil {
		return nil, err
	}
	var out []dsInfo
	for _, d := range settings.Datasources {
		if !d.Meta.BuiltIn {
			out = append(out, d)
		}
	}
	return out, nil
}
