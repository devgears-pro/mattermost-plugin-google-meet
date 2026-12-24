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
	"github.com/devgears-pro/mattermost-plugin-google-meet/server/store/kvstore/mocks"
)

var (
	testUserID    = "user-id"
	testChannelID = model.NewId()
)

const (
	defaultRoom = "https://meet.google.com/aaa-bbbb-ccc"
	overrideURL = "https://meet.google.com/xxx-yyyy-zzz"
)

func newTestCommandHandler(t *testing.T, configuredRoom string) (*Handler, *plugintest.API, *mocks.MockKVStore) {
	t.Helper()
	api := &plugintest.API{}
	t.Cleanup(func() { api.AssertExpectations(t) })
	api.On("RegisterCommand", mock.Anything).Return(nil).Once()

	client := pluginapi.NewClient(api, &plugintest.Driver{})
	store := mocks.NewMockKVStore(gomock.NewController(t))
	meetings := meeting.NewService(api, client, store, func() string { return configuredRoom })

	handler, err := NewCommandHandler(api, client, meetings)
	require.NoError(t, err)
	return handler.(*Handler), api, store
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

func allowPost(api *plugintest.API) {
	api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true)
	api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil)
}

func TestNewCommandHandler(t *testing.T) {
	t.Run("returns an error when registration fails", func(t *testing.T) {
		api := &plugintest.API{}
		t.Cleanup(func() { api.AssertExpectations(t) })
		client := pluginapi.NewClient(api, &plugintest.Driver{})
		store := mocks.NewMockKVStore(gomock.NewController(t))
		meetings := meeting.NewService(api, client, store, func() string { return "" })
		api.On("RegisterCommand", mock.Anything).Return(errors.New("boom"))

		handler, err := NewCommandHandler(api, client, meetings)

		assert.Nil(t, handler)
		assert.ErrorContains(t, err, "failed to register /meet command")
	})
}

func TestMeetHelp(t *testing.T) {
	handler, _, _ := newTestCommandHandler(t, defaultRoom)

	text := executeEphemeral(t, handler, "/meet help")

	assert.Contains(t, text, "/meet [topic]")
	assert.Contains(t, text, "/meet start [topic]")
	assert.Contains(t, text, "/meet room set <url>")
	assert.Contains(t, text, "/meet room clear")
	assert.Contains(t, text, "/meet room show")
	assert.Contains(t, text, "/meet help")
}

func TestMeetParsing(t *testing.T) {
	t.Run("empty command is ephemeral", func(t *testing.T) {
		handler, _, _ := newTestCommandHandler(t, defaultRoom)

		assert.Equal(t, "Empty command", executeEphemeral(t, handler, ""))
	})

	t.Run("unknown command is ephemeral", func(t *testing.T) {
		handler, _, _ := newTestCommandHandler(t, defaultRoom)

		assert.Equal(t, "Unknown command: /other", executeEphemeral(t, handler, "/other"))
	})
}

