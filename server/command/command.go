package command

import (
	"fmt"
	"strings"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/pkg/errors"

	"github.com/devgears-pro/mattermost-plugin-google-meet/server/meeting"
)

type Command interface {
	Handle(c *plugin.Context, args *model.CommandArgs) (*model.CommandResponse, error)
}

type Handler struct {
	api      plugin.API
	client   *pluginapi.Client
	meetings *meeting.Service
}

const (
	meetCommandTrigger = "meet"
	connectArgument    = "connect"
	disconnectArgument = "disconnect"
	helpArgument       = "help"

	userHelpText  = "Click the Google Meet button in any channel, direct message or group message header to create and post a new Google Meet link."
	adminHelpText = "**Google Meet**\n" +
		"- Click the Google Meet button in any channel, direct message or group message header to create and post a new Meet link\n" +
		"- `/meet connect`: connect the shared Google account (system admins only)\n" +
		"- `/meet disconnect`: disconnect the shared Google account (system admins only)\n" +
		"- `/meet help`: show this message"
)

// NewCommandHandler registers the plugin's slash commands and returns the handler that executes them.
func NewCommandHandler(api plugin.API, client *pluginapi.Client, meetings *meeting.Service) (Command, error) {
	err := client.SlashCommand.Register(&model.Command{
		Trigger:          meetCommandTrigger,
		AutoCompleteDesc: "Admin: manage the shared Google account for Google Meet",
		AutoCompleteHint: "[connect | disconnect | help]",
	})
	if err != nil {
		return nil, errors.Wrapf(err, "failed to register /%s command", meetCommandTrigger)
	}

	return &Handler{api: api, client: client, meetings: meetings}, nil
}

// Handle is called from the ExecuteCommand hook for every command registered in NewCommandHandler.
func (h *Handler) Handle(c *plugin.Context, args *model.CommandArgs) (*model.CommandResponse, error) {
	fields := strings.Fields(args.Command)
	if len(fields) == 0 {
		return ephemeral("Empty command"), nil
	}

	switch trigger := strings.TrimPrefix(fields[0], "/"); trigger {
	case meetCommandTrigger:
		return h.executeMeetCommand(c, args, fields[1:]), nil
	default:
		return ephemeral(fmt.Sprintf("Unknown command: /%s", trigger)), nil
	}
}

func (h *Handler) executeMeetCommand(c *plugin.Context, args *model.CommandArgs, params []string) *model.CommandResponse {
	if len(params) == 0 || params[0] == helpArgument {
		if len(params) > 1 {
			return ephemeral("Usage: `/meet help`")
		}
		return ephemeral(h.helpText(args.UserId))
	}

	switch params[0] {
	case connectArgument:
		if len(params) != 1 {
			return ephemeral("Usage: `/meet connect`")
		}
		authURL, err := h.meetings.Connect(c, "/"+meetCommandTrigger+" "+connectArgument, args.UserId)
		switch {
		case errors.Is(err, meeting.ErrForbidden):
			return ephemeral("Only system administrators can connect the shared Google account.")
		case errors.Is(err, meeting.ErrNotConfigured):
			return ephemeral("Google Meet is not configured. Set the Google OAuth Client ID, Client Secret and Encryption Key in the plugin settings first.")
		case err != nil:
			h.logError(args, "Failed to start the shared Google account connection", err)
			return ephemeral("Couldn't start the Google account connection. Please try again.")
		default:
			return ephemeral(fmt.Sprintf("Open this link to connect the shared Google account (expires in 10 minutes):\n\n%s", authURL))
		}
	case disconnectArgument:
		if len(params) != 1 {
			return ephemeral("Usage: `/meet disconnect`")
		}
		err := h.meetings.Disconnect(c, "/"+meetCommandTrigger+" "+disconnectArgument, args.UserId)
		switch {
		case errors.Is(err, meeting.ErrForbidden):
			return ephemeral("Only system administrators can disconnect the shared Google account.")
		case err != nil:
			h.logError(args, "Failed to disconnect the shared Google account", err)
			return ephemeral("Couldn't disconnect the shared Google account. Please try again.")
		default:
			return ephemeral("The shared Google account was disconnected.")
		}
	default:
		return ephemeral("Unknown command. " + userHelpText + " Use `/meet help` for details.")
	}
}

func (h *Handler) helpText(userID string) string {
	if h.client.User.HasPermissionTo(userID, model.PermissionManageSystem) {
		return adminHelpText
	}
	return userHelpText
}

func (h *Handler) logError(args *model.CommandArgs, message string, err error) {
	h.api.LogError(message, "error", err.Error(), "user_id", args.UserId)
}

func ephemeral(text string) *model.CommandResponse {
	return &model.CommandResponse{
		ResponseType: model.CommandResponseTypeEphemeral,
		Text:         text,
	}
}
