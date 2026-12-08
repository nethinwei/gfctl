package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// Session is what gfctl login keeps: a short-lived access token that Grafana accepts as the user,
// the refresh token that renews it, and the pairing token used to reach the plugin before that.
type Session struct {
	URL           string `json:"url"`
	PairingToken  string `json:"pairing_token"`
	JWTHeader     string `json:"jwt_header"`
	Login         string `json:"login"`
	AccessToken   string `json:"access_token"`
	AccessExpires int64  `json:"access_expires"` // Unix seconds
	RefreshToken  string `json:"refresh_token"`
}

var errNoSession = errors.New("not logged in: run gfctl login --url <grafana url>")

func sessionPath() (string, error) {
	if p := os.Getenv("GFCTL_SESSION_FILE"); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "gfctl", "session.json"), nil
}

func loadSession(path string) (*Session, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errNoSession
	}
	if err != nil {
		return nil, err
	}
	var s Session
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if s.URL == "" || s.RefreshToken == "" {
		return nil, errNoSession
	}
	return &s, nil
}

// saveSession writes a temporary file and renames it, so other processes always read a whole file.
func saveSession(path string, s *Session) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// lockSession serializes token refreshes between gfctl processes that share a session file: each
// refresh rotates the refresh token, so two concurrent refreshes would race.
func lockSession(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	// Closing the file releases the lock as well; the explicit unlock only makes it prompt.
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}
