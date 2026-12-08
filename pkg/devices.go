package main

import (
	"errors"
	"sync"
	"time"
)

type deviceStatus string

const (
	statusPending  deviceStatus = "pending"
	statusApproved deviceStatus = "approved"
	statusDenied   deviceStatus = "denied"
)

// maxPending bounds the memory of pending logins. A request costs a few hundred bytes. Whoever has
// the pairing token can fill it, which blocks new logins for device_code_ttl; see docs/security.md.
const maxPending = 10000

var (
	errNotFound       = errors.New("not found")
	errPending        = errors.New("pending")
	errAlreadyDecided = errors.New("already decided")
	errTooMany        = errors.New("too many pending logins")
)

// deviceRequest is a login that waits for approval. It lives in memory only.
type deviceRequest struct {
	UserCode  string
	Hostname  string
	Client    string
	CreatedAt time.Time
	ExpiresAt time.Time
	Status    deviceStatus
	Login     string // the approver
	UserUID   string // the approver's Grafana UID
}

// deviceStore holds pending logins by the hash of their device code, the CLI's secret.
type deviceStore struct {
	mu         sync.Mutex
	ttl        time.Duration
	now        func() time.Time
	byHash     map[string]*deviceRequest
	byUserCode map[string]string // user code → hash of the device code
}

func newDeviceStore(ttl time.Duration, now func() time.Time) *deviceStore {
	return &deviceStore{ttl: ttl, now: now, byHash: map[string]*deviceRequest{}, byUserCode: map[string]string{}}
}

// gcLocked drops expired requests.
func (s *deviceStore) gcLocked() {
	now := s.now()
	for h, d := range s.byHash {
		if now.After(d.ExpiresAt) {
			delete(s.byUserCode, d.UserCode)
			delete(s.byHash, h)
		}
	}
}

// start registers a login and returns its device code and user code.
func (s *deviceStore) start(hostname, client string) (deviceCode string, d deviceRequest, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gcLocked()
	if len(s.byHash) >= maxPending {
		return "", deviceRequest{}, errTooMany
	}
	userCode := newUserCode()
	for s.byUserCode[userCode] != "" {
		userCode = newUserCode()
	}
	deviceCode = randomToken(32)
	now := s.now()
	r := &deviceRequest{
		UserCode: userCode, Hostname: hostname, Client: client,
		CreatedAt: now, ExpiresAt: now.Add(s.ttl), Status: statusPending,
	}
	h := hashSecret(deviceCode)
	s.byHash[h] = r
	s.byUserCode[userCode] = h
	return deviceCode, *r, nil
}

// lookup returns a copy of the pending request with this user code, for the approval page.
func (s *deviceStore) lookup(userCode string) (deviceRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gcLocked()
	h, ok := s.byUserCode[userCode]
	if !ok {
		return deviceRequest{}, errNotFound
	}
	return *s.byHash[h], nil
}

// decide records the approver's answer. A request is decided once.
func (s *deviceStore) decide(userCode, login, uid string, approve bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gcLocked()
	h, ok := s.byUserCode[userCode]
	if !ok {
		return errNotFound
	}
	r := s.byHash[h]
	if r.Status != statusPending {
		return errAlreadyDecided
	}
	if approve {
		r.Status, r.Login, r.UserUID = statusApproved, login, uid
	} else {
		r.Status = statusDenied
	}
	return nil
}

// take answers a poll. A decided request is returned and forgotten, so a device code works once;
// a pending one gives errPending; an unknown or expired one errNotFound.
func (s *deviceStore) take(deviceCode string) (deviceRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gcLocked()
	h := hashSecret(deviceCode)
	r, ok := s.byHash[h]
	if !ok {
		return deviceRequest{}, errNotFound
	}
	if r.Status == statusPending {
		return deviceRequest{}, errPending
	}
	delete(s.byUserCode, r.UserCode)
	delete(s.byHash, h)
	return *r, nil
}
