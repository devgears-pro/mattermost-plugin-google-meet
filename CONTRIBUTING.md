# Contributing

Thanks for helping improve Google Meet for Mattermost.

## Requirements

- Go `1.27.5` (pinned in `go.mod`, checked by `make check-go`, and used by CI).
- Bun `1.5.0` (pinned in `.bun-version` and `package.json`). Node.js is not required.
- Python 3 (required by `build/reproducible-tar.py`; override with `PYTHON=...` if needed).

## Setup

```bash
make apply
cd webapp && bun install --frozen-lockfile
cd ..
```

`make apply` generates `server/manifest.go` and `webapp/src/manifest.ts` from `plugin.json`. Both generated files are gitignored; never edit them by hand.

## Checks before opening a PR

```bash
make check-style          # ESLint, TypeScript, go vet, golangci-lint, manifest check
make test                 # Go, build-tool and webapp tests, without touching dist/
make test-scripts         # release script tests
make test-coverage        # explicit Go + webapp coverage reports and thresholds
make check                # style checks + tests
make manifest-check       # validate plugin.json
make dist                 # deterministic dist/pro.devgears.google-meet.tar.gz + .sha256 sidecar
```

CI runs the same lint, typecheck, coverage, build, pinned `govulncheck@v1.11.0`, `bun audit --production`, CodeQL and OpenSSF Scorecard checks. Coverage thresholds are 85% globally for both Go and webapp tests.

## Code guidelines

- Keep the server authoritative. Every route and slash command checks Mattermost permissions on the server; hiding UI is not a permission check.
- Use the shared meeting service for Meet link validation, shared-account OAuth handling, attendee collection and permissions so the HTTP API and slash commands cannot drift. Meet URLs must stay canonical `https://meet.google.com/<meeting-code>` links; reject whitespace, control/format characters and Markdown-capable query payloads.
- State changes write Mattermost audit records (actor/session/IP/path metadata and validated IDs only, never OAuth codes/state, tokens, member emails or content) and use POST/PUT/PATCH/DELETE, never GET. The OAuth callback is a state-protected Google GET redirect.
- Never log secrets, OAuth tokens/codes/state, client credentials, message content or member emails; return generic messages for internal errors.
- Encrypt the shared Google OAuth token with AES-256-GCM before storing it in plugin KV, and keep the Google scope limited to `https://www.googleapis.com/auth/calendar.app.created`.
- Keep webapp business logic out of React components. Typed API requests/responses live in `webapp/src/types/api.ts`, API calls in `webapp/src/client.ts`, and action logic in `webapp/src/meeting.ts`. Avoid `any` and unnecessary type casts.
- All UI strings go through react-intl and `webapp/i18n/en.json`.
- Do not add dependencies that the Mattermost host, Compass or the standard library already provide.
- Pin third-party GitHub Actions to a commit SHA with the version in a comment, and start workflows with `permissions: {}`.
- Update `README.md` when behavior, commands or configuration change.

## Commits and pull requests

- Use a short, clear commit subject.
- Explain what changed, why, and how you tested it.
- Call out permission, authentication, secret or `min_server_version` changes.

## Security

Please report vulnerabilities privately as described in [SECURITY.md](SECURITY.md), not in a public issue.
