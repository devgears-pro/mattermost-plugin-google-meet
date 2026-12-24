# AGENTS.md

Google Meet for Mattermost: a Go server plugin (`server/`) and a React/TypeScript webapp plugin (`webapp/`). Either half can be deleted; the Makefile skips whatever `plugin.json` doesn't declare.

**Before editing `server/`, read `server/AGENTS.md`. Before editing `webapp/`, read `webapp/AGENTS.md`.** See `README.md` for architecture and `CONTRIBUTING.md` for the contributor workflow.

## Commands

While iterating, run the narrow command; `make test` and `make check-style` reinstall Go tools first and do not overwrite `dist/`. The webapp tooling uses Bun `1.5.0`.

```bash
go test ./server/...                              # server unit tests
go test ./server/meeting -run TestSetRoom         # single test
cd webapp && bun run test -- src/manifest.test.tsx # single webapp test
go vet ./... && golangci-lint run ./...           # server lint
cd webapp && bun run lint && bun run check-types
make test-coverage                                # Go and webapp coverage thresholds
make test-scripts                                 # release script tests
make check                                        # full check before pushing
make dist                                         # build the plugin bundle
make mock                                         # regenerate mocks after changing command.Command or kvstore.KVStore
```

`make help` lists the rest (deploy, watch, release bumps, debugger attach).

## Architecture

- `plugin.json` is the source of truth for ID, version, and settings. `make apply` generates `server/manifest.go` and `webapp/src/manifest.ts` from it; both are gitignored, so never edit them. A fresh checkout doesn't compile until `make apply` runs. Never edit `dist/`, `server/dist/` or `webapp/dist/`.
- Project-specific make targets go in `build/custom.mk`.
- `min_server_version` is 11.7.0, the oldest supported ESR. Don't use plugin API methods, host webapp exports or React 19 APIs newer than that without bumping it. CI runs lint, typecheck, coverage tests, build, security checks and CodeQL.

## Rules that apply everywhere

- The server only authenticates plugin requests. Every route and command that touches data checks the user's permission on that object, on the server; hiding UI is not a check.
- Anything that changes state uses POST, PUT, PATCH or DELETE. The server's CSRF check doesn't cover GET.
- Never send internal errors to clients or write secrets, tokens or message content to logs.
- Don't add dependencies the host, Compass or the standard library already provide. Fix CodeQL alerts instead of adding exclusions to `.github/codeql/codeql-config.yml`; the only one is `go/log-injection`, which the server excludes too.
- In GitHub workflows, pin third-party actions to a commit SHA with the version in a comment, and start from `permissions: {}`.

## Pull requests and commits

- Commit subject: one succinct line. Don't add a `Co-Authored-By` line for the agent.
- In the PR description, call out any change to permissions, authentication, secrets or `min_server_version`.
