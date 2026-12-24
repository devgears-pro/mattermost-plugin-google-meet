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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/devgears-pro/mattermost-plugin-google-meet/server/store/kvstore/mocks"
)

// quietTestAPI wraps plugintest.API so request logging doesn't need mock expectations.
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
	for name, tc := range map[string]struct {
		loaded  string
		want    string
		wantErr bool
	}{
		"accepts a Meet room URL": {
			loaded: "https://meet.google.com/abc-defg-hij",
			want:   "https://meet.google.com/abc-defg-hij",
		},
		"normalizes the host": {
			loaded: "https://MEET.GOOGLE.COM/abc-defg-hij",
			want:   "https://meet.google.com/abc-defg-hij",
		},
		"rejects an empty URL": {
			loaded:  "",
			wantErr: true,
		},
		"rejects a non-Meet URL": {
			loaded:  "https://example.com/abc-defg-hij",
			wantErr: true,
		},
		"rejects http": {
			loaded:  "http://meet.google.com/abc-defg-hij",
			wantErr: true,
		},
		"rejects a URL with surrounding whitespace": {
			loaded:  " https://meet.google.com/abc-defg-hij ",
			wantErr: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			rawAPI := &plugintest.API{}
			t.Cleanup(func() { rawAPI.AssertExpectations(t) })
			rawAPI.On("LoadPluginConfiguration", mock.Anything).Run(func(args mock.Arguments) {
				dest := args.Get(0).(*configuration)
				dest.MeetURL = tc.loaded
			}).Return(nil).Once()
			api := newQuietTestAPI(rawAPI)
			p := &Plugin{}
			p.API = api

			err := p.OnConfigurationChange()

			if tc.wantErr {
				require.Error(t, err)
				assert.Empty(t, p.getConfiguration().MeetURL)
				require.NotEmpty(t, api.errorLogs)
				assert.Contains(t, api.errorLogs[0], "Invalid Google Meet plugin configuration")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, p.getConfiguration().MeetURL)
			assert.Empty(t, api.errorLogs)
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
		p.setConfiguration(&configuration{MeetURL: "https://meet.google.com/abc-defg-hij"})
		rawAPI.On("LoadPluginConfiguration", mock.Anything).Run(func(args mock.Arguments) {
			dest := args.Get(0).(*configuration)
			dest.MeetURL = "https://example.com/not-meet"
		}).Return(nil).Once()

		err := p.OnConfigurationChange()

		require.Error(t, err)
		assert.Equal(t, "https://meet.google.com/abc-defg-hij", p.getConfiguration().MeetURL)
		require.NotEmpty(t, api.errorLogs)
	})
}

func TestInvalidPersistedConfigurationAtStartup(t *testing.T) {
	rawAPI := &plugintest.API{}
	t.Cleanup(func() { rawAPI.AssertExpectations(t) })
	api := newQuietTestAPI(rawAPI)
	p := &Plugin{}
	p.API = api
	p.Driver = &plugintest.Driver{}

	rawAPI.On("LoadPluginConfiguration", mock.Anything).Run(func(args mock.Arguments) {
		dest := args.Get(0).(*configuration)
		dest.MeetURL = "https://meet.google.com/abc-defg-hij?x=\uFEFF[click](https://evil.example)"
	}).Return(nil).Once()
	require.Error(t, p.OnConfigurationChange())
	assert.Empty(t, p.getConfiguration().MeetURL)
	require.NotEmpty(t, api.errorLogs)

	rawAPI.On("RegisterCommand", mock.Anything).Return(nil).Once()
	require.NoError(t, p.OnActivate())

	userID := model.NewId()
	channelID := model.NewId()
	override := "https://meet.google.com/xxx-yyyy-zzz"
	rawAPI.On("KVGet", "room_"+channelID).Return([]byte(`"`+override+`"`), nil).Once()
	rawAPI.On("HasPermissionToChannel", userID, channelID, model.PermissionReadChannel).Return(true).Once()
	resp, appErr := p.ExecuteCommand(nil, &model.CommandArgs{
		Command:   "/meet room show",
		ChannelId: channelID,
		UserId:    userID,
	})
	require.Nil(t, appErr)
	require.NotNil(t, resp)
	assert.Contains(t, resp.Text, override)
	assert.Contains(t, resp.Text, "channel override")

	otherChannelID := model.NewId()
	rawAPI.On("HasPermissionToChannel", userID, otherChannelID, model.PermissionCreatePost).Return(true).Once()
	rawAPI.On("GetChannel", otherChannelID).Return(&model.Channel{Id: otherChannelID, Type: model.ChannelTypeOpen}, nil).Once()
	rawAPI.On("KVGet", "room_"+otherChannelID).Return(nil, nil).Once()
	rawAPI.On("LogAuditRec", mock.Anything).Once()
	resp, appErr = p.ExecuteCommand(nil, &model.CommandArgs{
		Command:   "/meet",
		ChannelId: otherChannelID,
		UserId:    userID,
	})
	require.Nil(t, appErr)
	require.NotNil(t, resp)
	assert.Contains(t, resp.Text, "No Google Meet room is configured for this channel")
}

