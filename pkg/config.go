package main

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"time"
)

// Config comes from the [plugin.nethinwei-gfctl-app] section of grafana.ini. Grafana passes each key to
// the plugin as GF_PLUGIN_<KEY>, so the settings are per server, not per organization.
type Config struct {
	PrivateKeyFile string        // private_key_file: RSA key that signs access tokens
	DataDir        string        // data_dir: where grants are stored
	JWTHeader      string        // jwt_header: must equal header_name in [auth.jwt]
	Issuer         string        // issuer: must match expect_claims in [auth.jwt]
	Audience       string        // audience: must match expect_claims in [auth.jwt]
	AccessTTL      time.Duration // access_token_ttl
	RefreshTTL     time.Duration // refresh_token_ttl: a grant unused this long expires
	CodeTTL        time.Duration // device_code_ttl
}

func configFromEnv() (*Config, error) {
	c := &Config{
		PrivateKeyFile: os.Getenv("GF_PLUGIN_PRIVATE_KEY_FILE"),
		DataDir:        os.Getenv("GF_PLUGIN_DATA_DIR"),
		JWTHeader:      envOr("GF_PLUGIN_JWT_HEADER", "X-JWT-Assertion"),
		Issuer:         envOr("GF_PLUGIN_ISSUER", "gfctl"),
		Audience:       envOr("GF_PLUGIN_AUDIENCE", "gfctl"),
	}
	var err error
	if c.AccessTTL, err = durationEnv("GF_PLUGIN_ACCESS_TOKEN_TTL", 15*time.Minute); err != nil {
		return nil, err
	}
	if c.RefreshTTL, err = durationEnv("GF_PLUGIN_REFRESH_TOKEN_TTL", 30*24*time.Hour); err != nil {
		return nil, err
	}
	if c.CodeTTL, err = durationEnv("GF_PLUGIN_DEVICE_CODE_TTL", 10*time.Minute); err != nil {
		return nil, err
	}
	if c.PrivateKeyFile == "" || c.DataDir == "" {
		return nil, errors.New("set private_key_file and data_dir in [plugin.nethinwei-gfctl-app] of grafana.ini")
	}
	return c, nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func durationEnv(key string, def time.Duration) (time.Duration, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s: not a positive duration: %q", key, v)
	}
	return d, nil
}

func loadPrivateKey(path string) (*rsa.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	blk, _ := pem.Decode(b)
	if blk == nil {
		return nil, fmt.Errorf("%s: no PEM block", path)
	}
	if k, err := x509.ParsePKCS1PrivateKey(blk.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%s: not an RSA key", path)
	}
	if rk.N.BitLen() < 2048 {
		return nil, fmt.Errorf("%s: RSA key must be at least 2048 bits", path)
	}
	return rk, nil
}
