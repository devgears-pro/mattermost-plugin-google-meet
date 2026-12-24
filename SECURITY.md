# Security Policy

## Supported versions

Security fixes are made on the `master` branch. The plugin supports Mattermost server `min_server_version` `11.7.0` and newer, including Team Edition and Enterprise Edition.

| Version | Supported |
| --- | --- |
| `master` / latest release | Yes |
| Older releases | No |

## Reporting a vulnerability

Please do **not** open a public issue for a security problem.

Report it privately:

1. Open the repository's Security tab at <https://github.com/devgears-pro/mattermost-plugin-google-meet/security> and use **Report a vulnerability** if private vulnerability reporting is available.
2. Otherwise, open a short issue asking the maintainers for a private contact channel without disclosing vulnerability details.
3. Include the affected version or commit, steps to reproduce, impact and any suggested fix once you have a private channel.

Please avoid including real Mattermost tokens, Google credentials or user data in reports. The maintainers will investigate and coordinate a fix and disclosure privately.

## Scope

In scope:

- The plugin server (`server/`) and webapp bundle (`webapp/`).
- Authentication and authorization checks for the HTTP API and `/meet` slash commands.
- URL validation for returned Google Meet links and the OAuth callback/state flow.
- Handling and encryption of the shared Google OAuth token, plugin KV data, audit records and logs.

Out of scope:

- Vulnerabilities in Mattermost itself, Google Meet or third-party dependencies. Report those to the respective projects.
- Issues that require a compromised Mattermost admin account or server host.
- Social engineering or denial-of-service against Google Meet.

See the Security notes section of [README.md](README.md#security-notes) for how the plugin handles permissions, input validation, logging and secrets.
