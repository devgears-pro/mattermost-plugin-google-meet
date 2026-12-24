package kvstore

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest/mock"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestKVStore(t *testing.T) (KVStore, *plugintest.API) {
	t.Helper()
	api := &plugintest.API{}
	t.Cleanup(func() { api.AssertExpectations(t) })
	return NewKVStore(pluginapi.NewClient(api, &plugintest.Driver{})), api
}

func TestOAuthToken(t *testing.T) {
	encrypted := []byte{0x01, 0x02, 0x03, 0x04}

	t.Run("stores and reads the encrypted token under oauth_record", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVSetWithOptions", "oauth_record", encrypted, model.PluginKVSetOptions{}).Return(true, nil).Once()
		api.On("KVGet", "oauth_record").Return(encrypted, nil).Once()

		require.NoError(t, store.SetOAuthToken(encrypted))
		got, err := store.GetOAuthToken()

		require.NoError(t, err)
		assert.Equal(t, encrypted, got)
	})

	t.Run("returns nil when no token is stored", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVGet", "oauth_record").Return(nil, nil).Once()

		got, err := store.GetOAuthToken()

		require.NoError(t, err)
		assert.Nil(t, got)
	})

	t.Run("deletes the token", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVSetWithOptions", "oauth_record", mock.MatchedBy(func(value []byte) bool {
			return value == nil
		}), model.PluginKVSetOptions{}).Return(true, nil).Once()

		require.NoError(t, store.DeleteOAuthToken())
	})

	t.Run("propagates KVGet errors", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVGet", "oauth_record").Return(nil, model.NewAppError("KVGet", "plugin.kv.get.app_error", nil, "db down", http.StatusInternalServerError)).Once()

		_, err := store.GetOAuthToken()

		require.Error(t, err)
		assert.ErrorContains(t, err, "failed to get Google OAuth token")
	})

	t.Run("propagates KVSet errors", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVSetWithOptions", "oauth_record", encrypted, model.PluginKVSetOptions{}).Return(false, model.NewAppError("KVSet", "plugin.kv.set.app_error", nil, "db down", http.StatusInternalServerError)).Once()

		err := store.SetOAuthToken(encrypted)

		require.Error(t, err)
		assert.ErrorContains(t, err, "failed to set Google OAuth token")
	})
}

func TestCalendarID(t *testing.T) {
	const calendarID = "abc123@group.calendar.google.com"

	t.Run("stores and reads the calendar ID under calendar_id", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVSetWithOptions", "calendar_id", []byte(`"`+calendarID+`"`), model.PluginKVSetOptions{}).Return(true, nil).Once()
		api.On("KVGet", "calendar_id").Return([]byte(`"`+calendarID+`"`), nil).Once()

		require.NoError(t, store.SetCalendarID(calendarID))
		got, err := store.GetCalendarID()

		require.NoError(t, err)
		assert.Equal(t, calendarID, got)
	})

	t.Run("returns empty when no calendar ID is stored", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVGet", "calendar_id").Return(nil, nil).Once()

		got, err := store.GetCalendarID()

		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("deletes the calendar ID", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVSetWithOptions", "calendar_id", mock.MatchedBy(func(value []byte) bool {
			return value == nil
		}), model.PluginKVSetOptions{}).Return(true, nil).Once()

		require.NoError(t, store.DeleteCalendarID())
	})

	t.Run("propagates errors", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVGet", "calendar_id").Return(nil, model.NewAppError("KVGet", "plugin.kv.get.app_error", nil, "db down", http.StatusInternalServerError)).Once()
		api.On("KVSetWithOptions", "calendar_id", []byte(`"`+calendarID+`"`), model.PluginKVSetOptions{}).Return(false, model.NewAppError("KVSet", "plugin.kv.set.app_error", nil, "db down", http.StatusInternalServerError)).Once()

		_, getErr := store.GetCalendarID()
		setErr := store.SetCalendarID(calendarID)

		assert.ErrorContains(t, getErr, "failed to get Google Calendar ID")
		assert.ErrorContains(t, setErr, "failed to set Google Calendar ID")
	})
}

func TestOAuthState(t *testing.T) {
	state := OAuthState{
		StateHash: "hash-value",
		UserID:    "user-id",
		ExpiresAt: time.Date(2026, 12, 24, 12, 10, 0, 0, time.UTC),
	}

	t.Run("stores and reads the state under oauth_state", func(t *testing.T) {
		store, api := newTestKVStore(t)
		encoded := []byte(`{"state_hash":"hash-value","user_id":"user-id","expires_at":"2026-12-24T12:10:00Z"}`)
		api.On("KVSetWithOptions", "oauth_state", encoded, model.PluginKVSetOptions{}).Return(true, nil).Once()
		api.On("KVGet", "oauth_state").Return(encoded, nil).Once()

		require.NoError(t, store.SetOAuthState(state))
		got, err := store.GetOAuthState()

		require.NoError(t, err)
		assert.Equal(t, state, got)
	})

	t.Run("returns zero state when none is stored", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVGet", "oauth_state").Return(nil, nil).Once()

		got, err := store.GetOAuthState()

		require.NoError(t, err)
		assert.Equal(t, OAuthState{}, got)
	})

	t.Run("deletes the state", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVSetWithOptions", "oauth_state", mock.MatchedBy(func(value []byte) bool {
			return value == nil
		}), model.PluginKVSetOptions{}).Return(true, nil).Once()

		require.NoError(t, store.DeleteOAuthState())
	})

	t.Run("propagates errors", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVGet", "oauth_state").Return(nil, model.NewAppError("KVGet", "plugin.kv.get.app_error", nil, "db down", http.StatusInternalServerError)).Once()

		_, err := store.GetOAuthState()

		assert.ErrorContains(t, err, "failed to get OAuth state")
	})
}

