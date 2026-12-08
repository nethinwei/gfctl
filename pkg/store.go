package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// A device request waits here, in memory only, until the person approves or denies it, or it expires.
type deviceRequest struct {
	UserCode  string
	Hostname  string
	Client    string
	CreatedAt time.Time
	ExpiresAt time.Time
	Status    string // pending, approved, denied
	Login     string // who approved
}

// A Grant is one approved device. Its refresh token is stored only as a hash.
type Grant struct {
	ID          string    `json:"id"`
	Login       string    `json:"login"`
	Hostname    string    `json:"hostname"`
	Client      string    `json:"client"`
	CreatedAt   time.Time `json:"createdAt"`
	LastUsedAt  time.Time `json:"lastUsedAt"`
	RefreshHash string    `json:"refreshHash"`
	// The previous refresh token stays valid for a short time, so a client that lost the response
	// of a refresh (a crash, a timeout) can repeat it.
	PrevRefreshHash string    `json:"prevRefreshHash,omitempty"`
	PrevValidUntil  time.Time `json:"prevValidUntil,omitempty"`
}

const (
	statusPending  = "pending"
	statusApproved = "approved"
	statusDenied   = "denied"

	maxPending         = 1000
	refreshGracePeriod = time.Minute
)

var (
	errNotFound       = errors.New("not found")
	errExpired        = errors.New("expired")
	errAlreadyDecided = errors.New("already decided")
	errTooMany        = errors.New("too many pending requests")
)

type Store struct {
	mu         sync.Mutex
	path       string
	codeTTL    time.Duration
	refreshTTL time.Duration
	now        func() time.Time
	devices    map[string]*deviceRequest // by hash of the device code
	userCodes  map[string]string         // user code → hash of the device code
	grants     map[string]*Grant
}

func openStore(dir string, codeTTL, refreshTTL time.Duration) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{
		path: filepath.Join(dir, "grants.json"), codeTTL: codeTTL, refreshTTL: refreshTTL, now: time.Now,
		devices: map[string]*deviceRequest{}, userCodes: map[string]string{}, grants: map[string]*Grant{},
	}
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	var list []*Grant
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, err
	}
	for _, g := range list {
		s.grants[g.ID] = g
	}
	return s, nil
}

// save writes all grants; the caller holds s.mu.
func (s *Store) save() error {
	list := make([]*Grant, 0, len(s.grants))
	for _, g := range s.grants {
		list = append(list, g)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].CreatedAt.Before(list[j].CreatedAt) })
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// gc drops expired device requests and grants; the caller holds s.mu.
func (s *Store) gc() (changed bool) {
	now := s.now()
	for h, d := range s.devices {
		if now.After(d.ExpiresAt) {
			delete(s.userCodes, d.UserCode)
			delete(s.devices, h)
		}
	}
	for id, g := range s.grants {
		if now.After(g.LastUsedAt.Add(s.refreshTTL)) {
			delete(s.grants, id)
			changed = true
		}
	}
	return changed
}

// StartDevice registers a request and returns its device code (the CLI's secret) and user code.
func (s *Store) StartDevice(hostname, client string) (deviceCode, userCode string, expires time.Time, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gc() {
		if err := s.save(); err != nil {
			return "", "", time.Time{}, err
		}
	}
	if len(s.devices) >= maxPending {
		return "", "", time.Time{}, errTooMany
	}
	deviceCode = randomToken(32)
	for userCode = newUserCode(); s.userCodes[userCode] != ""; userCode = newUserCode() {
	}
	now := s.now()
	d := &deviceRequest{UserCode: userCode, Hostname: hostname, Client: client, CreatedAt: now, ExpiresAt: now.Add(s.codeTTL), Status: statusPending}
	h := hashSecret(deviceCode)
	s.devices[h] = d
	s.userCodes[userCode] = h
	return deviceCode, userCode, d.ExpiresAt, nil
}

