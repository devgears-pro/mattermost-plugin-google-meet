package command

import (
	"errors"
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
	"github.com/devgears-pro/mattermost-plugin-google-meet/server/store/kvstore"
	"github.com/devgears-pro/mattermost-plugin-google-meet/server/store/kvstore/mocks"
)

var (
	testUserID    = model.NewId()
	testChannelID = model.NewId()
)

type commandTestAPI struct {
	*plugintest.API
	errorLogs []string
	audits    []*model.AuditRecord
}

func (a *commandTestAPI) LogDebug(string, ...any) {}
func (a *commandTestAPI) LogInfo(string, ...any)  {}
func (a *commandTestAPI) LogWarn(string, ...any)  {}

func (a *commandTestAPI) LogError(msg string, keyValuePairs ...any) {
	entry := msg
	for _, value := range keyValuePairs {
		entry += " " + valueString(value)
	}
	a.errorLogs = append(a.errorLogs, entry)
}

func (a *commandTestAPI) LogAuditRec(record *model.AuditRecord) {
	a.audits = append(a.audits, record)
}

func (a *commandTestAPI) lastAudit() *model.AuditRecord {
	if len(a.audits) == 0 {
		return nil
	}
	return a.audits[len(a.audits)-1]
}

func valueString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case error:
		return typed.Error()
	default:
		return ""
	}
}

func validConfig() meeting.Config {
	return meeting.Config{
		ClientID:      "client-id.apps.googleusercontent.com",
		ClientSecret:  "client-secret-value",
		EncryptionKey: "KioqKioqKioqKioqKioqKioqKioqKioqKioqKioqKio=",
		SiteURL:       "https://chat.example.com",
	}
}

func newTestCommandHandler(t *testing.T, cfg meeting.Config) (*Handler, *plugintest.API, *mocks.MockKVStore, *commandTestAPI) {
	t.Helper()
	rawAPI := &plugintest.API{}
	t.Cleanup(func() { rawAPI.AssertExpectations(t) })
	api := &commandTestAPI{API: rawAPI}
	rawAPI.On("RegisterCommand", mock.Anything).Return(nil).Once()

	client := pluginapi.NewClient(api, &plugintest.Driver{})
	store := mocks.NewMockKVStore(gomock.NewController(t))
	meetings := meeting.NewService(api, client, store, func() meeting.Config { return cfg })

	handler, err := NewCommandHandler(api, client, meetings)
	require.NoError(t, err)
	return handler.(*Handler), rawAPI, store, api
}

