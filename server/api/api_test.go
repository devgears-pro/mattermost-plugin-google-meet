package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest/mock"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/devgears-pro/mattermost-plugin-google-meet/server/meeting"
	"github.com/devgears-pro/mattermost-plugin-google-meet/server/store/kvstore/mocks"
)

const (
	testUserID  = "test-user-id"
	defaultRoom = "https://meet.google.com/aaa-bbbb-ccc"
	overrideURL = "https://meet.google.com/xxx-yyyy-zzz"
)

var testChannelID = model.NewId()

type logEntry struct {
	level  string
	msg    string
	fields map[string]any
}

// logRecorder captures log calls; plugintest.API can't match them because
// the request logger emits fields in random map order.
type logRecorder struct {
	*plugintest.API
	entries []logEntry
}

func (l *logRecorder) record(level, msg string, keyValuePairs []any) {
	fields := map[string]any{}
	for i := 0; i+1 < len(keyValuePairs); i += 2 {
		fields[keyValuePairs[i].(string)] = keyValuePairs[i+1]
	}
	l.entries = append(l.entries, logEntry{level: level, msg: msg, fields: fields})
}

func (l *logRecorder) LogDebug(msg string, keyValuePairs ...any) {
	l.record("debug", msg, keyValuePairs)
}

func (l *logRecorder) LogWarn(msg string, keyValuePairs ...any) {
	l.record("warn", msg, keyValuePairs)
}

func (l *logRecorder) LogError(msg string, keyValuePairs ...any) {
	l.record("error", msg, keyValuePairs)
}

