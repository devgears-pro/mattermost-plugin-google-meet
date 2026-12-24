package kvstore

import (
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/pkg/errors"
)

// KVStore wraps the plugin's KV records so the rest of the plugin never builds keys or
// decodes values itself. Add a method here for each kind of record the plugin stores.
type KVStore interface {
	// GetChannelRoom returns a channel's Google Meet room override, or "" if none is set.
	GetChannelRoom(channelID string) (string, error)

	// SetChannelRoom stores a channel's Google Meet room override.
	SetChannelRoom(channelID, roomURL string) error

	// DeleteChannelRoom removes a channel's Google Meet room override.
	DeleteChannelRoom(channelID string) error
}

// channelRoomKeyPrefix namespaces per-channel records. Keys are capped at 150 bytes,
// so keep prefixes short.
const channelRoomKeyPrefix = "room_"

type Client struct {
	client *pluginapi.Client
}

func NewKVStore(client *pluginapi.Client) KVStore {
	return Client{
		client: client,
	}
}

func channelRoomKey(channelID string) string {
	return channelRoomKeyPrefix + channelID
}

func (kv Client) GetChannelRoom(channelID string) (string, error) {
	var roomURL string
	if err := kv.client.KV.Get(channelRoomKey(channelID), &roomURL); err != nil {
		return "", errors.Wrap(err, "failed to get channel room")
	}
	return roomURL, nil
}

func (kv Client) SetChannelRoom(channelID, roomURL string) error {
	_, err := kv.client.KV.Set(channelRoomKey(channelID), roomURL)
	return errors.Wrap(err, "failed to set channel room")
}

func (kv Client) DeleteChannelRoom(channelID string) error {
	return errors.Wrap(kv.client.KV.Delete(channelRoomKey(channelID)), "failed to delete channel room")
}
