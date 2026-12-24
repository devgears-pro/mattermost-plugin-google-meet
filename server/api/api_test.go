package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest/mock"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/devgears-pro/mattermost-plugin-google-meet/server/google"
	"github.com/devgears-pro/mattermost-plugin-google-meet/server/meeting"
	"github.com/devgears-pro/mattermost-plugin-google-meet/server/secrets"
	"github.com/devgears-pro/mattermost-plugin-google-meet/server/store/kvstore"
	"github.com/devgears-pro/mattermost-plugin-google-meet/server/store/kvstore/mocks"
)

var (
	testUserID    = model.NewId()
	testChannelID = model.NewId()
	testNow       = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	testConfig    = meeting.Config{
		ClientID:      "client-id.apps.googleusercontent.com",
		ClientSecret:  "client-secret-value",
		EncryptionKey: base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x2a}, secrets.KeySize)),
		SiteURL:       "https://chat.example.com",
	}
)

const meetLink = "https://meet.google.com/abc-defg-hij"

type logEntry struct {
	level  string
	msg    string
	fields map[string]any
}

type ephemeralPost struct {
	userID string
	post   *model.Post
}

// logRecorder captures log calls; plugintest.API can't match them because
// the request logger emits fields in random map order.
type logRecorder struct {
	*plugintest.API
	entries        []logEntry
	auditRecords   []*model.AuditRecord
	ephemeralPosts []ephemeralPost
}

func (l *logRecorder) record(level, msg string, keyValuePairs []any) {
	fields := map[string]any{}
	for i := 0; i+1 < len(keyValuePairs); i += 2 {
		if key, ok := keyValuePairs[i].(string); ok {
			fields[key] = keyValuePairs[i+1]
		}
	}
	l.entries = append(l.entries, logEntry{level: level, msg: msg, fields: fields})
}

func (l *logRecorder) LogDebug(msg string, keyValuePairs ...any) {
	l.record("debug", msg, keyValuePairs)
}

func (l *logRecorder) LogInfo(msg string, keyValuePairs ...any) {
	l.record("info", msg, keyValuePairs)
}

func (l *logRecorder) LogWarn(msg string, keyValuePairs ...any) {
	l.record("warn", msg, keyValuePairs)
}

func (l *logRecorder) LogError(msg string, keyValuePairs ...any) {
	l.record("error", msg, keyValuePairs)
}

func (l *logRecorder) LogAuditRec(record *model.AuditRecord) {
	l.auditRecords = append(l.auditRecords, record)
}

func (l *logRecorder) SendEphemeralPost(userID string, post *model.Post) *model.Post {
	l.ephemeralPosts = append(l.ephemeralPosts, ephemeralPost{userID: userID, post: post})
	return post
}

func (l *logRecorder) lastAudit() *model.AuditRecord {
	if len(l.auditRecords) == 0 {
		return nil
	}
	return l.auditRecords[len(l.auditRecords)-1]
}

func allLogText(entries []logEntry) string {
	var builder strings.Builder
	for _, entry := range entries {
		builder.WriteString(entry.msg)
		builder.WriteByte(' ')
		for key, value := range entry.fields {
			fmt.Fprintf(&builder, "%s=%v ", key, value)
		}
		builder.WriteByte('\n')
	}
	return builder.String()
}

func newTestHandler(t *testing.T, cfg meeting.Config, opts ...meeting.Option) (*Handler, *logRecorder, *mocks.MockKVStore) {
	t.Helper()
	api := &logRecorder{API: &plugintest.API{}}
	t.Cleanup(func() { api.AssertExpectations(t) })
	store := mocks.NewMockKVStore(gomock.NewController(t))
	client := pluginapi.NewClient(api, &plugintest.Driver{})
	baseOpts := []meeting.Option{meeting.WithClock(func() time.Time { return testNow })}
	baseOpts = append(baseOpts, opts...)
	meetings := meeting.NewService(api, client, store, func() meeting.Config { return cfg }, baseOpts...)
	return NewHandler(api, meetings), api, store
}

func serve(h *Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(nil, w, r)
	return w
}

func newStartRequest(body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/api/v1/start", strings.NewReader(body))
	r.Header.Set("Mattermost-User-ID", testUserID)
	return r
}

