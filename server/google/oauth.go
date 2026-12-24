// Package google implements the small subset of Google OAuth 2.0 and Calendar API calls the
// plugin needs. Endpoints and the HTTP client are configurable so tests can use local servers.
package google

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	OAuthAuthEndpoint     = "https://accounts.google.com/o/oauth2/v2/auth"
	OAuthExchangeEndpoint = "https://oauth2.googleapis.com/token"
	CalendarAPIBaseURL    = "https://www.googleapis.com/calendar/v3"
	CalendarScope         = "https://www.googleapis.com/auth/calendar.app.created"

	defaultHTTPTimeout       = 20 * time.Second
	maxOAuthErrorCodeLength  = 64
	maxOAuthErrorResponseLen = 1 << 20
)

var (
	ErrInvalidGrant  = errors.New("google oauth invalid_grant")
	ErrUnauthorized  = errors.New("google api unauthorized")
	ErrNoMeetingLink = errors.New("google calendar event has no meeting link")
)

// Token is the shared Google account's OAuth token. Only the plugin's encrypted KV record
// persists it; it is never logged or returned to clients.
type Token struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	TokenType    string    `json:"token_type,omitempty"`
	Expiry       time.Time `json:"expiry"`
}

// NeedsRefresh reports whether the access token is missing or expires within skew.
func (t *Token) NeedsRefresh(now time.Time, skew time.Duration) bool {
	return t.AccessToken == "" || !t.Expiry.After(now.Add(skew))
}

// tokenRecord is the inner plaintext JSON of the encrypted token KV record. Field names are
// short and neutral; the record is always encrypted before it reaches the KV store.
type tokenRecord struct {
	Access  string    `json:"a"`
	Refresh string    `json:"r,omitempty"`
	Type    string    `json:"t,omitempty"`
	Expiry  time.Time `json:"e"`
}

// EncodeToken serializes a token for encrypted storage.
func EncodeToken(token *Token) ([]byte, error) {
	return json.Marshal(tokenRecord{
		Access:  token.AccessToken,
		Refresh: token.RefreshToken,
		Type:    token.TokenType,
		Expiry:  token.Expiry,
	})
}

// DecodeToken parses a token produced by EncodeToken.
func DecodeToken(data []byte) (*Token, error) {
	var record tokenRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, err
	}
	return &Token{
		AccessToken:  record.Access,
		RefreshToken: record.Refresh,
		TokenType:    record.Type,
		Expiry:       record.Expiry,
	}, nil
}

// OAuthClient performs Google OAuth 2.0 authorization code and refresh token requests.
type OAuthClient struct {
	ClientID      string
	ClientSecret  string
	RedirectURI   string
	AuthEndpoint  string
	TokenEndpoint string
	HTTPClient    *http.Client
	Now           func() time.Time
}

func (c *OAuthClient) authEndpoint() string {
	if c.AuthEndpoint != "" {
		return c.AuthEndpoint
	}
	return OAuthAuthEndpoint
}

func (c *OAuthClient) tokenEndpoint() string {
	if c.TokenEndpoint != "" {
		return c.TokenEndpoint
	}
	return OAuthExchangeEndpoint
}

func (c *OAuthClient) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: defaultHTTPTimeout}
}

func (c *OAuthClient) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// AuthorizationURL builds the Google consent URL for the given CSRF state.
func (c *OAuthClient) AuthorizationURL(state string) string {
	query := url.Values{}
	query.Set("client_id", c.ClientID)
	query.Set("redirect_uri", c.RedirectURI)
	query.Set("response_type", "code")
	query.Set("scope", CalendarScope)
	query.Set("access_type", "offline")
	query.Set("prompt", "consent")
	query.Set("state", state)
	return c.authEndpoint() + "?" + query.Encode()
}

// Exchange trades an authorization code for tokens.
func (c *OAuthClient) Exchange(ctx context.Context, code string) (*Token, error) {
	form := url.Values{}
	form.Set("code", code)
	form.Set("client_id", c.ClientID)
	form.Set("client_secret", c.ClientSecret)
	form.Set("redirect_uri", c.RedirectURI)
	form.Set("grant_type", "authorization_code")
	return c.requestToken(ctx, form)
}

// Refresh obtains a new access token using the shared refresh token. If Google does not return
// a rotated refresh token, the existing one is kept.
func (c *OAuthClient) Refresh(ctx context.Context, refreshToken string) (*Token, error) {
	if refreshToken == "" {
		return nil, errors.New("missing google refresh token")
	}

	form := url.Values{}
	form.Set("client_id", c.ClientID)
	form.Set("client_secret", c.ClientSecret)
	form.Set("refresh_token", refreshToken)
	form.Set("grant_type", "refresh_token")

	token, err := c.requestToken(ctx, form)
	if err != nil {
		return nil, err
	}
	if token.RefreshToken == "" {
		token.RefreshToken = refreshToken
	}
	return token, nil
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	Error        string `json:"error"`
}

func (c *OAuthClient) requestToken(ctx context.Context, form url.Values) (*Token, error) {
	encodedForm := form.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tokenEndpoint(), strings.NewReader(encodedForm))
	if err != nil {
		return nil, fmt.Errorf("build Google token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	// The form body holds the client secret, authorization code or refresh token. Never include it
	// in errors or logs; the request body is not logged by net/http.
	req.Header.Set("Cache-Control", "no-store")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("google token request failed: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOAuthErrorResponseLen))
	if err != nil {
		return nil, fmt.Errorf("read Google token response: %w", err)
	}

	var payload tokenResponse
	decodeErr := json.Unmarshal(body, &payload)
	if decodeErr != nil {
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("google token endpoint returned HTTP %d", resp.StatusCode)
		}
		return nil, errors.New("invalid google token response")
	}

	if payload.Error != "" {
		code := sanitizeOAuthErrorCode(payload.Error)
		if code == "invalid_grant" {
			return nil, ErrInvalidGrant
		}
		return nil, fmt.Errorf("google OAuth error: %s", code)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("google token endpoint returned HTTP %d", resp.StatusCode)
	}
	if payload.AccessToken == "" {
		return nil, errors.New("google token response is missing an access token")
	}
	if payload.ExpiresIn <= 0 {
		return nil, errors.New("google token response has an invalid expiry")
	}

	return &Token{
		AccessToken:  payload.AccessToken,
		RefreshToken: payload.RefreshToken,
		TokenType:    payload.TokenType,
		Expiry:       c.now().Add(time.Duration(payload.ExpiresIn) * time.Second),
	}, nil
}

func sanitizeOAuthErrorCode(raw string) string {
	if len(raw) == 0 || len(raw) > maxOAuthErrorCodeLength {
		return "unknown"
	}
	for _, r := range raw {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return "unknown"
		}
	}
	return raw
}

// NewUUID returns a random RFC 4122 version 4 UUID for conferenceData.createRequest.requestId.
func NewUUID() (string, error) {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return "", fmt.Errorf("generate UUID: %w", err)
	}
	bytes[6] = (bytes[6] & 0x0f) | 0x40
	bytes[8] = (bytes[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(bytes)
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32], nil
}
