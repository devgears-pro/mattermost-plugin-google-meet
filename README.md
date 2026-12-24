# Google Meet

A Mattermost plugin that starts a Google Meet call in any channel with one click. Click the Google Meet camera icon in the channel header, or run `/meet`, to post the channel's Meet link and join the call.

## Why no Google Workspace, OAuth or API key?

The plugin uses an existing Google Meet room URL. It does not call Google APIs, does not require OAuth, and does not need a Google Workspace or paid Google account. Anyone in Mattermost can use the link, and Google Meet joins through the normal browser experience.

## Features

- **Channel header button**: one click calls the plugin server for the current channel, posts the Meet link there, and opens the returned Meet URL in a new browser tab.
- **`/meet` slash command**:
  - `/meet [topic]` or `/meet start [topic]`: posts the channel's Meet link (with an optional topic) in the channel and replies with an ephemeral confirmation.
  - `/meet room set <url>`: validates and stores a per-channel room override.
  - `/meet room clear`: removes the channel override.
  - `/meet room show`: shows the current room and whether it is the channel override or the global default.
  - `/meet help`: shows usage.
- **Per-channel rooms**: resolution order is the channel override stored in plugin KV under `room_<channelID>`, then the global `MeetURL` plugin setting. Different channels, DMs and group messages can therefore use different rooms.

### Room permissions

`/meet room set` and `/meet room clear` are allowed for:

- system admins;
- channel admins in public and private channels;
- any participant in a direct or group message.

`/meet room show` is available to channel members. Starting a meeting requires permission to post in the channel.

### No room configured

If neither a channel override nor the global default is set, `/meet` replies with a clear ephemeral error and the channel header button shows an alert explaining that no room is configured.

## Requirements

- Mattermost server `min_server_version` `11.7.0`. Tested on Mattermost Team Edition 12.2.1.
- Go version from `go.mod` to build the server.
- Node.js version from `.nvmrc` and npm to build the webapp.

## Build

From the plugin root:

```bash
make dist
```

This generates the plugin manifest, builds the server executables and webapp bundle, and writes:

```
dist/pro.devgears.google-meet.tar.gz
```

For development and style checks:

```bash
make check-style
go test ./server/...
cd webapp && npm test
```

## Install

Upload the archive with `mmctl`:

```bash
mmctl plugin add dist/pro.devgears.google-meet.tar.gz
mmctl plugin enable pro.devgears.google-meet
```

Or upload `dist/pro.devgears.google-meet.tar.gz` from **System Console > Plugins > Plugin Management** and enable **Google Meet**. Plugin uploads must be enabled on the server (`PluginSettings.EnableUploads`).

## Configure

1. Open **System Console > Plugins > Google Meet**.
2. Set **Google Meet Room URL** (`MeetURL`) to the default room, for example `https://meet.google.com/xxx-xxxx-xxx`.
3. Save the settings.

`MeetURL` is required. The plugin validates it when the configuration is applied and rejects URLs that are not `https://meet.google.com/...` links. A changed setting applies without reactivating the plugin.

## Usage

- Click the Google Meet icon in the channel header to post the channel's Meet link and open it in a new tab.
- `/meet` or `/meet start` posts the channel's link with no topic.
- `/meet Weekly sync` or `/meet start Weekly sync` includes the topic in the post.
- `/meet room set https://meet.google.com/xxx-xxxx-xxx` overrides the room for the current channel.
- `/meet room clear` returns the channel to the global default.
- `/meet room show` displays the resolved room and its source.
- `/meet help` displays the command reference.

The channel header button calls `POST /plugins/pro.devgears.google-meet/api/v1/start` with `{"channel_id": "...", "topic": "..."}` and receives `{"meeting_url": "..."}`. The server verifies the user can post in the channel before creating the post.

## Icon attribution

Google Meet icon is a trademark of Google LLC, used for identification.

The icon comes from Google's official brand assets (`https://www.gstatic.com/images/branding/productlogos/meet_2026/v2/web/192px.svg`, linked from Google Workspace brand resources and `meet.google.com`). It is stored as `assets/icon.svg` and inlined in the webapp channel header button.

## License

Apache License 2.0. See [LICENSE](LICENSE).
