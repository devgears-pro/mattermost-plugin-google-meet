package main

import (
	"reflect"
	"strings"
	"unicode"

	"github.com/pkg/errors"

	"github.com/devgears-pro/mattermost-plugin-google-meet/server/secrets"
)

const maxCredentialSettingLength = 1024

// configuration captures the plugin's external configuration as exposed in the Mattermost server
// configuration, as well as values computed from the configuration. Any public fields will be
// deserialized from the Mattermost server configuration in OnConfigurationChange.
//
// As plugins are inherently concurrent (hooks being called asynchronously), and the plugin
// configuration can change at any time, access to the configuration must be synchronized. The
// strategy used in this plugin is to guard a pointer to the configuration, and clone the entire
// struct whenever it changes. You may replace this with whatever strategy you choose.
//
// If you add non-reference types to your configuration struct, be sure to rewrite Clone as a deep
// copy appropriate for your types.
type configuration struct {
	// GoogleClientID is the OAuth 2.0 web client ID from Google Cloud Console.
	GoogleClientID string

	// GoogleClientSecret is the OAuth 2.0 web client secret from Google Cloud Console.
	GoogleClientSecret string

	// EncryptionKey is a base64-encoded 32-byte AES-256-GCM key used to encrypt the shared OAuth token.
	EncryptionKey string
}

// Clone shallow copies the configuration. Your implementation may require a deep copy if
// your configuration has reference types.
func (c *configuration) Clone() *configuration {
	clone := *c
	return &clone
}

// getConfiguration retrieves the active configuration under lock, making it safe to use
// concurrently. The active configuration may change underneath the client of this method, but
// the struct returned by this API call is considered immutable.
func (p *Plugin) getConfiguration() *configuration {
	p.configurationLock.RLock()
	defer p.configurationLock.RUnlock()

	if p.configuration == nil {
		return &configuration{}
	}

	return p.configuration
}

// setConfiguration replaces the active configuration under lock.
//
// Do not call setConfiguration while holding the configurationLock, as sync.Mutex is not
// reentrant. In particular, avoid using the plugin API entirely, as this may in turn trigger a
// hook back into the plugin. If that hook attempts to acquire this lock, a deadlock may occur.
//
// This method panics if setConfiguration is called with the existing configuration. This almost
// certainly means that the configuration was modified without being cloned and may result in
// an unsafe access.
func (p *Plugin) setConfiguration(configuration *configuration) {
	p.configurationLock.Lock()
	defer p.configurationLock.Unlock()

	if configuration != nil && p.configuration == configuration {
		// Ignore assignment if the configuration struct is empty. Go will optimize the
		// allocation for same to point at the same memory address, breaking the check
		// above.
		if reflect.ValueOf(*configuration).NumField() == 0 {
			return
		}

		panic("setConfiguration called with the existing configuration")
	}

	p.configuration = configuration
}

// validateConfiguration normalizes and validates the plugin settings. An all-empty configuration
// is valid and means the plugin is not configured yet: the webapp still loads, and clicking the
// button shows a user-only configuration message until an admin saves valid settings.
func validateConfiguration(c *configuration) error {
	if c == nil {
		return errors.New("configuration is required")
	}

	c.GoogleClientID = strings.TrimSpace(c.GoogleClientID)
	c.GoogleClientSecret = strings.TrimSpace(c.GoogleClientSecret)
	c.EncryptionKey = strings.TrimSpace(c.EncryptionKey)

	if c.GoogleClientID == "" && c.GoogleClientSecret == "" && c.EncryptionKey == "" {
		return nil
	}

	if c.GoogleClientID == "" || c.GoogleClientSecret == "" || c.EncryptionKey == "" {
		return errors.New("Google OAuth Client ID, Client Secret and Encryption Key must all be set")
	}
	if err := validateCredentialSetting(c.GoogleClientID); err != nil {
		return errors.Wrap(err, "Google OAuth Client ID")
	}
	if err := validateCredentialSetting(c.GoogleClientSecret); err != nil {
		return errors.Wrap(err, "Google OAuth Client Secret")
	}
	if _, err := secrets.ParseKey(c.EncryptionKey); err != nil {
		return errors.Wrap(err, "Encryption Key")
	}
	return nil
}

func validateCredentialSetting(value string) error {
	if value == "" || len(value) > maxCredentialSettingLength {
		return errors.New("must be between 1 and 1024 characters")
	}
	for _, r := range value {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return errors.New("must not contain whitespace or control characters")
		}
	}
	return nil
}

// OnConfigurationChange is invoked when configuration changes may have been made.
// Mattermost persists plugin settings even when this hook returns an error, so an invalid
// setting is logged and ignored: the running plugin keeps its last valid configuration, and
// after a restart the plugin starts unconfigured until valid settings are saved.
func (p *Plugin) OnConfigurationChange() error {
	configuration := new(configuration)

	// Load the public configuration fields from the Mattermost server configuration.
	if err := p.API.LoadPluginConfiguration(configuration); err != nil {
		p.API.LogError("Failed to load Google Meet plugin configuration", "error", err.Error())
		return errors.Wrap(err, "failed to load plugin configuration")
	}

	if err := validateConfiguration(configuration); err != nil {
		p.API.LogError("Invalid Google Meet plugin configuration, keeping the previous settings", "error", err.Error())
		return err
	}

	p.setConfiguration(configuration)

	return nil
}
