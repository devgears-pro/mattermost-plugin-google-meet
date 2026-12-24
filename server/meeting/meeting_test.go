package meeting

import (
	"bytes"
	"context"
	"encoding/base64"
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
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest/mock"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devgears-pro/mattermost-plugin-google-meet/server/google"
	"github.com/devgears-pro/mattermost-plugin-google-meet/server/secrets"
	"github.com/devgears-pro/mattermost-plugin-google-meet/server/store/kvstore"
)

const (
	testClientID     = "client-id.apps.googleusercontent.com"
	testClientSecret = "client-secret-value"
	testSiteURL      = "https://chat.example.com"
)

var (
	testUserID    = model.NewId()
	testAdminID   = model.NewId()
	testChannelID = model.NewId()
	testNow       = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	testEncKey    = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x2a}, secrets.KeySize))
)

func validConfig() Config {
	return Config{
		ClientID:      testClientID,
		ClientSecret:  testClientSecret,
		EncryptionKey: testEncKey,
		SiteURL:       testSiteURL,
	}
}

type ephemeralPost struct {
	userID string
	post   *model.Post
}

type testAPI struct {
	*plugintest.API
	errorLogs      []string
	auditRecords   []*model.AuditRecord
	ephemeralPosts []ephemeralPost
}

func (a *testAPI) LogDebug(string, ...any) {}
func (a *testAPI) LogInfo(string, ...any)  {}
func (a *testAPI) LogWarn(string, ...any)  {}

func (a *testAPI) LogError(msg string, keyValuePairs ...any) {
	var entry strings.Builder
	entry.WriteString(msg)
	for _, value := range keyValuePairs {
		entry.WriteString(" ")
		_, _ = fmt.Fprintf(&entry, " %v", value)
	}
	a.errorLogs = append(a.errorLogs, entry.String())
}

func (a *testAPI) LogAuditRec(record *model.AuditRecord) {
	a.auditRecords = append(a.auditRecords, record)
}

func (a *testAPI) SendEphemeralPost(userID string, post *model.Post) *model.Post {
	a.ephemeralPosts = append(a.ephemeralPosts, ephemeralPost{userID: userID, post: post})
	return post
}

func (a *testAPI) lastAudit() *model.AuditRecord {
	if len(a.auditRecords) == 0 {
		return nil
	}
	return a.auditRecords[len(a.auditRecords)-1]
}

type fakeStore struct {
	token      []byte
	calendarID string
	state      kvstore.OAuthState

	getTokenErr      error
	setTokenErr      error
	deleteTokenErr   error
	getCalendarErr   error
	setCalendarErr   error
	deleteCalErr     error
	getStateErr      error
	setStateErr      error
	deleteStateErr   error
	deleteTokenCalls int
	deleteCalCalls   int
}

func newFakeStore() *fakeStore {
	return &fakeStore{}
}

func (f *fakeStore) GetOAuthToken() ([]byte, error) {
	if f.getTokenErr != nil {
		return nil, f.getTokenErr
	}
	return f.token, nil
}

func (f *fakeStore) SetOAuthToken(token []byte) error {
	if f.setTokenErr != nil {
		return f.setTokenErr
	}
	f.token = append([]byte(nil), token...)
	return nil
}

func (f *fakeStore) DeleteOAuthToken() error {
	f.deleteTokenCalls++
	if f.deleteTokenErr != nil {
		return f.deleteTokenErr
	}
	f.token = nil
	return nil
}

func (f *fakeStore) GetCalendarID() (string, error) {
	if f.getCalendarErr != nil {
		return "", f.getCalendarErr
	}
	return f.calendarID, nil
}

func (f *fakeStore) SetCalendarID(calendarID string) error {
	if f.setCalendarErr != nil {
		return f.setCalendarErr
	}
	f.calendarID = calendarID
	return nil
}

func (f *fakeStore) DeleteCalendarID() error {
	f.deleteCalCalls++
	if f.deleteCalErr != nil {
		return f.deleteCalErr
	}
	f.calendarID = ""
	return nil
}

func (f *fakeStore) GetOAuthState() (kvstore.OAuthState, error) {
	if f.getStateErr != nil {
		return kvstore.OAuthState{}, f.getStateErr
	}
	return f.state, nil
}

func (f *fakeStore) SetOAuthState(state kvstore.OAuthState) error {
	if f.setStateErr != nil {
		return f.setStateErr
	}
	f.state = state
	return nil
}

func (f *fakeStore) DeleteOAuthState() error {
	if f.deleteStateErr != nil {
		return f.deleteStateErr
	}
	f.state = kvstore.OAuthState{}
	return nil
}

func (f *fakeStore) CleanupLegacyRoomKeys() (int, int) {
	return 0, 0
}

