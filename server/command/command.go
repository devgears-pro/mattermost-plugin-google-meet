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
	meetings *meeting.Service
}

const (
	meetCommandTrigger = "meet"
	startArgument      = "start"
	roomArgument       = "room"
	helpArgument       = "help"
	setArgument        = "set"
	clearArgument      = "clear"
	showArgument       = "show"

	helpText = "**Google Meet**\n" +
		"- `/meet [topic]` or `/meet start [topic]`: post the Google Meet link in this channel\n" +
		"- `/meet room set <url>`: set a Google Meet room for this channel (system admin or channel admin; any participant in a direct or group message)\n" +
		"- `/meet room clear`: remove this channel's Google Meet room\n" +
		"- `/meet room show`: show this channel's Google Meet room\n" +
		"- `/meet help`: show this message"
)

// NewCommandHandler registers the plugin's slash commands and returns the handler that executes them.
func NewCommandHandler(api plugin.API, client *pluginapi.Client, meetings *meeting.Service) (Command, error) {
	items := []model.AutocompleteListItem{
		{Item: startArgument, HelpText: "Start a Google Meet call"},
		{Item: roomArgument, HelpText: "Manage this channel's Google Meet room"},
		{Item: helpArgument, HelpText: "Show Google Meet help"},
	}

	autocomplete := model.NewAutocompleteData(meetCommandTrigger, "[topic]", "Start a Google Meet call in this channel")
	autocomplete.AddStaticListArgument("Command", false, items)

	err := client.SlashCommand.Register(&model.Command{
		Trigger:          meetCommandTrigger,
		AutoComplete:     true,
		AutoCompleteDesc: "Start a Google Meet call in this channel",
		AutoCompleteHint: "[start [topic] | room set <url> | room clear | room show | help]",
		AutocompleteData: autocomplete,
	})
	if err != nil {
		return nil, errors.Wrapf(err, "failed to register /%s command", meetCommandTrigger)
	}

	return &Handler{api: api, meetings: meetings}, nil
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
	if len(params) == 0 {
		return h.startMeeting(c, args, "")
	}

	switch params[0] {
	case helpArgument:
		return ephemeral(helpText)
	case startArgument:
		return h.startMeeting(c, args, strings.Join(params[1:], " "))
	case roomArgument:
		return h.executeRoomCommand(c, args, params[1:])
	default:
		return h.startMeeting(c, args, strings.Join(params, " "))
	}
}

func (h *Handler) executeRoomCommand(c *plugin.Context, args *model.CommandArgs, params []string) *model.CommandResponse {
	if len(params) == 0 {
		return ephemeral("Usage: `/meet room set <url>`, `/meet room clear` or `/meet room show`.")
	}

	switch params[0] {
	case setArgument:
		if len(params) != 2 {
			return ephemeral("Usage: `/meet room set <https://meet.google.com/...>`")
		}
		roomURL, err := h.meetings.SetRoom(c, "/"+meetCommandTrigger, args.UserId, args.ChannelId, params[1])
		switch {
		case errors.Is(err, meeting.ErrInvalidRoomURL):
			return ephemeral("Invalid Google Meet URL. Use a link like `https://meet.google.com/xxx-xxxx-xxx`.")
		case errors.Is(err, meeting.ErrForbidden):
			return ephemeral("You don't have permission to change this channel's Google Meet room.")
		case errors.Is(err, meeting.ErrChannelNotFound):
			return ephemeral("Channel not found.")
		case err != nil:
			h.logError(args, "Failed to set the channel Google Meet room", err)
			return ephemeral("Couldn't update this channel's Google Meet room. Please try again.")
		default:
			return ephemeral(fmt.Sprintf("This channel's Google Meet room is now %s.", roomURL))
		}
	case clearArgument:
		if len(params) != 1 {
			return ephemeral("Usage: `/meet room clear`")
		}
		err := h.meetings.ClearRoom(c, "/"+meetCommandTrigger, args.UserId, args.ChannelId)
		switch {
		case errors.Is(err, meeting.ErrForbidden):
			return ephemeral("You don't have permission to change this channel's Google Meet room.")
		case errors.Is(err, meeting.ErrChannelNotFound):
			return ephemeral("Channel not found.")
		case err != nil:
			h.logError(args, "Failed to clear the channel Google Meet room", err)
			return ephemeral("Couldn't update this channel's Google Meet room. Please try again.")
		default:
			return ephemeral("This channel's Google Meet room override was removed. The global default room will be used.")
		}
	case showArgument:
		if len(params) != 1 {
			return ephemeral("Usage: `/meet room show`")
		}
		room, err := h.meetings.GetRoom(args.UserId, args.ChannelId)
		switch {
		case errors.Is(err, meeting.ErrNoRoom):
			return ephemeral("No Google Meet room is configured for this channel. Set one with `/meet room set <url>` or ask a system admin to set the global default room.")
		case errors.Is(err, meeting.ErrForbidden):
			return ephemeral("You don't have permission to view this channel's Google Meet room.")
		case errors.Is(err, meeting.ErrChannelNotFound):
			return ephemeral("Channel not found.")
		case err != nil:
			h.logError(args, "Failed to show the channel Google Meet room", err)
			return ephemeral("Couldn't load this channel's Google Meet room. Please try again.")
		default:
			return ephemeral(fmt.Sprintf("This channel's Google Meet room is %s (%s).", room.URL, room.Source))
		}
	default:
		return ephemeral("Unknown room command. Use `/meet room set <url>`, `/meet room clear` or `/meet room show`.")
	}
}

func (h *Handler) startMeeting(c *plugin.Context, args *model.CommandArgs, topic string) *model.CommandResponse {
	roomURL, err := h.meetings.Start(c, "/"+meetCommandTrigger, args.UserId, args.ChannelId, topic)
	switch {
	case errors.Is(err, meeting.ErrNoRoom):
		return ephemeral("No Google Meet room is configured for this channel. Set one with `/meet room set <url>` or ask a system admin to set the global default room.")
	case errors.Is(err, meeting.ErrForbidden):
		return ephemeral("You don't have permission to post in this channel.")
	case errors.Is(err, meeting.ErrTopicTooLong):
		return ephemeral(fmt.Sprintf("Topic is too long. Use at most %d characters.", meeting.MaxTopicRunes))
	case errors.Is(err, meeting.ErrChannelNotFound):
		return ephemeral("Channel not found.")
	case err != nil:
		h.logError(args, "Failed to start a Google Meet call", err)
		return ephemeral("Couldn't start the Google Meet call. Please try again.")
	default:
		return ephemeral(fmt.Sprintf("Google Meet link posted in this channel: %s", roomURL))
	}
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
