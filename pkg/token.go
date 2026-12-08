package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
)

// signAccessToken makes the JWT that Grafana's [auth.jwt] accepts as the user. It carries only sub
// (the Grafana login): Grafana syncs name and email from the token on every request, so a stale
// value in a token would overwrite the user's profile.
func signAccessToken(
	key *rsa.PrivateKey, cfg *Config, login, jti string, ttl time.Duration, now time.Time,
) (string, error) {
	enc := func(v any) (string, error) {
		b, err := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b), err
	}
	head, err := enc(map[string]string{"alg": "RS256", "typ": "JWT"})
	if err != nil {
		return "", err
	}
	body, err := enc(map[string]any{
		"iss": cfg.Issuer,
		"aud": cfg.Audience,
		"sub": login,
		"jti": jti,
		"iat": now.Unix(),
		"nbf": now.Add(-time.Minute).Unix(),
		"exp": now.Add(ttl).Unix(),
	})
	if err != nil {
		return "", err
	}
	signing := head + "." + body
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// randomToken returns n random bytes, URL-safe encoded.
func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on supported platforms
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// userCodeAlphabet has no vowels (no words) and no look-alike characters.
const userCodeAlphabet = "BCDFGHJKLMNPQRSTVWXZ"

// newUserCode returns a code like WDJB-MJHT for the person to compare on the approval page.
func newUserCode() string {
	var s strings.Builder
	b := make([]byte, 1)
	for n := 0; n < 8; {
		if _, err := rand.Read(b); err != nil {
			panic(err)
		}
		// Reject the top of the byte range so that every letter is equally likely.
		if int(b[0]) >= 256-256%len(userCodeAlphabet) {
			continue
		}
		if n == 4 {
			s.WriteByte('-')
		}
		s.WriteByte(userCodeAlphabet[int(b[0])%len(userCodeAlphabet)])
		n++
	}
	return s.String()
}

// normalizeUserCode accepts the code in any case, with or without the dash.
func normalizeUserCode(s string) string {
	s = strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(s))
	if len(s) != 8 {
		return ""
	}
	return s[:4] + "-" + s[4:]
}

// hashSecret is how secrets are stored: a leaked store does not give working tokens.
func hashSecret(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
