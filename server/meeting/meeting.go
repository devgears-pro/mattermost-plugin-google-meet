// Package meeting holds the rules for creating Google Meet links: URL validation, OAuth
// connection of the shared Google account, Calendar event creation, attendee collection,
// permission checks and posting the meeting link. The slash command and the HTTP API both go
// through it, so they enforce the same checks.
package meeting

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/pkg/errors"

	"github.com/devgears-pro/mattermost-plugin-google-meet/server/google"
	"github.com/devgears-pro/mattermost-plugin-google-meet/server/secrets"
	"github.com/devgears-pro/mattermost-plugin-google-meet/server/store/kvstore"
)

var meetCodePattern = regexp.MustCompile(`^[a-z0-9]{3}-[a-z0-9]{4}-[a-z0-9]{3}$`)

const (
	PluginID             = "pro.devgears.google-meet"
	OAuthCallbackPath    = "/plugins/" + PluginID + "/api/v1/oauth/callback"
	NotConfiguredMessage = "Google Meet is not configured. Please contact your system administrator."

	meetHost             = "meet.google.com"
	maxMeetURLLength     = 2048
	oauthStateTTL        = 10 * time.Minute
	tokenRefreshSkew     = 5 * time.Minute
	googleCallTimeout    = 30 * time.Second
	defaultHTTPTimeout   = 20 * time.Second
	membersPageSize      = 200
	userBatchSize        = 100
	maxOAuthStateLength  = 128
	auditEventStart      = "startMeeting"
	auditEventConnect    = "connectGoogleAccount"
	auditEventDisconnect = "disconnectGoogleAccount"
	auditEventCallback   = "oauthCallback"
	auditKeyChannelID    = "channel_id"
)

var (
	ErrInvalidMeetURL      = errors.New("invalid Google Meet URL")
	ErrInvalidChannel      = errors.New("invalid channel ID")
	ErrForbidden           = errors.New("not allowed")
	ErrChannelNotFound     = errors.New("channel not found")
	ErrNotConfigured       = errors.New("google meet is not configured")
	ErrInvalidMeetingURL   = errors.New("meeting URL returned by Google is invalid")
	ErrOAuthDenied         = errors.New("google authorization was cancelled")
	ErrInvalidOAuthState   = errors.New("invalid OAuth state")
	ErrOAuthCallbackFailed = errors.New("google OAuth callback failed")
)

// Config is a snapshot of the plugin and site settings needed by the service. The service reads
// it on every call so changed plugin settings apply without reactivating the plugin.
type Config struct {
	ClientID      string
	ClientSecret  string
	EncryptionKey string
	SiteURL       string
}

// Option configures a Service. Tests use it to point at mock Google HTTP endpoints and a fixed
// clock. Production uses the defaults.
type Option func(*Service)

// WithHTTPClient sets the HTTP client used for Google requests.
func WithHTTPClient(httpClient *http.Client) Option {
	return func(s *Service) {
		s.httpClient = httpClient
	}
}

// WithGoogleEndpoints overrides the Google OAuth and Calendar API endpoints.
func WithGoogleEndpoints(authURL, tokenURL, calendarBaseURL string) Option {
	return func(s *Service) {
		s.authURL = authURL
		s.tokenURL = tokenURL
		s.calendarBaseURL = calendarBaseURL
	}
}

// WithClock overrides the service clock.
func WithClock(now func() time.Time) Option {
	return func(s *Service) {
		if now != nil {
			s.now = now
		}
	}
}

// WithRetryDelay overrides the delay between Google Calendar conference status polls.
func WithRetryDelay(delay time.Duration) Option {
	return func(s *Service) {
		s.retryDelay = delay
	}
}

type Service struct {
	api             plugin.API
	client          *pluginapi.Client
	store           kvstore.KVStore
	config          func() Config
	httpClient      *http.Client
	authURL         string
	tokenURL        string
	calendarBaseURL string
	now             func() time.Time
	retryDelay      time.Duration
	tokenLock       sync.Mutex
}

// NewService builds the meeting service. config is read on every call so changes apply without
// reactivating the plugin.
func NewService(api plugin.API, client *pluginapi.Client, store kvstore.KVStore, config func() Config, opts ...Option) *Service {
	service := &Service{
		api:             api,
		client:          client,
		store:           store,
		config:          config,
		httpClient:      &http.Client{Timeout: defaultHTTPTimeout},
		authURL:         google.OAuthAuthEndpoint,
		tokenURL:        google.OAuthExchangeEndpoint,
		calendarBaseURL: google.CalendarAPIBaseURL,
		now:             time.Now,
		retryDelay:      400 * time.Millisecond,
	}
	for _, opt := range opts {
		opt(service)
	}
	return service
}

func (s *Service) settings() Config {
	if s.config == nil {
		return Config{}
	}
	return s.config()
}

func (s *Service) requireConfig() (Config, error) {
	cfg := s.settings()
	if cfg.ClientID == "" || cfg.ClientSecret == "" || cfg.EncryptionKey == "" {
		return Config{}, ErrNotConfigured
	}
	if _, err := secrets.ParseKey(cfg.EncryptionKey); err != nil {
		return Config{}, ErrNotConfigured
	}
	return cfg, nil
}

