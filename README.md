<p align="center">
  <img src="assets/icon.svg" width="112" height="112" alt="Google Meet icon">
</p>

<h1 align="center">Google Meet for Mattermost</h1>

<p align="center"><strong>Create a brand-new Google Meet link in any Mattermost channel, DM or group message with one click. One shared Google account is connected once by a system admin; everyone else just clicks.</strong></p>

<p align="center">
  <a href="https://github.com/devgears-pro/mattermost-plugin-google-meet/actions/workflows/ci.yml"><img src="https://github.com/devgears-pro/mattermost-plugin-google-meet/actions/workflows/ci.yml/badge.svg?branch=master" alt="CI status"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue.svg" alt="License: Apache 2.0"></a>
  <img src="https://img.shields.io/badge/Mattermost-11.7.0%2B-blue" alt="Mattermost 11.7.0 or newer">
  <a href="https://github.com/devgears-pro/mattermost-plugin-google-meet/releases/latest"><img src="https://img.shields.io/github/v/release/devgears-pro/mattermost-plugin-google-meet" alt="Latest release"></a>
</p>

Google Meet for Mattermost lets any Mattermost user create and post a fresh Google Meet link without connecting a Google account. Click the Google Meet camera icon in the header of a channel, direct message or group message. The plugin creates a new Google Calendar event with a Google Meet conference on the shared account's secondary calendar, posts the link in the conversation as the person who clicked, and opens it in a new tab.

It works with a free Gmail account (no Google Workspace required) and supports Mattermost Team Edition and Enterprise Edition (`min_server_version` `11.7.0`).

## How it works

A Mattermost system admin connects one shared Google account once:

1. The admin configures a Google OAuth 2.0 web client in the plugin settings and runs `/meet connect`.
2. The plugin requests only the `https://www.googleapis.com/auth/calendar.app.created` scope. This lets it create and manage a secondary calendar and events on it, without access to the shared account's primary calendar.
3. On the first successful connection the plugin creates a secondary calendar named `Mattermost Meet` and stores its ID.
4. The shared OAuth token is encrypted with AES-256-GCM using the plugin's Encryption Key and stored in plugin KV. The plugin refreshes the access token shortly before it expires.

On every click by any Mattermost user:

1. The header button calls `POST /plugins/pro.devgears.google-meet/api/v1/start` with the current `channel_id` and normal Mattermost session/CSRF headers.
2. The server authenticates the user from `Mattermost-User-ID`, checks that the channel exists and that the user has `PermissionCreatePost` in that open channel, private channel, DM or group message.
3. The server reads the shared account's access token, refreshing it if needed, and collects the email addresses of the channel/DM/GM members through the Mattermost plugin API.
4. Google Calendar `events.insert` creates a 30-minute event with `conferenceDataVersion=1`, a unique `conferenceData.createRequest.requestId`, `conferenceSolutionKey.type=hangoutsMeet`, the member emails as `attendees`, and `sendUpdates=none`. If Google returns conference data as pending, the plugin briefly retries `events.get`.
5. The returned `hangoutLink` or video `entryPoints[].uri` is validated as a canonical `https://meet.google.com/<3-4-3>` link.
6. The link is posted in the conversation as the user who clicked, and returned as `meeting_url` so the webapp can open it in a new tab with `noopener,noreferrer`.

The calendar event is intentionally **never deleted**. Invitees can join without the host only while the event exists; deleting it makes Google Meet ask for host admission again. Events stay in the shared account's `Mattermost Meet` secondary calendar.

## Google Cloud setup

The plugin is self-hosted, so each Mattermost admin creates their own Google Cloud OAuth client. No credentials are shipped with the plugin.

1. **Create a Google Cloud project** at <https://console.cloud.google.com/> and enable the **Google Calendar API** under **APIs & Services > Library**.
2. **Configure the OAuth consent screen** under **APIs & Services > OAuth consent screen**:
   - User type: **External** for a personal/free Gmail account (choose **Internal** if your Google Workspace organization allows it).
   - App name, support email and developer contact email: your choice.
   - Scopes: add only `https://www.googleapis.com/auth/calendar.app.created`.
   - If publishing status is **Testing**, add the shared Google account's email under **Test users**.
   - **Publishing status notes**:
     - While the app is in **Testing**, Google issues refresh tokens that expire after **7 days** for external apps with this scope. Re-run `/meet connect` weekly, or publish the app.
     - In **Production**, an unverified app shows Google's "unverified app" warning during connection and has Google's 100-user limit. Complete Google's verification process if you need to remove the warning or support more users. A personal self-hosted setup can stay unverified if the admin accepts the warning; publish and verify according to your organization's policy.
