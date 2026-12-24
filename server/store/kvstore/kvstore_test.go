package kvstore

import (
	"net/http"
	"testing"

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

func TestChannelRoom(t *testing.T) {
	channelID := model.NewId()
	key := "room_" + channelID
	roomURL := "https://meet.google.com/abc-defg-hij"

	t.Run("stores and reads the room under the room_ prefix", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVSetWithOptions", key, []byte(`"`+roomURL+`"`), model.PluginKVSetOptions{}).Return(true, nil).Once()
		api.On("KVGet", key).Return([]byte(`"`+roomURL+`"`), nil).Once()

		require.NoError(t, store.SetChannelRoom(channelID, roomURL))
		got, err := store.GetChannelRoom(channelID)

		require.NoError(t, err)
		assert.Equal(t, roomURL, got)
	})

	t.Run("returns an empty room when no override is stored", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVGet", key).Return(nil, nil).Once()

		got, err := store.GetChannelRoom(channelID)

		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("deletes the override", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVSetWithOptions", key, mock.MatchedBy(func(value []byte) bool {
			return value == nil
		}), model.PluginKVSetOptions{}).Return(true, nil).Once()

		require.NoError(t, store.DeleteChannelRoom(channelID))
	})

	t.Run("propagates KVGet errors", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVGet", key).Return(nil, model.NewAppError("KVGet", "plugin.kv.get.app_error", nil, "db down", http.StatusInternalServerError)).Once()

		_, err := store.GetChannelRoom(channelID)

		require.Error(t, err)
		assert.ErrorContains(t, err, "failed to get channel room")
	})

	t.Run("propagates KVSet errors", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVSetWithOptions", key, mock.Anything, model.PluginKVSetOptions{}).Return(false, model.NewAppError("KVSet", "plugin.kv.set.app_error", nil, "db down", http.StatusInternalServerError)).Once()

		err := store.SetChannelRoom(channelID, roomURL)

		require.Error(t, err)
		assert.ErrorContains(t, err, "failed to set channel room")
	})

	t.Run("propagates KVDelete errors", func(t *testing.T) {
		store, api := newTestKVStore(t)
		api.On("KVSetWithOptions", key, mock.Anything, model.PluginKVSetOptions{}).Return(false, model.NewAppError("KVSet", "plugin.kv.set.app_error", nil, "db down", http.StatusInternalServerError)).Once()

		err := store.DeleteChannelRoom(channelID)

		require.Error(t, err)
		assert.ErrorContains(t, err, "failed to delete channel room")
	})
}
