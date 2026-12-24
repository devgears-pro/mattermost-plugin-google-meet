package meeting

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest/mock"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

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

func newTestService(t *testing.T, defaultRoom string) (*Service, *plugintest.API, *mocks.MockKVStore) {
	t.Helper()
	api := &plugintest.API{}
	t.Cleanup(func() { api.AssertExpectations(t) })
	store := mocks.NewMockKVStore(gomock.NewController(t))
	client := pluginapi.NewClient(api, &plugintest.Driver{})
	return NewService(api, client, store, func() string { return defaultRoom }), api, store
}

func captureAudit(api *plugintest.API) *model.AuditRecord {
	rec := &model.AuditRecord{}
	api.On("LogAuditRec", mock.Anything).Run(func(args mock.Arguments) {
		*rec = *args.Get(0).(*model.AuditRecord)
	}).Once()
	return rec
}

func allowSystemAdmin(api *plugintest.API) {
	api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(true)
}

func allowChannelAdmin(api *plugintest.API, channelType model.ChannelType) {
	api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false)
	api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
	api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: channelType}, nil)
	api.On("GetChannelMember", testChannelID, testUserID).Return(&model.ChannelMember{
		ChannelId: testChannelID,
		UserId:    testUserID,
		Roles:     model.ChannelUserRoleId + " " + model.ChannelAdminRoleId,
	}, nil)
}

func allowDirectParticipant(api *plugintest.API, channelType model.ChannelType) {
	api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false)
	api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
	api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: channelType}, nil)
	api.On("GetChannelMember", testChannelID, testUserID).Return(&model.ChannelMember{ChannelId: testChannelID, UserId: testUserID}, nil)
}

func allowPost(api *plugintest.API) {
	api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true)
	api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil)
}

func credentialURL() string {
	return (&url.URL{
		Scheme: "https",
		User:   url.UserPassword("user", "pass"),
		Host:   "meet.google.com",
		Path:   "/abc-defg-hij",
	}).String()
}

