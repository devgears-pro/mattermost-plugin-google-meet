<p align="center">
  <img src="assets/icon.svg" width="112" height="112" alt="Google Meet icon">
</p>

<h1 align="center">Google Meet for Mattermost</h1>

<p align="center"><strong>Start a Google Meet call in any Mattermost channel with one click. No Google Workspace, OAuth or API keys required.</strong></p>

<p align="center">
  <a href="https://github.com/devgears-pro/mattermost-plugin-google-meet/actions/workflows/ci.yml"><img src="https://github.com/devgears-pro/mattermost-plugin-google-meet/actions/workflows/ci.yml/badge.svg?branch=master" alt="CI status"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue.svg" alt="License: Apache 2.0"></a>
  <img src="https://img.shields.io/badge/Mattermost-11.7.0%2B-blue" alt="Mattermost 11.7.0 or newer">
  <a href="https://github.com/devgears-pro/mattermost-plugin-google-meet/releases/latest"><img src="https://img.shields.io/github/v/release/devgears-pro/mattermost-plugin-google-meet" alt="Latest release"></a>
</p>

Google Meet for Mattermost is a small plugin for teams that already have a Google Meet room. Click the Google Meet icon in a channel header to post the channel's room link and open it in a new tab, or use `/meet` from the message box. It works on Mattermost Team Edition and Enterprise Edition, with no external service accounts or secrets.

## Why no Google Workspace or OAuth?

The plugin works with a Meeting URL you already have. It does not call Google APIs, does not ask users to sign in to Google, and does not store OAuth tokens or credentials. You configure one default `https://meet.google.com/...` URL, optionally override it for individual channels, and the plugin posts that link in Mattermost. Google Meet handles joining in the browser the same way any other Meet link does.

This makes the plugin a good fit for:

- Mattermost Team Edition or air-gapped setups without Google Cloud projects.
- Teams that use one standing Meet room per team or project.
- Admins who want one-click calls without managing Google OAuth apps.