func newTestService(t *testing.T, cfg Config, opts ...Option) (*Service, *testAPI, *fakeStore) {
	t.Helper()
	rawAPI := &plugintest.API{}
	t.Cleanup(func() { rawAPI.AssertExpectations(t) })
	api := &testAPI{API: rawAPI}
	store := newFakeStore()
	client := pluginapi.NewClient(api, &plugintest.Driver{})
	baseOpts := []Option{
		WithClock(func() time.Time { return testNow }),
		WithRetryDelays([]time.Duration{time.Microsecond}),
	}
	baseOpts = append(baseOpts, opts...)
	service := NewService(api, client, store, func() Config { return cfg }, baseOpts...)
	return service, api, store
}

type googleRequest struct {
	Method        string
	Path          string
	RawQuery      string
	Authorization string
	Body          []byte
}

type mockGoogle struct {
	server   *httptest.Server
	mu       sync.Mutex
	requests []googleRequest
}

func newMockGoogle(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, body []byte)) *mockGoogle {
	t.Helper()
	m := &mockGoogle{}
	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		m.mu.Lock()
		m.requests = append(m.requests, googleRequest{
			Method:        r.Method,
			Path:          r.URL.Path,
			RawQuery:      r.URL.RawQuery,
			Authorization: r.Header.Get("Authorization"),
			Body:          body,
		})
		m.mu.Unlock()
		handler(w, r, body)
	}))
	t.Cleanup(m.server.Close)
	return m
}

func (m *mockGoogle) options() []Option {
	return []Option{
		WithGoogleEndpoints(m.server.URL+"/auth", m.server.URL+"/token", m.server.URL+"/calendar/v3"),
		WithHTTPClient(m.server.Client()),
	}
}

func (m *mockGoogle) recorded() []googleRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]googleRequest(nil), m.requests...)
}

func writeHTTPJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func setStoredToken(t *testing.T, cfg Config, store *fakeStore, token *google.Token) {
	t.Helper()
	key, err := secrets.ParseKey(cfg.EncryptionKey)
	require.NoError(t, err)
	plaintext, err := google.EncodeToken(token)
	require.NoError(t, err)
	encrypted, err := secrets.Encrypt(key, plaintext)
	require.NoError(t, err)
	store.token = encrypted
}

func decryptStoredToken(t *testing.T, cfg Config, store *fakeStore) google.Token {
	t.Helper()
	key, err := secrets.ParseKey(cfg.EncryptionKey)
	require.NoError(t, err)
	plaintext, err := secrets.Decrypt(key, store.token)
	require.NoError(t, err)
	token, err := google.DecodeToken(plaintext)
	require.NoError(t, err)
	return *token
}

func allowPostInChannel(api *plugintest.API, channelType model.ChannelType, memberUsers ...*model.User) {
	api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true).Once()
	api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: channelType}, nil).Once()
	if len(memberUsers) == 0 {
		return
	}
	members := make(model.ChannelMembers, 0, len(memberUsers))
	userIDs := make([]string, 0, len(memberUsers))
	for _, user := range memberUsers {
		members = append(members, model.ChannelMember{ChannelId: testChannelID, UserId: user.Id})
		userIDs = append(userIDs, user.Id)
	}
	api.On("GetChannelMembers", testChannelID, 0, membersPageSize).Return(members, nil).Once()
	api.On("GetUsersByIds", userIDs).Return(memberUsers, nil).Once()
}