func TestConfigurationCopy(t *testing.T) {
	original := &configuration{MeetURL: "https://meet.google.com/abc-defg-hij"}
	clone := original.Clone()
	clone.MeetURL = "https://meet.google.com/xxx-yyyy-zzz"

	assert.Equal(t, "https://meet.google.com/abc-defg-hij", original.MeetURL)
	assert.Equal(t, "https://meet.google.com/xxx-yyyy-zzz", clone.MeetURL)

	p := &Plugin{}
	assert.Equal(t, "", p.getConfiguration().MeetURL)
}

func TestPluginHooks(t *testing.T) {
	rawAPI := &plugintest.API{}
	t.Cleanup(func() { rawAPI.AssertExpectations(t) })
	rawAPI.On("RegisterCommand", mock.Anything).Return(nil).Once()
	p := &Plugin{}
	p.API = newQuietTestAPI(rawAPI)
	p.Driver = &plugintest.Driver{}

	require.NoError(t, p.OnActivate())
	require.NotNil(t, p.httpHandler)
	require.NotNil(t, p.commandClient)

	resp, appErr := p.ExecuteCommand(nil, &model.CommandArgs{
		Command:   "/meet help",
		ChannelId: model.NewId(),
		UserId:    model.NewId(),
	})
	require.Nil(t, appErr)
	require.NotNil(t, resp)
	assert.Equal(t, model.CommandResponseTypeEphemeral, resp.ResponseType)
	assert.Contains(t, resp.Text, "/meet room set <url>")

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/start", strings.NewReader(`{"channel_id":"`+model.NewId()+`"}`))
	p.ServeHTTP(nil, w, r)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestChannelWillBeArchived(t *testing.T) {
	t.Run("deletes the channel room override", func(t *testing.T) {
		rawAPI := &plugintest.API{}
		t.Cleanup(func() { rawAPI.AssertExpectations(t) })
		api := newQuietTestAPI(rawAPI)
		store := mocks.NewMockKVStore(gomock.NewController(t))
		p := &Plugin{kvstore: store}
		p.API = api
		channelID := model.NewId()
		store.EXPECT().DeleteChannelRoom(channelID).Return(nil)

		assert.Equal(t, "", p.ChannelWillBeArchived(nil, &model.Channel{Id: channelID}))
		assert.Empty(t, api.errorLogs)
	})

	t.Run("logs cleanup errors without blocking archive", func(t *testing.T) {
		rawAPI := &plugintest.API{}
		t.Cleanup(func() { rawAPI.AssertExpectations(t) })
		api := newQuietTestAPI(rawAPI)
		store := mocks.NewMockKVStore(gomock.NewController(t))
		p := &Plugin{kvstore: store}
		p.API = api
		channelID := model.NewId()
		store.EXPECT().DeleteChannelRoom(channelID).Return(errors.New("kv unavailable"))

		assert.Equal(t, "", p.ChannelWillBeArchived(nil, &model.Channel{Id: channelID}))
		require.NotEmpty(t, api.errorLogs)
		assert.Contains(t, api.errorLogs[0], "Failed to delete Google Meet room for archived channel")
	})

	t.Run("ignores nil or malformed channels", func(t *testing.T) {
		store := mocks.NewMockKVStore(gomock.NewController(t))
		p := &Plugin{kvstore: store}
		p.API = newQuietTestAPI(&plugintest.API{})

		assert.Equal(t, "", p.ChannelWillBeArchived(nil, nil))
		assert.Equal(t, "", p.ChannelWillBeArchived(nil, &model.Channel{Id: "not-a-channel-id"}))
	})
}
