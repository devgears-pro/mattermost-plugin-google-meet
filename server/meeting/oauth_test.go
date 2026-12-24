package meeting

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devgears-pro/mattermost-plugin-google-meet/server/google"
	"github.com/devgears-pro/mattermost-plugin-google-meet/server/store/kvstore"
)

func TestRedirectURI(t *testing.T) {
	service, _, _ := newTestService(t, validConfig())

	for name, tc := range map[string]struct {
		siteURL string
		want    string
		wantErr bool
	}{
		"https site URL": {
			siteURL: "https://chat.example.com",
			want:    "https://chat.example.com/plugins/pro.devgears.google-meet/api/v1/oauth/callback",
		},
		"trailing slash and subpath": {
			siteURL: "https://chat.example.com/mattermost/",
			want:    "https://chat.example.com/mattermost/plugins/pro.devgears.google-meet/api/v1/oauth/callback",
		},
		"http localhost": {
			siteURL: "http://localhost:8065",
			want:    "http://localhost:8065/plugins/pro.devgears.google-meet/api/v1/oauth/callback",
		},
		"empty site URL":       {siteURL: "", wantErr: true},
		"http non-localhost":   {siteURL: "http://chat.example.com", wantErr: true},
		"query in site URL":    {siteURL: "https://chat.example.com?x=1", wantErr: true},
		"fragment in site URL": {siteURL: "https://chat.example.com/#frag", wantErr: true},
		"userinfo in site URL": {siteURL: (&url.URL{Scheme: "https", User: url.UserPassword("user", "value"), Host: "chat.example.com"}).String(), wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := validConfig()
			cfg.SiteURL = tc.siteURL

			got, err := service.redirectURI(cfg)

			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestConnectRequiresSystemAdmin(t *testing.T) {
	service, api, store := newTestService(t, validConfig())
	api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false).Once()

	authURL, err := service.Connect(nil, "/meet connect", testUserID)

	assert.ErrorIs(t, err, ErrForbidden)
	assert.Empty(t, authURL)
	assert.Equal(t, kvstore.OAuthState{}, store.state)
	require.NotNil(t, api.lastAudit())
	assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
}

func TestConnectNotConfigured(t *testing.T) {
	t.Run("missing OAuth settings", func(t *testing.T) {
		service, api, store := newTestService(t, Config{})
		api.On("HasPermissionTo", testAdminID, model.PermissionManageSystem).Return(true).Once()

		authURL, err := service.Connect(nil, "/meet connect", testAdminID)

		assert.ErrorIs(t, err, ErrNotConfigured)
		assert.Empty(t, authURL)
		assert.Equal(t, kvstore.OAuthState{}, store.state)
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	})

	t.Run("missing SiteURL", func(t *testing.T) {
		cfg := validConfig()
		cfg.SiteURL = ""
		service, api, store := newTestService(t, cfg)
		api.On("HasPermissionTo", testAdminID, model.PermissionManageSystem).Return(true).Once()

		authURL, err := service.Connect(nil, "/meet connect", testAdminID)

		assert.ErrorIs(t, err, ErrNotConfigured)
		assert.Empty(t, authURL)
		assert.Equal(t, kvstore.OAuthState{}, store.state)
		require.NotEmpty(t, api.errorLogs)
		assert.Contains(t, api.errorLogs[0], "redirect URI")
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	})

	t.Run("state storage error", func(t *testing.T) {
		service, api, store := newTestService(t, validConfig())
		api.On("HasPermissionTo", testAdminID, model.PermissionManageSystem).Return(true).Once()
		store.setStateErr = errors.New("kv unavailable")

		authURL, err := service.Connect(nil, "/meet connect", testAdminID)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to store OAuth state")
		assert.Empty(t, authURL)
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	})
}

func TestConnectStoresHashedStateAndReturnsAuthorizationURL(t *testing.T) {
	service, api, store := newTestService(t, validConfig())
	api.On("HasPermissionTo", testAdminID, model.PermissionManageSystem).Return(true).Once()

	authURL, err := service.Connect(&plugin.Context{SessionId: "session-id"}, "/meet connect", testAdminID)

	require.NoError(t, err)
	parsed, err := url.Parse(authURL)
	require.NoError(t, err)
	assert.Equal(t, "https", parsed.Scheme)
	assert.Equal(t, "accounts.google.com", parsed.Host)
	assert.Equal(t, "/o/oauth2/v2/auth", parsed.Path)
	query := parsed.Query()
	assert.Equal(t, testClientID, query.Get("client_id"))
	assert.Equal(t, "https://chat.example.com/plugins/pro.devgears.google-meet/api/v1/oauth/callback", query.Get("redirect_uri"))
	assert.Equal(t, "code", query.Get("response_type"))
	assert.Equal(t, "https://www.googleapis.com/auth/calendar.app.created", query.Get("scope"))
	assert.Equal(t, "offline", query.Get("access_type"))
	assert.Equal(t, "consent", query.Get("prompt"))
	state := query.Get("state")
	require.NotEmpty(t, state)
	assert.LessOrEqual(t, len(state), maxOAuthStateLength)
	assert.Equal(t, hashOAuthState(state), store.state.StateHash)
	assert.NotEqual(t, state, store.state.StateHash)
	assert.Equal(t, testAdminID, store.state.UserID)
	assert.Equal(t, testNow.Add(oauthStateTTL), store.state.ExpiresAt)
	assert.NotContains(t, authURL, testClientSecret)

	require.NotNil(t, api.lastAudit())
	assert.Equal(t, auditEventConnect, api.lastAudit().EventName)
	assert.Equal(t, model.AuditStatusSuccess, api.lastAudit().Status)
	assert.Equal(t, testAdminID, api.lastAudit().Actor.UserId)
}

func TestDisconnectRequiresSystemAdmin(t *testing.T) {
	cfg := validConfig()
	service, api, store := newTestService(t, cfg)
	setStoredToken(t, cfg, store, &google.Token{AccessToken: "access-token", RefreshToken: "refresh-token", Expiry: testNow.Add(time.Hour)})
	store.calendarID = "calendar-1"
	store.state = kvstore.OAuthState{StateHash: "hash"}
	api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false).Once()

	err := service.Disconnect(nil, "/meet disconnect", testUserID)

	assert.ErrorIs(t, err, ErrForbidden)
	assert.NotNil(t, store.token)
	assert.Equal(t, "calendar-1", store.calendarID)
	assert.Equal(t, "hash", store.state.StateHash)
	assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
}

func TestDisconnectClearsStoredAuth(t *testing.T) {
	cfg := validConfig()
	service, api, store := newTestService(t, cfg)
	setStoredToken(t, cfg, store, &google.Token{AccessToken: "access-token", RefreshToken: "refresh-token", Expiry: testNow.Add(time.Hour)})
	store.calendarID = "calendar-1"
	store.state = kvstore.OAuthState{StateHash: "hash"}
	api.On("HasPermissionTo", testAdminID, model.PermissionManageSystem).Return(true).Once()

	err := service.Disconnect(&plugin.Context{SessionId: "session-id"}, "/meet disconnect", testAdminID)

	require.NoError(t, err)
	assert.Nil(t, store.token)
	assert.Empty(t, store.calendarID)
	assert.Equal(t, kvstore.OAuthState{}, store.state)
	assert.Equal(t, 1, store.deleteTokenCalls)
	assert.Equal(t, 1, store.deleteCalCalls)
	require.NotNil(t, api.lastAudit())
	assert.Equal(t, auditEventDisconnect, api.lastAudit().EventName)
	assert.Equal(t, model.AuditStatusSuccess, api.lastAudit().Status)
}

func TestDisconnectReportsStoreErrors(t *testing.T) {
	service, api, store := newTestService(t, validConfig())
	api.On("HasPermissionTo", testAdminID, model.PermissionManageSystem).Return(true).Once()
	store.deleteTokenErr = errors.New("kv unavailable")

	err := service.Disconnect(nil, "/meet disconnect", testAdminID)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to delete Google OAuth token")
	assert.Equal(t, 1, store.deleteTokenCalls)
	assert.Equal(t, 1, store.deleteCalCalls)
	assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
}

func setValidState(store *fakeStore, state string, expiresAt time.Time) {
	store.state = kvstore.OAuthState{
		StateHash: hashOAuthState(state),
		UserID:    testAdminID,
		ExpiresAt: expiresAt,
	}
}

func TestHandleOAuthCallbackStoresEncryptedTokenAndCalendar(t *testing.T) {
	cfg := validConfig()
	const state = "valid-oauth-state"
	const calendarID = "calendar-created@group.calendar.google.com"
	googleMock := newMockGoogle(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		switch r.URL.Path {
		case "/token":
			assert.Equal(t, http.MethodPost, r.Method)
			form, err := url.ParseQuery(string(body))
			assert.NoError(t, err)
			assert.Equal(t, "auth-code-value", form.Get("code"))
			assert.Equal(t, testClientID, form.Get("client_id"))
			assert.Equal(t, testClientSecret, form.Get("client_secret"))
			assert.Equal(t, "https://chat.example.com/plugins/pro.devgears.google-meet/api/v1/oauth/callback", form.Get("redirect_uri"))
			assert.Equal(t, "authorization_code", form.Get("grant_type"))
			writeHTTPJSON(w, http.StatusOK, `{"access_token":"new-access-token","refresh_token":"new-refresh-token","token_type":"Bearer","expires_in":3600}`)
		case "/calendar/v3/calendars":
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, "Bearer new-access-token", r.Header.Get("Authorization"))
			assert.JSONEq(t, `{"summary":"Mattermost Meet"}`, string(body))
			writeHTTPJSON(w, http.StatusOK, `{"id":"`+calendarID+`","summary":"Mattermost Meet"}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusInternalServerError)
		}
	})
	service, api, store := newTestService(t, cfg, googleMock.options()...)
	setValidState(store, state, testNow.Add(5*time.Minute))

	err := service.HandleOAuthCallback(&plugin.Context{SessionId: "session-id"}, OAuthCallbackPath, state, "auth-code-value", "")

	require.NoError(t, err)
	assert.Equal(t, kvstore.OAuthState{}, store.state)
	assert.Equal(t, calendarID, store.calendarID)
	require.NotNil(t, store.token)
	assert.NotContains(t, string(store.token), "new-access-token")
	assert.NotContains(t, string(store.token), "new-refresh-token")
	stored := decryptStoredToken(t, cfg, store)
	assert.Equal(t, "new-access-token", stored.AccessToken)
	assert.Equal(t, "new-refresh-token", stored.RefreshToken)
	assert.Equal(t, "Bearer", stored.TokenType)
	assert.Equal(t, testNow.Add(time.Hour), stored.Expiry)

	requests := googleMock.recorded()
	require.Len(t, requests, 2)
	assert.NotEqual(t, http.MethodDelete, requests[0].Method)
	assert.NotEqual(t, http.MethodDelete, requests[1].Method)

	require.NotNil(t, api.lastAudit())
	assert.Equal(t, auditEventCallback, api.lastAudit().EventName)
	assert.Equal(t, model.AuditStatusSuccess, api.lastAudit().Status)
	assert.Equal(t, testAdminID, api.lastAudit().Actor.UserId)
	assert.Empty(t, api.errorLogs)
}

func TestHandleOAuthCallbackRejectsInvalidState(t *testing.T) {
	for name, setup := range map[string]func(*fakeStore){
		"empty state":          func(*fakeStore) {},
		"missing stored state": func(*fakeStore) {},
		"wrong state": func(store *fakeStore) {
			setValidState(store, "good-state", testNow.Add(time.Minute))
		},
		"overlong state": func(store *fakeStore) {
			setValidState(store, "good-state", testNow.Add(time.Minute))
		},
	} {
		t.Run(name, func(t *testing.T) {
			googleMock := newMockGoogle(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
				t.Error("Google must not be called for an invalid state")
				http.Error(w, "unexpected", http.StatusInternalServerError)
			})
			service, api, store := newTestService(t, validConfig(), googleMock.options()...)
			setup(store)
			state := "wrong-state"
			if name == "empty state" {
				state = ""
			}
			if name == "overlong state" {
				state = strings.Repeat("a", maxOAuthStateLength+1)
			}

			err := service.HandleOAuthCallback(nil, OAuthCallbackPath, state, "auth-code", "")

			assert.ErrorIs(t, err, ErrInvalidOAuthState)
			assert.Empty(t, googleMock.recorded())
			require.NotNil(t, api.lastAudit())
			assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
		})
	}
}

func TestHandleOAuthCallbackRejectsExpiredStateAndConsumesIt(t *testing.T) {
	service, api, store := newTestService(t, validConfig())
	const state = "expired-state"
	setValidState(store, state, testNow.Add(-time.Second))

	err := service.HandleOAuthCallback(nil, OAuthCallbackPath, state, "auth-code", "")

	assert.ErrorIs(t, err, ErrInvalidOAuthState)
	assert.Equal(t, kvstore.OAuthState{}, store.state)
	assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
}

func TestHandleOAuthCallbackStateErrors(t *testing.T) {
	t.Run("state load error", func(t *testing.T) {
		service, api, store := newTestService(t, validConfig())
		store.getStateErr = errors.New("kv unavailable")

		err := service.HandleOAuthCallback(nil, OAuthCallbackPath, "state", "code", "")

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to load OAuth state")
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	})

	t.Run("state delete error", func(t *testing.T) {
		service, api, store := newTestService(t, validConfig())
		setValidState(store, "valid-state", testNow.Add(time.Minute))
		store.deleteStateErr = errors.New("kv unavailable")

		err := service.HandleOAuthCallback(nil, OAuthCallbackPath, "valid-state", "code", "")

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to consume OAuth state")
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	})
}

func TestHandleOAuthCallbackHandlesDeniedAndMissingCode(t *testing.T) {
	t.Run("Google authorization denied", func(t *testing.T) {
		service, api, store := newTestService(t, validConfig())
		setValidState(store, "valid-state", testNow.Add(time.Minute))

		err := service.HandleOAuthCallback(nil, OAuthCallbackPath, "valid-state", "", "access_denied")

		assert.ErrorIs(t, err, ErrOAuthDenied)
		assert.Equal(t, kvstore.OAuthState{}, store.state)
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	})

	t.Run("missing authorization code", func(t *testing.T) {
		service, api, store := newTestService(t, validConfig())
		setValidState(store, "valid-state", testNow.Add(time.Minute))

		err := service.HandleOAuthCallback(nil, OAuthCallbackPath, "valid-state", "", "")

		assert.ErrorIs(t, err, ErrInvalidOAuthState)
		assert.Equal(t, kvstore.OAuthState{}, store.state)
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	})

	t.Run("plugin no longer configured", func(t *testing.T) {
		service, api, store := newTestService(t, Config{})
		setValidState(store, "valid-state", testNow.Add(time.Minute))

		err := service.HandleOAuthCallback(nil, OAuthCallbackPath, "valid-state", "code", "")

		assert.ErrorIs(t, err, ErrNotConfigured)
		assert.Equal(t, kvstore.OAuthState{}, store.state)
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	})
}

func TestHandleOAuthCallbackExchangeErrors(t *testing.T) {
	t.Run("invalid grant is wrapped generically without leaking secrets", func(t *testing.T) {
		googleMock := newMockGoogle(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeHTTPJSON(w, http.StatusBadRequest, `{"error":"invalid_grant","error_description":"secret `+testClientSecret+`","access_token":"leaked-access-token","refresh_token":"leaked-refresh-token"}`)
		})
		service, api, store := newTestService(t, validConfig(), googleMock.options()...)
		setValidState(store, "valid-state", testNow.Add(time.Minute))

		err := service.HandleOAuthCallback(nil, OAuthCallbackPath, "valid-state", "auth-code-secret", "")

		require.ErrorIs(t, err, ErrOAuthCallbackFailed)
		for _, secret := range []string{testClientSecret, "leaked-access-token", "leaked-refresh-token", "auth-code-secret", testEncKey} {
			assert.NotContains(t, err.Error(), secret)
		}
		assert.Empty(t, store.token)
		assert.Empty(t, store.calendarID)
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	})

	t.Run("missing refresh token is rejected before creating a calendar", func(t *testing.T) {
		googleMock := newMockGoogle(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeHTTPJSON(w, http.StatusOK, `{"access_token":"new-access-token","expires_in":3600}`)
		})
		service, api, store := newTestService(t, validConfig(), googleMock.options()...)
		setValidState(store, "valid-state", testNow.Add(time.Minute))

		err := service.HandleOAuthCallback(nil, OAuthCallbackPath, "valid-state", "auth-code", "")

		require.ErrorIs(t, err, ErrOAuthCallbackFailed)
		assert.Contains(t, err.Error(), "refresh token")
		require.Len(t, googleMock.recorded(), 1)
		assert.Empty(t, store.token)
		assert.Empty(t, store.calendarID)
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	})

	t.Run("calendar creation failure does not store token", func(t *testing.T) {
		googleMock := newMockGoogle(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
			if r.URL.Path == "/token" {
				writeHTTPJSON(w, http.StatusOK, `{"access_token":"new-access-token","refresh_token":"new-refresh-token","expires_in":3600}`)
				return
			}
			writeHTTPJSON(w, http.StatusInternalServerError, `{"error":{"message":"secret upstream detail"}}`)
		})
		service, api, store := newTestService(t, validConfig(), googleMock.options()...)
		setValidState(store, "valid-state", testNow.Add(time.Minute))

		err := service.HandleOAuthCallback(nil, OAuthCallbackPath, "valid-state", "auth-code", "")

		require.ErrorIs(t, err, ErrOAuthCallbackFailed)
		assert.NotContains(t, err.Error(), "secret upstream detail")
		assert.NotContains(t, err.Error(), "new-access-token")
		assert.Empty(t, store.token)
		assert.Empty(t, store.calendarID)
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	})

	t.Run("calendar ID storage failure does not store token", func(t *testing.T) {
		googleMock := newMockGoogle(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
			if r.URL.Path == "/token" {
				writeHTTPJSON(w, http.StatusOK, `{"access_token":"new-access-token","refresh_token":"new-refresh-token","expires_in":3600}`)
				return
			}
			writeHTTPJSON(w, http.StatusOK, `{"id":"calendar-created"}`)
		})
		service, api, store := newTestService(t, validConfig(), googleMock.options()...)
		setValidState(store, "valid-state", testNow.Add(time.Minute))
		store.setCalendarErr = errors.New("kv unavailable")

		err := service.HandleOAuthCallback(nil, OAuthCallbackPath, "valid-state", "auth-code", "")

		require.ErrorIs(t, err, ErrOAuthCallbackFailed)
		assert.Contains(t, err.Error(), "failed to store Google Calendar ID")
		assert.Empty(t, store.token)
		assert.Empty(t, store.calendarID)
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	})

	t.Run("token storage failure cleans up calendar ID", func(t *testing.T) {
		googleMock := newMockGoogle(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
			if r.URL.Path == "/token" {
				writeHTTPJSON(w, http.StatusOK, `{"access_token":"new-access-token","refresh_token":"new-refresh-token","expires_in":3600}`)
				return
			}
			writeHTTPJSON(w, http.StatusOK, `{"id":"calendar-created"}`)
		})
		service, api, store := newTestService(t, validConfig(), googleMock.options()...)
		setValidState(store, "valid-state", testNow.Add(time.Minute))
		store.setTokenErr = errors.New("kv unavailable")

		err := service.HandleOAuthCallback(nil, OAuthCallbackPath, "valid-state", "auth-code", "")

		require.ErrorIs(t, err, ErrOAuthCallbackFailed)
		assert.Contains(t, err.Error(), "failed to store Google OAuth token")
		assert.Empty(t, store.token)
		assert.Empty(t, store.calendarID)
		assert.Equal(t, 1, store.deleteCalCalls)
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	})
}

func TestTokenEncryptionAtRest(t *testing.T) {
	cfg := validConfig()
	service, _, store := newTestService(t, cfg)
	token := &google.Token{
		AccessToken:  "secret-access-token",
		RefreshToken: "secret-refresh-token",
		TokenType:    "Bearer",
		Expiry:       testNow.Add(time.Hour),
	}

	require.NoError(t, service.saveToken(cfg, token))

	require.NotEmpty(t, store.token)
	assert.NotContains(t, string(store.token), "secret-access-token")
	assert.NotContains(t, string(store.token), "secret-refresh-token")
	loaded, err := service.loadToken(cfg)
	require.NoError(t, err)
	assert.Equal(t, token, loaded)
}

func TestGetAccessTokenRefreshesNearExpiry(t *testing.T) {
	t.Run("refreshes within five minutes of expiry", func(t *testing.T) {
		cfg := validConfig()
		googleMock := newMockGoogle(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeHTTPJSON(w, http.StatusOK, `{"access_token":"new-access-token","expires_in":3600}`)
		})
		service, _, store := newTestService(t, cfg, googleMock.options()...)
		setStoredToken(t, cfg, store, &google.Token{
			AccessToken:  "old-access-token",
			RefreshToken: "stored-refresh-token",
			Expiry:       testNow.Add(4 * time.Minute),
		})

		accessToken, err := service.getAccessToken(context.Background(), false)

		require.NoError(t, err)
		assert.Equal(t, "new-access-token", accessToken)
		stored := decryptStoredToken(t, cfg, store)
		assert.Equal(t, "new-access-token", stored.AccessToken)
		assert.Equal(t, "stored-refresh-token", stored.RefreshToken)
		require.Len(t, googleMock.recorded(), 1)
	})

	t.Run("does not refresh outside the skew window", func(t *testing.T) {
		cfg := validConfig()
		googleMock := newMockGoogle(t, func(http.ResponseWriter, *http.Request, []byte) {
			t.Error("token endpoint must not be called for a fresh token")
		})
		service, _, store := newTestService(t, cfg, googleMock.options()...)
		setStoredToken(t, cfg, store, &google.Token{
			AccessToken:  "fresh-access-token",
			RefreshToken: "stored-refresh-token",
			Expiry:       testNow.Add(5*time.Minute + time.Second),
		})

		accessToken, err := service.getAccessToken(context.Background(), false)

		require.NoError(t, err)
		assert.Equal(t, "fresh-access-token", accessToken)
		assert.Empty(t, googleMock.recorded())
	})

	t.Run("invalid_grant clears token and calendar", func(t *testing.T) {
		cfg := validConfig()
		googleMock := newMockGoogle(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeHTTPJSON(w, http.StatusBadRequest, `{"error":"invalid_grant"}`)
		})
		service, api, store := newTestService(t, cfg, googleMock.options()...)
		store.calendarID = "calendar-1"
		setStoredToken(t, cfg, store, &google.Token{
			AccessToken:  "old-access-token",
			RefreshToken: "stored-refresh-token",
			Expiry:       testNow.Add(-time.Minute),
		})

		_, err := service.getAccessToken(context.Background(), false)

		assert.ErrorIs(t, err, ErrNotConfigured)
		assert.Nil(t, store.token)
		assert.Empty(t, store.calendarID)
		require.NotEmpty(t, api.errorLogs)
		for _, logLine := range api.errorLogs {
			assert.NotContains(t, logLine, "stored-refresh-token")
			assert.NotContains(t, logLine, "old-access-token")
			assert.NotContains(t, logLine, testClientSecret)
		}
	})

	t.Run("refresh save error does not leak token", func(t *testing.T) {
		cfg := validConfig()
		googleMock := newMockGoogle(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeHTTPJSON(w, http.StatusOK, `{"access_token":"new-access-token","refresh_token":"new-refresh-token","expires_in":3600}`)
		})
		service, _, store := newTestService(t, cfg, googleMock.options()...)
		setStoredToken(t, cfg, store, &google.Token{
			AccessToken:  "old-access-token",
			RefreshToken: "stored-refresh-token",
			Expiry:       testNow.Add(-time.Minute),
		})
		store.setTokenErr = errors.New("kv unavailable")

		_, err := service.getAccessToken(context.Background(), false)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to store Google OAuth token")
		assert.NotContains(t, err.Error(), "new-access-token")
		assert.NotContains(t, err.Error(), "new-refresh-token")
	})
}

func TestOAuthStateHashingAndGeneration(t *testing.T) {
	first, err := newOAuthState()
	require.NoError(t, err)
	second, err := newOAuthState()
	require.NoError(t, err)

	assert.NotEmpty(t, first)
	assert.NotEqual(t, first, second)
	assert.Len(t, hashOAuthState(first), 64)
	assert.NotEqual(t, hashOAuthState(first), hashOAuthState(second))
	assert.False(t, bytes.Contains([]byte(hashOAuthState(first)), []byte(first)))
}