func newTestHandler(t *testing.T, configuredRoom string) (*Handler, *logRecorder, *mocks.MockKVStore) {
	t.Helper()
	api := &logRecorder{API: &plugintest.API{}}
	t.Cleanup(func() { api.AssertExpectations(t) })
	store := mocks.NewMockKVStore(gomock.NewController(t))
	client := pluginapi.NewClient(api, &plugintest.Driver{})
	meetings := meeting.NewService(api, client, store, func() string { return configuredRoom })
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

func startBody(t *testing.T, channelID, topic string) string {
	t.Helper()
	payload := struct {
		ChannelID string `json:"channel_id"`
		Topic     string `json:"topic,omitempty"`
	}{ChannelID: channelID, Topic: topic}
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	return string(raw)
}

func TestServeHTTPRequiresAuthorization(t *testing.T) {
	h, _, _ := newTestHandler(t, defaultRoom)
	r := httptest.NewRequest(http.MethodPost, "/api/v1/start", strings.NewReader(`{"channel_id":"`+testChannelID+`"}`))

	w := serve(h, r)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Equal(t, "application/json", w.Header().Get("Content-Type"))
	assert.JSONEq(t, `{"error": "Not authorized"}`, w.Body.String())
}

func TestServeHTTPRecoversFromPanic(t *testing.T) {
	t.Run("before the response is written", func(t *testing.T) {
		h, api, _ := newTestHandler(t, defaultRoom)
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
		h, api, _ := newTestHandler(t, defaultRoom)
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
	h, _, _ := newTestHandler(t, defaultRoom)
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

func TestServeHTTPLogsRequests(t *testing.T) {
	h, api, _ := newTestHandler(t, defaultRoom)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/start?token=secret", strings.NewReader(`{}`))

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
}

func TestStartAPI(t *testing.T) {
	t.Run("posts the default room and returns the meeting URL", func(t *testing.T) {
		h, api, store := newTestHandler(t, defaultRoom)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true)
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil)
		store.EXPECT().GetChannelRoom(testChannelID).Return("", nil)
		var post *model.Post
		api.On("CreatePost", mock.MatchedBy(func(p *model.Post) bool {
			post = p
			return true
		})).Return(&model.Post{Id: model.NewId()}, nil).Once()
		api.On("LogAuditRec", mock.Anything).Once()

		w := serve(h, newStartRequest(startBody(t, testChannelID, "Weekly sync")))

		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "application/json", w.Header().Get("Content-Type"))
		assert.JSONEq(t, `{"meeting_url":"`+defaultRoom+`"}`, w.Body.String())
		require.NotNil(t, post)
		assert.Equal(t, testChannelID, post.ChannelId)
		assert.Equal(t, testUserID, post.UserId)
		assert.Contains(t, post.Message, defaultRoom)
		assert.Contains(t, post.Message, "Weekly sync")
	})

	t.Run("uses the channel room override", func(t *testing.T) {
		h, api, store := newTestHandler(t, defaultRoom)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true)
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil)
		store.EXPECT().GetChannelRoom(testChannelID).Return(overrideURL, nil)
		api.On("CreatePost", mock.MatchedBy(func(post *model.Post) bool {
			return strings.Contains(post.Message, overrideURL) && !strings.Contains(post.Message, defaultRoom)
		})).Return(&model.Post{Id: model.NewId()}, nil).Once()
		api.On("LogAuditRec", mock.Anything).Once()

		w := serve(h, newStartRequest(startBody(t, testChannelID, "")))

		assert.Equal(t, http.StatusOK, w.Code)
		assert.JSONEq(t, `{"meeting_url":"`+overrideURL+`"}`, w.Body.String())
	})

	t.Run("rejects invalid JSON", func(t *testing.T) {
		h, _, _ := newTestHandler(t, defaultRoom)

		w := serve(h, newStartRequest(`{`))

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.JSONEq(t, `{"error": "Request body must be valid JSON"}`, w.Body.String())
	})

	for name, body := range map[string]string{
		"missing channel ID":   `{}`,
		"malformed channel ID": `{"channel_id": "not-a-channel-id"}`,
	} {
		t.Run("rejects "+name, func(t *testing.T) {
			h, _, _ := newTestHandler(t, defaultRoom)

			w := serve(h, newStartRequest(body))

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.JSONEq(t, `{"error": "Invalid channel ID"}`, w.Body.String())
		})
	}

	t.Run("rejects users without permission to post", func(t *testing.T) {
		h, api, _ := newTestHandler(t, defaultRoom)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(false)
		api.On("LogAuditRec", mock.Anything).Once()

		w := serve(h, newStartRequest(startBody(t, testChannelID, "")))

		assert.Equal(t, http.StatusForbidden, w.Code)
		assert.JSONEq(t, `{"error": "You don't have permission to post in this channel"}`, w.Body.String())
	})

	t.Run("returns a clear error when no room is configured", func(t *testing.T) {
		h, api, store := newTestHandler(t, "")
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true)
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil)
		store.EXPECT().GetChannelRoom(testChannelID).Return("", nil)
		api.On("LogAuditRec", mock.Anything).Once()

		w := serve(h, newStartRequest(startBody(t, testChannelID, "")))

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.JSONEq(t, `{"error": "No Google Meet room is configured for this channel"}`, w.Body.String())
	})

	t.Run("returns 404 when the channel is missing", func(t *testing.T) {
		h, api, _ := newTestHandler(t, defaultRoom)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true)
		api.On("GetChannel", testChannelID).Return(nil, model.NewAppError("GetChannel", "app.channel.get.existing.app_error", nil, "", http.StatusNotFound))
		api.On("LogAuditRec", mock.Anything).Once()

		w := serve(h, newStartRequest(startBody(t, testChannelID, "")))

		assert.Equal(t, http.StatusNotFound, w.Code)
		assert.JSONEq(t, `{"error": "Channel not found"}`, w.Body.String())
	})

	t.Run("rejects too long topics", func(t *testing.T) {
		h, api, _ := newTestHandler(t, defaultRoom)
		api.On("LogAuditRec", mock.Anything).Once()

		w := serve(h, newStartRequest(startBody(t, testChannelID, strings.Repeat("a", meeting.MaxTopicRunes+1))))

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.JSONEq(t, `{"error": "Topic is too long (maximum 300 characters)"}`, w.Body.String())
	})

	t.Run("logs post errors without returning them", func(t *testing.T) {
		h, api, store := newTestHandler(t, defaultRoom)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true)
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil)
		store.EXPECT().GetChannelRoom(testChannelID).Return("", nil)
		api.On("CreatePost", mock.Anything).Return(nil, model.NewAppError("CreatePost", "post.create.app_error", nil, "database down", http.StatusInternalServerError)).Once()
		api.On("LogAuditRec", mock.Anything).Once()

		w := serve(h, newStartRequest(startBody(t, testChannelID, "")))

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.JSONEq(t, `{"error": "Failed to start a Google Meet call"}`, w.Body.String())
		assert.NotContains(t, w.Body.String(), "database down")
		require.Len(t, api.entries, 2)
		errorLog := api.entries[0]
		assert.Equal(t, "error", errorLog.level)
		assert.Equal(t, "Failed to start a Google Meet call", errorLog.msg)
		assert.Contains(t, errorLog.fields["error"], "database down")
		assert.Equal(t, testUserID, errorLog.fields["user_id"])
	})

	t.Run("returns 500 on unexpected errors without leaking details", func(t *testing.T) {
		h, api, store := newTestHandler(t, defaultRoom)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true)
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil)
		store.EXPECT().GetChannelRoom(testChannelID).Return("", errors.New("secret internal detail"))
		api.On("LogAuditRec", mock.Anything).Once()

		w := serve(h, newStartRequest(startBody(t, testChannelID, "")))

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.JSONEq(t, `{"error": "Failed to start a Google Meet call"}`, w.Body.String())
		assert.NotContains(t, w.Body.String(), "secret internal detail")
	})
}
