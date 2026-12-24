package main

import (
	"errors"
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
)

type quietTestAPI struct {
	*plugintest.API
	errorLogs []string
}

func newQuietTestAPI(rawAPI *plugintest.API) *quietTestAPI {
	return &quietTestAPI{API: rawAPI}
}

func (a *quietTestAPI) LogDebug(string, ...any) {}
func (a *quietTestAPI) LogInfo(string, ...any)  {}
func (a *quietTestAPI) LogWarn(string, ...any)  {}
func (a *quietTestAPI) LogError(msg string, _ ...any) {
	a.errorLogs = append(a.errorLogs, msg)
}

func TestOnConfigurationChange(t *testing.T) {
	t.Run("accepts valid Google OAuth settings", func(t *testing.T) {
		rawAPI := &plugintest.API{}
		t.Cleanup(func() { rawAPI.AssertExpectations(t) })
		rawAPI.On("LoadPluginConfiguration", mock.Anything).Run(func(args mock.Arguments) {
			dest := args.Get(0).(*configuration)
			dest.GoogleClientID = " 123456.apps.googleusercontent.com "
			dest.GoogleClientSecret = "test-client-value"
			dest.EncryptionKey = validKey()
		}).Return(nil).Once()
		api := newQuietTestAPI(rawAPI)
		p := &Plugin{}
		p.API = api

		err := p.OnConfigurationChange()

		require.NoError(t, err)
		assert.Equal(t, "123456.apps.googleusercontent.com", p.getConfiguration().GoogleClientID)
		assert.Equal(t, "test-client-value", p.getConfiguration().GoogleClientSecret)
		assert.Equal(t, validKey(), p.getConfiguration().EncryptionKey)
		assert.Empty(t, api.errorLogs)
	})

	t.Run("accepts an empty unconfigured plugin", func(t *testing.T) {
		rawAPI := &plugintest.API{}
		t.Cleanup(func() { rawAPI.AssertExpectations(t) })
		rawAPI.On("LoadPluginConfiguration", mock.Anything).Return(nil).Once()
		api := newQuietTestAPI(rawAPI)
		p := &Plugin{}
		p.API = api

		err := p.OnConfigurationChange()

		require.NoError(t, err)
		assert.Equal(t, &configuration{}, p.getConfiguration())
		assert.Empty(t, api.errorLogs)
	})

	for name, tc := range map[string]struct {
		loaded configuration
	}{
		"missing client secret": {loaded: configuration{GoogleClientID: "client-id", EncryptionKey: validKey()}},
		"invalid encryption key": {loaded: configuration{
			GoogleClientID:     "client-id",
			GoogleClientSecret: "client-secret",
			EncryptionKey:      "not-a-key",
		}},
		"whitespace inside client ID": {loaded: configuration{
			GoogleClientID:     "client id",
			GoogleClientSecret: "client-secret",
			EncryptionKey:      validKey(),
		}},
	} {
		t.Run("rejects "+name, func(t *testing.T) {
			rawAPI := &plugintest.API{}
			t.Cleanup(func() { rawAPI.AssertExpectations(t) })
			rawAPI.On("LoadPluginConfiguration", mock.Anything).Run(func(args mock.Arguments) {
				dest := args.Get(0).(*configuration)
				*dest = tc.loaded
			}).Return(nil).Once()
			api := newQuietTestAPI(rawAPI)
			p := &Plugin{}
			p.API = api

			err := p.OnConfigurationChange()

			require.Error(t, err)
			assert.Empty(t, p.getConfiguration().GoogleClientID)
			require.NotEmpty(t, api.errorLogs)
			assert.Contains(t, api.errorLogs[0], "Invalid Google Meet plugin configuration")
		})
	}

	t.Run("wraps configuration load errors and logs them", func(t *testing.T) {
		rawAPI := &plugintest.API{}
		t.Cleanup(func() { rawAPI.AssertExpectations(t) })
		rawAPI.On("LoadPluginConfiguration", mock.Anything).Return(errors.New("config unavailable")).Once()
		api := newQuietTestAPI(rawAPI)
		p := &Plugin{}
		p.API = api

		err := p.OnConfigurationChange()

		assert.ErrorContains(t, err, "failed to load plugin configuration")
		require.NotEmpty(t, api.errorLogs)
		assert.Contains(t, api.errorLogs[0], "Failed to load Google Meet plugin configuration")
	})

	t.Run("keeps the last valid configuration in memory after a failed change", func(t *testing.T) {
		rawAPI := &plugintest.API{}
		t.Cleanup(func() { rawAPI.AssertExpectations(t) })
		api := newQuietTestAPI(rawAPI)
		p := &Plugin{}
		p.API = api
		p.setConfiguration(validConfiguration())
		rawAPI.On("LoadPluginConfiguration", mock.Anything).Run(func(args mock.Arguments) {
			dest := args.Get(0).(*configuration)
			dest.GoogleClientID = "new-client-id"
			dest.GoogleClientSecret = ""
		}).Return(nil).Once()

		err := p.OnConfigurationChange()

		require.Error(t, err)
		assert.Equal(t, "123456.apps.googleusercontent.com", p.getConfiguration().GoogleClientID)
		assert.Equal(t, "test-client-value", p.getConfiguration().GoogleClientSecret)
		require.NotEmpty(t, api.errorLogs)
	})
}

