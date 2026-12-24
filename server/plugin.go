package main

import (
	"net/http"
	"strings"
	"sync"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/mattermost/mattermost/server/public/pluginapi"

	"github.com/devgears-pro/mattermost-plugin-google-meet/server/api"
	"github.com/devgears-pro/mattermost-plugin-google-meet/server/command"
	"github.com/devgears-pro/mattermost-plugin-google-meet/server/meeting"
	"github.com/devgears-pro/mattermost-plugin-google-meet/server/store/kvstore"
)

// Plugin implements the interface expected by the Mattermost server to communicate between the server and plugin processes.
type Plugin struct {
	plugin.MattermostPlugin

	// kvstore is the client used to read/write KV records for this plugin.
	kvstore kvstore.KVStore

	// meetings creates Google Meet links, manages the shared Google OAuth connection and
	// posts meeting links.
	meetings *meeting.Service

	// client is the Mattermost server API client.
	client *pluginapi.Client

	// commandClient is the client used to register and execute slash commands.
	commandClient command.Command

	// httpHandler serves the routes in server/api.
	httpHandler *api.Handler

	// configurationLock synchronizes access to the configuration.
	configurationLock sync.RWMutex

	// configuration is the active plugin configuration. Consult getConfiguration and
	// setConfiguration for usage.
	configuration *configuration
}

// OnActivate is invoked when the plugin is activated. If an error is returned, the plugin will be deactivated.
func (p *Plugin) OnActivate() error {
	p.client = pluginapi.NewClient(p.API, p.Driver)

	p.kvstore = kvstore.NewKVStore(p.client)
	p.cleanupLegacyRoomRecords()
	p.meetings = meeting.NewService(p.API, p.client, p.kvstore, p.meetingConfig)

	commandClient, err := command.NewCommandHandler(p.API, p.client, p.meetings)
	if err != nil {
		return err
	}
	p.commandClient = commandClient

	p.httpHandler = api.NewHandler(p.API, p.meetings)

	return nil
}

// cleanupLegacyRoomRecords removes old v0.1.x per-channel room_* KV records on activation.
// Cleanup is best-effort and logs only record counts, never keys or values.
func (p *Plugin) cleanupLegacyRoomRecords() {
	deleted, failed := p.kvstore.CleanupLegacyRoomKeys()
	if deleted > 0 {
		p.API.LogInfo("Removed legacy Google Meet room records", "deleted", deleted)
	}
	if failed > 0 {
		p.API.LogWarn("Failed to clean up some legacy Google Meet room records", "failed", failed)
	}
}

func (p *Plugin) meetingConfig() meeting.Config {
	cfg := p.getConfiguration()
	return meeting.Config{
		ClientID:      cfg.GoogleClientID,
		ClientSecret:  cfg.GoogleClientSecret,
		EncryptionKey: cfg.EncryptionKey,
		SiteURL:       p.siteURL(),
	}
}

func (p *Plugin) siteURL() string {
	if p.client == nil {
		return ""
	}
	config := p.client.Configuration.GetConfig()
	if config == nil || config.ServiceSettings.SiteURL == nil {
		return ""
	}
	return strings.TrimSpace(*config.ServiceSettings.SiteURL)
}

// ServeHTTP is invoked for requests to /plugins/{plugin_id}.
func (p *Plugin) ServeHTTP(c *plugin.Context, w http.ResponseWriter, r *http.Request) {
	p.httpHandler.ServeHTTP(c, w, r)
}

// This will execute the commands that were registered in the NewCommandHandler function.
func (p *Plugin) ExecuteCommand(c *plugin.Context, args *model.CommandArgs) (*model.CommandResponse, *model.AppError) {
	response, err := p.commandClient.Handle(c, args)
	if err != nil {
		return nil, model.NewAppError("ExecuteCommand", "plugin.command.execute_command.app_error", nil, err.Error(), http.StatusInternalServerError)
	}
	return response, nil
}

// See https://developers.mattermost.com/extend/plugins/server/reference/
