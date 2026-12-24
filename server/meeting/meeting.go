// Package meeting holds the rules for Google Meet rooms: URL validation, resolving a
// channel's room, changing per-channel overrides, and posting meeting links. The slash
// command and the HTTP API both go through it, so they enforce the same checks.
package meeting

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/pkg/errors"

	"github.com/devgears-pro/mattermost-plugin-google-meet/server/store/kvstore"
)

var meetCodePattern = regexp.MustCompile(`^[a-z0-9]{3}-[a-z0-9]{4}-[a-z0-9]{3}$`)

const (
	meetHost            = "meet.google.com"
	maxRoomURLLength    = 2048
	MaxTopicRunes       = 300
	RoomSourceOverride  = "channel override"
	RoomSourceGlobalDef = "global default"
	auditEventStart     = "startMeeting"
	auditEventSetRoom   = "setChannelRoom"
	auditEventClearRoom = "clearChannelRoom"
	auditKeyChannelID   = "channel_id"
)

var (
	ErrInvalidRoomURL  = errors.New("invalid Google Meet URL")
	ErrInvalidChannel  = errors.New("invalid channel ID")
	ErrForbidden       = errors.New("not allowed")
	ErrNoRoom          = errors.New("no Google Meet room configured")
	ErrChannelNotFound = errors.New("channel not found")
	ErrTopicTooLong    = errors.New("topic too long")
)

// Room is the Google Meet room resolved for a channel and where it came from.
type Room struct {
	URL    string
	Source string
}

type Service struct {
	api         plugin.API
	client      *pluginapi.Client
	store       kvstore.KVStore
	defaultRoom func() string
}

// NewService builds the meeting service. defaultRoom is read on every resolution so a
// changed plugin setting applies without reactivating the plugin.
func NewService(api plugin.API, client *pluginapi.Client, store kvstore.KVStore, defaultRoom func() string) *Service {
	return &Service{api: api, client: client, store: store, defaultRoom: defaultRoom}
}

// ValidateRoomURL accepts only clean https://meet.google.com/<meeting-code> URLs and returns
// the canonical form. The meeting code has the 3-4-3 format, with lowercase letters or digits.
// Whitespace, control characters, format characters such as U+FEFF, queries, fragments,
// credentials, ports, extra paths and other hosts are rejected so stored room URLs can't
// smuggle Markdown or point users at another service.
func ValidateRoomURL(raw string) (string, error) {
	if raw == "" || len(raw) > maxRoomURLLength || !strings.HasPrefix(raw, "https://") || strings.ContainsAny(raw, "?#") {
		return "", ErrInvalidRoomURL
	}
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.IsSpace(r) {
			return "", ErrInvalidRoomURL
		}
	}

	parsed, err := url.Parse(raw)
	if err != nil || parsed.Opaque != "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.RawPath != "" {
		return "", ErrInvalidRoomURL
	}
	if parsed.Scheme != "https" || !strings.EqualFold(parsed.Host, meetHost) {
		return "", ErrInvalidRoomURL
	}
	if !strings.HasPrefix(parsed.Path, "/") || strings.Count(parsed.Path, "/") != 1 {
		return "", ErrInvalidRoomURL
	}

	code := strings.TrimPrefix(parsed.Path, "/")
	if !meetCodePattern.MatchString(code) {
		return "", ErrInvalidRoomURL
	}
	return "https://" + meetHost + "/" + code, nil
}

// Resolve returns the channel's override when present, otherwise the global default room.
func (s *Service) Resolve(channelID string) (Room, error) {
	override, err := s.store.GetChannelRoom(channelID)
	if err != nil {
		return Room{}, err
	}
	if override != "" {
		roomURL, validateErr := ValidateRoomURL(override)
		if validateErr != nil {
			return Room{}, errors.Wrap(validateErr, "stored channel room URL is invalid")
		}
		return Room{URL: roomURL, Source: RoomSourceOverride}, nil
	}

	var configured string
	if s.defaultRoom != nil {
		configured = s.defaultRoom()
	}
	if configured == "" {
		return Room{}, ErrNoRoom
	}

	roomURL, err := ValidateRoomURL(configured)
	if err != nil {
		return Room{}, errors.Wrap(err, "configured default room URL is invalid")
	}
	return Room{URL: roomURL, Source: RoomSourceGlobalDef}, nil
}

// GetRoom returns the channel's resolved room to a channel member.
func (s *Service) GetRoom(userID, channelID string) (Room, error) {
	if !model.IsValidId(channelID) {
		return Room{}, ErrInvalidChannel
	}
	if !s.client.User.HasPermissionToChannel(userID, channelID, model.PermissionReadChannel) {
		return Room{}, ErrForbidden
	}
	return s.Resolve(channelID)
}