func TestConfigurationCopy(t *testing.T) {
	original := &configuration{
		GoogleClientID:     "client-id",
		GoogleClientSecret: "client-secret",
		EncryptionKey:      validKey(),
	}
	clone := original.Clone()
	clone.GoogleClientID = "other-client-id"

	assert.Equal(t, "client-id", original.GoogleClientID)
	assert.Equal(t, "other-client-id", clone.GoogleClientID)

	p := &Plugin{}
	assert.Equal(t, "", p.getConfiguration().GoogleClientID)
}

func TestPluginHooks(t *testing.T) {
	rawAPI := &plugintest.API{}
	t.Cleanup(func() { rawAPI.AssertExpectations(t) })
	var registered *model.Command
	rawAPI.On("RegisterCommand", mock.MatchedBy(func(command *model.Command) bool {
		registered = command
		return true
	})).Return(nil).Once()
	rawAPI.On("HasPermissionTo", "regular-user", model.PermissionManageSystem).Return(false).Once()
	rawAPI.On("KVGet", "oauth_state").Return(nil, nil).Once()
	rawAPI.On("LogAuditRec", mock.Anything).Once()
	p := &Plugin{}
	p.API = newQuietTestAPI(rawAPI)
	p.Driver = &plugintest.Driver{}

	require.NoError(t, p.OnActivate())
	require.NotNil(t, p.httpHandler)
	require.NotNil(t, p.commandClient)
	require.NotNil(t, registered)
	assert.Equal(t, "meet", registered.Trigger)
	assert.False(t, registered.AutoComplete)
	assert.NotContains(t, registered.AutoCompleteHint, "room")
	assert.NotContains(t, registered.AutoCompleteDesc, "room")

	resp, appErr := p.ExecuteCommand(nil, &model.CommandArgs{
		Command:   "/meet help",
		ChannelId: model.NewId(),
		UserId:    "regular-user",
	})
	require.Nil(t, appErr)
	require.NotNil(t, resp)
	assert.Equal(t, model.CommandResponseTypeEphemeral, resp.ResponseType)
	assert.Contains(t, resp.Text, "Click the Google Meet button")
	assert.NotContains(t, resp.Text, "/meet connect")

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/start", strings.NewReader(`{"channel_id":"`+model.NewId()+`"}`))
	p.ServeHTTP(nil, w, r)
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	callbackRecorder := httptest.NewRecorder()
	callbackRequest := httptest.NewRequest(http.MethodGet, "/api/v1/oauth/callback?state=bad&code=bad", nil)
	p.ServeHTTP(nil, callbackRecorder, callbackRequest)
	assert.Equal(t, http.StatusBadRequest, callbackRecorder.Code)
	assert.Contains(t, callbackRecorder.Body.String(), "Couldn’t connect the Google account")
}

func TestSiteURLAndMeetingConfig(t *testing.T) {
	siteURL := " https://chat.example.com/mattermost/ "
	rawAPI := &plugintest.API{}
	t.Cleanup(func() { rawAPI.AssertExpectations(t) })
	rawAPI.On("GetConfig").Return(&model.Config{
		ServiceSettings: model.ServiceSettings{SiteURL: &siteURL},
	}).Twice()
	p := &Plugin{}
	p.API = rawAPI
	p.Driver = &plugintest.Driver{}
	p.client = pluginapi.NewClient(p.API, p.Driver)
	p.setConfiguration(validConfiguration())

	assert.Equal(t, "https://chat.example.com/mattermost/", p.siteURL())
	cfg := p.meetingConfig()
	assert.Equal(t, "123456.apps.googleusercontent.com", cfg.ClientID)
	assert.Equal(t, "test-client-value", cfg.ClientSecret)
	assert.Equal(t, validKey(), cfg.EncryptionKey)
	assert.Equal(t, "https://chat.example.com/mattermost/", cfg.SiteURL)

	p.client = nil
	assert.Empty(t, p.siteURL())
}