3. **Create an OAuth 2.0 Client ID** under **APIs & Services > Credentials > Create credentials > OAuth client ID**:
   - Application type: **Web application**.
   - Authorized redirect URI: `<SiteURL>/plugins/pro.devgears.google-meet/api/v1/oauth/callback`
     - Replace `<SiteURL>` with the exact Mattermost **Site URL** configured in **System Console > Environment > Web Server > Site URL**, for example `https://chat.example.com`. The URI must match Google's configured redirect URI exactly: scheme, host, optional subpath and path, with no trailing slash after `callback`.
     - Google requires HTTPS except for localhost.
   - Copy the **Client ID** and **Client Secret**.
4. **Generate an Encryption Key**: use a random 32-byte key encoded as base64, for example:
   ```bash
   openssl rand -base64 32
   ```
   Keep it secret. Changing this key makes the stored token unreadable, so the admin must run `/meet connect` again.
5. **Save plugin settings** in Mattermost under **System Console > Plugins > Google Meet**:
   - Google OAuth Client ID
   - Google OAuth Client Secret
   - Encryption Key (base64-encoded 32 bytes)
6. **Connect the shared account** as a Mattermost system admin: run `/meet connect` in any channel, open the ephemeral link, sign in with the shared Google account (a free Gmail account works) and approve the Calendar permission. The plugin creates the `Mattermost Meet` secondary calendar and finishes on a confirmation page. Re-running `/meet connect` later (for example for a Testing-mode weekly reconnect) creates a new `Mattermost Meet` secondary calendar and overwrites the stored calendar ID; previous calendars and their events remain in the shared Google account.

The Mattermost server needs outbound HTTPS access to `accounts.google.com`, `oauth2.googleapis.com` and `www.googleapis.com`.

To disconnect, a system admin runs `/meet disconnect`. This clears the stored token, secondary calendar ID and pending OAuth state from the plugin KV. It does not delete the `Mattermost Meet` calendar or its existing events from the shared Google account; remove them in Google Calendar and revoke the app in the shared Google account's security settings if needed.

## Configuration

| Setting | Key | Type | Required | Secret | Description |
| --- | --- | --- | --- | --- | --- |
| Google OAuth Client ID | `GoogleClientID` | text | Yes to enable | No | OAuth 2.0 Web application Client ID from Google Cloud Console. |
| Google OAuth Client Secret | `GoogleClientSecret` | text | Yes to enable | Yes | OAuth 2.0 Web application Client Secret from Google Cloud Console. |
| Encryption Key | `EncryptionKey` | text | Yes to enable | Yes | Base64-encoded 32-byte key used to encrypt the stored Google OAuth token. Generate with `openssl rand -base64 32`. |

An all-empty configuration is accepted so the plugin can be installed before setup; clicking the button then shows a configuration message and posts nothing to the channel. If only some fields are set or the Encryption Key is invalid, `OnConfigurationChange` logs an error and the running plugin keeps its previous valid configuration. After a restart the plugin starts unconfigured until valid settings are saved. Valid changed settings apply without reactivating the plugin.

## Upgrading from v0.1.x

- The old `MeetURL` setting is no longer part of the plugin settings schema. A stale `MeetURL` value left in stored Mattermost plugin configuration is ignored by v0.2.0 and is not read by the plugin; an admin may clear it if desired.
- On activation, the plugin removes legacy v0.1.x per-channel KV records with the `room_` prefix (the old `room_<channelID>` overrides). Cleanup is best-effort, reads only key names and deletes them without reading values, and logs only counts on failure, never keys or values.
- Configure `GoogleClientID`, `GoogleClientSecret` and `EncryptionKey`, run `/meet connect` once as a system admin, and users start clicking the header button. No room configuration is needed.

## User flow

Regular users never see OAuth or connect commands:

1. Click the Google Meet camera icon in the header of a channel, direct message or group message.
2. If the plugin and shared account are ready, a new Meet event is created on the shared account's `Mattermost Meet` calendar with the conversation members as attendees, the link is posted in the conversation as the clicking user, and the link opens in a new tab with `noopener,noreferrer`.
3. Every click creates a new unique event and link.
4. If the plugin is not configured or the shared token is invalid, the server sends an ephemeral message only to the user and does not post anything in the channel. The webapp also shows the error.

## Slash commands