// LookupDevice returns a copy of a pending request for the approval page.
func (s *Store) LookupDevice(userCode string) (deviceRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gc()
	h, ok := s.userCodes[userCode]
	if !ok {
		return deviceRequest{}, errNotFound
	}
	return *s.devices[h], nil
}

// Decide records the person's answer. Only a pending request can be decided, once.
func (s *Store) Decide(userCode, login string, approve bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gc()
	h, ok := s.userCodes[userCode]
	if !ok {
		return errNotFound
	}
	d := s.devices[h]
	if d.Status != statusPending {
		return errAlreadyDecided
	}
	if approve {
		d.Status, d.Login = statusApproved, login
	} else {
		d.Status = statusDenied
	}
	return nil
}

// PollDevice answers the CLI. When the request was approved it creates the grant, returns it with a
// new refresh token, and forgets the request, so the device code works only once.
func (s *Store) PollDevice(deviceCode string) (status string, g *Grant, refresh string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := hashSecret(deviceCode)
	d, ok := s.devices[h]
	if !ok {
		return "", nil, "", errNotFound
	}
	if s.now().After(d.ExpiresAt) {
		delete(s.userCodes, d.UserCode)
		delete(s.devices, h)
		return "", nil, "", errExpired
	}
	if d.Status == statusPending {
		return statusPending, nil, "", nil
	}
	delete(s.userCodes, d.UserCode)
	delete(s.devices, h)
	if d.Status == statusDenied {
		return statusDenied, nil, "", nil
	}
	now := s.now()
	refresh = randomToken(32)
	g = &Grant{ID: randomToken(12), Login: d.Login, Hostname: d.Hostname, Client: d.Client, CreatedAt: now, LastUsedAt: now, RefreshHash: hashSecret(refresh)}
	s.grants[g.ID] = g
	if err := s.save(); err != nil {
		delete(s.grants, g.ID)
		return "", nil, "", err
	}
	cp := *g
	return statusApproved, &cp, refresh, nil
}

// findByRefresh finds the grant of a refresh token, current or within the grace period of the previous one.
func (s *Store) findByRefresh(refresh string) *Grant {
	h := hashSecret(refresh)
	now := s.now()
	for _, g := range s.grants {
		if g.RefreshHash == h || (g.PrevRefreshHash == h && now.Before(g.PrevValidUntil)) {
			return g
		}
	}
	return nil
}

// Refresh rotates the refresh token of a grant and returns the grant and the new token.
func (s *Store) Refresh(refresh string) (*Grant, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gc()
	g := s.findByRefresh(refresh)
	if g == nil {
		return nil, "", errNotFound
	}
	now := s.now()
	next := randomToken(32)
	old := *g
	g.PrevRefreshHash, g.PrevValidUntil = g.RefreshHash, now.Add(refreshGracePeriod)
	g.RefreshHash, g.LastUsedAt = hashSecret(next), now
	if err := s.save(); err != nil {
		*g = old
		return nil, "", err
	}
	cp := *g
	return &cp, next, nil
}

// RevokeByRefresh deletes the grant of a refresh token (gfctl logout).
func (s *Store) RevokeByRefresh(refresh string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.findByRefresh(refresh)
	if g == nil {
		return errNotFound
	}
	delete(s.grants, g.ID)
	return s.save()
}

// RevokeGrant deletes a grant of the given user.
func (s *Store) RevokeGrant(id, login string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.grants[id]
	if !ok || g.Login != login {
		return errNotFound
	}
	delete(s.grants, id)
	return s.save()
}

// Grants lists the grants of a user, newest first, without secrets.
func (s *Store) Grants(login string) []Grant {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gc()
	var out []Grant
	for _, g := range s.grants {
		if g.Login == login {
			cp := *g
			cp.RefreshHash, cp.PrevRefreshHash, cp.PrevValidUntil = "", "", time.Time{}
			out = append(out, cp)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}
