# Contributing

Thanks for helping improve Google Meet for Mattermost.

## Requirements

- Go version from `go.mod`.
- Bun `1.5.0` (pinned in `.bun-version` and `package.json`). Node.js is not required.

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
go test ./server/...      # Go unit tests
cd webapp && bun run test # Jest tests with coverage thresholds
make test-coverage        # both coverage reports with 85% thresholds
make check                # style checks + tests
make dist                 # produces dist/pro.devgears.google-meet.tar.gz
```

CI runs the same lint, typecheck, coverage, build, `govulncheck`, `bun audit --production` and CodeQL checks. Coverage thresholds are 85% globally for both Go and webapp tests.

## Code guidelines

- Keep the server authoritative. Every route and slash command checks Mattermost permissions on the server; hiding UI is not a permission check.
- Use the shared meeting service for room validation, resolution and permissions so the HTTP API and slash commands cannot drift.
- State changes write Mattermost audit records and use POST/PUT/PATCH/DELETE, never GET.
- Never log secrets, tokens, message content or room URLs; return generic messages for internal errors.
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