func startBody(t *testing.T, channelID string) string {
	t.Helper()
	payload := struct {
		ChannelID string `json:"channel_id"`
	}{ChannelID: channelID}
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	return string(raw)
}

func encryptedToken(t *testing.T, token *google.Token) []byte {
	t.Helper()
	key, err := secrets.ParseKey(testConfig.EncryptionKey)
	require.NoError(t, err)
	plaintext, err := google.EncodeToken(token)
	require.NoError(t, err)
	encrypted, err := secrets.Encrypt(key, plaintext)
	require.NoError(t, err)
	return encrypted
}

func hashOAuthState(state string) string {
	sum := sha256.Sum256([]byte(state))
	return hex.EncodeToString(sum[:])
}

type apiGoogleRequest struct {
	Method string
	Path   string
	Query  string
	Body   []byte
}

type apiGoogleServer struct {
	server   *httptest.Server
	mu       sync.Mutex
	requests []apiGoogleRequest
}

func newAPIGoogleServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, body []byte)) *apiGoogleServer {
	t.Helper()
	g := &apiGoogleServer{}
	g.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		g.mu.Lock()
		g.requests = append(g.requests, apiGoogleRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: body})
		g.mu.Unlock()
		handler(w, r, body)
	}))
	t.Cleanup(g.server.Close)
	return g
}

func (g *apiGoogleServer) options() []meeting.Option {
	return []meeting.Option{
		meeting.WithGoogleEndpoints(g.server.URL+"/auth", g.server.URL+"/token", g.server.URL+"/calendar/v3"),
		meeting.WithHTTPClient(g.server.Client()),
		meeting.WithRetryDelays([]time.Duration{time.Microsecond}),
	}
}

func (g *apiGoogleServer) recorded() []apiGoogleRequest {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]apiGoogleRequest(nil), g.requests...)
}

func writeAPIJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func TestServeHTTPRequiresAuthorization(t *testing.T) {
	h, _, _ := newTestHandler(t, testConfig)
	r := httptest.NewRequest(http.MethodPost, "/api/v1/start", strings.NewReader(`{"channel_id":"`+testChannelID+`"}`))

	w := serve(h, r)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Equal(t, "application/json", w.Header().Get("Content-Type"))
	assert.JSONEq(t, `{"error": "Not authorized"}`, w.Body.String())
}

func TestServeHTTPRecoversFromPanic(t *testing.T) {
	t.Run("before the response is written", func(t *testing.T) {
		h, api, _ := newTestHandler(t, testConfig)
		h.router.HandleFunc("/api/v1/panic", func(http.ResponseWriter, *http.Request) {
			panic("boom")
		})
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/panic", nil)
		r.Header.Set("Mattermost-User-ID", testUserID)

		h.ServeHTTP(nil, w, r)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		require.Len(t, api.entries, 2)
		panicLog := api.entries[0]
		assert.Equal(t, "error", panicLog.level)
		assert.Equal(t, "Recovered from panic in HTTP handler", panicLog.msg)
		assert.Equal(t, "boom", panicLog.fields["panic"])
		assert.Equal(t, testUserID, panicLog.fields["user_id"])
		assert.NotEmpty(t, panicLog.fields["stack"])
		assert.Equal(t, http.StatusInternalServerError, api.entries[1].fields["status"])
		assert.Equal(t, testUserID, api.entries[1].fields["user_id"])
	})

	t.Run("after the response is written", func(t *testing.T) {
		h, api, _ := newTestHandler(t, testConfig)
		h.router.HandleFunc("/api/v1/panic", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("partial"))
			panic("boom")
		})
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/panic", nil)
		r.Header.Set("Mattermost-User-ID", testUserID)

		h.ServeHTTP(nil, w, r)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "partial", w.Body.String())
		require.Len(t, api.entries, 2)
		assert.Equal(t, http.StatusOK, api.entries[1].fields["status"])
	})
}