func TestValidateRoomURL(t *testing.T) {
	for name, tc := range map[string]struct {
		input   string
		want    string
		wantErr bool
	}{
		"accepts a standard room": {
			input: "https://meet.google.com/abc-defg-hij",
			want:  "https://meet.google.com/abc-defg-hij",
		},
		"accepts digits in the meeting code": {
			input: "https://meet.google.com/abc-1234-xyz",
			want:  "https://meet.google.com/abc-1234-xyz",
		},
		"normalizes an uppercase host": {
			input: "https://MEET.GOOGLE.COM/abc-defg-hij",
			want:  "https://meet.google.com/abc-defg-hij",
		},
		"rejects empty": {
			input:   "",
			wantErr: true,
		},
		"rejects http": {
			input:   "http://meet.google.com/abc-defg-hij",
			wantErr: true,
		},
		"rejects surrounding whitespace": {
			input:   " https://meet.google.com/abc-defg-hij ",
			wantErr: true,
		},
		"rejects embedded whitespace": {
			input:   "https://meet.google.com/abc-defg hij",
			wantErr: true,
		},
		"rejects a control character": {
			input:   "https://meet.google.com/abc-defg-hij\x00",
			wantErr: true,
		},
		"rejects a U+FEFF format character in a query payload": {
			input:   "https://meet.google.com/abc-defg-hij?x=\uFEFF[click](https://evil.example)",
			wantErr: true,
		},
		"rejects a trailing U+FEFF": {
			input:   "https://meet.google.com/abc-defg-hij\uFEFF",
			wantErr: true,
		},
		"rejects query parameters": {
			input:   "https://meet.google.com/abc-defg-hij?authuser=0",
			wantErr: true,
		},
		"rejects fragments": {
			input:   "https://meet.google.com/abc-defg-hij#fragment",
			wantErr: true,
		},
		"rejects lookup links": {
			input:   "https://meet.google.com/lookup/abc123",
			wantErr: true,
		},
		"rejects another host": {
			input:   "https://example.com/abc-defg-hij",
			wantErr: true,
		},
		"rejects a lookalike host": {
			input:   "https://meet.google.com.evil.example/abc-defg-hij",
			wantErr: true,
		},
		"rejects a subdomain": {
			input:   "https://evil.meet.google.com/abc-defg-hij",
			wantErr: true,
		},
		"rejects credentials": {
			input:   credentialURL(),
			wantErr: true,
		},
		"rejects a port": {
			input:   "https://meet.google.com:8443/abc-defg-hij",
			wantErr: true,
		},
		"rejects an encoded path": {
			input:   "https://meet.google.com/abc%2Ddefg-hij",
			wantErr: true,
		},
		"rejects uppercase meeting codes": {
			input:   "https://meet.google.com/ABC-DEFG-HIJ",
			wantErr: true,
		},
		"rejects malformed meeting codes": {
			input:   "https://meet.google.com/abc-def-hij",
			wantErr: true,
		},
		"rejects a missing path": {
			input:   "https://meet.google.com",
			wantErr: true,
		},
		"rejects a root-only path": {
			input:   "https://meet.google.com/",
			wantErr: true,
		},
		"rejects extra path segments": {
			input:   "https://meet.google.com/abc-defg-hij/extra",
			wantErr: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ValidateRoomURL(tc.input)

			if tc.wantErr {
				require.ErrorIs(t, err, ErrInvalidRoomURL)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestResolve(t *testing.T) {
	t.Run("uses the channel override when present", func(t *testing.T) {
		service, _, store := newTestService(t, defaultRoom)
		store.EXPECT().GetChannelRoom(testChannelID).Return(overrideURL, nil)

		room, err := service.Resolve(testChannelID)

		require.NoError(t, err)
		assert.Equal(t, overrideURL, room.URL)
		assert.Equal(t, RoomSourceOverride, room.Source)
	})

	t.Run("falls back to the global default", func(t *testing.T) {
		service, _, store := newTestService(t, defaultRoom)
		store.EXPECT().GetChannelRoom(testChannelID).Return("", nil)

		room, err := service.Resolve(testChannelID)

		require.NoError(t, err)
		assert.Equal(t, defaultRoom, room.URL)
		assert.Equal(t, RoomSourceGlobalDef, room.Source)
	})

	t.Run("returns ErrNoRoom when neither is configured", func(t *testing.T) {
		service, _, store := newTestService(t, "")
		store.EXPECT().GetChannelRoom(testChannelID).Return("", nil)

		_, err := service.Resolve(testChannelID)

		assert.ErrorIs(t, err, ErrNoRoom)
	})

	t.Run("propagates store errors", func(t *testing.T) {
		service, _, store := newTestService(t, defaultRoom)
		store.EXPECT().GetChannelRoom(testChannelID).Return("", errors.New("kv unavailable"))

		_, err := service.Resolve(testChannelID)

		assert.EqualError(t, err, "kv unavailable")
	})

	t.Run("rejects a stored invalid override", func(t *testing.T) {
		service, _, store := newTestService(t, defaultRoom)
		store.EXPECT().GetChannelRoom(testChannelID).Return("https://example.com/abc", nil)

		_, err := service.Resolve(testChannelID)

		assert.ErrorIs(t, err, ErrInvalidRoomURL)
	})
}

func TestGetRoom(t *testing.T) {
	t.Run("returns the room to a channel member", func(t *testing.T) {
		service, api, store := newTestService(t, defaultRoom)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
		store.EXPECT().GetChannelRoom(testChannelID).Return(overrideURL, nil)

		room, err := service.GetRoom(testUserID, testChannelID)

		require.NoError(t, err)
		assert.Equal(t, overrideURL, room.URL)
	})

	t.Run("rejects non-members", func(t *testing.T) {
		service, api, _ := newTestService(t, defaultRoom)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(false)

		_, err := service.GetRoom(testUserID, testChannelID)

		assert.ErrorIs(t, err, ErrForbidden)
	})

	t.Run("rejects malformed channel IDs", func(t *testing.T) {
		service, _, _ := newTestService(t, defaultRoom)

		_, err := service.GetRoom(testUserID, "not-a-channel-id")

		assert.ErrorIs(t, err, ErrInvalidChannel)
	})
}

func TestSetRoom(t *testing.T) {
	ctx := &plugin.Context{SessionId: "session-id", IPAddress: "10.0.0.1"}

	for name, channelType := range map[string]model.ChannelType{
		"public channel":  model.ChannelTypeOpen,
		"private channel": model.ChannelTypePrivate,
	} {
		t.Run("lets a channel admin set the room in a "+name, func(t *testing.T) {
			service, api, store := newTestService(t, defaultRoom)
			allowChannelAdmin(api, channelType)
			store.EXPECT().SetChannelRoom(testChannelID, overrideURL).Return(nil)
			audit := captureAudit(api)

			got, err := service.SetRoom(ctx, "/meet", testUserID, testChannelID, "https://MEET.GOOGLE.COM/xxx-yyyy-zzz")

			require.NoError(t, err)
			assert.Equal(t, overrideURL, got)
			assert.Equal(t, auditEventSetRoom, audit.EventName)
			assert.Equal(t, model.AuditStatusSuccess, audit.Status)
			assert.Equal(t, testUserID, audit.Actor.UserId)
			assert.Equal(t, "session-id", audit.Actor.SessionId)
			assert.Equal(t, "/meet", audit.Meta[model.AuditKeyAPIPath])
			assert.Equal(t, testChannelID, audit.EventData.Parameters[auditKeyChannelID])
			assert.NotContains(t, audit.EventData.Parameters, "url")
		})
	}

	t.Run("lets a system admin set the room without channel membership", func(t *testing.T) {
		service, api, store := newTestService(t, defaultRoom)
		allowSystemAdmin(api)
		store.EXPECT().SetChannelRoom(testChannelID, overrideURL).Return(nil)
		audit := captureAudit(api)

		_, err := service.SetRoom(ctx, "/meet", testUserID, testChannelID, overrideURL)

		require.NoError(t, err)
		assert.Equal(t, model.AuditStatusSuccess, audit.Status)
	})

	for name, channelType := range map[string]model.ChannelType{
		"public channel":  model.ChannelTypeOpen,
		"private channel": model.ChannelTypePrivate,
	} {
		t.Run("rejects a regular member in a "+name, func(t *testing.T) {
			service, api, _ := newTestService(t, defaultRoom)
			api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false)
			api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
			api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: channelType}, nil)
			api.On("GetChannelMember", testChannelID, testUserID).Return(&model.ChannelMember{
				ChannelId: testChannelID,
				UserId:    testUserID,
				Roles:     model.ChannelUserRoleId,
			}, nil)
			audit := captureAudit(api)

			_, err := service.SetRoom(ctx, "/meet", testUserID, testChannelID, overrideURL)

			assert.ErrorIs(t, err, ErrForbidden)
			assert.Equal(t, model.AuditStatusFail, audit.Status)
		})
	}

	t.Run("rejects a team admin without the channel_admin role", func(t *testing.T) {
		service, api, _ := newTestService(t, defaultRoom)
		api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil)
		api.On("GetChannelMember", testChannelID, testUserID).Return(&model.ChannelMember{
			ChannelId: testChannelID,
			UserId:    testUserID,
			Roles:     model.ChannelUserRoleId,
		}, nil)
		audit := captureAudit(api)

		_, err := service.SetRoom(ctx, "/meet", testUserID, testChannelID, overrideURL)

		assert.ErrorIs(t, err, ErrForbidden)
		assert.Equal(t, model.AuditStatusFail, audit.Status)
	})

	for name, channelType := range map[string]model.ChannelType{
		"direct message": model.ChannelTypeDirect,
		"group message":  model.ChannelTypeGroup,
	} {
		t.Run("lets any participant set the room in a "+name, func(t *testing.T) {
			service, api, store := newTestService(t, defaultRoom)
			allowDirectParticipant(api, channelType)
			store.EXPECT().SetChannelRoom(testChannelID, overrideURL).Return(nil)
			audit := captureAudit(api)

			_, err := service.SetRoom(ctx, "/meet", testUserID, testChannelID, overrideURL)

			require.NoError(t, err)
			assert.Equal(t, model.AuditStatusSuccess, audit.Status)
		})
	}

	t.Run("rejects a non-participant in a direct message", func(t *testing.T) {
		service, api, _ := newTestService(t, defaultRoom)
		api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeDirect}, nil)
		api.On("GetChannelMember", testChannelID, testUserID).Return(nil, model.NewAppError("GetChannelMember", "app.channel.get_member.missing.app_error", nil, "", http.StatusNotFound))
		audit := captureAudit(api)

		_, err := service.SetRoom(ctx, "/meet", testUserID, testChannelID, overrideURL)

		assert.ErrorIs(t, err, ErrForbidden)
		assert.Equal(t, model.AuditStatusFail, audit.Status)
	})

	t.Run("rejects invalid URLs before touching the store", func(t *testing.T) {
		service, api, _ := newTestService(t, defaultRoom)
		audit := captureAudit(api)

		_, err := service.SetRoom(ctx, "/meet", testUserID, testChannelID, "http://meet.google.com/xxx-yyyy-zzz")

		assert.ErrorIs(t, err, ErrInvalidRoomURL)
		assert.Equal(t, model.AuditStatusFail, audit.Status)
	})

	t.Run("rejects malformed channel IDs", func(t *testing.T) {
		service, api, _ := newTestService(t, defaultRoom)
		audit := captureAudit(api)

		_, err := service.SetRoom(ctx, "/meet", testUserID, "not-a-channel-id", overrideURL)

		assert.ErrorIs(t, err, ErrInvalidChannel)
		assert.Equal(t, model.AuditStatusFail, audit.Status)
	})

	t.Run("reports store errors and fails the audit record", func(t *testing.T) {
		service, api, store := newTestService(t, defaultRoom)
		allowSystemAdmin(api)
		store.EXPECT().SetChannelRoom(testChannelID, overrideURL).Return(errors.New("kv unavailable"))
		audit := captureAudit(api)

		_, err := service.SetRoom(ctx, "/meet", testUserID, testChannelID, overrideURL)

		assert.EqualError(t, err, "kv unavailable")
		assert.Equal(t, model.AuditStatusFail, audit.Status)
	})
}