func TestValidateMeetURL(t *testing.T) {
	for name, tc := range map[string]struct {
		input   string
		want    string
		wantErr bool
	}{
		"accepts a standard meeting link":    {input: "https://meet.google.com/abc-defg-hij", want: "https://meet.google.com/abc-defg-hij"},
		"accepts digits in the meeting code": {input: "https://meet.google.com/abc-1234-xyz", want: "https://meet.google.com/abc-1234-xyz"},
		"normalizes an uppercase host":       {input: "https://MEET.GOOGLE.COM/abc-defg-hij", want: "https://meet.google.com/abc-defg-hij"},
		"rejects empty":                      {input: "", wantErr: true},
		"rejects http":                       {input: "http://meet.google.com/abc-defg-hij", wantErr: true},
		"rejects surrounding whitespace":     {input: " https://meet.google.com/abc-defg-hij ", wantErr: true},
		"rejects embedded whitespace":        {input: "https://meet.google.com/abc-defg hij", wantErr: true},
		"rejects a control character":        {input: "https://meet.google.com/abc-defg-hij\x00", wantErr: true},
		"rejects a U+FEFF format character":  {input: "https://meet.google.com/abc-defg-hij\uFEFF", wantErr: true},
		"rejects query parameters":           {input: "https://meet.google.com/abc-defg-hij?authuser=0", wantErr: true},
		"rejects fragments":                  {input: "https://meet.google.com/abc-defg-hij#fragment", wantErr: true},
		"rejects lookup links":               {input: "https://meet.google.com/lookup/abc123", wantErr: true},
		"rejects another host":               {input: "https://example.com/abc-defg-hij", wantErr: true},
		"rejects a lookalike host":           {input: "https://meet.google.com.evil.example/abc-defg-hij", wantErr: true},
		"rejects a subdomain":                {input: "https://evil.meet.google.com/abc-defg-hij", wantErr: true},
		"rejects credentials":                {input: credentialURL(), wantErr: true},
		"rejects a port":                     {input: "https://meet.google.com:8443/abc-defg-hij", wantErr: true},
		"rejects an encoded path":            {input: "https://meet.google.com/abc%2Ddefg-hij", wantErr: true},
		"rejects uppercase meeting codes":    {input: "https://meet.google.com/ABC-DEFG-HIJ", wantErr: true},
		"rejects malformed meeting codes":    {input: "https://meet.google.com/abc-def-hij", wantErr: true},
		"rejects a missing path":             {input: "https://meet.google.com", wantErr: true},
		"rejects a root-only path":           {input: "https://meet.google.com/", wantErr: true},
		"rejects extra path segments":        {input: "https://meet.google.com/abc-defg-hij/extra", wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ValidateMeetURL(tc.input)

			if tc.wantErr {
				assert.ErrorIs(t, err, ErrInvalidMeetURL)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func credentialURL() string {
	return (&url.URL{
		Scheme: "https",
		User:   url.UserPassword("user", "pass"),
		Host:   "meet.google.com",
		Path:   "/abc-defg-hij",
	}).String()
}

func TestFormatPost(t *testing.T) {
	post := formatPost("https://meet.google.com/abc-defg-hij")

	assert.Equal(t, "**Google Meet**\nhttps://meet.google.com/abc-defg-hij", post)
	assert.NotContains(t, post, "](")
	assert.NotContains(t, post, "\uFEFF")
}

func TestStartRejectsInvalidChannel(t *testing.T) {
	service, api, _ := newTestService(t, validConfig())

	_, err := service.Start(&plugin.Context{SessionId: "session-id"}, "/api/v1/start", testUserID, "not-a-channel-id")

	assert.ErrorIs(t, err, ErrInvalidChannel)
	require.NotNil(t, api.lastAudit())
	assert.Equal(t, auditEventStart, api.lastAudit().EventName)
	assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
}

func TestStartRejectsUsersWithoutPostPermission(t *testing.T) {
	service, api, _ := newTestService(t, validConfig())
	api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(false).Once()

	_, err := service.Start(nil, "/api/v1/start", testUserID, testChannelID)

	assert.ErrorIs(t, err, ErrForbidden)
	assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	assert.Empty(t, api.ephemeralPosts)
	api.AssertNotCalled(t, "CreatePost", mock.Anything)
}

func TestStartReturnsChannelNotFound(t *testing.T) {
	service, api, _ := newTestService(t, validConfig())
	api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true).Once()
	api.On("GetChannel", testChannelID).Return(nil, model.NewAppError("GetChannel", "app.channel.get.existing.app_error", nil, "", http.StatusNotFound)).Once()

	_, err := service.Start(nil, "/api/v1/start", testUserID, testChannelID)

	assert.ErrorIs(t, err, ErrChannelNotFound)
	assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
}

func TestStartChannelLookupError(t *testing.T) {
	service, api, _ := newTestService(t, validConfig())
	api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true).Once()
	api.On("GetChannel", testChannelID).Return(nil, model.NewAppError("GetChannel", "app.channel.get.existing.app_error", nil, "db down", http.StatusInternalServerError)).Once()

	_, err := service.Start(nil, "/api/v1/start", testUserID, testChannelID)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get channel")
	assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
}

func TestStartNotConfiguredSendsEphemeralAndDoesNotPost(t *testing.T) {
	for name, setup := range map[string]func(*fakeStore){
		"missing plugin settings": func(*fakeStore) {},
		"no stored token":         func(*fakeStore) {},
		"missing calendar ID": func(store *fakeStore) {
			setStoredToken(t, validConfig(), store, &google.Token{AccessToken: "access-token", RefreshToken: "refresh-token", Expiry: testNow.Add(time.Hour)})
		},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := validConfig()
			if name == "missing plugin settings" {
				cfg = Config{}
			}
			service, api, store := newTestService(t, cfg)
			setup(store)
			if name == "no stored token" || name == "missing calendar ID" {
				allowPostInChannel(api.API, model.ChannelTypeOpen)
			} else {
				api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true).Once()
				api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil).Once()
			}
			if name == "missing calendar ID" {
				store.calendarID = ""
			}

			link, err := service.Start(nil, "/api/v1/start", testUserID, testChannelID)

			assert.ErrorIs(t, err, ErrNotConfigured)
			assert.Empty(t, link)
			require.Len(t, api.ephemeralPosts, 1)
			assert.Equal(t, testUserID, api.ephemeralPosts[0].userID)
			assert.Equal(t, testChannelID, api.ephemeralPosts[0].post.ChannelId)
			assert.Equal(t, NotConfiguredMessage, api.ephemeralPosts[0].post.Message)
			assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
			api.AssertNotCalled(t, "CreatePost", mock.Anything)
		})
	}
}

