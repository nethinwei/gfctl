package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/nethinwei/gfctl/internal/protocol"
)

func cmdLogin(args []string) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	u := fs.String("url", os.Getenv("GFCTL_URL"), "Grafana URL")
	pairingFile := fs.String("pairing-token-file", "", "file with the pairing token")
	insecure := fs.Bool("insecure", false, "allow plain http:// to a host other than localhost")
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
	base, err := checkURL(*u, *insecure)
	if err != nil {
		return err
	}
	pairing, err := pairingToken(*pairingFile, old, base)
	if err != nil {
		return err
	}

	c := newClient(&Session{URL: base, PairingToken: pairing}, "", "")
	if err := deviceLogin(c); err != nil {
		return err
	}
	if err := saveSession(path, c.sess); err != nil {
		return err
	}
	c.path = path
	b, err := call(c, http.MethodGet, "/api/user", nil)
	if err != nil {
		return err
	}
	var user struct{ Login, Name string }
	if err := json.Unmarshal(b, &user); err != nil {
		return fmt.Errorf("read /api/user: %w", err)
	}
	fmt.Printf("Logged in to %s as %s (%s)\n", base, user.Name, user.Login)
	return nil
}

// deviceLogin starts a login, shows the link and code, and waits for the approval; Ctrl-C cancels.
func deviceLogin(c *Client) error {
	hostname, _ := os.Hostname()
	var start protocol.StartResponse
	req := protocol.StartRequest{Hostname: hostname, Client: "gfctl/" + version}
	if err := c.plugin(protocol.PathStart, req, &start); err != nil {
		return fmt.Errorf("start login: %w", err)
	}
	fmt.Fprintf(os.Stderr, "Open this link in a browser where you are signed in to Grafana, "+
		"check the code and approve:\n\n  %s%s\n\n  Code: %s (expires in %d minutes)\n\nWaiting for approval…\n",
		c.sess.URL, start.VerificationURI, start.UserCode, (start.ExpiresIn+59)/60)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	t, err := waitForApproval(ctx, c, start)
	if err != nil {
		return err
	}
	c.apply(t)
	return nil
}

// checkURL returns the Grafana URL without a trailing slash. Tokens travel in headers, so plain
// http is refused unless it goes to this machine or the user insists.
func checkURL(raw string, insecure bool) (string, error) {
	if raw == "" {
		return "", errors.New("missing --url (or $GFCTL_URL)")
	}
	p, err := url.Parse(raw)
	if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
		return "", fmt.Errorf("--url is not an http(s) URL: %s", raw)
	}
	if p.Scheme == "http" && !insecure && !isLoopback(p.Hostname()) {
		return "", fmt.Errorf("%s is not encrypted, so tokens could be read on the way; use https, or --insecure",
			raw)
	}
	return strings.TrimRight(raw, "/"), nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// pairingToken finds the pairing token: a file, the environment, the previous login to the same
// Grafana, or a prompt.
func pairingToken(file string, old *Session, base string) (string, error) {
	if file != "" {
		b, err := os.ReadFile(file)
		return strings.TrimSpace(string(b)), err
	}
	if t := os.Getenv("GFCTL_PAIRING_TOKEN"); t != "" {
		return t, nil
	}
	if old != nil && old.URL == base && old.PairingToken != "" {
		return old.PairingToken, nil
	}
	t, err := readSecret("Pairing token (ask your Grafana admin; input is hidden): ")
	if err == nil && t == "" {
		err = errors.New("no pairing token: set $GFCTL_PAIRING_TOKEN or use --pairing-token-file")
	}
	return t, err
}

// waitForApproval polls until the person approves or denies, the code expires, or ctx ends.
func waitForApproval(ctx context.Context, c *Client, start protocol.StartResponse) (*protocol.TokenResponse, error) {
	interval := time.Duration(start.Interval) * time.Second
	if interval <= 0 {
		interval = protocol.DefaultInterval * time.Second
	}
	deadline := time.Now().Add(time.Duration(start.ExpiresIn) * time.Second)
	for {
		select {
		case <-ctx.Done():
			return nil, errors.New("login cancelled")
		case <-time.After(interval):
		}
		var t protocol.TokenResponse
		err := c.plugin(protocol.PathPoll, protocol.PollRequest{DeviceCode: start.DeviceCode}, &t)
		var pe *pluginError
		if errors.As(err, &pe) && pe.Code == protocol.ErrAuthorizationPending {
			if time.Now().After(deadline) {
				return nil, errors.New("the login request expired, run gfctl login again")
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		return &t, nil
	}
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
	fs := flag.NewFlagSet("logout", flag.ContinueOnError)
	if _, err := parse(fs, args); err != nil {
		return err
	}
	path, err := sessionPath()
	if err != nil {
		return err
	}
	if c, err := client(""); err == nil {
		var out struct{}
		req := protocol.RefreshRequest{RefreshToken: c.sess.RefreshToken}
		if err := c.plugin(protocol.PathRevoke, req, &out); err != nil {
			fmt.Fprintln(os.Stderr, "gfctl: could not revoke the login on the server:", err)
		}
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	fmt.Println("Logged out")
	return nil
}