func TestMeetStart(t *testing.T) {
	t.Run("starts a meeting with the default room and no topic", func(t *testing.T) {
		handler, api, store := newTestCommandHandler(t, defaultRoom)
		allowPost(api)
		store.EXPECT().GetChannelRoom(testChannelID).Return("", nil)
		api.On("CreatePost", mock.MatchedBy(func(post *model.Post) bool {
			return post.ChannelId == testChannelID && post.UserId == testUserID && post.Message == "**Google Meet**\n"+defaultRoom
		})).Return(&model.Post{Id: model.NewId()}, nil).Once()
		api.On("LogAuditRec", mock.Anything).Once()

		text := executeEphemeral(t, handler, "/meet")

		assert.Contains(t, text, defaultRoom)
	})

	t.Run("treats a bare argument as the topic", func(t *testing.T) {
		handler, api, store := newTestCommandHandler(t, defaultRoom)
		allowPost(api)
		store.EXPECT().GetChannelRoom(testChannelID).Return("", nil)
		api.On("CreatePost", mock.MatchedBy(func(post *model.Post) bool {
			return strings.Contains(post.Message, "Weekly sync") && strings.Contains(post.Message, defaultRoom)
		})).Return(&model.Post{Id: model.NewId()}, nil).Once()
		api.On("LogAuditRec", mock.Anything).Once()

		text := executeEphemeral(t, handler, "/meet Weekly sync")

		assert.Contains(t, text, defaultRoom)
	})

	t.Run("parses the start subcommand and topic", func(t *testing.T) {
		handler, api, store := newTestCommandHandler(t, defaultRoom)
		allowPost(api)
		store.EXPECT().GetChannelRoom(testChannelID).Return("", nil)
		api.On("CreatePost", mock.MatchedBy(func(post *model.Post) bool {
			return strings.Contains(post.Message, "**Google Meet: Standup**")
		})).Return(&model.Post{Id: model.NewId()}, nil).Once()
		api.On("LogAuditRec", mock.Anything).Once()

		text := executeEphemeral(t, handler, "/meet start Standup")

		assert.Contains(t, text, defaultRoom)
	})

	t.Run("posts the channel override", func(t *testing.T) {
		handler, api, store := newTestCommandHandler(t, defaultRoom)
		allowPost(api)
		store.EXPECT().GetChannelRoom(testChannelID).Return(overrideURL, nil)
		api.On("CreatePost", mock.MatchedBy(func(post *model.Post) bool {
			return strings.Contains(post.Message, overrideURL)
		})).Return(&model.Post{Id: model.NewId()}, nil).Once()
		api.On("LogAuditRec", mock.Anything).Once()

		text := executeEphemeral(t, handler, "/meet")

		assert.Contains(t, text, overrideURL)
	})

	t.Run("has a clear error when no room is configured", func(t *testing.T) {
		handler, api, store := newTestCommandHandler(t, "")
		allowPost(api)
		store.EXPECT().GetChannelRoom(testChannelID).Return("", nil)
		api.On("LogAuditRec", mock.Anything).Once()

		text := executeEphemeral(t, handler, "/meet")

		assert.Contains(t, text, "No Google Meet room is configured for this channel")
		api.AssertNotCalled(t, "CreatePost", mock.Anything)
	})

	t.Run("rejects users who can't post", func(t *testing.T) {
		handler, api, _ := newTestCommandHandler(t, defaultRoom)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(false)
		api.On("LogAuditRec", mock.Anything).Once()

		text := executeEphemeral(t, handler, "/meet")

		assert.Contains(t, text, "don't have permission to post")
		api.AssertNotCalled(t, "CreatePost", mock.Anything)
	})

	t.Run("logs internal errors and shows a generic message", func(t *testing.T) {
		handler, api, store := newTestCommandHandler(t, defaultRoom)
		allowPost(api)
		store.EXPECT().GetChannelRoom(testChannelID).Return("", errors.New("kv unavailable"))
		api.On("LogAuditRec", mock.Anything).Once()
		api.On("LogError", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Once()

		text := executeEphemeral(t, handler, "/meet")

		assert.Contains(t, text, "Couldn't start the Google Meet call")
		assert.NotContains(t, text, "kv unavailable")
	})

	t.Run("rejects too long topics", func(t *testing.T) {
		handler, api, _ := newTestCommandHandler(t, defaultRoom)
		api.On("LogAuditRec", mock.Anything).Once()

		text := executeEphemeral(t, handler, "/meet "+strings.Repeat("a", meeting.MaxTopicRunes+1))

		assert.Contains(t, text, "Topic is too long")
	})
}

func TestMeetRoomSet(t *testing.T) {
	t.Run("sets the room for a system admin", func(t *testing.T) {
		handler, api, store := newTestCommandHandler(t, defaultRoom)
		api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(true)
		store.EXPECT().SetChannelRoom(testChannelID, overrideURL).Return(nil)
		api.On("LogAuditRec", mock.Anything).Once()

		text := executeEphemeral(t, handler, "/meet room set "+overrideURL)

		assert.Contains(t, text, overrideURL)
	})

	t.Run("sets a normalized room for a channel admin", func(t *testing.T) {
		handler, api, store := newTestCommandHandler(t, defaultRoom)
		api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil)
		api.On("GetChannelMember", testChannelID, testUserID).Return(&model.ChannelMember{
			ChannelId: testChannelID,
			UserId:    testUserID,
			Roles:     model.ChannelUserRoleId + " " + model.ChannelAdminRoleId,
		}, nil)
		store.EXPECT().SetChannelRoom(testChannelID, overrideURL).Return(nil)
		api.On("LogAuditRec", mock.Anything).Once()

		text := executeEphemeral(t, handler, "/meet room set https://MEET.GOOGLE.COM/xxx-yyyy-zzz")

		assert.Contains(t, text, overrideURL)
	})

	t.Run("rejects an invalid URL", func(t *testing.T) {
		handler, api, _ := newTestCommandHandler(t, defaultRoom)
		api.On("LogAuditRec", mock.Anything).Once()

		text := executeEphemeral(t, handler, "/meet room set https://example.com/xxx-yyyy-zzz")

		assert.Contains(t, text, "Invalid Google Meet URL")
	})

	t.Run("rejects a URL with a U+FEFF Markdown payload", func(t *testing.T) {
		handler, api, _ := newTestCommandHandler(t, defaultRoom)
		api.On("LogAuditRec", mock.Anything).Once()

		text := executeEphemeral(t, handler, "/meet room set https://meet.google.com/abc-defg-hij?x=\uFEFF[click](https://evil.example)")

		assert.Contains(t, text, "Invalid Google Meet URL")
	})

	t.Run("shows usage when the URL is missing", func(t *testing.T) {
		handler, _, _ := newTestCommandHandler(t, defaultRoom)

		text := executeEphemeral(t, handler, "/meet room set")

		assert.Contains(t, text, "Usage: `/meet room set")
	})

	t.Run("rejects a regular channel member", func(t *testing.T) {
		handler, api, _ := newTestCommandHandler(t, defaultRoom)
		api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypePrivate}, nil)
		api.On("GetChannelMember", testChannelID, testUserID).Return(&model.ChannelMember{
			ChannelId: testChannelID,
			UserId:    testUserID,
			Roles:     model.ChannelUserRoleId,
		}, nil)
		api.On("LogAuditRec", mock.Anything).Once()

		text := executeEphemeral(t, handler, "/meet room set "+overrideURL)

		assert.Contains(t, text, "don't have permission to change")
	})

	t.Run("logs internal errors and shows a generic message", func(t *testing.T) {
		handler, api, store := newTestCommandHandler(t, defaultRoom)
		api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(true)
		store.EXPECT().SetChannelRoom(testChannelID, overrideURL).Return(errors.New("kv unavailable"))
		api.On("LogAuditRec", mock.Anything).Once()
		api.On("LogError", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Once()

		text := executeEphemeral(t, handler, "/meet room set "+overrideURL)

		assert.Contains(t, text, "Couldn't update this channel's Google Meet room")
		assert.NotContains(t, text, "kv unavailable")
	})
}