func TestStartCreatesMeetingAndPostsLink(t *testing.T) {
	cfg := validConfig()
	alice := &model.User{Id: model.NewId(), Email: "Alice@Example.com"}
	bob := &model.User{Id: model.NewId(), Email: "bob@example.com"}
	googleMock := newMockGoogle(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "Bearer access-token", r.Header.Get("Authorization"))
		assert.Equal(t, "1", r.URL.Query().Get("conferenceDataVersion"))
		assert.Equal(t, "none", r.URL.Query().Get("sendUpdates"))
		var payload struct {
			Summary   string `json:"summary"`
			Attendees []struct {
				Email string `json:"email"`
			} `json:"attendees"`
			ConferenceData struct {
				CreateRequest struct {
					ConferenceSolutionKey struct {
						Type string `json:"type"`
					} `json:"conferenceSolutionKey"`
				} `json:"createRequest"`
			} `json:"conferenceData"`
		}
		if assert.NoError(t, json.Unmarshal(body, &payload)) && assert.Len(t, payload.Attendees, 2) {
			assert.Equal(t, "Mattermost Meet", payload.Summary)
			assert.Equal(t, "alice@example.com", payload.Attendees[0].Email)
			assert.Equal(t, "bob@example.com", payload.Attendees[1].Email)
			assert.Equal(t, "hangoutsMeet", payload.ConferenceData.CreateRequest.ConferenceSolutionKey.Type)
		}
		writeHTTPJSON(w, http.StatusOK, `{"id":"event-1","hangoutLink":"https://meet.google.com/abc-defg-hij","conferenceData":{"createRequest":{"status":{"statusCode":"success"}}}}`)
	})
	service, api, store := newTestService(t, cfg, googleMock.options()...)
	store.calendarID = "calendar-1"
	setStoredToken(t, cfg, store, &google.Token{AccessToken: "access-token", RefreshToken: "refresh-token", Expiry: testNow.Add(time.Hour)})
	allowPostInChannel(api.API, model.ChannelTypeOpen, alice, bob)
	var created *model.Post
	api.On("CreatePost", mock.MatchedBy(func(post *model.Post) bool {
		created = post
		return true
	})).Return(&model.Post{Id: model.NewId()}, nil).Once()

	link, err := service.Start(&plugin.Context{SessionId: "session-id"}, "/api/v1/start", testUserID, testChannelID)

	require.NoError(t, err)
	assert.Equal(t, "https://meet.google.com/abc-defg-hij", link)
	require.NotNil(t, created)
	assert.Equal(t, testChannelID, created.ChannelId)
	assert.Equal(t, testUserID, created.UserId)
	assert.Equal(t, "**Google Meet**\nhttps://meet.google.com/abc-defg-hij", created.Message)
	assert.Empty(t, api.ephemeralPosts)
	require.NotNil(t, api.lastAudit())
	assert.Equal(t, auditEventStart, api.lastAudit().EventName)
	assert.Equal(t, model.AuditStatusSuccess, api.lastAudit().Status)
	assert.Equal(t, testChannelID, api.lastAudit().EventData.Parameters[auditKeyChannelID])

	requests := googleMock.recorded()
	require.Len(t, requests, 1)
	assert.Equal(t, "/calendar/v3/calendars/calendar-1/events", requests[0].Path)
	assert.NotEqual(t, http.MethodDelete, requests[0].Method)
}

