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
)

// quietTestAPI wraps plugintest.API so request logging doesn't need mock expectations.
type quietTestAPI struct {
	*plugintest.API
}

func (quietTestAPI) LogDebug(string, ...any) {}
func (quietTestAPI) LogInfo(string, ...any)  {}
func (quietTestAPI) LogWarn(string, ...any)  {}
func (quietTestAPI) LogError(string, ...any) {}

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
		"normalizes host and spacing": {
			loaded: " https://MEET.GOOGLE.COM/abc-defg-hij ",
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
	} {
		t.Run(name, func(t *testing.T) {
			rawAPI := &plugintest.API{}
			t.Cleanup(func() { rawAPI.AssertExpectations(t) })
			rawAPI.On("LoadPluginConfiguration", mock.Anything).Run(func(args mock.Arguments) {
				dest := args.Get(0).(*configuration)
				dest.MeetURL = tc.loaded
			}).Return(nil).Once()
			p := &Plugin{}
			p.API = quietTestAPI{rawAPI}

			err := p.OnConfigurationChange()

			if tc.wantErr {
				require.Error(t, err)
				assert.Empty(t, p.getConfiguration().MeetURL)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, p.getConfiguration().MeetURL)
		})
	}

	t.Run("wraps configuration load errors", func(t *testing.T) {
		rawAPI := &plugintest.API{}
		t.Cleanup(func() { rawAPI.AssertExpectations(t) })
		rawAPI.On("LoadPluginConfiguration", mock.Anything).Return(errors.New("config unavailable")).Once()
		p := &Plugin{}
		p.API = quietTestAPI{rawAPI}

		err := p.OnConfigurationChange()

		assert.ErrorContains(t, err, "failed to load plugin configuration")
	})

	t.Run("keeps the last valid configuration after a failed change", func(t *testing.T) {
		rawAPI := &plugintest.API{}
		t.Cleanup(func() { rawAPI.AssertExpectations(t) })
		p := &Plugin{}
		p.API = quietTestAPI{rawAPI}
		p.setConfiguration(&configuration{MeetURL: "https://meet.google.com/abc-defg-hij"})
		rawAPI.On("LoadPluginConfiguration", mock.Anything).Run(func(args mock.Arguments) {
			dest := args.Get(0).(*configuration)
			dest.MeetURL = "https://example.com/not-meet"
		}).Return(nil).Once()

		err := p.OnConfigurationChange()

		require.Error(t, err)
		assert.Equal(t, "https://meet.google.com/abc-defg-hij", p.getConfiguration().MeetURL)
	})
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
	p.API = quietTestAPI{rawAPI}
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
