package google

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testClientID     = "client-id.apps.googleusercontent.com"
	testClientSecret = "client-secret-value"
	testRedirectURI  = "https://chat.example.com/plugins/pro.devgears.google-meet/api/v1/oauth/callback"
	testAccessValue  = "sample-access-value"
	testRefreshValue = "sample-refresh-value"
)

type tokenServer struct {
	server   *httptest.Server
	form     url.Values
	requests int
}

func newTokenServer(t *testing.T, status int, body string) *tokenServer {
	t.Helper()
	ts := &tokenServer{}
	ts.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ts.requests++
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		ts.form, _ = url.ParseQuery(string(raw))
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "application/x-www-form-urlencoded", r.Header.Get("Content-Type"))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(ts.server.Close)
	return ts
}

func newTestOAuthClient(ts *tokenServer) *OAuthClient {
	return &OAuthClient{
		ClientID:      testClientID,
		ClientSecret:  testClientSecret,
		RedirectURI:   testRedirectURI,
		AuthEndpoint:  "https://accounts.example.test/auth",
		TokenEndpoint: ts.server.URL + "/token",
		HTTPClient:    ts.server.Client(),
		Now:           func() time.Time { return time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC) },
	}
}

func TestAuthorizationURL(t *testing.T) {
	client := &OAuthClient{
		ClientID:     testClientID,
		RedirectURI:  testRedirectURI,
		AuthEndpoint: "https://accounts.example.test/auth",
	}

	raw := client.AuthorizationURL("state-value")
	parsed, err := url.Parse(raw)
	require.NoError(t, err)

	assert.Equal(t, "https", parsed.Scheme)
	assert.Equal(t, "accounts.example.test", parsed.Host)
	assert.Equal(t, "/auth", parsed.Path)
	query := parsed.Query()
	assert.Equal(t, testClientID, query.Get("client_id"))
	assert.Equal(t, testRedirectURI, query.Get("redirect_uri"))
	assert.Equal(t, "code", query.Get("response_type"))
	assert.Equal(t, CalendarScope, query.Get("scope"))
	assert.Equal(t, "offline", query.Get("access_type"))
	assert.Equal(t, "consent", query.Get("prompt"))
	assert.Equal(t, "state-value", query.Get("state"))
	assert.Equal(t, "https://www.googleapis.com/auth/calendar.app.created", query.Get("scope"))
	assert.NotContains(t, query, "include_granted_scopes")
}

func TestExchange(t *testing.T) {
	ts := newTokenServer(t, http.StatusOK, `{"access_token":"`+testAccessValue+`","refresh_token":"`+testRefreshValue+`","token_type":"Bearer","expires_in":3600}`)
	client := newTestOAuthClient(ts)

	token, err := client.Exchange(context.Background(), "auth-code-value")

	require.NoError(t, err)
	assert.Equal(t, testAccessValue, token.AccessToken)
	assert.Equal(t, testRefreshValue, token.RefreshToken)
	assert.Equal(t, "Bearer", token.TokenType)
	assert.Equal(t, time.Date(2026, 12, 24, 13, 0, 0, 0, time.UTC), token.Expiry)
	assert.Equal(t, "auth-code-value", ts.form.Get("code"))
	assert.Equal(t, testClientID, ts.form.Get("client_id"))
	assert.Equal(t, testClientSecret, ts.form.Get("client_secret"))
	assert.Equal(t, testRedirectURI, ts.form.Get("redirect_uri"))
	assert.Equal(t, "authorization_code", ts.form.Get("grant_type"))
}

func TestRefresh(t *testing.T) {
	t.Run("uses the refresh grant and keeps the refresh token when Google omits it", func(t *testing.T) {
		ts := newTokenServer(t, http.StatusOK, `{"access_token":"new-access-token","token_type":"Bearer","expires_in":3600}`)
		client := newTestOAuthClient(ts)

		token, err := client.Refresh(context.Background(), testRefreshValue)

		require.NoError(t, err)
		assert.Equal(t, "new-access-token", token.AccessToken)
		assert.Equal(t, testRefreshValue, token.RefreshToken)
		assert.Equal(t, testClientID, ts.form.Get("client_id"))
		assert.Equal(t, testClientSecret, ts.form.Get("client_secret"))
		assert.Equal(t, testRefreshValue, ts.form.Get("refresh_token"))
		assert.Equal(t, "refresh_token", ts.form.Get("grant_type"))
	})

	t.Run("returns a rotated refresh token", func(t *testing.T) {
		ts := newTokenServer(t, http.StatusOK, `{"access_token":"new-access-token","refresh_token":"rotated-refresh","expires_in":3600}`)
		client := newTestOAuthClient(ts)

		token, err := client.Refresh(context.Background(), testRefreshValue)

		require.NoError(t, err)
		assert.Equal(t, "rotated-refresh", token.RefreshToken)
	})

	t.Run("maps invalid_grant to a sentinel error", func(t *testing.T) {
		ts := newTokenServer(t, http.StatusBadRequest, `{"error":"invalid_grant","error_description":"Token has been expired or revoked.","access_token":"`+testAccessValue+`"}`)
		client := newTestOAuthClient(ts)

		token, err := client.Refresh(context.Background(), testRefreshValue)

		assert.Nil(t, token)
		assert.ErrorIs(t, err, ErrInvalidGrant)
		assert.NotContains(t, err.Error(), testRefreshValue)
		assert.NotContains(t, err.Error(), testAccessValue)
		assert.NotContains(t, err.Error(), testClientSecret)
	})
}