func TestCleanupLegacyRoomKeys(t *testing.T) {
	deleteValue := mock.MatchedBy(func(value []byte) bool {
		return value == nil
	})

	t.Run("deletes only room_ keys without reading values", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVListWithOptions", 0, legacyCleanupPageSize, model.PluginKVListOptions{Prefix: legacyRoomKeyPrefix}).
			Return([]string{"room_channel-1", "calendar_id", "room_channel-2"}, nil).Once()
		api.On("KVSetWithOptions", "room_channel-1", deleteValue, model.PluginKVSetOptions{}).Return(true, nil).Once()
		api.On("KVSetWithOptions", "room_channel-2", deleteValue, model.PluginKVSetOptions{}).Return(true, nil).Once()

		deleted, failed := store.CleanupLegacyRoomKeys()

		assert.Equal(t, 2, deleted)
		assert.Equal(t, 0, failed)
		api.AssertNotCalled(t, "KVGet", mock.Anything)
		api.AssertNotCalled(t, "KVSetWithOptions", "calendar_id", mock.Anything, mock.Anything)
	})

	t.Run("pages through legacy keys before deleting", func(t *testing.T) {
		store, api := newTestKVStore(t)
		firstPage := make([]string, legacyCleanupPageSize)
		for i := range firstPage {
			firstPage[i] = fmt.Sprintf("room_channel-%03d", i)
		}
		api.On("KVListWithOptions", 0, legacyCleanupPageSize, model.PluginKVListOptions{Prefix: legacyRoomKeyPrefix}).
			Return(firstPage, nil).Once()
		api.On("KVListWithOptions", 1, legacyCleanupPageSize, model.PluginKVListOptions{Prefix: legacyRoomKeyPrefix}).
			Return([]string{"room_channel-last"}, nil).Once()
		api.On("KVSetWithOptions",
			mock.MatchedBy(func(key string) bool { return strings.HasPrefix(key, legacyRoomKeyPrefix) }),
			deleteValue,
			model.PluginKVSetOptions{},
		).Return(true, nil)

		deleted, failed := store.CleanupLegacyRoomKeys()

		assert.Equal(t, legacyCleanupPageSize+1, deleted)
		assert.Equal(t, 0, failed)
		api.AssertNumberOfCalls(t, "KVSetWithOptions", legacyCleanupPageSize+1)
	})

	t.Run("returns an empty cleanup when no legacy keys exist", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVListWithOptions", 0, legacyCleanupPageSize, model.PluginKVListOptions{Prefix: legacyRoomKeyPrefix}).
			Return([]string{}, nil).Once()

		deleted, failed := store.CleanupLegacyRoomKeys()

		assert.Equal(t, 0, deleted)
		assert.Equal(t, 0, failed)
	})

	t.Run("counts failed deletions and continues", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVListWithOptions", 0, legacyCleanupPageSize, model.PluginKVListOptions{Prefix: legacyRoomKeyPrefix}).
			Return([]string{"room_channel-1", "room_channel-2"}, nil).Once()
		api.On("KVSetWithOptions", "room_channel-1", deleteValue, model.PluginKVSetOptions{}).Return(true, nil).Once()
		api.On("KVSetWithOptions", "room_channel-2", deleteValue, model.PluginKVSetOptions{}).
			Return(false, model.NewAppError("KVSet", "plugin.kv.set.app_error", nil, "db down", http.StatusInternalServerError)).Once()

		deleted, failed := store.CleanupLegacyRoomKeys()

		assert.Equal(t, 1, deleted)
		assert.Equal(t, 1, failed)
	})

	t.Run("counts a listing failure without deleting anything", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVListWithOptions", 0, legacyCleanupPageSize, model.PluginKVListOptions{Prefix: legacyRoomKeyPrefix}).
			Return([]string(nil), model.NewAppError("KVList", "plugin.kv.list.app_error", nil, "db down", http.StatusInternalServerError)).Once()

		deleted, failed := store.CleanupLegacyRoomKeys()

		assert.Equal(t, 0, deleted)
		assert.Equal(t, 1, failed)
		api.AssertNotCalled(t, "KVSetWithOptions", mock.Anything, mock.Anything, mock.Anything)
	})
}
