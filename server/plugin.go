package main

import (
	"net/http"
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

	// meetings resolves and changes Google Meet rooms and posts meeting links.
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
	p.meetings = meeting.NewService(p.API, p.client, p.kvstore, func() string {
		return p.getConfiguration().MeetURL
	})

	commandClient, err := command.NewCommandHandler(p.API, p.client, p.meetings)
	if err != nil {
		return err
	}
	p.commandClient = commandClient

	p.httpHandler = api.NewHandler(p.API, p.meetings)

	return nil
}

// ChannelWillBeArchived deletes a channel's Google Meet room override when the channel is
// archived. Mattermost server has no channel-deleted hook; archiving is the closest cleanup
// point. Cleanup failures are logged and never block archiving.
func (p *Plugin) ChannelWillBeArchived(_ *plugin.Context, channel *model.Channel) string {
	if channel == nil || !model.IsValidId(channel.Id) || p.kvstore == nil {
		return ""
	}
	if err := p.kvstore.DeleteChannelRoom(channel.Id); err != nil {
		p.API.LogError("Failed to delete Google Meet room for archived channel", "channel_id", channel.Id, "error", err.Error())
	}
	return ""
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