// Start posts the channel's Meet link (with an optional topic) and returns the meeting URL.
func (s *Service) Start(c *plugin.Context, path, userID, channelID, topic string) (string, error) {
	if c == nil {
		c = &plugin.Context{}
	}
	auditRec := plugin.MakeAuditRecordWithContext(auditEventStart, model.AuditStatusFail, c, userID, path)
	defer s.api.LogAuditRec(auditRec)

	if !model.IsValidId(channelID) {
		return "", ErrInvalidChannel
	}
	model.AddEventParameterToAuditRec(auditRec, auditKeyChannelID, channelID)

	topic = normalizeTopic(topic)
	if utf8.RuneCountInString(topic) > MaxTopicRunes {
		return "", ErrTopicTooLong
	}

	if !s.client.User.HasPermissionToChannel(userID, channelID, model.PermissionCreatePost) {
		return "", ErrForbidden
	}
	if _, err := s.client.Channel.Get(channelID); err != nil {
		if errors.Is(err, pluginapi.ErrNotFound) {
			return "", ErrChannelNotFound
		}
		return "", errors.Wrap(err, "failed to get channel")
	}

	room, err := s.Resolve(channelID)
	if err != nil {
		return "", err
	}

	post := &model.Post{
		ChannelId: channelID,
		UserId:    userID,
		Message:   formatPost(room.URL, topic),
	}
	if _, appErr := s.api.CreatePost(post); appErr != nil {
		return "", errors.Wrap(appErr, "failed to create post")
	}

	auditRec.Success()
	return room.URL, nil
}

// SetRoom validates and stores a channel's room override, returning the normalized URL.
func (s *Service) SetRoom(c *plugin.Context, path, userID, channelID, roomURL string) (string, error) {
	if c == nil {
		c = &plugin.Context{}
	}
	auditRec := plugin.MakeAuditRecordWithContext(auditEventSetRoom, model.AuditStatusFail, c, userID, path)
	defer s.api.LogAuditRec(auditRec)

	if !model.IsValidId(channelID) {
		return "", ErrInvalidChannel
	}
	model.AddEventParameterToAuditRec(auditRec, auditKeyChannelID, channelID)

	normalized, err := ValidateRoomURL(roomURL)
	if err != nil {
		return "", err
	}

	if err := s.checkCanManage(userID, channelID); err != nil {
		return "", err
	}
	if err := s.store.SetChannelRoom(channelID, normalized); err != nil {
		return "", err
	}

	auditRec.Success()
	return normalized, nil
}

// ClearRoom removes a channel's room override.
func (s *Service) ClearRoom(c *plugin.Context, path, userID, channelID string) error {
	if c == nil {
		c = &plugin.Context{}
	}
	auditRec := plugin.MakeAuditRecordWithContext(auditEventClearRoom, model.AuditStatusFail, c, userID, path)
	defer s.api.LogAuditRec(auditRec)

	if !model.IsValidId(channelID) {
		return ErrInvalidChannel
	}
	model.AddEventParameterToAuditRec(auditRec, auditKeyChannelID, channelID)

	if err := s.checkCanManage(userID, channelID); err != nil {
		return err
	}
	if err := s.store.DeleteChannelRoom(channelID); err != nil {
		return err
	}

	auditRec.Success()
	return nil
}

// checkCanManage allows system admins, channel admins (members with the channel_admin role)
// in public and private channels, and any participant in direct and group messages. Team
// admins do not get room management unless they are system admins or channel admins.
func (s *Service) checkCanManage(userID, channelID string) error {
	if s.client.User.HasPermissionTo(userID, model.PermissionManageSystem) {
		return nil
	}
	if !s.client.User.HasPermissionToChannel(userID, channelID, model.PermissionReadChannel) {
		return ErrForbidden
	}

	channel, err := s.client.Channel.Get(channelID)
	if err != nil {
		if errors.Is(err, pluginapi.ErrNotFound) {
			return ErrChannelNotFound
		}
		return errors.Wrap(err, "failed to get channel")
	}

	switch channel.Type {
	case model.ChannelTypeOpen, model.ChannelTypePrivate:
		member, memberErr := s.client.Channel.GetMember(channelID, userID)
		if memberErr != nil {
			if errors.Is(memberErr, pluginapi.ErrNotFound) {
				return ErrForbidden
			}
			return errors.Wrap(memberErr, "failed to get channel member")
		}
		if member == nil || !slices.Contains(strings.Fields(member.Roles), model.ChannelAdminRoleId) {
			return ErrForbidden
		}
	case model.ChannelTypeDirect, model.ChannelTypeGroup:
		if _, memberErr := s.client.Channel.GetMember(channelID, userID); memberErr != nil {
			if errors.Is(memberErr, pluginapi.ErrNotFound) {
				return ErrForbidden
			}
			return errors.Wrap(memberErr, "failed to get channel member")
		}
	default:
		return ErrForbidden
	}

	return nil
}

func normalizeTopic(topic string) string {
	return strings.Join(strings.Fields(topic), " ")
}

func formatPost(roomURL, topic string) string {
	if topic == "" {
		return fmt.Sprintf("**Google Meet**\n%s", roomURL)
	}
	return fmt.Sprintf("**Google Meet: %s**\n%s", topic, roomURL)
}