func TestStartWorksInChannelDMsAndGroupMessages(t *testing.T) {
	for name, channelType := range map[string]model.ChannelType{
		"public channel":  model.ChannelTypeOpen,
		"private channel": model.ChannelTypePrivate,
		"direct message":  model.ChannelTypeDirect,
		"group message":   model.ChannelTypeGroup,
	} {
		t.Run(name, func(t *testing.T) {
			cfg := validConfig()
			googleMock := newMockGoogle(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
				writeHTTPJSON(w, http.StatusOK, `{"id":"event-1","hangoutLink":"https://meet.google.com/abc-defg-hij"}`)
			})
			service, api, store := newTestService(t, cfg, googleMock.options()...)
			store.calendarID = "calendar-1"
			setStoredToken(t, cfg, store, &google.Token{AccessToken: "access-token", RefreshToken: "refresh-token", Expiry: testNow.Add(time.Hour)})
			other := &model.User{Id: model.NewId(), Email: "member@example.com"}
			allowPostInChannel(api.API, channelType, other)
			api.On("CreatePost", mock.Anything).Return(&model.Post{Id: model.NewId()}, nil).Once()

			link, err := service.Start(nil, "/api/v1/start", testUserID, testChannelID)

			require.NoError(t, err)
			assert.Equal(t, "https://meet.google.com/abc-defg-hij", link)
			assert.Equal(t, model.AuditStatusSuccess, api.lastAudit().Status)
		})
	}
}

func TestStartFiltersAndDeduplicatesAttendeeEmails(t *testing.T) {
	cfg := validConfig()
	aliceA := &model.User{Id: model.NewId(), Email: "alice@example.com"}
	aliceB := &model.User{Id: model.NewId(), Email: " ALICE@Example.com "}
	emptyEmail := &model.User{Id: model.NewId(), Email: ""}
	invalidEmail := &model.User{Id: model.NewId(), Email: "not-an-email"}
	googleMock := newMockGoogle(t, func(w http.ResponseWriter, _ *http.Request, body []byte) {
		var payload struct {
			Attendees []struct {
				Email string `json:"email"`
			} `json:"attendees"`
		}
		if assert.NoError(t, json.Unmarshal(body, &payload)) && assert.Len(t, payload.Attendees, 1) {
			assert.Equal(t, "alice@example.com", payload.Attendees[0].Email)
		}
		writeHTTPJSON(w, http.StatusOK, `{"id":"event-1","hangoutLink":"https://meet.google.com/abc-defg-hij"}`)
	})
	service, api, store := newTestService(t, cfg, googleMock.options()...)
	store.calendarID = "calendar-1"
	setStoredToken(t, cfg, store, &google.Token{AccessToken: "access-token", RefreshToken: "refresh-token", Expiry: testNow.Add(time.Hour)})
	api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true).Once()
	api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil).Once()
	members := model.ChannelMembers{
		{ChannelId: testChannelID, UserId: aliceA.Id},
		{ChannelId: testChannelID, UserId: aliceB.Id},
		{ChannelId: testChannelID, UserId: emptyEmail.Id},
		{ChannelId: testChannelID, UserId: invalidEmail.Id},
		{ChannelId: testChannelID, UserId: "not-a-user-id"},
	}
	api.On("GetChannelMembers", testChannelID, 0, membersPageSize).Return(members, nil).Once()
	api.On("GetUsersByIds", []string{aliceA.Id, aliceB.Id, emptyEmail.Id, invalidEmail.Id}).Return([]*model.User{aliceA, aliceB, emptyEmail, invalidEmail, nil}, nil).Once()
	api.On("CreatePost", mock.Anything).Return(&model.Post{Id: model.NewId()}, nil).Once()

	_, err := service.Start(nil, "/api/v1/start", testUserID, testChannelID)

	require.NoError(t, err)
}

func TestStartPaginatesMembers(t *testing.T) {
	cfg := validConfig()
	googleMock := newMockGoogle(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		writeHTTPJSON(w, http.StatusOK, `{"id":"event-1","hangoutLink":"https://meet.google.com/abc-defg-hij"}`)
	})
	service, api, store := newTestService(t, cfg, googleMock.options()...)
	store.calendarID = "calendar-1"
	setStoredToken(t, cfg, store, &google.Token{AccessToken: "access-token", RefreshToken: "refresh-token", Expiry: testNow.Add(time.Hour)})
	api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true).Once()
	api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil).Once()

	firstPage := make(model.ChannelMembers, 0, membersPageSize)
	firstIDs := make([]string, 0, membersPageSize)
	for range membersPageSize {
		id := model.NewId()
		firstIDs = append(firstIDs, id)
		firstPage = append(firstPage, model.ChannelMember{ChannelId: testChannelID, UserId: id})
	}
	lastID := model.NewId()
	api.On("GetChannelMembers", testChannelID, 0, membersPageSize).Return(firstPage, nil).Once()
	api.On("GetChannelMembers", testChannelID, 1, membersPageSize).Return(model.ChannelMembers{{ChannelId: testChannelID, UserId: lastID}}, nil).Once()
	api.On("GetUsersByIds", firstIDs[:userBatchSize]).Return([]*model.User{{Id: firstIDs[0], Email: "first@example.com"}}, nil).Once()
	api.On("GetUsersByIds", firstIDs[userBatchSize:]).Return([]*model.User{{Id: firstIDs[userBatchSize], Email: "second@example.com"}}, nil).Once()
	api.On("GetUsersByIds", []string{lastID}).Return([]*model.User{{Id: lastID, Email: "last@example.com"}}, nil).Once()
	api.On("CreatePost", mock.Anything).Return(&model.Post{Id: model.NewId()}, nil).Once()

	_, err := service.Start(nil, "/api/v1/start", testUserID, testChannelID)

	require.NoError(t, err)
}