func execute(t *testing.T, handler *Handler, command string) *model.CommandResponse {
	t.Helper()
	resp, err := handler.Handle(nil, &model.CommandArgs{
		Command:   command,
		ChannelId: testChannelID,
		UserId:    testUserID,
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	return resp
}

func executeEphemeral(t *testing.T, handler *Handler, command string) string {
	t.Helper()
	resp := execute(t, handler, command)
	assert.Equal(t, model.CommandResponseTypeEphemeral, resp.ResponseType)
	return resp.Text
}

func TestNewCommandHandlerRegistersAdminCommand(t *testing.T) {
	t.Run("returns an error when registration fails", func(t *testing.T) {
		rawAPI := &plugintest.API{}
		t.Cleanup(func() { rawAPI.AssertExpectations(t) })
		api := &commandTestAPI{API: rawAPI}
		client := pluginapi.NewClient(api, &plugintest.Driver{})
		store := mocks.NewMockKVStore(gomock.NewController(t))
		meetings := meeting.NewService(api, client, store, func() meeting.Config { return meeting.Config{} })
		rawAPI.On("RegisterCommand", mock.Anything).Return(errors.New("boom")).Once()

		handler, err := NewCommandHandler(api, client, meetings)

		assert.Nil(t, handler)
		assert.ErrorContains(t, err, "failed to register /meet command")
	})

	t.Run("registers /meet without room or topic autocomplete", func(t *testing.T) {
		rawAPI := &plugintest.API{}
		t.Cleanup(func() { rawAPI.AssertExpectations(t) })
		var registered *model.Command
		rawAPI.On("RegisterCommand", mock.MatchedBy(func(command *model.Command) bool {
			registered = command
			return true
		})).Return(nil).Once()
		api := &commandTestAPI{API: rawAPI}
		client := pluginapi.NewClient(api, &plugintest.Driver{})
		store := mocks.NewMockKVStore(gomock.NewController(t))
		meetings := meeting.NewService(api, client, store, func() meeting.Config { return meeting.Config{} })

		_, err := NewCommandHandler(api, client, meetings)

		require.NoError(t, err)
		require.NotNil(t, registered)
		assert.Equal(t, "meet", registered.Trigger)
		assert.False(t, registered.AutoComplete)
		assert.Nil(t, registered.AutocompleteData)
		assert.NotContains(t, registered.AutoCompleteHint, "room")
		assert.NotContains(t, registered.AutoCompleteDesc, "room")
	})
}

func TestMeetHelp(t *testing.T) {
	t.Run("regular users are told to click the header button", func(t *testing.T) {
		handler, rawAPI, _, api := newTestCommandHandler(t, validConfig())
		rawAPI.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false).Once()

		text := executeEphemeral(t, handler, "/meet help")

		assert.Contains(t, text, "Click the Google Meet button")
		assert.NotContains(t, text, "/meet connect")
		assert.NotContains(t, text, "/meet room")
		assert.Empty(t, api.audits)
	})

	t.Run("system admins see only the admin commands", func(t *testing.T) {
		handler, rawAPI, _, _ := newTestCommandHandler(t, validConfig())
		rawAPI.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(true).Once()

		text := executeEphemeral(t, handler, "/meet help")

		assert.Contains(t, text, "Click the Google Meet button")
		assert.Contains(t, text, "/meet connect")
		assert.Contains(t, text, "/meet disconnect")
		assert.Contains(t, text, "/meet help")
		assert.NotContains(t, text, "/meet room")
		assert.NotContains(t, text, "/meet [topic]")
		assert.NotContains(t, text, "/meet start")
	})

	t.Run("bare /meet shows help", func(t *testing.T) {
		handler, rawAPI, _, _ := newTestCommandHandler(t, validConfig())
		rawAPI.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false).Once()

		text := executeEphemeral(t, handler, "/meet")

		assert.Contains(t, text, "Click the Google Meet button")
	})
}

func TestMeetParsing(t *testing.T) {
	t.Run("empty command is ephemeral", func(t *testing.T) {
		handler, _, _, _ := newTestCommandHandler(t, validConfig())

		assert.Equal(t, "Empty command", executeEphemeral(t, handler, ""))
	})

	t.Run("unknown command is ephemeral", func(t *testing.T) {
		handler, _, _, _ := newTestCommandHandler(t, validConfig())

		assert.Equal(t, "Unknown command: /other", executeEphemeral(t, handler, "/other"))
	})

	t.Run("old topic commands do not post a meeting", func(t *testing.T) {
		handler, rawAPI, _, api := newTestCommandHandler(t, validConfig())

		text := executeEphemeral(t, handler, "/meet Weekly sync")

		assert.Contains(t, text, "Unknown command")
		assert.Contains(t, text, "Click the Google Meet button")
		rawAPI.AssertNotCalled(t, "HasPermissionToChannel", mock.Anything, mock.Anything, mock.Anything)
		rawAPI.AssertNotCalled(t, "CreatePost", mock.Anything)
		assert.Empty(t, api.audits)
	})

	t.Run("usage errors for extra arguments", func(t *testing.T) {
		handler, _, _, _ := newTestCommandHandler(t, validConfig())

		assert.Contains(t, executeEphemeral(t, handler, "/meet connect now"), "Usage: `/meet connect`")
		assert.Contains(t, executeEphemeral(t, handler, "/meet disconnect now"), "Usage: `/meet disconnect`")
		assert.Contains(t, executeEphemeral(t, handler, "/meet help now"), "Usage: `/meet help`")
	})
}