func TestMeetRoomClear(t *testing.T) {
	t.Run("clears the room override", func(t *testing.T) {
		handler, api, store := newTestCommandHandler(t, defaultRoom)
		api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(true)
		store.EXPECT().DeleteChannelRoom(testChannelID).Return(nil)
		api.On("LogAuditRec", mock.Anything).Once()

		text := executeEphemeral(t, handler, "/meet room clear")

		assert.Contains(t, text, "override was removed")
	})

	t.Run("rejects a regular channel member", func(t *testing.T) {
		handler, api, _ := newTestCommandHandler(t, defaultRoom)
		api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil)
		api.On("GetChannelMember", testChannelID, testUserID).Return(&model.ChannelMember{
			ChannelId: testChannelID,
			UserId:    testUserID,
			Roles:     model.ChannelUserRoleId,
		}, nil)
		api.On("LogAuditRec", mock.Anything).Once()

		text := executeEphemeral(t, handler, "/meet room clear")

		assert.Contains(t, text, "don't have permission to change")
	})

	t.Run("shows usage for extra arguments", func(t *testing.T) {
		handler, _, _ := newTestCommandHandler(t, defaultRoom)

		text := executeEphemeral(t, handler, "/meet room clear now")

		assert.Contains(t, text, "Usage: `/meet room clear`")
	})
}

func TestMeetRoomShow(t *testing.T) {
	t.Run("shows the global default", func(t *testing.T) {
		handler, api, store := newTestCommandHandler(t, defaultRoom)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
		store.EXPECT().GetChannelRoom(testChannelID).Return("", nil)

		text := executeEphemeral(t, handler, "/meet room show")

		assert.Contains(t, text, defaultRoom)
		assert.Contains(t, text, meeting.RoomSourceGlobalDef)
	})

	t.Run("shows the channel override", func(t *testing.T) {
		handler, api, store := newTestCommandHandler(t, defaultRoom)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
		store.EXPECT().GetChannelRoom(testChannelID).Return(overrideURL, nil)

		text := executeEphemeral(t, handler, "/meet room show")

		assert.Contains(t, text, overrideURL)
		assert.Contains(t, text, meeting.RoomSourceOverride)
	})

	t.Run("explains when no room is configured", func(t *testing.T) {
		handler, api, store := newTestCommandHandler(t, "")
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
		store.EXPECT().GetChannelRoom(testChannelID).Return("", nil)

		text := executeEphemeral(t, handler, "/meet room show")

		assert.Contains(t, text, "No Google Meet room is configured")
	})

	t.Run("rejects users who can't read the channel", func(t *testing.T) {
		handler, api, _ := newTestCommandHandler(t, defaultRoom)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(false)

		text := executeEphemeral(t, handler, "/meet room show")

		assert.Contains(t, text, "don't have permission to view")
	})
}

func TestMeetRoomUsage(t *testing.T) {
	t.Run("shows usage without a subcommand", func(t *testing.T) {
		handler, _, _ := newTestCommandHandler(t, defaultRoom)

		text := executeEphemeral(t, handler, "/meet room")

		assert.Contains(t, text, "Usage: `/meet room set <url>`")
	})

	t.Run("rejects an unknown subcommand", func(t *testing.T) {
		handler, _, _ := newTestCommandHandler(t, defaultRoom)

		text := executeEphemeral(t, handler, "/meet room rename")

		assert.Contains(t, text, "Unknown room command")
	})
}