func TestStartRefreshesExpiredToken(t *testing.T) {
	cfg := validConfig()
	googleMock := newMockGoogle(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		switch r.URL.Path {
		case "/token":
			writeHTTPJSON(w, http.StatusOK, `{"access_token":"refreshed-access-token","token_type":"Bearer","expires_in":3600}`)
		case "/calendar/v3/calendars/calendar-1/events":
			assert.Equal(t, "Bearer refreshed-access-token", r.Header.Get("Authorization"))
			writeHTTPJSON(w, http.StatusOK, `{"id":"event-1","hangoutLink":"https://meet.google.com/abc-defg-hij"}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusInternalServerError)
		}
	})
	service, api, store := newTestService(t, cfg, googleMock.options()...)
	store.calendarID = "calendar-1"
	setStoredToken(t, cfg, store, &google.Token{
		AccessToken:  "old-access-token",
		RefreshToken: "stored-refresh-token",
		Expiry:       testNow.Add(2 * time.Minute),
	})
	other := &model.User{Id: model.NewId(), Email: "member@example.com"}
	allowPostInChannel(api.API, model.ChannelTypeOpen, other)
	api.On("CreatePost", mock.Anything).Return(&model.Post{Id: model.NewId()}, nil).Once()

	link, err := service.Start(nil, "/api/v1/start", testUserID, testChannelID)

	require.NoError(t, err)
	assert.Equal(t, "https://meet.google.com/abc-defg-hij", link)
	stored := decryptStoredToken(t, cfg, store)
	assert.Equal(t, "refreshed-access-token", stored.AccessToken)
	assert.Equal(t, "stored-refresh-token", stored.RefreshToken)
	assert.Equal(t, testNow.Add(time.Hour), stored.Expiry)

	requests := googleMock.recorded()
	require.Len(t, requests, 2)
	assert.Equal(t, "/token", requests[0].Path)
	form, err := url.ParseQuery(string(requests[0].Body))
	require.NoError(t, err)
	assert.Equal(t, "refresh_token", form.Get("grant_type"))
	assert.Equal(t, "stored-refresh-token", form.Get("refresh_token"))
	assert.Equal(t, testClientID, form.Get("client_id"))
	assert.Equal(t, testClientSecret, form.Get("client_secret"))
}

func TestStartInvalidGrantClearsTokenAndSendsEphemeral(t *testing.T) {
	cfg := validConfig()
	googleMock := newMockGoogle(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		writeHTTPJSON(w, http.StatusBadRequest, `{"error":"invalid_grant","error_description":"Token has been expired or revoked."}`)
	})
	service, api, store := newTestService(t, cfg, googleMock.options()...)
	store.calendarID = "calendar-1"
	setStoredToken(t, cfg, store, &google.Token{
		AccessToken:  "old-access-token",
		RefreshToken: "revoked-refresh-token",
		Expiry:       testNow.Add(-time.Hour),
	})
	allowPostInChannel(api.API, model.ChannelTypeOpen)

	link, err := service.Start(nil, "/api/v1/start", testUserID, testChannelID)

	assert.ErrorIs(t, err, ErrNotConfigured)
	assert.Empty(t, link)
	assert.Nil(t, store.token)
	assert.Empty(t, store.calendarID)
	require.Len(t, api.ephemeralPosts, 1)
	assert.Equal(t, NotConfiguredMessage, api.ephemeralPosts[0].post.Message)
	assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	api.AssertNotCalled(t, "CreatePost", mock.Anything)
	for _, logLine := range api.errorLogs {
		assert.NotContains(t, logLine, "revoked-refresh-token")
		assert.NotContains(t, logLine, "old-access-token")
		assert.NotContains(t, logLine, testClientSecret)
		assert.NotContains(t, logLine, testEncKey)
	}
}

func TestStartRefreshServerErrorDoesNotLeakOrClearToken(t *testing.T) {
	cfg := validConfig()
	googleMock := newMockGoogle(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		writeHTTPJSON(w, http.StatusBadGateway, "upstream secret "+testClientSecret)
	})
	service, api, store := newTestService(t, cfg, googleMock.options()...)
	store.calendarID = "calendar-1"
	setStoredToken(t, cfg, store, &google.Token{
		AccessToken:  "old-access-token",
		RefreshToken: "stored-refresh-token",
		Expiry:       testNow.Add(-time.Hour),
	})
	allowPostInChannel(api.API, model.ChannelTypeOpen)

	_, err := service.Start(nil, "/api/v1/start", testUserID, testChannelID)

	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrNotConfigured)
	assert.Contains(t, err.Error(), "failed to refresh Google access token")
	assert.NotContains(t, err.Error(), "upstream secret")
	assert.NotContains(t, err.Error(), testClientSecret)
	assert.NotEmpty(t, store.token)
	assert.Empty(t, api.ephemeralPosts)
	api.AssertNotCalled(t, "CreatePost", mock.Anything)
}

func TestStartRefreshesUnauthorizedCalendarRequest(t *testing.T) {
	cfg := validConfig()
	var eventAttempts int
	googleMock := newMockGoogle(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		switch r.URL.Path {
		case "/token":
			writeHTTPJSON(w, http.StatusOK, `{"access_token":"fresh-access-token","expires_in":3600}`)
		case "/calendar/v3/calendars/calendar-1/events":
			eventAttempts++
			if r.Header.Get("Authorization") == "Bearer old-access-token" {
				writeHTTPJSON(w, http.StatusUnauthorized, `{"error":{"message":"invalid credentials"}}`)
				return
			}
			assert.Equal(t, "Bearer fresh-access-token", r.Header.Get("Authorization"))
			writeHTTPJSON(w, http.StatusOK, `{"id":"event-1","hangoutLink":"https://meet.google.com/abc-defg-hij"}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusInternalServerError)
		}
	})
	service, api, store := newTestService(t, cfg, googleMock.options()...)
	store.calendarID = "calendar-1"
	setStoredToken(t, cfg, store, &google.Token{
		AccessToken:  "old-access-token",
		RefreshToken: "stored-refresh-token",
		Expiry:       testNow.Add(time.Hour),
	})
	other := &model.User{Id: model.NewId(), Email: "member@example.com"}
	allowPostInChannel(api.API, model.ChannelTypeOpen, other)
	api.On("CreatePost", mock.Anything).Return(&model.Post{Id: model.NewId()}, nil).Once()

	link, err := service.Start(nil, "/api/v1/start", testUserID, testChannelID)

	require.NoError(t, err)
	assert.Equal(t, "https://meet.google.com/abc-defg-hij", link)
	assert.Equal(t, 2, eventAttempts)
	require.Len(t, googleMock.recorded(), 3)
}

