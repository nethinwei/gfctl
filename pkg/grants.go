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

// refreshGracePeriod keeps the previous refresh token valid for a moment, so a client that lost
// the answer of a refresh (a timeout, a crash) can repeat it.
const refreshGracePeriod = time.Minute

// errReused means a refresh token was used again after it was rotated: someone else has a copy.
var errReused = errors.New("refresh token reused")

// Grant is an approved device. Refresh tokens are stored only as hashes.
type Grant struct {
	ID              string    `json:"id"`
	Login           string    `json:"login"`
	UserUID         string    `json:"userUid"`
	Hostname        string    `json:"hostname"`
	Client          string    `json:"client"`
	CreatedAt       time.Time `json:"createdAt"`
	LastUsedAt      time.Time `json:"lastUsedAt"`
	RefreshHash     string    `json:"refreshHash"`
	PrevRefreshHash string    `json:"prevRefreshHash,omitempty"`
	PrevValidUntil  time.Time `json:"prevValidUntil"`
}

// grantStore keeps grants in a JSON file, with an index from refresh-token hash (current and
// previous) to grant.
type grantStore struct {
	mu     sync.Mutex
	path   string
	ttl    time.Duration // a grant unused this long expires
	now    func() time.Time
	grants map[string]*Grant
	byHash map[string]string // refresh-token hash → grant ID
}

func openGrantStore(dir string, ttl time.Duration, now func() time.Time) (*grantStore, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &grantStore{
		path: filepath.Join(dir, "grants.json"), ttl: ttl, now: now,
		grants: map[string]*Grant{}, byHash: map[string]string{},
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
		s.addLocked(g)
	}
	return s, nil
}

func (s *grantStore) addLocked(g *Grant) {
	s.grants[g.ID] = g
	s.byHash[g.RefreshHash] = g.ID
	if g.PrevRefreshHash != "" {
		s.byHash[g.PrevRefreshHash] = g.ID
	}
}

func (s *grantStore) removeLocked(g *Grant) {
	delete(s.grants, g.ID)
	delete(s.byHash, g.RefreshHash)
	delete(s.byHash, g.PrevRefreshHash)
}

// saveLocked writes all grants to a temporary file, syncs it and renames it over the old one.
func (s *grantStore) saveLocked() error {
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
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// gcLocked drops grants that were not used for the TTL; it reports whether any went.
func (s *grantStore) gcLocked() bool {
	cut := s.now().Add(-s.ttl)
	changed := false
	for _, g := range s.grants {
		if g.LastUsedAt.Before(cut) {
			s.removeLocked(g)
			changed = true
		}
	}
	return changed
}

// create makes the grant of an approved login and returns it with its first refresh token.
func (s *grantStore) create(d deviceRequest) (Grant, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gcLocked()
	now := s.now()
	refresh := randomToken(32)
	g := &Grant{ID: randomToken(12), Login: d.Login, UserUID: d.UserUID, Hostname: d.Hostname, Client: d.Client,
		CreatedAt: now, LastUsedAt: now, RefreshHash: hashSecret(refresh)}
	s.addLocked(g)
	if err := s.saveLocked(); err != nil {
		s.removeLocked(g)
		return Grant{}, "", err
	}
	return *g, refresh, nil
}

// findLocked returns the live grant of a refresh token. The previous token of a grant is accepted
// during the grace period; after it, its use revokes the grant and returns it with errReused.
func (s *grantStore) findLocked(refresh string) (*Grant, error) {
	h := hashSecret(refresh)
	g, ok := s.grants[s.byHash[h]]
	if !ok || s.now().After(g.LastUsedAt.Add(s.ttl)) {
		return nil, errNotFound
	}
	if h == g.PrevRefreshHash && s.now().After(g.PrevValidUntil) {
		s.removeLocked(g)
		if err := s.saveLocked(); err != nil {
			return nil, err
		}
		return g, errReused
	}
	return g, nil
}

// find returns a copy of the grant of a refresh token, without using the token up. With
// errReused, the grant is the one just revoked.
func (s *grantStore) find(refresh string) (Grant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.findLocked(refresh)
	if g == nil {
		return Grant{}, err
	}
	return *g, err
}

// rotate replaces the refresh token of a grant and returns the grant and the new token.
func (s *grantStore) rotate(refresh string) (Grant, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.findLocked(refresh)
	if err != nil {
		return Grant{}, "", err
	}
	old := *g
	next := randomToken(32)
	delete(s.byHash, g.PrevRefreshHash)
	g.PrevRefreshHash, g.PrevValidUntil = g.RefreshHash, s.now().Add(refreshGracePeriod)
	g.RefreshHash, g.LastUsedAt = hashSecret(next), s.now()
	s.byHash[g.RefreshHash] = g.ID
	if err := s.saveLocked(); err != nil {
		delete(s.byHash, g.RefreshHash)
		*g = old
		s.addLocked(g)
		return Grant{}, "", err
	}
	return *g, next, nil
}

// revoke deletes a grant by ID. An empty login matches any owner.
func (s *grantStore) revoke(id, login string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.grants[id]
	if !ok || (login != "" && g.Login != login) {
		return errNotFound
	}
	s.removeLocked(g)
	return s.saveLocked()
}

// revokeToken deletes the grant of a refresh token (gfctl logout).
func (s *grantStore) revokeToken(refresh string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.grants[s.byHash[hashSecret(refresh)]]
	if !ok {
		return errNotFound
	}
	s.removeLocked(g)
	return s.saveLocked()
}

// revokeLogin deletes every grant of a user and tells how many there were.
func (s *grantStore) revokeLogin(login string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, g := range s.grants {
		if g.Login == login {
			s.removeLocked(g)
			n++
		}
	}
	if n == 0 {
		return 0, nil
	}
	return n, s.saveLocked()
}

// list returns the grants of a user, or of everyone when login is empty, newest first.
func (s *grantStore) list(login string) []Grant {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gcLocked() {
		_ = s.saveLocked() // best effort: expired grants are dropped again next time
	}
	var out []Grant
	for _, g := range s.grants {
		if login == "" || g.Login == login {
			out = append(out, *g)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}