func (s *Service) oauthClient(cfg Config, redirectURI string) *google.OAuthClient {
	return &google.OAuthClient{
		ClientID:      cfg.ClientID,
		ClientSecret:  cfg.ClientSecret,
		RedirectURI:   redirectURI,
		AuthEndpoint:  s.authURL,
		TokenEndpoint: s.tokenURL,
		HTTPClient:    s.httpClient,
		Now:           s.now,
	}
}

func (s *Service) calendarClient() *google.CalendarClient {
	return &google.CalendarClient{
		BaseURL:    s.calendarBaseURL,
		HTTPClient: s.httpClient,
		RetryDelay: s.retryDelay,
	}
}

// ValidateMeetURL accepts only clean https://meet.google.com/<meeting-code> URLs and returns
// the canonical form. The meeting code has the 3-4-3 format, with lowercase letters or digits.
// Whitespace, control characters, format characters such as U+FEFF, queries, fragments,
// credentials, ports, extra paths and other hosts are rejected.
func ValidateMeetURL(raw string) (string, error) {
	if raw == "" || len(raw) > maxMeetURLLength || !strings.HasPrefix(raw, "https://") || strings.ContainsAny(raw, "?#") {
		return "", ErrInvalidMeetURL
	}
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.IsSpace(r) {
			return "", ErrInvalidMeetURL
		}
	}

	parsed, err := url.Parse(raw)
	if err != nil || parsed.Opaque != "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.RawPath != "" {
		return "", ErrInvalidMeetURL
	}
	if parsed.Scheme != "https" || !strings.EqualFold(parsed.Host, meetHost) {
		return "", ErrInvalidMeetURL
	}
	if !strings.HasPrefix(parsed.Path, "/") || strings.Count(parsed.Path, "/") != 1 {
		return "", ErrInvalidMeetURL
	}

	code := strings.TrimPrefix(parsed.Path, "/")
	if !meetCodePattern.MatchString(code) {
		return "", ErrInvalidMeetURL
	}
	return "https://" + meetHost + "/" + code, nil
}

// Start creates a new Google Meet link on the shared account's secondary calendar, posts it in
// the channel as the requesting user and returns the validated URL.
func (s *Service) Start(c *plugin.Context, path, userID, channelID string) (string, error) {
	if c == nil {
		c = &plugin.Context{}
	}
	auditRec := plugin.MakeAuditRecordWithContext(auditEventStart, model.AuditStatusFail, c, userID, path)
	defer s.api.LogAuditRec(auditRec)

	if !model.IsValidId(channelID) {
		return "", ErrInvalidChannel
	}
	model.AddEventParameterToAuditRec(auditRec, auditKeyChannelID, channelID)

	if !s.client.User.HasPermissionToChannel(userID, channelID, model.PermissionCreatePost) {
		return "", ErrForbidden
	}
	if _, err := s.client.Channel.Get(channelID); err != nil {
		if errors.Is(err, pluginapi.ErrNotFound) {
			return "", ErrChannelNotFound
		}
		return "", errors.Wrap(err, "failed to get channel")
	}

	ctx, cancel := context.WithTimeout(context.Background(), googleCallTimeout)
	defer cancel()

	accessToken, err := s.getAccessToken(ctx, false)
	if err != nil {
		return "", s.handleStartAuthError(userID, channelID, err)
	}

	calendarID, err := s.store.GetCalendarID()
	if err != nil {
		return "", errors.Wrap(err, "failed to load Google Calendar ID")
	}
	if calendarID == "" {
		s.sendNotConfiguredEphemeral(userID, channelID)
		return "", ErrNotConfigured
	}

	attendees, err := s.collectAttendeeEmails(channelID)
	if err != nil {
		return "", err
	}

	meetingURL, err := s.calendarClient().InsertMeeting(ctx, accessToken, calendarID, attendees, s.now())
	if err != nil && errors.Is(err, google.ErrUnauthorized) {
		accessToken, err = s.getAccessToken(ctx, true)
		if err != nil {
			return "", s.handleStartAuthError(userID, channelID, err)
		}
		meetingURL, err = s.calendarClient().InsertMeeting(ctx, accessToken, calendarID, attendees, s.now())
	}
	if err != nil {
		return "", errors.Wrap(err, "failed to create Google Calendar event")
	}

	validatedURL, err := ValidateMeetURL(meetingURL)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidMeetingURL, err)
	}

	post := &model.Post{
		ChannelId: channelID,
		UserId:    userID,
		Message:   formatPost(validatedURL),
	}
	if _, appErr := s.api.CreatePost(post); appErr != nil {
		return "", errors.Wrap(appErr, "failed to create post")
	}

	auditRec.Success()
	return validatedURL, nil
}

func (s *Service) handleStartAuthError(userID, channelID string, err error) error {
	if errors.Is(err, ErrNotConfigured) {
		s.sendNotConfiguredEphemeral(userID, channelID)
	}
	return err
}