func TestStartRejectsInvalidReturnedMeetingURL(t *testing.T) {
	cfg := validConfig()
	googleMock := newMockGoogle(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		writeHTTPJSON(w, http.StatusOK, `{"id":"event-1","hangoutLink":"https://meet.google.com/lookup/abc123"}`)
	})
	service, api, store := newTestService(t, cfg, googleMock.options()...)
	store.calendarID = "calendar-1"
	setStoredToken(t, cfg, store, &google.Token{AccessToken: "access-token", RefreshToken: "refresh-token", Expiry: testNow.Add(time.Hour)})
	other := &model.User{Id: model.NewId(), Email: "member@example.com"}
	allowPostInChannel(api.API, model.ChannelTypeOpen, other)

	_, err := service.Start(nil, "/api/v1/start", testUserID, testChannelID)

	assert.ErrorIs(t, err, ErrInvalidMeetingURL)
	assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	api.AssertNotCalled(t, "CreatePost", mock.Anything)
}

func TestStartReturnsPostCreationErrors(t *testing.T) {
	cfg := validConfig()
	googleMock := newMockGoogle(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		writeHTTPJSON(w, http.StatusOK, `{"id":"event-1","hangoutLink":"https://meet.google.com/abc-defg-hij"}`)
	})
	service, api, store := newTestService(t, cfg, googleMock.options()...)
	store.calendarID = "calendar-1"
	setStoredToken(t, cfg, store, &google.Token{AccessToken: "access-token", RefreshToken: "refresh-token", Expiry: testNow.Add(time.Hour)})
	other := &model.User{Id: model.NewId(), Email: "member@example.com"}
	allowPostInChannel(api.API, model.ChannelTypeOpen, other)
	api.On("CreatePost", mock.Anything).Return(nil, model.NewAppError("CreatePost", "post.create.app_error", nil, "db down", http.StatusInternalServerError)).Once()

	_, err := service.Start(nil, "/api/v1/start", testUserID, testChannelID)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create post")
	assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
}