If you need per-user meeting creation, recurring subscriptions, or recordings and transcripts, see the [official Mattermost Google Meet plugin](https://github.com/mattermost/mattermost-plugin-google-meet) comparison below.

## Features

- **Channel header button**: one click posts the current channel's Google Meet link (without a topic) and opens it in a new tab. It opens a blank tab synchronously during the click so strict popup blockers do not stop the call, then navigates it on success.
- **`/meet` slash command**: start a call with an optional topic, manage per-channel rooms, and show the resolved room.
- **Per-channel rooms**: each channel, DM or group message can use the global default or its own room override stored in plugin KV.
- **Clear ephemeral feedback**: confirmations, help and errors from `/meet` are only visible to the user who ran the command.
- **No Google Cloud setup**: no Google API keys, OAuth client, Workspace account or outbound HTTP calls.
- **Mattermost-native permissions**: room changes respect system admin, channel admin and DM/GM participant rules.
- **Automatic cleanup**: archiving a channel removes its room override.

## Install

### One-line install from a release

```bash
mmctl plugin install-url https://github.com/devgears-pro/mattermost-plugin-google-meet/releases/latest/download/pro.devgears.google-meet.tar.gz
mmctl plugin enable pro.devgears.google-meet
```

If `mmctl` is not connected to your server yet, run `mmctl auth login <server-url>` first.

### Or build and install locally

```bash
make dist
mmctl plugin add dist/pro.devgears.google-meet.tar.gz
mmctl plugin enable pro.devgears.google-meet
```

You can also upload `dist/pro.devgears.google-meet.tar.gz` in **System Console > Plugins > Plugin Management** and enable **Google Meet**. Plugin uploads must be enabled on the server (`PluginSettings.EnableUploads`).

## Configuration

Open **System Console > Plugins > Google Meet** and set:

| Setting | Key | Type | Required | Default | Description |
| --- | --- | --- | --- | --- | --- |
| Google Meet Room URL | `MeetURL` | text | Yes | none | Default room URL. Must be a clean canonical `https://meet.google.com/xxx-xxxx-xxx` link with a 3-4-3 lowercase letter or digit meeting code. |

The plugin validates `MeetURL` in `OnConfigurationChange`. Mattermost persists the raw setting even when the hook returns an error, so an invalid or empty value is logged with `LogError` and ignored while the plugin process keeps its last valid value. After a restart, if the persisted value is still invalid, the plugin starts without a global default room (channel overrides still work) and `/meet` returns a clear "No Google Meet room is configured" error until an admin saves a valid URL. A valid change applies without reactivating the plugin.

Accepted URLs are canonical `https://meet.google.com/<meeting-code>` links with a 3-4-3 lowercase letter or digit code. Query strings, fragments, extra paths, userinfo, ports, whitespace, control characters and Unicode format characters such as U+FEFF are rejected.

Each channel can override the default with `/meet room set`, or return to it with `/meet room clear`. Room resolution order is:

1. Per-channel KV override at `room_<channelID>`.
2. Global `MeetURL` plugin setting.
3. A clear "No Google Meet room is configured" error.

## `/meet` usage

| Command | What it does | Who can use it |
| --- | --- | --- |
| `/meet [topic]` or `/meet start [topic]` | Posts the channel's Meet link, with the optional topic, and replies with an ephemeral confirmation. | Anyone who can post in the channel. |
| `/meet room set <url>` | Validates a clean `https://meet.google.com/<meeting-code>` URL and stores a per-channel room override. | System admins, channel admins in public and private channels, and any participant in a DM or group message. |
| `/meet room clear` | Removes the channel override so the global default applies again. | Same as `/meet room set`. |
| `/meet room show` | Shows the resolved room and whether it is the channel override or the global default. | Channel members. |
| `/meet help` | Shows the command reference. | Everyone. |

Room set and clear require a system admin, a channel admin (a channel member with the `channel_admin` role) in a public or private channel, or any participant in a DM or group message. Team admins do not get room management unless they are also system admins or channel admins.

Examples:

```text
/meet Weekly sync
/meet start Sprint planning
/meet room set https://meet.google.com/xxx-xxxx-xxx
/meet room show
/meet room clear
/meet help
```

You can also click the Google Meet camera icon in the channel header. The button calls `POST /plugins/pro.devgears.google-meet/api/v1/start` with `{"channel_id": "..."}` only (no topic), posts the returned link as the user, opens a blank tab synchronously in the click handler, sets its location to the returned Meet URL, and closes the tab on failure. Use `/meet [topic]` or `/meet start [topic]` when you want a topic in the post; the slash command replies ephemerally instead of opening a tab.

## Differences from the official Mattermost Google Meet plugin

The [official Mattermost Google Meet plugin](https://github.com/mattermost/mattermost-plugin-google-meet) is a different, larger integration. Both are valid choices depending on what you need.

| | This plugin | Official Mattermost plugin |
| --- | --- | --- |
| Google account / Workspace | Not required | Each user connects a Google account through OAuth |
| Google Cloud setup | None | Requires a Google Cloud project with the Google Meet REST API and OAuth client credentials (Google Calendar API is optional for calendar-synced posts) |
| Mattermost compatibility | Team Edition and Enterprise Edition, `min_server_version` `11.7.0` | `min_server_version` `12.0.0`; official README marks it beta and outside Mattermost Enterprise support entitlements |
| Meeting behavior | Posts a configured room URL; one global default plus optional per-channel overrides | Creates a new Meet link as the connected Google user |
| Extras | One-click button, `/meet` commands, per-channel rooms, room show/clear | Subscriptions to recurring spaces, conference-start notifications, recordings/transcripts/smart notes posts, per-user `authuser` index |
| Setup effort | Set one URL in the plugin settings | Google Cloud, OAuth credentials, OAuth connect flow per user |

Choose this plugin when you want one-click links without Google Cloud or OAuth. Choose the official plugin when you need new per-user meeting creation or Google-side meeting artifacts.

## Architecture

```mermaid
flowchart LR
    Button["Channel header button"] -->|"POST /api/v1/start"| API["HTTP API\nserver/api"]
    Slash["/meet slash command"] --> Command["Command handler\nserver/command"]
    API --> Service["Meeting service\nserver/meeting"]
    Command --> Service
    Service --> Permissions["Mattermost permission checks"]
    Service --> KV[("Plugin KV\nroom overrides")]
    Service --> Config["MeetURL plugin setting"]
    Service --> Posts["CreatePost in channel"]
```

The code is split by responsibility:

- `server/configuration.go`: loads and validates the global `MeetURL` setting in `OnConfigurationChange`.
- `server/meeting/`: URL validation, room resolution, permission rules, audit records, and posting the meeting link.
- `server/store/kvstore/`: channel room overrides stored under `room_<channelID>`.
- `server/api/`: authenticated `POST /api/v1/start` endpoint with JSON errors for validation and business failures, request size limits, and panic recovery (unexpected panics return a plain-text 500 so the plugin process stays up).
- `server/command/`: `/meet` parsing, autocomplete registration and ephemeral responses.
- `server/plugin.go`: plugin lifecycle, command execution and `ChannelWillBeArchived` cleanup of channel room overrides.
- `webapp/src/client.ts`: typed API client; sends the Mattermost session and CSRF token through `Client4.getOptions`.
- `webapp/src/meeting.ts`: action logic for starting a meeting, opening a blank popup synchronously and navigating it on success, closing it on failure, and showing errors.
- `webapp/src/components/google_meet_icon.tsx` and `webapp/src/index.tsx`: UI icon and channel header button registration.

## Security notes

- **Authentication**: `/api/v1/start` trusts only the `Mattermost-User-ID` header set by Mattermost after session authentication and returns `401` JSON when it is missing. The acting user is never read from the request body.
- **Authorization**: the server checks `HasPermissionToChannel` for posting and channel membership/admin rules for room overrides on every slash command and API entry point. Room set/clear checks happen in one service function shared by all paths and require a system admin, a channel member with the `channel_admin` role in public/private channels, or a DM/GM participant.
- **Input validation**: IDs are checked with `model.IsValidId`, topics are capped at 300 characters, and room URLs must be canonical `https://meet.google.com/<meeting-code>` links with a 3-4-3 lowercase letter or digit code. Query strings, fragments, extra paths, lookalike hosts, credentials, ports, non-HTTPS schemes, whitespace, control characters and Unicode format characters such as U+FEFF are rejected on configuration, on `/meet room set` and when resolving stored overrides. This prevents stored Markdown injection from room URLs. The webapp also verifies the returned URL uses the Meet prefix before opening it.
- **CSRF and state changes**: state-changing API calls use `POST`; the webapp uses `Client4.getOptions` so the session CSRF token is included. Request bodies are capped at 1 MiB.
- **Popup safety**: the header button opens a blank tab synchronously in the click handler, clears its `opener`, navigates it only after the server returns a validated Meet URL, and closes it on failure.
- **Error handling**: validation and business errors return JSON. Unexpected panics are recovered, logged and returned as a plain-text 500 so the plugin process stays up; internal error details are never returned to clients.
- **No secrets or external calls**: the plugin stores no OAuth tokens or secrets, makes no outbound HTTP requests, and only stores room URLs in plugin KV. Error details are logged server-side with `LogError` and generic messages are returned to clients; logs never include message content or tokens.
- **Audit trail**: starting a meeting and setting/clearing a room write Mattermost audit records, including denied attempts. Records contain actor, session, IP address and request path metadata plus the validated channel ID and result; they never contain room URLs, topics, message content or tokens.
- **Supply chain**: dependencies are pinned in `bun.lock` and `go.sum`; CI runs lint, type checks, coverage tests, manifest validation, a bundle build, pinned `govulncheck@v1.11.0`, `bun audit --production`, CodeQL and OpenSSF Scorecard. Release artifacts include a `.sha256` sidecar. Dev-only ESLint/Jest toolchain advisories reported by a full `bun audit` do not ship in the plugin bundle.

## FAQ

**Do I need Google Workspace?**
No. The plugin only posts and opens `https://meet.google.com/...` URLs. Your users join with whichever Google account their browser uses.

**Does it create a new meeting link every time?**
No. It posts the configured room URL, which is usually the right behavior for a team room. Use `/meet room set <url>` to give a channel its own room, or the official plugin if you need new per-user links.

**Can different channels use different rooms?**
Yes. A channel override takes precedence over the global `MeetURL`. DMs and group messages can have their own overrides too.

**Why do I get "No Google Meet room is configured"?**
Neither `MeetURL` nor a channel override is set. A system admin can set `MeetURL` in the plugin settings, or a channel admin/participant can run `/meet room set <url>` in the channel.

**Does it work on Mattermost Team Edition?**
Yes. `min_server_version` is `11.7.0` and the plugin uses standard Mattermost plugin APIs available in Team Edition and Enterprise Edition. Repository tests cover the Go service, commands, API and webapp logic; a live Mattermost server compatibility matrix is not part of this repository's CI.

**Why do I see a browser alert when clicking the header button?**
The button closes the blank tab and shows an alert with the server error when a meeting can't be started, for example when no room is configured or the request fails. If the browser blocks the new tab, it tells the user the link was posted so they can open it from the channel. `/meet` shows the same feedback as an ephemeral message.

**What data does the plugin store?**
Room override URLs in plugin KV under `room_<channelID>`, removed when the channel is archived. Mattermost audit records include actor/session/IP/path metadata and the validated channel ID only, never room URLs, topics or message content. No tokens or secrets are stored.

**Which room URLs are accepted?**
Only clean canonical `https://meet.google.com/xxx-xxxx-xxx` links with a 3-4-3 lowercase letter or digit meeting code. Query strings, fragments, extra paths and formatting characters are rejected.

**Why no Node.js requirement?**
The webapp tooling uses Bun 1.5.0 for install, scripts, build and tests. CI and the Makefile use Bun only.

## Development

Requirements:

- Go `1.27.5` (pinned by the `go` directive in `go.mod`, checked by `make check-go`, and used by CI).
- Bun `1.5.0` (pinned in `.bun-version` and `package.json` `packageManager`).
- Python 3 (used by `build/reproducible-tar.py` for deterministic archives; `make` calls `python3` through the `PYTHON` variable).

`make dist` writes both `dist/pro.devgears.google-meet.tar.gz` and its `.sha256` sidecar.

```bash
make apply                 # generate server/manifest.go and webapp/src/manifest.ts
cd webapp && bun install --frozen-lockfile
cd webapp && bun run lint && bun run check-types && bun run test
go test ./server/...
make test                  # server, build-tool and webapp tests without touching dist/
make test-scripts          # release script tests
make test-coverage         # Go + webapp coverage reports and 85% thresholds
make check                 # style checks + tests
make watch                 # webapp watch plus plugin bundle rebuild
make manifest-check        # validate plugin.json
make dist                  # build deterministic dist/pro.devgears.google-meet.tar.gz + .sha256
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for the full contributor workflow and [SECURITY.md](SECURITY.md) for reporting vulnerabilities.

## Contributing

Issues and pull requests are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) before opening a PR, and report security issues privately as described in [SECURITY.md](SECURITY.md).

## Icon attribution

Google Meet icon is a trademark of Google LLC, used for identification.

The icon comes from Google's official brand assets (`https://www.gstatic.com/images/branding/productlogos/meet_2026/v2/web/192px.svg`, linked from Google Workspace brand resources and `meet.google.com`). It is stored as `assets/icon.svg` and inlined in the webapp channel header button.

## License

Apache License 2.0. See [LICENSE](LICENSE).