func TestClearRoom(t *testing.T) {
	ctx := &plugin.Context{SessionId: "session-id"}

	t.Run("clears the override for a channel admin", func(t *testing.T) {
		service, api, store := newTestService(t, defaultRoom)
		allowChannelAdmin(api, model.ChannelTypeOpen)
		store.EXPECT().DeleteChannelRoom(testChannelID).Return(nil)
		audit := captureAudit(api)

		err := service.ClearRoom(ctx, "/meet", testUserID, testChannelID)

		require.NoError(t, err)
		assert.Equal(t, auditEventClearRoom, audit.EventName)
		assert.Equal(t, model.AuditStatusSuccess, audit.Status)
		assert.Equal(t, testChannelID, audit.EventData.Parameters[auditKeyChannelID])
	})

	t.Run("lets a direct message participant clear the override", func(t *testing.T) {
		service, api, store := newTestService(t, defaultRoom)
		allowDirectParticipant(api, model.ChannelTypeDirect)
		store.EXPECT().DeleteChannelRoom(testChannelID).Return(nil)
		audit := captureAudit(api)

		err := service.ClearRoom(ctx, "/meet", testUserID, testChannelID)

		require.NoError(t, err)
		assert.Equal(t, model.AuditStatusSuccess, audit.Status)
	})

	t.Run("rejects a regular channel member", func(t *testing.T) {
		service, api, _ := newTestService(t, defaultRoom)
		api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil)
		api.On("GetChannelMember", testChannelID, testUserID).Return(&model.ChannelMember{
			ChannelId: testChannelID,
			UserId:    testUserID,
			Roles:     model.ChannelUserRoleId,
		}, nil)
		audit := captureAudit(api)

		err := service.ClearRoom(ctx, "/meet", testUserID, testChannelID)

		assert.ErrorIs(t, err, ErrForbidden)
		assert.Equal(t, model.AuditStatusFail, audit.Status)
	})

	t.Run("reports store errors", func(t *testing.T) {
		service, api, store := newTestService(t, defaultRoom)
		allowSystemAdmin(api)
		store.EXPECT().DeleteChannelRoom(testChannelID).Return(errors.New("kv unavailable"))
		audit := captureAudit(api)

		err := service.ClearRoom(ctx, "/meet", testUserID, testChannelID)

		assert.EqualError(t, err, "kv unavailable")
		assert.Equal(t, model.AuditStatusFail, audit.Status)
	})
}