func TestStartLoadsTokenErrors(t *testing.T) {
	t.Run("token store error is generic", func(t *testing.T) {
		service, api, store := newTestService(t, validConfig())
		store.getTokenErr = errors.New("kv unavailable")
		allowPostInChannel(api.API, model.ChannelTypeOpen)

		_, err := service.Start(nil, "/api/v1/start", testUserID, testChannelID)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to load Google OAuth token")
		assert.Empty(t, api.ephemeralPosts)
	})

	t.Run("calendar ID store error is generic", func(t *testing.T) {
		cfg := validConfig()
		service, api, store := newTestService(t, cfg)
		store.getCalendarErr = errors.New("kv unavailable")
		setStoredToken(t, cfg, store, &google.Token{AccessToken: "access-token", RefreshToken: "refresh-token", Expiry: testNow.Add(time.Hour)})
		allowPostInChannel(api.API, model.ChannelTypeOpen)

		_, err := service.Start(nil, "/api/v1/start", testUserID, testChannelID)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to load Google Calendar ID")
	})

	t.Run("corrupt stored token is cleared and treated as not configured", func(t *testing.T) {
		cfg := validConfig()
		service, api, store := newTestService(t, cfg)
		store.token = []byte("not valid ciphertext")
		store.calendarID = "calendar-1"
		allowPostInChannel(api.API, model.ChannelTypeOpen)

		_, err := service.Start(nil, "/api/v1/start", testUserID, testChannelID)

		assert.ErrorIs(t, err, ErrNotConfigured)
		assert.Nil(t, store.token)
		assert.Empty(t, store.calendarID)
		require.Len(t, api.ephemeralPosts, 1)
		require.NotEmpty(t, api.errorLogs)
		assert.Contains(t, api.errorLogs[0], "cannot be decrypted")
		for _, logLine := range api.errorLogs {
			assert.NotContains(t, logLine, "not valid ciphertext")
			assert.NotContains(t, logLine, testEncKey)
		}
	})

	t.Run("stored token without refresh token is cleared", func(t *testing.T) {
		cfg := validConfig()
		service, api, store := newTestService(t, cfg)
		setStoredToken(t, cfg, store, &google.Token{AccessToken: "access-token", Expiry: testNow.Add(-time.Hour)})
		store.calendarID = "calendar-1"
		allowPostInChannel(api.API, model.ChannelTypeOpen)

		_, err := service.Start(nil, "/api/v1/start", testUserID, testChannelID)

		assert.ErrorIs(t, err, ErrNotConfigured)
		assert.Nil(t, store.token)
		assert.Empty(t, store.calendarID)
		require.Len(t, api.ephemeralPosts, 1)
		require.NotEmpty(t, api.errorLogs)
		assert.Contains(t, api.errorLogs[0], "no refresh token")
	})
}

func TestStartMemberCollectionErrors(t *testing.T) {
	t.Run("profile lookup error", func(t *testing.T) {
		cfg := validConfig()
		service, api, store := newTestService(t, cfg)
		store.calendarID = "calendar-1"
		setStoredToken(t, cfg, store, &google.Token{AccessToken: "access-token", RefreshToken: "refresh-token", Expiry: testNow.Add(time.Hour)})
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true).Once()
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil).Once()
		userID := model.NewId()
		api.On("GetChannelMembers", testChannelID, 0, membersPageSize).Return(model.ChannelMembers{{ChannelId: testChannelID, UserId: userID}}, nil).Once()
		api.On("GetUsersByIds", []string{userID}).Return(nil, model.NewAppError("GetUsersByIds", "app.user.get_by_ids.app_error", nil, "db down", http.StatusInternalServerError)).Once()

		_, err := service.Start(nil, "/api/v1/start", testUserID, testChannelID)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to get channel member profiles")
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	})

	t.Run("member list error", func(t *testing.T) {
		cfg := validConfig()
		service, api, store := newTestService(t, cfg)
		store.calendarID = "calendar-1"
		setStoredToken(t, cfg, store, &google.Token{AccessToken: "access-token", RefreshToken: "refresh-token", Expiry: testNow.Add(time.Hour)})
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true).Once()
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil).Once()
		api.On("GetChannelMembers", testChannelID, 0, membersPageSize).Return(model.ChannelMembers(nil), model.NewAppError("GetChannelMembers", "app.channel.get_members.app_error", nil, "db down", http.StatusInternalServerError)).Once()

		_, err := service.Start(nil, "/api/v1/start", testUserID, testChannelID)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to list channel members")
	})
}

func TestGetAccessTokenDoesNotRefreshFreshToken(t *testing.T) {
	cfg := validConfig()
	service, _, store := newTestService(t, cfg)
	setStoredToken(t, cfg, store, &google.Token{
		AccessToken:  "fresh-access-token",
		RefreshToken: "stored-refresh-token",
		Expiry:       testNow.Add(5*time.Minute + time.Second),
	})

	token, err := service.getAccessToken(context.Background(), false)

	require.NoError(t, err)
	assert.Equal(t, "fresh-access-token", token)
}