Slash commands are for connection administration only. Regular users do not need them; they only click the header button.

| Command | What it does | Who can use it |
| --- | --- | --- |
| `/meet connect` | Returns an ephemeral Google authorization link that expires after 10 minutes. The link connects the shared Google account and creates the `Mattermost Meet` secondary calendar. | System admins only. |
| `/meet disconnect` | Clears the stored shared OAuth token, secondary calendar ID and pending OAuth state. | System admins only. |
| `/meet help` (or `/meet`) | Shows click guidance to regular users and the admin command reference to system admins. | Everyone. |

There is no `/meet [topic]` start command and no room management command. Static room URLs such as the removed `MeetURL` setting are not used.

## Limitations and privacy

- **Matching Google email is required to join without host admission.** Channel, DM or group message member emails from Mattermost are added to the Calendar event as attendees. A participant must join the Meet with a Google account whose email matches their Mattermost email. Someone with a different Google account, a late joiner who was not a member when the button was clicked, or an uninvited user may see Google Meet's ask-to-join screen.
- **Events are kept on purpose.** The plugin never deletes the calendar event because deleting it makes Google Meet require host admission again. Events accumulate in the `Mattermost Meet` secondary calendar of the shared account, one per click. The shared account is a dedicated shared Google/Gmail account; regular Mattermost users do not see its calendar.
- **Guest defaults on events.** Inserted Calendar events set `guestsCanSeeOtherGuests`, `guestsCanInviteOthers` and `guestsCanModify` to `false`, so attendees cannot see each other's email addresses or invite extra guests through Google Calendar.
- **Free Gmail group call limit.** Google limits free Gmail group calls with 3 or more participants to 60 minutes. This is a Google limit, not a plugin limit.
- **One shared account.** All users create meetings through the single shared Google account connected by the admin. The plugin does not support per-user OAuth connections or multiple shared accounts.
- **OAuth token lifetime.** A Google Cloud app in Testing gets refresh tokens that expire after 7 days for this scope; reconnect with `/meet connect`. Re-running `/meet connect` creates a new `Mattermost Meet` secondary calendar and overwrites the stored calendar ID; previous calendars and their events remain in the shared Google account. An unverified Production app shows a warning and has Google's 100-user limit; see the Google Cloud setup notes.
- **Privacy: member emails go to Google Calendar.** To build the attendee list, the plugin reads the email addresses of members of the channel, DM or group message where the button was clicked and sends them to Google Calendar as event `attendees` with `sendUpdates=none` (so Google does not send invitation emails). The plugin does not send message content to Google. The shared OAuth token is stored encrypted in plugin KV; the secondary calendar ID and a short-lived hashed OAuth state are also stored in plugin KV. Logs never include tokens, client secrets, encryption keys, OAuth codes or member emails.
- **Setup requirements.** Requires Google Cloud OAuth credentials, a configured Mattermost `SiteURL` matching the Google redirect URI, and outbound HTTPS access to Google. No Google Workspace account is required.

## Differences from the official Mattermost Google Meet plugin

