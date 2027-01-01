# Changelog

Notable changes to hsadm. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/)
and the project uses [Semantic Versioning](https://semver.org/). Release binaries and checksums are
on the [releases page](https://github.com/happyx94/hsadm/releases).

## [Unreleased]

## [0.11.0] - 2027-01-01

### Added

- `users available <localpart>` checks whether a localpart can be registered with Synapse's admin API. It prints
  `available` and exits 0, or `taken` and exits 3. Thanks @SatriaBagusNurhadianto (#8).

## [0.10.1] - 2026-12-31

### Fixed

- `NaNd` is no longer accepted as a number of days. It parsed as a valid float, so a flag like
  `--before NaNd` became a meaningless date (in the 1700s on amd64) instead of failing. It now fails
  with the usual `bad duration` error. This covers every flag that takes a duration or a date,
  including `--before` on `media delete-before` and `media purge-remote`, and `--expires` on
  registration tokens.

## [0.10.0] - 2026-12-31

### Added

- `stats media` lists local users by how much media they uploaded, largest first, with `--since`,
  `--until` and `--search`.
- `stats rooms` lists the 10 rooms using the most database space (PostgreSQL only).
- `users delete-media <user> --yes` deletes a local user's uploads, newest first: up to `--limit`
  files (default 100), or everything with `--all`.
- `users find --email`, `--msisdn` or `--provider P --external-id ID` prints the bound user, and exits
  with 3 when nobody is.
- `rooms extremities <room>` and `rooms delete-extremities <room> --yes`. Synapse advises against
  running the delete on a schedule.
- `server tasks` lists the background tasks Synapse still remembers, with `--action`, `--status`,
  `--resource` and `--before` filters (Synapse 1.130+).

### Changed

- Built on synapse-admin-go v0.10.0.

## [0.9.0] - 2026-12-30

### Added

- `users login-as <user>` prints an access token for a local user without adding a device. One hour
  by default; `--valid-for 0` never expires.
- `users activity <user> --since 7d` counts invites sent and rooms joined (Synapse 1.122+).
- `users list --only-deactivated`.
- `media quarantine-changes [--from N] [--all]` reads the quarantine change feed and prints the
  position to resume from (Synapse 1.152+).

### Changed

- Built on synapse-admin-go v0.10.0.

## [0.8.0] - 2026-12-29

### Added

- `users suspend <user> true|false`.
- `users redact <user>` redacts a user's messages, encrypted messages and joins in all their rooms or
  only in `--rooms`, optionally within `--since`/`--until` (Synapse 1.157+, checked before sending).
  `--wait` follows the job, and it needs `--yes`. `users redact-status` shows a job's state.
- `users ratelimit`, `set-ratelimit` and `clear-ratelimit` for per-user overrides. `0 0` turns off
  rate limits for that user.
- `users register <localpart>` creates an account with the registration shared secret, so it works on
  a fresh server with no admin token yet. `--token-out` writes the new token to a new 0600 file.
- `users memberships`, `pushers`, `account-data`, `create-device` and `delete-devices`.
- `rooms messages <room-id>` prints one page of a room's events, with `--type`, `--sender`, `--dir`
  and `--from`.

### Changed

- Built on synapse-admin-go v0.9.0.

## [0.7.0] - 2026-12-27

### Added

- `federation destinations list`, `get`, `rooms` and `reset` for servers this one talks to over
  federation. `list` takes `--failing`; `reset` clears the retry wait once a server is back. All four
  take `--json`, and an unknown server exits with 3.

### Changed

- Built on synapse-admin-go v0.7.0.

## [0.6.0] - 2026-12-27

### Added

- `rooms join --user` takes `--via`, for joining a room ID this server isn't in yet.

### Changed

- Built on synapse-admin-go v0.6.0.

## [0.5.0] - 2026-12-27

### Added

- `reports` for abuse reports: `list`, `show` and `delete` for event reports, `users`, `user-show` and
  `user-delete` for reports against users (Synapse 1.152+). Deleting needs `--yes`. Report text is
  cleaned of control and bidi characters before printing.
- `rooms join <room-id|alias>` joins the token's user, accepting an invite if there is one. With
  `--user` it force-joins a local user instead.
- `rooms make-admin <room-id|alias>` raises a local user to the level of the room's most powerful
  local member.

### Changed

- Built on synapse-admin-go v0.5.0.

## [0.4.0] - 2026-12-27

### Added

- `rooms upgrade <room-id>` replaces a room with one of another version (`--to`). Needs `--yes`;
  `--make-admin` gets the token's user in first, and `--creators` keeps the old owner on top from room
  version 12. Tombstoned rooms and downgrades are refused unless `--allow-downgrade`.
- `server room-versions`.

### Changed

- Server text in error messages is cleaned of control characters.
- Built on synapse-admin-go v0.4.0.

## [0.3.0] - 2026-12-26

### Added

- `rooms purge-history <room-id>` purges old events up to `--before` or `--event`. Local users'
  events are kept unless `--delete-local`. Needs `--yes`; `--wait` polls and exits 1 if it failed.
- `rooms purge-status <purge-id>`.

### Changed

- Built on synapse-admin-go v0.3.0.

## [0.2.0] - 2026-12-26

### Added

- `bg resign` starts Synapse's `event_resign` job (Synapse 1.152+) with `--old-key` and `--before`.
- `users lock`, `users shadow-ban` and `users whois`. `lock` checks the user exists first.

### Changed

- Global flags (`--url`, `--token-file`, `--json`, `--timeout`) also work between the group and the
  command.
- Built on synapse-admin-go v0.2.0.

## [0.1.0] - 2026-12-26

First release: `users`, `rooms`, `tokens`, `media` and `bg` commands for the Synapse admin API.
Every command takes `--json`. The token comes from `SYNAPSE_TOKEN` or a token file, passwords from
stdin.

[Unreleased]: https://github.com/happyx94/hsadm/compare/v0.11.0...HEAD
[0.11.0]: https://github.com/happyx94/hsadm/compare/v0.10.1...v0.11.0
[0.10.1]: https://github.com/happyx94/hsadm/compare/v0.10.0...v0.10.1
[0.10.0]: https://github.com/happyx94/hsadm/compare/v0.9.0...v0.10.0
[0.9.0]: https://github.com/happyx94/hsadm/compare/v0.8.0...v0.9.0
[0.8.0]: https://github.com/happyx94/hsadm/compare/v0.7.0...v0.8.0
[0.7.0]: https://github.com/happyx94/hsadm/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/happyx94/hsadm/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/happyx94/hsadm/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/happyx94/hsadm/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/happyx94/hsadm/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/happyx94/hsadm/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/happyx94/hsadm/releases/tag/v0.1.0
