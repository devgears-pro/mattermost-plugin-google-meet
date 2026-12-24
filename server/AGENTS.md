# AGENTS.md (server)

`server/api`, `server/command` and `server/meeting` show the authentication, permission, validation, audit and error-handling rules below; copy their patterns.

## Security

On `/plugins/{id}/...` requests the server strips spoofed `Mattermost-User-ID` and `Mattermost-Plugin-ID` headers, sets `Mattermost-User-ID` only for a valid session, and checks CSRF tokens on cookie-authenticated non-GET requests. Requests without a session still reach the plugin: `apiRouter` (`/api/v1`) rejects them, and every other route must verify its caller. The rest is the plugin's job.

- Take the acting user only from the `Mattermost-User-ID` header, never from the body, query or path.
- Before reading or changing anything named in a request, check `p.client.User.HasPermissionTo` (system), `HasPermissionToTeam` or `HasPermissionToChannel`. For a post, file or thread, check its channel. Check the permission for the resource being changed: channel actions use a channel permission (`meeting.Service.Start` checks `PermissionCreatePost` on the channel), team actions a team permission, and system-wide admin actions `model.PermissionManageSystem` (`meeting.Service.Connect` and `Disconnect`).
- When a feature has several entry points (slash command, API, webhook), put its checks in one function they all call, as `meeting.Service` does.
- KV records are shared by all users of the plugin: key per-user data by user ID and check ownership on every access.
- Slash commands: the server only checks that the user can post in the channel. Admin subcommands check permissions themselves; replies stay ephemeral unless the channel should see them.
- Routes outside `/api/v1` are unauthenticated. Verify callers with a `"type": "generated"`, `"secret": true` setting compared via `crypto/subtle.ConstantTimeCompare`, or the provider's HMAC over the raw body. Reject everything while the secret is unset; read it from a header, never the query string.
- Requests from other plugins have an empty `Mattermost-User-ID` and the caller in `Mattermost-Plugin-ID`; routes for them check an allowlist.
- `public/` is served to anyone. Never put secrets or private data there.
- Interactive actions, dialog submissions and `post.Props` in hooks are user-controlled. Re-check permissions, and identify the plugin's own posts by `post.UserId`, not by a prop.
- Validate IDs with `model.IsValidId`, check enums and lengths, keep `limitRequestBody`, and cap page sizes.
- `PublishWebSocketEvent` payloads are readable by every recipient: broadcast to a `ChannelId` or `UserId`, never to all users unless the data is public.
- Errors go through `writeError` (logs the cause, returns a generic message).
- SQL uses placeholders; no user input in `os/exec`; check user-supplied path parts with `filepath.IsLocal`.
- Outbound HTTP uses a client with a timeout. User-supplied URLs must be `https` and on an allowlist, so the plugin can't reach internal services. Never forward Mattermost tokens.
- Settings holding credentials get `"secret": true`. Encrypt OAuth tokens before storing them (AES-GCM, key from a generated setting). Never return plugin config to non-admins.
- State changes write an audit record: `plugin.MakeAuditRecordWithContext` + `defer p.API.LogAuditRec`, then `Success()` (see `meeting.Service.Start`, `Connect`, `Disconnect` and `HandleOAuthCallback`). Record denied attempts too, and only validated IDs, never content, credentials or config.
- KV read-modify-write uses `SetAtomicWithRetries`; background jobs use `cluster.Schedule`. The plugin runs on every cluster node.
- Inline hooks (`MessageWillBePosted`, `MessageWillBeUpdated`, `FileWillBeUploaded`) block the user's request: keep them fast. Goroutines you start need their own `recover`.
- Before releasing: `go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...`.

## Tests

- Unit tests drive `Handler.ServeHTTP` with `httptest` from a `NewHandler` built on `plugintest.API` (`server/api/api_test.go`), and exercise `meeting.Service`, `command`, `configuration` and `kvstore` rules with mocked APIs and KV stores.
- Mocked-API tests use `plugintest.API` wrapped in `pluginapi.NewClient`, or the mockgen mocks in `server/command/mocks` and `server/store/kvstore/mocks`.
- Every new route gets a test for the denied case (401/403), not just the happy path.
- testify `require`/`assert`, table-driven when there's more than one case of the same shape, no new test or mocking libraries. Don't assert implementation details like validation order.
- `make test-coverage` enforces an 85% statement coverage threshold for the Go packages.