func TestStart(t *testing.T) {
	ctx := &plugin.Context{SessionId: "session-id"}

	t.Run("posts the default room with a topic and audits success", func(t *testing.T) {
		service, api, store := newTestService(t, defaultRoom)
		allowPost(api)
		store.EXPECT().GetChannelRoom(testChannelID).Return("", nil)
		var created *model.Post
		api.On("CreatePost", mock.MatchedBy(func(post *model.Post) bool {
			created = post
			return true
		})).Return(&model.Post{Id: model.NewId()}, nil).Once()
		audit := captureAudit(api)

		meetingURL, err := service.Start(ctx, "/meet", testUserID, testChannelID, "  Weekly   sync ")

		require.NoError(t, err)
		assert.Equal(t, defaultRoom, meetingURL)
		require.NotNil(t, created)
		assert.Equal(t, testChannelID, created.ChannelId)
		assert.Equal(t, testUserID, created.UserId)
		assert.Contains(t, created.Message, defaultRoom)
		assert.Contains(t, created.Message, "Weekly sync")
		assert.Equal(t, auditEventStart, audit.EventName)
		assert.Equal(t, model.AuditStatusSuccess, audit.Status)
		assert.Equal(t, testChannelID, audit.EventData.Parameters[auditKeyChannelID])
		assert.NotContains(t, audit.EventData.Parameters, "topic")
	})

	t.Run("prefers the channel override", func(t *testing.T) {
		service, api, store := newTestService(t, defaultRoom)
		allowPost(api)
		store.EXPECT().GetChannelRoom(testChannelID).Return(overrideURL, nil)
		api.On("CreatePost", mock.MatchedBy(func(post *model.Post) bool {
			return post.Message == "**Google Meet**\n"+overrideURL
		})).Return(&model.Post{Id: model.NewId()}, nil).Once()
		captureAudit(api)

		meetingURL, err := service.Start(ctx, "/meet", testUserID, testChannelID, "")

		require.NoError(t, err)
		assert.Equal(t, overrideURL, meetingURL)
	})

	t.Run("returns ErrNoRoom when no room is configured", func(t *testing.T) {
		service, api, store := newTestService(t, "")
		allowPost(api)
		store.EXPECT().GetChannelRoom(testChannelID).Return("", nil)
		audit := captureAudit(api)

		_, err := service.Start(ctx, "/meet", testUserID, testChannelID, "")

		assert.ErrorIs(t, err, ErrNoRoom)
		assert.Equal(t, model.AuditStatusFail, audit.Status)
		api.AssertNotCalled(t, "CreatePost", mock.Anything)
	})

	t.Run("rejects users without permission to post", func(t *testing.T) {
		service, api, _ := newTestService(t, defaultRoom)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(false)
		audit := captureAudit(api)

		_, err := service.Start(ctx, "/meet", testUserID, testChannelID, "")

		assert.ErrorIs(t, err, ErrForbidden)
		assert.Equal(t, model.AuditStatusFail, audit.Status)
	})

	t.Run("returns ErrChannelNotFound when the channel is missing", func(t *testing.T) {
		service, api, _ := newTestService(t, defaultRoom)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionCreatePost).Return(true)
		api.On("GetChannel", testChannelID).Return(nil, model.NewAppError("GetChannel", "app.channel.get.existing.app_error", nil, "", http.StatusNotFound))
		audit := captureAudit(api)

		_, err := service.Start(ctx, "/meet", testUserID, testChannelID, "")

		assert.ErrorIs(t, err, ErrChannelNotFound)
		assert.Equal(t, model.AuditStatusFail, audit.Status)
	})

	t.Run("rejects too long topics", func(t *testing.T) {
		service, api, _ := newTestService(t, defaultRoom)
		audit := captureAudit(api)

		_, err := service.Start(ctx, "/meet", testUserID, testChannelID, strings.Repeat("a", MaxTopicRunes+1))

		assert.ErrorIs(t, err, ErrTopicTooLong)
		assert.Equal(t, model.AuditStatusFail, audit.Status)
	})

	t.Run("rejects malformed channel IDs", func(t *testing.T) {
		service, api, _ := newTestService(t, defaultRoom)
		audit := captureAudit(api)

		_, err := service.Start(ctx, "/meet", testUserID, "not-a-channel-id", "")

		assert.ErrorIs(t, err, ErrInvalidChannel)
		assert.Equal(t, model.AuditStatusFail, audit.Status)
	})

	t.Run("returns post creation errors", func(t *testing.T) {
		service, api, store := newTestService(t, defaultRoom)
		allowPost(api)
		store.EXPECT().GetChannelRoom(testChannelID).Return("", nil)
		api.On("CreatePost", mock.Anything).Return(nil, model.NewAppError("CreatePost", "post.create.app_error", nil, "db down", http.StatusInternalServerError)).Once()
		audit := captureAudit(api)

		_, err := service.Start(ctx, "/meet", testUserID, testChannelID, "")

		assert.ErrorContains(t, err, "failed to create post")
		assert.Equal(t, model.AuditStatusFail, audit.Status)
	})
}