func TestServeHTTPLimitsRequestBody(t *testing.T) {
	h, _, _ := newTestHandler(t, testConfig)
	var readErr error
	h.router.HandleFunc("/api/v1/echo", func(_ http.ResponseWriter, r *http.Request) {
		_, readErr = io.ReadAll(r.Body)
	})
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/echo", strings.NewReader(strings.Repeat("a", maxRequestBodyBytes+1)))
	r.Header.Set("Mattermost-User-ID", testUserID)

	h.ServeHTTP(nil, w, r)

	var maxBytesErr *http.MaxBytesError
	assert.ErrorAs(t, readErr, &maxBytesErr)
}

func TestServeHTTPLogsRequestsWithoutQuery(t *testing.T) {
	h, api, _ := newTestHandler(t, testConfig)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/start?token=secret-token-value&state=secret-state", strings.NewReader(`{}`))

	h.ServeHTTP(nil, w, r)

	require.NotEmpty(t, api.entries)
	entry := api.entries[len(api.entries)-1]
	assert.Equal(t, "debug", entry.level)
	assert.Equal(t, "HTTP request", entry.msg)
	assert.Equal(t, http.MethodPost, entry.fields["method"])
	assert.Equal(t, "/api/v1/start", entry.fields["path"])
	assert.Equal(t, http.StatusUnauthorized, entry.fields["status"])
	assert.Equal(t, "", entry.fields["user_id"])
	assert.NotEmpty(t, entry.fields["duration"])
	assert.NotContains(t, allLogText(api.entries), "secret-token-value")
	assert.NotContains(t, allLogText(api.entries), "secret-state")
}