func TestMeetConnect(t *testing.T) {
	t.Run("system admin receives an ephemeral Google authorization link", func(t *testing.T) {
		handler, rawAPI, store, api := newTestCommandHandler(t, validConfig())
		rawAPI.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(true).Once()
		var stored kvstore.OAuthState
		store.EXPECT().SetOAuthState(gomock.Any()).DoAndReturn(func(state kvstore.OAuthState) error {
			stored = state
			return nil
		}).Times(1)

		text := executeEphemeral(t, handler, "/meet connect")

		assert.Contains(t, text, "Open this link to connect the shared Google account")
		assert.Contains(t, text, "client_id=client-id.apps.googleusercontent.com")
		assert.Contains(t, text, "scope=https%3A%2F%2Fwww.googleapis.com%2Fauth%2Fcalendar.app.created")
		assert.Contains(t, text, "redirect_uri=https%3A%2F%2Fchat.example.com%2Fplugins%2Fpro.devgears.google-meet%2Fapi%2Fv1%2Foauth%2Fcallback")
		assert.NotContains(t, text, "client-secret-value")
		assert.Equal(t, testUserID, stored.UserID)
		assert.NotEmpty(t, stored.StateHash)
		require.NotNil(t, api.lastAudit())
		assert.Equal(t, model.AuditStatusSuccess, api.lastAudit().Status)
	})

	t.Run("regular users cannot connect the shared account", func(t *testing.T) {
		handler, rawAPI, _, api := newTestCommandHandler(t, validConfig())
		rawAPI.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false).Once()

		text := executeEphemeral(t, handler, "/meet connect")

		assert.Contains(t, text, "Only system administrators can connect")
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	})

	t.Run("shows a configuration error when settings are missing", func(t *testing.T) {
		handler, rawAPI, _, api := newTestCommandHandler(t, meeting.Config{})
		rawAPI.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(true).Once()

		text := executeEphemeral(t, handler, "/meet connect")

		assert.Contains(t, text, "Google Meet is not configured")
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	})

	t.Run("logs internal errors without leaking them", func(t *testing.T) {
		handler, rawAPI, store, api := newTestCommandHandler(t, validConfig())
		rawAPI.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(true).Once()
		store.EXPECT().SetOAuthState(gomock.Any()).Return(errors.New("kv unavailable")).Times(1)

		text := executeEphemeral(t, handler, "/meet connect")

		assert.Contains(t, text, "Couldn't start the Google account connection")
		assert.NotContains(t, text, "kv unavailable")
		require.NotEmpty(t, api.errorLogs)
		assert.Contains(t, api.errorLogs[0], "kv unavailable")
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	})
}

func TestMeetDisconnect(t *testing.T) {
	t.Run("system admin disconnects the shared account", func(t *testing.T) {
		handler, rawAPI, store, api := newTestCommandHandler(t, validConfig())
		rawAPI.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(true).Once()
		store.EXPECT().DeleteOAuthToken().Return(nil).Times(1)
		store.EXPECT().DeleteCalendarID().Return(nil).Times(1)
		store.EXPECT().DeleteOAuthState().Return(nil).Times(1)

		text := executeEphemeral(t, handler, "/meet disconnect")

		assert.Contains(t, text, "The shared Google account was disconnected")
		require.NotNil(t, api.lastAudit())
		assert.Equal(t, model.AuditStatusSuccess, api.lastAudit().Status)
	})

	t.Run("regular users cannot disconnect the shared account", func(t *testing.T) {
		handler, rawAPI, _, api := newTestCommandHandler(t, validConfig())
		rawAPI.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false).Once()

		text := executeEphemeral(t, handler, "/meet disconnect")

		assert.Contains(t, text, "Only system administrators can disconnect")
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	})

	t.Run("logs internal errors without leaking them", func(t *testing.T) {
		handler, rawAPI, store, api := newTestCommandHandler(t, validConfig())
		rawAPI.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(true).Once()
		store.EXPECT().DeleteOAuthToken().Return(errors.New("kv unavailable")).Times(1)
		store.EXPECT().DeleteCalendarID().Return(nil).Times(1)
		store.EXPECT().DeleteOAuthState().Return(nil).Times(1)

		text := executeEphemeral(t, handler, "/meet disconnect")

		assert.Contains(t, text, "Couldn't disconnect the shared Google account")
		assert.NotContains(t, text, "kv unavailable")
		require.NotEmpty(t, api.errorLogs)
		assert.True(t, strings.Contains(api.errorLogs[0], "kv unavailable"))
		assert.Equal(t, model.AuditStatusFail, api.lastAudit().Status)
	})
}