func TestStartRejectsUnsafeStoredRoomURL(t *testing.T) {
	const payload = "https://meet.google.com/abc-defg-hij?x=\uFEFF[click](https://evil.example)"
	service, api, store := newTestService(t, defaultRoom)
	allowPost(api)
	store.EXPECT().GetChannelRoom(testChannelID).Return(payload, nil)
	audit := captureAudit(api)

	_, err := service.Start(&plugin.Context{}, "/meet", testUserID, testChannelID, "")

	assert.ErrorIs(t, err, ErrInvalidRoomURL)
	assert.Equal(t, model.AuditStatusFail, audit.Status)
	api.AssertNotCalled(t, "CreatePost", mock.Anything)
}

func TestFormattedPostUsesCanonicalRoomURL(t *testing.T) {
	roomURL, err := ValidateRoomURL("https://MEET.GOOGLE.COM/abc-defg-hij")
	require.NoError(t, err)

	post := formatPost(roomURL, "Weekly sync")

	assert.Equal(t, "**Google Meet: Weekly sync**\nhttps://meet.google.com/abc-defg-hij", post)
	assert.NotContains(t, post, "](")
	assert.NotContains(t, post, "\uFEFF")
}

func TestCheckCanManage(t *testing.T) {
	t.Run("allows system admins", func(t *testing.T) {
		service, api, _ := newTestService(t, defaultRoom)
		api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(true)

		require.NoError(t, service.checkCanManage(testUserID, testChannelID))
	})

	t.Run("rejects users without read permission", func(t *testing.T) {
		service, api, _ := newTestService(t, defaultRoom)
		api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(false)

		assert.ErrorIs(t, service.checkCanManage(testUserID, testChannelID), ErrForbidden)
	})

	t.Run("returns channel not found", func(t *testing.T) {
		service, api, _ := newTestService(t, defaultRoom)
		api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
		api.On("GetChannel", testChannelID).Return(nil, model.NewAppError("GetChannel", "app.channel.get.existing.app_error", nil, "", http.StatusNotFound))

		assert.ErrorIs(t, service.checkCanManage(testUserID, testChannelID), ErrChannelNotFound)
	})

	t.Run("wraps channel lookup errors", func(t *testing.T) {
		service, api, _ := newTestService(t, defaultRoom)
		api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
		api.On("GetChannel", testChannelID).Return(nil, model.NewAppError("GetChannel", "app.channel.get.existing.app_error", nil, "db down", http.StatusInternalServerError))

		err := service.checkCanManage(testUserID, testChannelID)

		assert.ErrorContains(t, err, "failed to get channel")
	})

	t.Run("rejects a public channel member without the channel_admin role", func(t *testing.T) {
		service, api, _ := newTestService(t, defaultRoom)
		api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil)
		api.On("GetChannelMember", testChannelID, testUserID).Return(&model.ChannelMember{ChannelId: testChannelID, UserId: testUserID, Roles: model.ChannelUserRoleId}, nil)

		assert.ErrorIs(t, service.checkCanManage(testUserID, testChannelID), ErrForbidden)
	})

	t.Run("rejects a public channel member with no membership record", func(t *testing.T) {
		service, api, _ := newTestService(t, defaultRoom)
		api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil)
		api.On("GetChannelMember", testChannelID, testUserID).Return(nil, model.NewAppError("GetChannelMember", "app.channel.get_member.missing.app_error", nil, "", http.StatusNotFound))

		assert.ErrorIs(t, service.checkCanManage(testUserID, testChannelID), ErrForbidden)
	})

	t.Run("wraps public channel member lookup errors", func(t *testing.T) {
		service, api, _ := newTestService(t, defaultRoom)
		api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeOpen}, nil)
		api.On("GetChannelMember", testChannelID, testUserID).Return(nil, model.NewAppError("GetChannelMember", "app.channel.get_member.app_error", nil, "db down", http.StatusInternalServerError))

		err := service.checkCanManage(testUserID, testChannelID)

		assert.ErrorContains(t, err, "failed to get channel member")
	})

	t.Run("rejects a nil channel member", func(t *testing.T) {
		service, api, _ := newTestService(t, defaultRoom)
		api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypePrivate}, nil)
		api.On("GetChannelMember", testChannelID, testUserID).Return(nil, nil)

		assert.ErrorIs(t, service.checkCanManage(testUserID, testChannelID), ErrForbidden)
	})

	t.Run("allows a private channel admin", func(t *testing.T) {
		service, api, _ := newTestService(t, defaultRoom)
		api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypePrivate}, nil)
		api.On("GetChannelMember", testChannelID, testUserID).Return(&model.ChannelMember{ChannelId: testChannelID, UserId: testUserID, Roles: model.ChannelAdminRoleId}, nil)

		require.NoError(t, service.checkCanManage(testUserID, testChannelID))
	})

	t.Run("wraps direct message participant lookup errors", func(t *testing.T) {
		service, api, _ := newTestService(t, defaultRoom)
		api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelTypeDirect}, nil)
		api.On("GetChannelMember", testChannelID, testUserID).Return(nil, model.NewAppError("GetChannelMember", "app.channel.get_member.app_error", nil, "db down", http.StatusInternalServerError))

		err := service.checkCanManage(testUserID, testChannelID)

		assert.ErrorContains(t, err, "failed to get channel member")
	})

	t.Run("rejects unsupported channel types", func(t *testing.T) {
		service, api, _ := newTestService(t, defaultRoom)
		api.On("HasPermissionTo", testUserID, model.PermissionManageSystem).Return(false)
		api.On("HasPermissionToChannel", testUserID, testChannelID, model.PermissionReadChannel).Return(true)
		api.On("GetChannel", testChannelID).Return(&model.Channel{Id: testChannelID, Type: model.ChannelType("X")}, nil)

		assert.ErrorIs(t, service.checkCanManage(testUserID, testChannelID), ErrForbidden)
	})
}