func TestExchangeErrorsAreGeneric(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"oauth error": {
			status: http.StatusBadRequest,
			body:   `{"error":"redirect_uri_mismatch","error_description":"secret ` + testClientSecret + `"}`,
			want:   "google OAuth error: redirect_uri_mismatch",
		},
		"unexpected error code": {
			status: http.StatusBadRequest,
			body:   `{"error":"secret-value-with-spaces"}`,
			want:   "google OAuth error: unknown",
		},
		"http error with non-JSON body": {
			status: http.StatusBadGateway,
			body:   "upstream secret " + testClientSecret,
			want:   "google token endpoint returned HTTP 502",
		},
		"success response missing access token": {
			status: http.StatusOK,
			body:   `{"refresh_token":"` + testRefreshValue + `","expires_in":3600}`,
			want:   "google token response is missing an access token",
		},
		"success response invalid expiry": {
			status: http.StatusOK,
			body:   `{"access_token":"` + testAccessValue + `","expires_in":0}`,
			want:   "google token response has an invalid expiry",
		},
		"success response invalid JSON": {
			status: http.StatusOK,
			body:   `{`,
			want:   "invalid google token response",
		},
	} {
		t.Run(name, func(t *testing.T) {
			ts := newTokenServer(t, tc.status, tc.body)
			client := newTestOAuthClient(ts)

			token, err := client.Exchange(context.Background(), "auth-code")

			assert.Nil(t, token)
			require.EqualError(t, err, tc.want)
			assert.NotContains(t, err.Error(), testClientSecret)
			assert.NotContains(t, err.Error(), testAccessValue)
			assert.NotContains(t, err.Error(), testRefreshValue)
			assert.NotContains(t, err.Error(), "auth-code")
		})
	}
}

func TestRefreshRejectsMissingRefreshTokenWithoutRequest(t *testing.T) {
	ts := newTokenServer(t, http.StatusOK, `{}`)
	client := newTestOAuthClient(ts)

	token, err := client.Refresh(context.Background(), "")

	assert.Nil(t, token)
	require.Error(t, err)
	assert.Equal(t, 0, ts.requests)
}

func TestTokenNeedsRefresh(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	skew := 5 * time.Minute

	assert.True(t, (&Token{}).NeedsRefresh(now, skew))
	assert.False(t, (&Token{AccessToken: "a", Expiry: now.Add(6 * time.Minute)}).NeedsRefresh(now, skew))
	assert.True(t, (&Token{AccessToken: "a", Expiry: now.Add(5 * time.Minute)}).NeedsRefresh(now, skew))
	assert.True(t, (&Token{AccessToken: "a", Expiry: now.Add(4 * time.Minute)}).NeedsRefresh(now, skew))
}

func TestEncodeDecodeToken(t *testing.T) {
	token := &Token{
		AccessToken:  testAccessValue,
		RefreshToken: testRefreshValue,
		TokenType:    "Bearer",
		Expiry:       time.Date(2026, 12, 24, 13, 0, 0, 0, time.UTC),
	}

	encoded, err := EncodeToken(token)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "access_token")
	assert.NotContains(t, string(encoded), "refresh_token")

	decoded, err := DecodeToken(encoded)
	require.NoError(t, err)
	assert.Equal(t, token, decoded)

	_, err = DecodeToken([]byte("{"))
	require.Error(t, err)
}

func TestNewUUID(t *testing.T) {
	uuidPattern := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

	first, err := NewUUID()
	require.NoError(t, err)
	second, err := NewUUID()
	require.NoError(t, err)

	assert.Regexp(t, uuidPattern, first)
	assert.Regexp(t, uuidPattern, second)
	assert.NotEqual(t, first, second)
}
