package meeting

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/pkg/errors"

	"github.com/devgears-pro/mattermost-plugin-google-meet/server/store/kvstore"
)

func (s *Service) redirectURI(cfg Config) (string, error) {
	siteURL := strings.TrimSpace(cfg.SiteURL)
	if siteURL == "" {
		return "", errors.New("Mattermost Site URL is not configured")
	}

	parsed, err := url.Parse(siteURL)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("Mattermost Site URL is invalid")
	}
	if parsed.Scheme != "https" {
		host := strings.ToLower(parsed.Hostname())
		if parsed.Scheme != "http" || (host != "localhost" && host != "127.0.0.1" && host != "::1") {
			return "", errors.New("Mattermost Site URL must use https")
		}
	}

	return strings.TrimRight(siteURL, "/") + OAuthCallbackPath, nil
}

// Connect returns the Google OAuth consent URL for a system admin. The one-time CSRF state is
// stored as a SHA-256 hash and expires after ten minutes.
func (s *Service) Connect(c *plugin.Context, path, userID string) (string, error) {
	if c == nil {
		c = &plugin.Context{}
	}
	auditRec := plugin.MakeAuditRecordWithContext(auditEventConnect, model.AuditStatusFail, c, userID, path)
	defer s.api.LogAuditRec(auditRec)

	if !s.client.User.HasPermissionTo(userID, model.PermissionManageSystem) {
		return "", ErrForbidden
	}

	cfg, err := s.requireConfig()
	if err != nil {
		return "", err
	}
	redirectURI, err := s.redirectURI(cfg)
	if err != nil {
		s.api.LogError("Google Meet OAuth redirect URI is not configured", "error", err.Error())
		return "", ErrNotConfigured
	}

	state, err := newOAuthState()
	if err != nil {
		return "", errors.Wrap(err, "failed to generate OAuth state")
	}
	if err := s.store.SetOAuthState(kvstore.OAuthState{
		StateHash: hashOAuthState(state),
		UserID:    userID,
		ExpiresAt: s.now().Add(oauthStateTTL),
	}); err != nil {
		return "", errors.Wrap(err, "failed to store OAuth state")
	}

	authURL := s.oauthClient(cfg, redirectURI).AuthorizationURL(state)
	auditRec.Success()
	return authURL, nil
}

// Disconnect clears the shared OAuth token, secondary calendar ID and pending OAuth state.
func (s *Service) Disconnect(c *plugin.Context, path, userID string) error {
	if c == nil {
		c = &plugin.Context{}
	}
	auditRec := plugin.MakeAuditRecordWithContext(auditEventDisconnect, model.AuditStatusFail, c, userID, path)
	defer s.api.LogAuditRec(auditRec)

	if !s.client.User.HasPermissionTo(userID, model.PermissionManageSystem) {
		return ErrForbidden
	}

	var firstErr error
	if err := s.store.DeleteOAuthToken(); err != nil {
		firstErr = errors.Wrap(err, "failed to delete Google OAuth token")
	}
	if err := s.store.DeleteCalendarID(); err != nil && firstErr == nil {
		firstErr = errors.Wrap(err, "failed to delete Google Calendar ID")
	}
	if err := s.store.DeleteOAuthState(); err != nil && firstErr == nil {
		firstErr = errors.Wrap(err, "failed to delete OAuth state")
	}
	if firstErr != nil {
		return firstErr
	}

	auditRec.Success()
	return nil
}

// HandleOAuthCallback validates the one-time state, exchanges the authorization code for a
// token, creates the secondary calendar and stores the encrypted token plus calendar ID.
func (s *Service) HandleOAuthCallback(c *plugin.Context, path, state, code, oauthError string) error {
	if c == nil {
		c = &plugin.Context{}
	}

	storedState, err := s.consumeOAuthState(state)
	if err != nil {
		auditRec := plugin.MakeAuditRecordWithContext(auditEventCallback, model.AuditStatusFail, c, "", path)
		s.api.LogAuditRec(auditRec)
		return err
	}

	auditRec := plugin.MakeAuditRecordWithContext(auditEventCallback, model.AuditStatusFail, c, storedState.UserID, path)
	defer s.api.LogAuditRec(auditRec)

	if oauthError != "" {
		return ErrOAuthDenied
	}
	if code == "" {
		return ErrInvalidOAuthState
	}

	cfg, err := s.requireConfig()
	if err != nil {
		return err
	}
	redirectURI, err := s.redirectURI(cfg)
	if err != nil {
		return ErrNotConfigured
	}

	ctx, cancel := context.WithTimeout(context.Background(), googleCallTimeout)
	defer cancel()

	token, err := s.oauthClient(cfg, redirectURI).Exchange(ctx, code)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrOAuthCallbackFailed, err)
	}
	if token.RefreshToken == "" {
		return fmt.Errorf("%w: Google did not return a refresh token", ErrOAuthCallbackFailed)
	}

	calendarID, err := s.calendarClient().CreateCalendar(ctx, token.AccessToken)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrOAuthCallbackFailed, err)
	}

	if err := s.store.SetCalendarID(calendarID); err != nil {
		return fmt.Errorf("%w: %v", ErrOAuthCallbackFailed, errors.Wrap(err, "failed to store Google Calendar ID"))
	}
	if err := s.saveToken(cfg, token); err != nil {
		if cleanupErr := s.store.DeleteCalendarID(); cleanupErr != nil {
			s.api.LogError("Failed to clean up Google Calendar ID after token storage error", "error", cleanupErr.Error())
		}
		return fmt.Errorf("%w: %v", ErrOAuthCallbackFailed, err)
	}

	auditRec.Success()
	return nil
}

func (s *Service) consumeOAuthState(state string) (kvstore.OAuthState, error) {
	if state == "" || len(state) > maxOAuthStateLength {
		return kvstore.OAuthState{}, ErrInvalidOAuthState
	}

	stored, err := s.store.GetOAuthState()
	if err != nil {
		return kvstore.OAuthState{}, errors.Wrap(err, "failed to load OAuth state")
	}
	if stored.StateHash == "" {
		return kvstore.OAuthState{}, ErrInvalidOAuthState
	}
	if subtle.ConstantTimeCompare([]byte(stored.StateHash), []byte(hashOAuthState(state))) != 1 {
		return kvstore.OAuthState{}, ErrInvalidOAuthState
	}
	if stored.ExpiresAt.IsZero() || s.now().After(stored.ExpiresAt) {
		if err := s.store.DeleteOAuthState(); err != nil {
			s.api.LogError("Failed to delete expired OAuth state", "error", err.Error())
		}
		return kvstore.OAuthState{}, ErrInvalidOAuthState
	}
	if err := s.store.DeleteOAuthState(); err != nil {
		return kvstore.OAuthState{}, errors.Wrap(err, "failed to consume OAuth state")
	}
	return stored, nil
}

func newOAuthState() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func hashOAuthState(state string) string {
	sum := sha256.Sum256([]byte(state))
	return hex.EncodeToString(sum[:])
}