func TestStartAPI(t *testing.T) {
	t.Run("creates a new meeting, posts the link as the user and returns the meeting URL", func(t *testing.T) {
		googleServer := newAPIGoogleServer(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, "/calendar/v3/calendars/calendar-1/events", r.URL.Path)
			assert.Equal(t, "1", r.URL.Query().Get("conferenceDataVersion"))
			assert.Equal(t, "none", r.URL.Query().Get("sendUpdates"))
			assert.Contains(t, string(body), `"type":"hangoutsMeet"`)
			writeAPIJSON(w, http.StatusOK, `{"id":"event-1","hangoutLink":"`+meetLink+`","conferenceData":{"createRequest":{"status":{"statusCode":"success"}}}}`)
		})
		h, api, store := newTestHandler(t, testConfig, googleServer.options()...)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true).Once()
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil).Once()
		store.EXPECT().GetOAuthToken().Return(encryptedToken(t, &google.Token{
			AccessToken:  "access-token",
			RefreshToken: "refresh-token",
			Expiry:       testNow.Add(time.Hour),
		}), nil).Times(1)
		store.EXPECT().GetCalendarID().Return("calendar-1", nil).Times(1)
		memberA := &model.User{Id: model.NewId(), Email: "member-a@example.com"}
		memberB := &model.User{Id: model.NewId(), Email: "member-b@example.com"}
		api.On("GetChannelMembers", testChannelID, 0, 200).Return(model.ChannelMembers{
			{ChannelId: testChannelID, UserId: memberA.Id},
			{ChannelId: testChannelID, UserId: memberB.Id},
		}, nil).Once()
		api.On("GetUsersByIds", []string{memberA.Id, memberB.Id}).Return([]*model.User{memberA, memberB}, nil).Once()
		var post *model.Post
		api.On("CreatePost", mock.MatchedBy(func(p *model.Post) bool {
			post = p
			return true
		})).Return(&model.Post{Id: model.NewId()}, nil).Once()

		w := serve(h, newStartRequest(startBody(t, testChannelID)))

		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "application/json", w.Header().Get("Content-Type"))
		assert.JSONEq(t, `{"meeting_url":"`+meetLink+`"}`, w.Body.String())
		require.NotNil(t, post)
		assert.Equal(t, testChannelID, post.ChannelId)
		assert.Equal(t, testUserID, post.UserId)
		assert.Equal(t, "**Google Meet**\n"+meetLink, post.Message)
		assert.Empty(t, api.ephemeralPosts)
		require.NotNil(t, api.lastAudit())
		assert.Equal(t, model.AuditStatusSuccess, api.lastAudit().Status)
		for _, request := range googleServer.recorded() {
			assert.NotEqual(t, http.MethodDelete, request.Method)
		}
	})

	t.Run("rejects invalid JSON", func(t *testing.T) {
		h, _, _ := newTestHandler(t, testConfig)

		w := serve(h, newStartRequest(`{`))

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.JSONEq(t, `{"error": "Request body must be valid JSON"}`, w.Body.String())
	})

	for name, body := range map[string]string{
		"missing channel ID":   `{}`,
		"malformed channel ID": `{"channel_id": "not-a-channel-id"}`,
	} {
		t.Run("rejects "+name, func(t *testing.T) {
			h, _, _ := newTestHandler(t, testConfig)

			w := serve(h, newStartRequest(body))

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.JSONEq(t, `{"error": "Invalid channel ID"}`, w.Body.String())
		})
	}

	t.Run("rejects users without permission to post", func(t *testing.T) {
		h, api, _ := newTestHandler(t, testConfig)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(false).Once()

		w := serve(h, newStartRequest(startBody(t, testChannelID)))

		assert.Equal(t, http.StatusForbidden, w.Code)
		assert.JSONEq(t, `{"error": "You don't have permission to post in this channel"}`, w.Body.String())
		require.NotNil(t, api.lastAudit())
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
		api.AssertNotCalled(t, "CreatePost", mock.Anything)
	})

	t.Run("returns 404 when the channel is missing", func(t *testing.T) {
		h, api, _ := newTestHandler(t, testConfig)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true).Once()
		api.On("GetChannel", testChannelID).Return(nil, model.NewAppError("GetChannel", "app.channel.get.existing.app_error", nil, "", http.StatusNotFound)).Once()

		w := serve(h, newStartRequest(startBody(t, testChannelID)))

		assert.Equal(t, http.StatusNotFound, w.Code)
		assert.JSONEq(t, `{"error": "Channel not found"}`, w.Body.String())
	})

	t.Run("not configured sends an ephemeral message and does not post to the channel", func(t *testing.T) {
		h, api, _ := newTestHandler(t, meeting.Config{})
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true).Once()
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil).Once()

		w := serve(h, newStartRequest(startBody(t, testChannelID)))

		assert.Equal(t, http.StatusServiceUnavailable, w.Code)
		assert.JSONEq(t, `{"error": "`+meeting.NotConfiguredMessage+`"}`, w.Body.String())
		require.Len(t, api.ephemeralPosts, 1)
		assert.Equal(t, testUserID, api.ephemeralPosts[0].userID)
		assert.Equal(t, testChannelID, api.ephemeralPosts[0].post.ChannelId)
		assert.Equal(t, meeting.NotConfiguredMessage, api.ephemeralPosts[0].post.Message)
		api.AssertNotCalled(t, "CreatePost", mock.Anything)
		assert.NotContains(t, w.Body.String(), testConfig.ClientSecret)
	})

	t.Run("logs post errors without returning them", func(t *testing.T) {
		googleServer := newAPIGoogleServer(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeAPIJSON(w, http.StatusOK, `{"id":"event-1","hangoutLink":"`+meetLink+`"}`)
		})
		h, api, store := newTestHandler(t, testConfig, googleServer.options()...)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true).Once()
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil).Once()
		store.EXPECT().GetOAuthToken().Return(encryptedToken(t, &google.Token{
			AccessToken:  "access-token",
			RefreshToken: "refresh-token",
			Expiry:       testNow.Add(time.Hour),
		}), nil).Times(1)
		store.EXPECT().GetCalendarID().Return("calendar-1", nil).Times(1)
		api.On("GetChannelMembers", testChannelID, 0, 200).Return(model.ChannelMembers(nil), nil).Once()
		api.On("CreatePost", mock.Anything).Return(nil, model.NewAppError("CreatePost", "post.create.app_error", nil, "database down", http.StatusInternalServerError)).Once()

		w := serve(h, newStartRequest(startBody(t, testChannelID)))

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.JSONEq(t, `{"error": "Failed to start a Google Meet call"}`, w.Body.String())
		assert.NotContains(t, w.Body.String(), "database down")
		logText := allLogText(api.entries)
		assert.Contains(t, logText, "Failed to start a Google Meet call")
		assert.Contains(t, logText, "database down")
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	})

	t.Run("returns 500 on unexpected errors without leaking details or secrets", func(t *testing.T) {
		h, api, store := newTestHandler(t, testConfig)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true).Once()
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil).Once()
		store.EXPECT().GetOAuthToken().Return(nil, errors.New("secret internal detail")).Times(1)

		w := serve(h, newStartRequest(startBody(t, testChannelID)))

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.JSONEq(t, `{"error": "Failed to start a Google Meet call"}`, w.Body.String())
		assert.NotContains(t, w.Body.String(), "secret internal detail")
		assert.NotContains(t, w.Body.String(), testConfig.ClientSecret)
		assert.NotContains(t, w.Body.String(), testConfig.EncryptionKey)
	})

	t.Run("invalid meeting URL returned by Google returns a generic error and no post", func(t *testing.T) {
		googleServer := newAPIGoogleServer(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeAPIJSON(w, http.StatusOK, `{"id":"event-1","hangoutLink":"https://example.com/abc-defg-hij"}`)
		})
		h, api, store := newTestHandler(t, testConfig, googleServer.options()...)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true).Once()
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil).Once()
		store.EXPECT().GetOAuthToken().Return(encryptedToken(t, &google.Token{
			AccessToken:  "access-token",
			RefreshToken: "refresh-token",
			Expiry:       testNow.Add(time.Hour),
		}), nil).Times(1)
		store.EXPECT().GetCalendarID().Return("calendar-1", nil).Times(1)
		api.On("GetChannelMembers", testChannelID, 0, 200).Return(model.ChannelMembers(nil), nil).Once()

		w := serve(h, newStartRequest(startBody(t, testChannelID)))

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.JSONEq(t, `{"error": "Failed to start a Google Meet call"}`, w.Body.String())
		assert.NotContains(t, w.Body.String(), "example.com")
		api.AssertNotCalled(t, "CreatePost", mock.Anything)
	})
}