func (s *Service) sendNotConfiguredEphemeral(userID, channelID string) {
	s.api.SendEphemeralPost(userID, &model.Post{
		ChannelId: channelID,
		Message:   NotConfiguredMessage,
	})
}

func (s *Service) collectAttendeeEmails(channelID string) ([]string, error) {
	seen := make(map[string]struct{})
	emails := make([]string, 0)

	for page := 0; ; page++ {
		members, err := s.client.Channel.ListMembers(channelID, page, membersPageSize)
		if err != nil {
			return nil, errors.Wrap(err, "failed to list channel members")
		}
		if len(members) == 0 {
			break
		}

		userIDs := make([]string, 0, len(members))
		for _, member := range members {
			if member == nil || !model.IsValidId(member.UserId) {
				continue
			}
			userIDs = append(userIDs, member.UserId)
		}

		for start := 0; start < len(userIDs); start += userBatchSize {
			end := min(start+userBatchSize, len(userIDs))
			users, err := s.client.User.ListByUserIDs(userIDs[start:end])
			if err != nil {
				return nil, errors.Wrap(err, "failed to get channel member profiles")
			}
			for _, user := range users {
				if user == nil {
					continue
				}
				email := strings.ToLower(strings.TrimSpace(user.Email))
				if email == "" || !model.IsValidEmail(email) {
					continue
				}
				if _, ok := seen[email]; ok {
					continue
				}
				seen[email] = struct{}{}
				emails = append(emails, email)
			}
		}

		if len(members) < membersPageSize {
			break
		}
	}

	return emails, nil
}

func (s *Service) loadToken(cfg Config) (*google.Token, error) {
	key, err := secrets.ParseKey(cfg.EncryptionKey)
	if err != nil {
		return nil, ErrNotConfigured
	}
	encrypted, err := s.store.GetOAuthToken()
	if err != nil {
		return nil, errors.Wrap(err, "failed to load Google OAuth token")
	}
	if len(encrypted) == 0 {
		return nil, ErrNotConfigured
	}

	plaintext, err := secrets.Decrypt(key, encrypted)
	if err != nil {
		s.api.LogError("Stored Google OAuth token cannot be decrypted; clearing it")
		s.clearStoredToken()
		return nil, ErrNotConfigured
	}

	token, err := google.DecodeToken(plaintext)
	if err != nil {
		s.api.LogError("Stored Google OAuth token is invalid; clearing it")
		s.clearStoredToken()
		return nil, ErrNotConfigured
	}
	if token.AccessToken == "" && token.RefreshToken == "" {
		s.api.LogError("Stored Google OAuth token is empty; clearing it")
		s.clearStoredToken()
		return nil, ErrNotConfigured
	}
	return token, nil
}

func (s *Service) saveToken(cfg Config, token *google.Token) error {
	key, err := secrets.ParseKey(cfg.EncryptionKey)
	if err != nil {
		return ErrNotConfigured
	}
	plaintext, err := google.EncodeToken(token)
	if err != nil {
		return errors.Wrap(err, "failed to encode Google OAuth token")
	}
	encrypted, err := secrets.Encrypt(key, plaintext)
	if err != nil {
		return errors.Wrap(err, "failed to encrypt Google OAuth token")
	}
	if err = s.store.SetOAuthToken(encrypted); err != nil {
		return errors.Wrap(err, "failed to store Google OAuth token")
	}
	return nil
}

func (s *Service) clearStoredToken() {
	if err := s.store.DeleteOAuthToken(); err != nil {
		s.api.LogError("Failed to clear stored Google OAuth token", "error", err.Error())
	}
	if err := s.store.DeleteCalendarID(); err != nil {
		s.api.LogError("Failed to clear stored Google Calendar ID", "error", err.Error())
	}
}

func (s *Service) getAccessToken(ctx context.Context, forceRefresh bool) (string, error) {
	s.tokenLock.Lock()
	defer s.tokenLock.Unlock()

	cfg, err := s.requireConfig()
	if err != nil {
		return "", err
	}
	token, err := s.loadToken(cfg)
	if err != nil {
		return "", err
	}
	if !forceRefresh && !token.NeedsRefresh(s.now(), tokenRefreshSkew) {
		return token.AccessToken, nil
	}
	if token.RefreshToken == "" {
		s.api.LogError("Stored Google OAuth token has no refresh token; clearing it")
		s.clearStoredToken()
		return "", ErrNotConfigured
	}

	refreshed, err := s.oauthClient(cfg, "").Refresh(ctx, token.RefreshToken)
	if err != nil {
		if errors.Is(err, google.ErrInvalidGrant) {
			s.api.LogError("Google OAuth refresh token is invalid; clearing stored token", "error", err.Error())
			s.clearStoredToken()
			return "", ErrNotConfigured
		}
		return "", errors.Wrap(err, "failed to refresh Google access token")
	}
	if err := s.saveToken(cfg, refreshed); err != nil {
		return "", err
	}
	return refreshed.AccessToken, nil
}

func formatPost(meetingURL string) string {
	return fmt.Sprintf("**Google Meet**\n%s", meetingURL)
}
