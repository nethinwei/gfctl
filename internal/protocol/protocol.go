// Package protocol is the contract between the gfctl plugin and the gfctl CLI: the resource paths
// of the plugin, the bodies they take and return, and the error codes. It follows the OAuth 2.0
// device authorization grant (RFC 8628) in spirit, with JSON bodies.
package protocol

// PluginID is the ID of the gfctl app plugin; its resources live under ResourceBase.
const (
	PluginID     = "nethinwei-gfctl-app"
	ResourceBase = "/api/plugins/" + PluginID + "/resources"
)

// Paths of the plugin resources that the CLI calls with the pairing token.
const (
	PathStart   = "/device/start"
	PathPoll    = "/device/token"
	PathRefresh = "/token/refresh"
	PathRevoke  = "/token/revoke"
)

// DefaultInterval is the polling interval when the plugin gives none (RFC 8628, section 3.2).
const DefaultInterval = 5

type StartRequest struct {
	Hostname string `json:"hostname"`
	Client   string `json:"client"`
}

type StartResponse struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"` // path below the Grafana URL
	ExpiresIn       int    `json:"expires_in"`       // seconds
	Interval        int    `json:"interval"`         // seconds between polls
}

type PollRequest struct {
	DeviceCode string `json:"device_code"`
}

type RefreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

// TokenResponse answers a successful poll or refresh.
type TokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"` // seconds
	RefreshToken string `json:"refresh_token"`
	JWTHeader    string `json:"jwt_header"` // header that carries AccessToken to Grafana
	Login        string `json:"login"`
}

// Error is the body of every error answer.
type Error struct {
	Code        string `json:"error"`
	Description string `json:"error_description,omitempty"`
}

// Error codes. The first five are those of RFC 6749 and RFC 8628.
const (
	ErrInvalidRequest       = "invalid_request"
	ErrAuthorizationPending = "authorization_pending"
	ErrAccessDenied         = "access_denied"
	ErrExpiredToken         = "expired_token"
	ErrInvalidGrant         = "invalid_grant"
	ErrSlowDown             = "slow_down"
	ErrNotConfigured        = "not_configured"
	ErrServerError          = "server_error"
	ErrUnauthorized         = "unauthorized"
	ErrForbidden            = "forbidden"
	ErrNotFound             = "not_found"
	ErrAlreadyDecided       = "already_decided"
)