func TestOAuthCallbackAPI(t *testing.T) {
	t.Run("completes the shared Google account connection and renders a static success page", func(t *testing.T) {
		const state = "valid-callback-state"
		const calendarID = "calendar-created"
		googleServer := newAPIGoogleServer(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
			switch r.URL.Path {
			case "/token":
				assert.Equal(t, "authorization_code", mustFormValue(t, body, "grant_type"))
				writeAPIJSON(w, http.StatusOK, `{"access_token":"callback-access-token","refresh_token":"callback-refresh-token","token_type":"Bearer","expires_in":3600}`)
			case "/calendar/v3/calendars":
				writeAPIJSON(w, http.StatusOK, `{"id":"`+calendarID+`"}`)
			default:
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				http.Error(w, "unexpected", http.StatusInternalServerError)
			}
		})
		h, api, store := newTestHandler(t, testConfig, googleServer.options()...)
		store.EXPECT().GetOAuthState().Return(kvstore.OAuthState{
			StateHash: hashOAuthState(state),
			UserID:    testUserID,
			ExpiresAt: testNow.Add(time.Minute),
		}, nil).Times(1)
		store.EXPECT().DeleteOAuthState().Return(nil).Times(1)
		store.EXPECT().SetCalendarID(calendarID).Return(nil).Times(1)
		var storedToken []byte
		store.EXPECT().SetOAuthToken(gomock.Any()).DoAndReturn(func(token []byte) error {
			storedToken = append([]byte(nil), token...)
			return nil
		}).Times(1)

		request := httptest.NewRequest(http.MethodGet, "/api/v1/oauth/callback?state="+state+"&code=auth-code-secret", nil)
		w := serve(h, request)

		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "text/html; charset=utf-8", w.Header().Get("Content-Type"))
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		assert.Contains(t, w.Header().Get("Content-Security-Policy"), "default-src 'none'")
		assert.Equal(t, "DENY", w.Header().Get("X-Frame-Options"))
		assert.Contains(t, w.Body.String(), "Google Meet is connected")
		assert.NotContains(t, w.Body.String(), state)
		assert.NotContains(t, w.Body.String(), "auth-code-secret")

		require.NotEmpty(t, storedToken)
		assert.NotContains(t, string(storedToken), "callback-access-token")
		assert.NotContains(t, string(storedToken), "callback-refresh-token")
		key, err := secrets.ParseKey(testConfig.EncryptionKey)
		require.NoError(t, err)
		plaintext, err := secrets.Decrypt(key, storedToken)
		require.NoError(t, err)
		token, err := google.DecodeToken(plaintext)
		require.NoError(t, err)
		assert.Equal(t, "callback-access-token", token.AccessToken)
		assert.Equal(t, "callback-refresh-token", token.RefreshToken)

		require.Len(t, googleServer.recorded(), 2)
		require.NotNil(t, api.lastAudit())
		assert.Equal(t, model.AuditStatusSuccess, api.lastAudit().Status)
		logText := allLogText(api.entries)
		assert.NotContains(t, logText, state)
		assert.NotContains(t, logText, "auth-code-secret")
		assert.NotContains(t, logText, "callback-access-token")
		assert.NotContains(t, logText, "callback-refresh-token")
		assert.NotContains(t, logText, testConfig.ClientSecret)
	})

	t.Run("rejects an invalid state without Mattermost auth and hides the state", func(t *testing.T) {
		const state = "attacker-state-value"
		h, api, store := newTestHandler(t, testConfig)
		store.EXPECT().GetOAuthState().Return(kvstore.OAuthState{}, nil).Times(1)

		request := httptest.NewRequest(http.MethodGet, "/api/v1/oauth/callback?state="+state+"&code=auth-code", nil)
		w := serve(h, request)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Equal(t, "text/html; charset=utf-8", w.Header().Get("Content-Type"))
		assert.Contains(t, w.Body.String(), "Couldn’t connect the Google account")
		assert.NotContains(t, w.Body.String(), state)
		assert.NotContains(t, w.Body.String(), "auth-code")
		require.NotNil(t, api.lastAudit())
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
		logText := allLogText(api.entries)
		assert.NotContains(t, logText, state)
		assert.NotContains(t, logText, "auth-code")
	})

	t.Run("renders a cancellation page when Google authorization is denied", func(t *testing.T) {
		const state = "valid-callback-state"
		h, _, store := newTestHandler(t, testConfig)
		store.EXPECT().GetOAuthState().Return(kvstore.OAuthState{
			StateHash: hashOAuthState(state),
			UserID:    testUserID,
			ExpiresAt: testNow.Add(time.Minute),
		}, nil).Times(1)
		store.EXPECT().DeleteOAuthState().Return(nil).Times(1)

		request := httptest.NewRequest(http.MethodGet, "/api/v1/oauth/callback?state="+state+"&error=access_denied", nil)
		w := serve(h, request)

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "Google authorization was cancelled")
		assert.Contains(t, w.Body.String(), "/meet connect")
	})

	t.Run("renders a generic failure page without leaking upstream details", func(t *testing.T) {
		const state = "valid-callback-state"
		googleServer := newAPIGoogleServer(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeAPIJSON(w, http.StatusBadRequest, `{"error":"invalid_grant","error_description":"secret `+testConfig.ClientSecret+`","access_token":"leaked-access-token"}`)
		})
		h, api, store := newTestHandler(t, testConfig, googleServer.options()...)
		store.EXPECT().GetOAuthState().Return(kvstore.OAuthState{
			StateHash: hashOAuthState(state),
			UserID:    testUserID,
			ExpiresAt: testNow.Add(time.Minute),
		}, nil).Times(1)
		store.EXPECT().DeleteOAuthState().Return(nil).Times(1)

		request := httptest.NewRequest(http.MethodGet, "/api/v1/oauth/callback?state="+state+"&code=auth-code-secret", nil)
		w := serve(h, request)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "Couldn’t connect the Google account")
		body := w.Body.String()
		logText := allLogText(api.entries)
		for _, secret := range []string{testConfig.ClientSecret, "leaked-access-token", "auth-code-secret", state} {
			assert.NotContains(t, body, secret)
			assert.NotContains(t, logText, secret)
		}
		require.NotNil(t, api.lastAudit())
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	})

	t.Run("callback route rejects non-GET methods", func(t *testing.T) {
		h, _, _ := newTestHandler(t, testConfig)
		request := httptest.NewRequest(http.MethodPost, "/api/v1/oauth/callback", nil)

		w := serve(h, request)

		assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	})
}

func mustFormValue(t *testing.T, body []byte, key string) string {
	t.Helper()
	values, err := url.ParseQuery(string(body))
	require.NoError(t, err)
	return values.Get(key)
}