The [official Mattermost Google Meet plugin](https://github.com/mattermost/mattermost-plugin-google-meet) is a different, larger integration. Both are valid choices depending on what you need.

| | This plugin | Official Mattermost plugin |
| --- | --- | --- |
| Google account / Workspace | One shared Google account connected once by a Mattermost system admin; free Gmail works | Each user connects their own Google account through OAuth |
| Google Cloud setup | Google Calendar API, Web OAuth client, redirect URI, encryption key, one admin `/meet connect` | Requires a Google Cloud project with the Google Meet REST API and OAuth client credentials (Google Calendar API optional) |
| Mattermost compatibility | Team Edition and Enterprise Edition, `min_server_version` `11.7.0` | `min_server_version` `12.0.0`; official README marks it beta and outside Mattermost Enterprise support entitlements |
| Meeting behavior | Creates a new Meet link and Calendar event per click as the shared account, posts the link as the clicking user | Creates a new Meet link as each connected Google user |
| Extras | One-click button, admin `/meet connect` and `/meet disconnect`, shared secondary calendar `Mattermost Meet` with member attendees | Subscriptions to recurring spaces, conference-start notifications, recordings/transcripts/smart notes posts, per-user `authuser` index |
| Setup effort | Google Cloud, OAuth credentials, encryption key, one admin connection | Google Cloud, OAuth credentials, OAuth connect flow per user |

## Architecture

```mermaid
flowchart LR
    Button["Channel header button"] -->|"POST /api/v1/start"| API["HTTP API\nserver/api"]
    Connect["/meet connect | disconnect | help"] --> Command["Command handler\nserver/command"]
    Callback["Google OAuth callback\nGET /api/v1/oauth/callback"] --> API
    API --> Service["Meeting service\nserver/meeting"]
    Command --> Service
    Service --> Permissions["Mattermost permission and member APIs"]
    Service --> KV[("Plugin KV\nencrypted OAuth token\ncalendar ID\nhashed one-time state")]
    Service --> OAuth["Google OAuth\nAuthorization Code + refresh"]
    Service --> Calendar["Google Calendar API\nsecondary calendar + events"]
    Service --> Posts["CreatePost / ephemeral feedback"]
```

The code is split by responsibility:

- `server/configuration.go`: loads, normalizes and validates `GoogleClientID`, `GoogleClientSecret` and `EncryptionKey` in `OnConfigurationChange`.
- `server/google/`: Google OAuth 2.0 Authorization Code/token refresh client and Calendar API client (`calendars.insert`, `events.insert` with `conferenceData`, pending `events.get` retry), token JSON encoding and UUID generation.
- `server/secrets/`: base64 AES-256 key parsing and AES-GCM encrypt/decrypt with random nonces.
- `server/meeting/`: link creation workflow, canonical Meet URL validation, permission checks, channel/DM/GM attendee collection, post creation, ephemeral configuration feedback, admin connect/disconnect, one-time hashed CSRF state, OAuth callback handling, audit records and Google error sanitization.
- `server/store/kvstore/`: encrypted OAuth token record, secondary calendar ID and hashed OAuth state record.
- `server/api/`: authenticated `POST /api/v1/start`, the state-protected OAuth callback, JSON errors for validation and business failures, request size limits and panic recovery.
- `server/command/`: `/meet connect`, `/meet disconnect` and `/meet help` parsing and ephemeral responses.
- `server/plugin.go`: plugin lifecycle, configuration snapshot and service wiring.
- `webapp/src/client.ts`: typed API client; sends the Mattermost session and CSRF token through `Client4.getOptions`.
- `webapp/src/meeting.ts`: action logic calling `/api/v1/start`, validating the returned canonical Meet URL, opening it in a new tab with `noopener,noreferrer`, and showing errors.
- `webapp/src/components/google_meet_icon.tsx` and `webapp/src/index.tsx`: official Google Meet icon and channel header button registration.

## Security notes

- **Authentication**: `/api/v1/start` trusts only the `Mattermost-User-ID` header set by Mattermost after session authentication and returns `401` JSON when it is missing. The acting user is never read from the request body. The OAuth callback is a top-level Google redirect, so it cannot require a Mattermost session; it requires a one-time, unguessable CSRF state whose SHA-256 hash is stored for 10 minutes, compared in constant time and consumed before the authorization code is exchanged.
- **Authorization**: starting a meeting checks `HasPermissionToChannel` with `PermissionCreatePost` and verifies the channel exists on every API call. `/meet connect` and `/meet disconnect` require `PermissionManageSystem` on the server. Regular users never connect Google accounts and do not need OAuth.
- **CSRF and state changes**: state-changing API calls use `POST`; the webapp uses `Client4.getOptions` so the session CSRF token is included. The OAuth callback is a GET by OAuth protocol design and is protected by the one-time state. Request bodies are capped at 1 MiB.
- **Secrets and tokens**: Client Secret and Encryption Key use secret plugin settings. The shared OAuth token is encrypted with AES-256-GCM using a fresh random nonce and associated data before being written to plugin KV; `invalid_grant` clears the stored token and calendar ID. Tokens, client secrets, encryption keys and OAuth authorization codes are never logged or returned to clients. The OAuth state is never logged; its raw value is returned only to the system admin inside the `/meet connect` authorization URL and is never exposed to regular users. Google token and Calendar responses are not echoed in errors; clients receive generic messages. Outbound Google requests use a client timeout, and OAuth/Calendar endpoints are fixed and allowlisted.
- **Least privilege**: OAuth scope is only `https://www.googleapis.com/auth/calendar.app.created`. The plugin creates one secondary calendar and manages events on it; it does not touch the shared account's primary calendar.
- **Input validation**: channel IDs are checked with `model.IsValidId`. Meet URLs accepted from Google and opened by the webapp must be canonical `https://meet.google.com/<3-4-3>` links with lowercase letters or digits; query strings, fragments, extra paths, lookalike hosts, credentials, ports, non-HTTPS schemes, whitespace, control characters and Unicode format characters are rejected. The webapp verifies the returned URL matches the canonical pattern before navigating a blank tab opened synchronously during the click; it sets the tab's `opener = null` before navigation, closes the tab on failure, and shows `google_meet.popup_blocked` when the browser blocks the tab. OAuth callback pages are static HTML with `Cache-Control: no-store`, CSP and `Referrer-Policy: no-referrer`.
- **Audit trail**: starting a meeting, starting connection, disconnecting and OAuth callback completion write Mattermost audit records, including denied attempts. Records contain actor, session, IP address and request path metadata plus the validated channel ID where applicable; they never contain tokens, secrets, member emails, meeting links or message content.
- **Privacy**: channel/DM/GM member email addresses are sent to Google Calendar as event attendees. This required data flow and its matching-email limitation are documented above.
- **Supply chain**: dependencies are pinned in `bun.lock` and `go.sum`; CI runs lint, type checks, coverage tests, manifest validation, a bundle build, pinned `govulncheck@v1.11.0`, `bun audit --production`, CodeQL and OpenSSF Scorecard. Release artifacts include a `.sha256` sidecar. Dev-only ESLint/Jest toolchain advisories reported by a full `bun audit` do not ship in the plugin bundle.

## FAQ

**Do I need Google Workspace?**
No. A free Gmail account can be the shared account, and Mattermost users do not need Workspace either. Free Gmail group calls with 3 or more participants are limited by Google to 60 minutes. An admin needs a Google Cloud project to create the OAuth client.

**Does every click create a new meeting link?**
Yes. Each click creates a new Calendar event and conference on the shared account's `Mattermost Meet` secondary calendar, posts the new link in the active conversation as the clicking user, and returns it for opening in a new tab. Two clicks produce two different links.

**Why must participants use a Google account with their Mattermost email?**
The plugin adds the Mattermost channel, DM or group message member emails to the Calendar event as attendees. Google Meet lets an attendee join without the host while the event exists only when their Google account email matches an attendee email. Someone using another Google account, or joining after the click from outside the member list, may get an ask-to-join request.

**Why are calendar events not deleted?**
The event must stay in the `Mattermost Meet` calendar for invitees to join without the host. Deleting the event makes Google Meet ask for host admission again. Events accumulate in that secondary calendar; they are not visible to regular Mattermost users.

**Why does `/meet connect` stop working after a week?**
A Google Cloud app in **Testing** publishing status gets refresh tokens that expire after 7 days for this scope. Re-run `/meet connect` to reconnect, or publish the app to Production (note the unverified-app warning and 100-user limit until verification). The plugin handles expired or revoked tokens by clearing the stored token and showing the admin-configuration message on the next click.

**What happens if the plugin is not configured or the token is invalid?**
The server sends an ephemeral message only to the user and does not post in the channel; the webapp also shows the error message. A system admin should set all three plugin settings and run `/meet connect` again.

**Do I need to see OAuth or connect commands as a regular user?**
No. Regular users only click the Google Meet icon in a conversation header. `/meet connect` and `/meet disconnect` are system-admin-only commands; `/meet help` shows click guidance to regular users.

**Does it work on Mattermost Team Edition?**
Yes. `min_server_version` is `11.7.0` and the plugin uses standard Mattermost plugin APIs available in Team Edition and Enterprise Edition. Repository tests cover the Go service, OAuth/Calendar HTTP clients, commands, API and webapp logic; live compatibility and Google account behavior are verified during release QA.

**What data does the plugin store?**
In plugin KV: the encrypted shared OAuth token, the `Mattermost Meet` secondary calendar ID, and a short-lived SHA-256 hash of the pending OAuth CSRF state. It does not store rooms or static Meet URLs. Mattermost audit records include actor/session/IP/path metadata and the validated channel ID only, never tokens, member emails, links or message content. Member emails are sent to Google Calendar as attendees when a meeting is created.

**Why do I see a browser alert when clicking the header button?**
The button shows an alert with the server error when a meeting cannot be started, for example when the plugin is not configured, the shared token is invalid, or the request fails. If the browser blocks the new tab, the link was still posted in the conversation, the plugin shows the popup-blocked message, and the link can be opened from the channel. The server also sends an ephemeral message for configuration/token errors.

**Which meeting URLs are accepted?**
Only clean canonical `https://meet.google.com/<meeting-code>` links with a 3-4-3 lowercase letter or digit code. Query strings, fragments, extra paths, lookalike hosts and formatting characters are rejected.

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
