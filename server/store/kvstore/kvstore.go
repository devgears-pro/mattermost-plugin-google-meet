package kvstore

import (
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/pkg/errors"
)

// OAuthState is the one-time CSRF state record stored between `/meet connect` and the OAuth
// callback. Only the SHA-256 hash of the state is stored.
type OAuthState struct {
	StateHash string    `json:"state_hash"`
	UserID    string    `json:"user_id"`
	ExpiresAt time.Time `json:"expires_at"`
}

// KVStore wraps the plugin's KV records so the rest of the plugin never builds keys or
// decodes values itself. Add a method here for each kind of record the plugin stores.
type KVStore interface {
	// GetOAuthToken returns the encrypted shared Google OAuth token record, or nil if none is stored.
	GetOAuthToken() ([]byte, error)

	// SetOAuthToken stores the encrypted shared Google OAuth token record.
	SetOAuthToken(token []byte) error

	// DeleteOAuthToken removes the stored shared Google OAuth token record.
	DeleteOAuthToken() error

	// GetCalendarID returns the shared account's secondary calendar ID, or "" if none is stored.
	GetCalendarID() (string, error)

	// SetCalendarID stores the shared account's secondary calendar ID.
	SetCalendarID(calendarID string) error

	// DeleteCalendarID removes the stored secondary calendar ID.
	DeleteCalendarID() error

	// GetOAuthState returns the pending OAuth state record, or the zero value if none is stored.
	GetOAuthState() (OAuthState, error)

	// SetOAuthState stores the pending OAuth state record.
	SetOAuthState(state OAuthState) error

	// DeleteOAuthState removes the pending OAuth state record.
	DeleteOAuthState() error

	// CleanupLegacyRoomKeys removes legacy v0.1.x per-channel `room_*` KV records.
	// It returns the number of deleted records and the number of failed operations
	// (a listing failure counts as one failure). It never returns or logs record values.
	CleanupLegacyRoomKeys() (deleted, failed int)
}

// Keys are capped at 150 bytes, so keep names short and descriptive.
const (
	oauthRecordKey        = "oauth_record"
	calendarIDKey         = "calendar_id"
	oauthStateKey         = "oauth_state"
	legacyRoomKeyPrefix   = "room_"
	legacyCleanupPageSize = 100
)

type Client struct {
	client *pluginapi.Client
}

func NewKVStore(client *pluginapi.Client) KVStore {
	return Client{
		client: client,
	}
}

func (kv Client) GetOAuthToken() ([]byte, error) {
	var token []byte
	if err := kv.client.KV.Get(oauthRecordKey, &token); err != nil {
		return nil, errors.Wrap(err, "failed to get Google OAuth token")
	}
	return token, nil
}

func (kv Client) SetOAuthToken(token []byte) error {
	_, err := kv.client.KV.Set(oauthRecordKey, token)
	return errors.Wrap(err, "failed to set Google OAuth token")
}

func (kv Client) DeleteOAuthToken() error {
	return errors.Wrap(kv.client.KV.Delete(oauthRecordKey), "failed to delete Google OAuth token")
}

func (kv Client) GetCalendarID() (string, error) {
	var calendarID string
	if err := kv.client.KV.Get(calendarIDKey, &calendarID); err != nil {
		return "", errors.Wrap(err, "failed to get Google Calendar ID")
	}
	return calendarID, nil
}

func (kv Client) SetCalendarID(calendarID string) error {
	_, err := kv.client.KV.Set(calendarIDKey, calendarID)
	return errors.Wrap(err, "failed to set Google Calendar ID")
}

func (kv Client) DeleteCalendarID() error {
	return errors.Wrap(kv.client.KV.Delete(calendarIDKey), "failed to delete Google Calendar ID")
}

func (kv Client) GetOAuthState() (OAuthState, error) {
	var state OAuthState
	if err := kv.client.KV.Get(oauthStateKey, &state); err != nil {
		return OAuthState{}, errors.Wrap(err, "failed to get OAuth state")
	}
	return state, nil
}

func (kv Client) SetOAuthState(state OAuthState) error {
	_, err := kv.client.KV.Set(oauthStateKey, state)
	return errors.Wrap(err, "failed to set OAuth state")
}

func (kv Client) DeleteOAuthState() error {
	return errors.Wrap(kv.client.KV.Delete(oauthStateKey), "failed to delete OAuth state")
}

// CleanupLegacyRoomKeys removes legacy v0.1.x per-channel room_* KV records on activation.
// It lists only keys with the legacy prefix and deletes them without reading their values.
func (kv Client) CleanupLegacyRoomKeys() (deleted, failed int) {
	var keys []string
	for page := 0; ; page++ {
		batch, err := kv.client.KV.ListKeys(page, legacyCleanupPageSize, pluginapi.WithPrefix(legacyRoomKeyPrefix))
		if err != nil {
			failed++
			break
		}
		for _, key := range batch {
			if strings.HasPrefix(key, legacyRoomKeyPrefix) {
				keys = append(keys, key)
			}
		}
		if len(batch) < legacyCleanupPageSize {
			break
		}
	}

	for _, key := range keys {
		if err := kv.client.KV.Delete(key); err != nil {
			failed++
			continue
		}
		deleted++
	}
	return deleted, failed
}
