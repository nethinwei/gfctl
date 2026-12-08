package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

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
	fmt.Printf("%s (%s) %s\ncurrent org %d, server admin %v, %s\n",
		user.Name, user.Login, user.Email, user.OrgID, user.IsGrafanaAdmin, c.sess.URL)
	b, err = call(c, http.MethodGet, "/api/user/orgs", nil)
	if err != nil {
		return err
	}
	var orgs []struct {
		OrgID      int `json:"orgId"`
		Name, Role string
	}
	if err := json.Unmarshal(b, &orgs); err != nil {
		return fmt.Errorf("read /api/user/orgs: %w", err)
	}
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
	if !readOnly(method, path) && !*write {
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
	if len(resp) > 0 {
		fmt.Println(strings.TrimRight(string(resp), "\n"))
	}
	return err
}

// readOnly tells the requests that gfctl api runs without --write: reads and data source queries.
func readOnly(method, path string) bool {
	p, _, _ := strings.Cut(path, "?")
	return method == http.MethodGet || (method == http.MethodPost && p == "/api/ds/query")
}
