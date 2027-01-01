# hsadm

[![CI](https://github.com/happyx94/hsadm/actions/workflows/ci.yml/badge.svg)](https://github.com/happyx94/hsadm/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/happyx94/hsadm.svg)](https://pkg.go.dev/github.com/happyx94/hsadm)

A command line tool for the [Synapse](https://github.com/element-hq/synapse) admin API. One static binary, no
runtime to install, tables for people and `--json` for scripts.

hsadm by Lu Labs, maintained by [@happyx94](https://github.com/happyx94). Built on
[synapse-admin-go](https://github.com/happyx94/synapse-admin-go). Not affiliated with or endorsed by Element or the
Matrix.org Foundation.

If you already use [synadm](https://github.com/JOJ0/synadm) and like it, keep using it; it covers more of the API.
hsadm is for places where a Python install is a pain (minimal containers, CI jobs, a box you SSH into once a month)
and for scripts that want stable JSON and exit codes.

## Install

Download a binary for Linux, macOS or Windows (amd64 and arm64) from
[Releases](https://github.com/happyx94/hsadm/releases), or build it:

```sh
go install github.com/happyx94/hsadm@latest
```

## Setup

```sh
export SYNAPSE_URL=https://matrix.example.org
export SYNAPSE_TOKEN_FILE=~/.config/hsadm/token   # file holding an admin access token
```

`SYNAPSE_TOKEN` works too (it wins over `SYNAPSE_TOKEN_FILE`; `--token-file` wins over both). There is deliberately no flag that takes the token itself, so it doesn't end up in shell
history or `ps` output. Passwords are read from stdin for the same reason.

The token must belong to a server admin. You can copy one from Element (Settings > Help & About > Access token) or
log in as an admin user with the client API.

## Examples

```sh
hsadm users list --admins=true
hsadm users show @alice:example.org
pwgen -s 24 1 > bot.pw && hsadm users create @bot:example.org --password-stdin --user-type bot < bot.pw
hsadm users reset-password @alice:example.org < newpass.txt
hsadm users deactivate @spammer:example.org --erase --yes
hsadm users lock @alice:example.org true
hsadm users whois @alice:example.org
hsadm users suspend @spammer:example.org true
hsadm users redact @spammer:example.org --since 2d --reason spam --yes --wait
hsadm users set-ratelimit @bridge:example.org 0 0   # no rate limits at all for this user
hsadm users find --email alice@example.org
hsadm users delete-media @spammer:example.org --all --yes

hsadm rooms list --order-by joined_members --dir b --limit 20
hsadm rooms delete '!abc:example.org' --block --yes --wait
hsadm rooms delete-status --room '!abc:example.org'
hsadm rooms purge-history '!abc:example.org' --before 365d --yes --wait
hsadm rooms make-admin '!abc:example.org' && hsadm rooms join '!abc:example.org'
hsadm rooms messages '!abc:example.org' --type m.room.message --limit 50
hsadm rooms extremities '!abc:example.org'

hsadm reports list --limit 20
hsadm reports show 42
hsadm reports list --sender @spammer:example.org --json | jq -r '.[].id'
hsadm reports users --target @spammer:example.org

hsadm federation destinations list --failing
hsadm federation destinations get matrix.org
hsadm federation destinations reset matrix.org

hsadm tokens create --uses 5 --expires 7d
hsadm tokens update abcd1234 --uses unlimited --expires never

hsadm media info mxc://example.org/AbCdEf
hsadm media quarantine mxc://example.org/AbCdEf mxc://example.org/GhIjKl
hsadm media list --user @alice:example.org --limit 50
hsadm media delete-before --before 180d --size-gt 10485760 --yes

hsadm stats media --since 30d --limit 10
hsadm stats rooms

hsadm server tasks --status active,failed
hsadm bg status
# After rotating the signing key; put your old key ID and public key here.
hsadm bg resign --old-key 'ed25519:a_old <old public key, base64>' --yes
```

Scripting with JSON:

```sh
# Deactivate regular users that never logged in and are older than a year.
# Appservice users also have last_seen_ts 0 and can't be told apart in this list; check before running.
hsadm users list --order-by creation_ts --json |
  jq -r --argjson cutoff "$(( ($(date +%s) - 31536000) * 1000 ))" \
    '.[] | select(.last_seen_ts == 0 and .creation_ts < $cutoff and .admin == false and (.user_type // "") == "") | .name' |
  while read -r u; do hsadm users deactivate "$u" --yes; done
```

Run `hsadm`, `hsadm <group>` or `hsadm <group> <command> -h` for the full list of commands and flags. Global flags
(`--url`, `--token-file`, `--json`, `--timeout`) can go before the group, after it or after the command. Flags can go
before or after arguments; put `--` before an argument that starts with `-`. Tri-state filters such as `--admins`
take `=true` or `=false`. Room commands take room IDs (`!...`), not aliases; `rooms join`, `rooms make-admin`, `rooms extremities` and `rooms delete-extremities` also take aliases.

## Commands

| Group | Commands |
| --- | --- |
| `users` | `list` `show` `create` `register` `deactivate` `reset-password` `set-admin` `lock` `suspend` `shadow-ban` `redact` `redact-status` `ratelimit` `set-ratelimit` `clear-ratelimit` `whois` `devices` `create-device` `delete-devices` `rooms` `memberships` `pushers` `account-data` `media` `delete-media` `login-as` `activity` `find` `available` |
| `rooms` | `list` `show` `members` `delete` `delete-status` `purge-history` `purge-status` `upgrade` `join` `make-admin` `block` `unblock` `messages` `extremities` `delete-extremities` |
| `reports` | `list` `show` `delete` `users` `user-show` `user-delete` |
| `tokens` | `list` `show` `create` `update` `delete` |
| `media` | `info` `list` `quarantine` `unquarantine` `quarantine-room` `quarantine-user` `protect` `unprotect` `delete` `delete-before` `purge-remote` `quarantine-changes` |
| `federation` | `destinations list` `destinations get` `destinations rooms` `destinations reset` |
| `stats` | `media` `rooms` |
| `background-updates` (`bg`) | `status` `enable` `disable` `start` `resign` |
| `server` | `version` `room-versions` `notice` `tasks` |

Commands that can't be undone (deactivate, redact, device delete, room delete, history purge, room upgrade, token delete, report delete, media delete and purge, a user's media delete, forward extremity delete, event re-signing) refuse to run without
`--yes`. A queued `bg resign` job can't be cancelled through the admin API.

`rooms upgrade` replaces a room with one of another room version through the client API, as the token's user, which
has to be in the room and allowed to send `m.room.tombstone`. `--make-admin` gets it there first if a local user is a
room admin. From version 12 whoever upgrades becomes the new room's creator, so name the old owner with `--creators`:

```sh
hsadm rooms upgrade '!abc:example.org' --to 12 --make-admin --creators @owner:example.org --yes
```

It refuses rooms that are already tombstoned and lower versions unless you pass `--allow-downgrade`.

`users login-as` prints a token for that user without adding a device. It lasts an hour unless you pass
`--valid-for` (0 never expires), and Synapse turns it off when Matrix Authentication Service handles login.
`users activity` counts the invites a user sent and the rooms they joined since `--since` (default 24h), which
helps spot invite spam.
`users available <localpart>` asks Synapse whether a localpart can be registered. It prints `available` and exits 0,
or `taken` and exits 3, so a script can gate a bulk import on it. `@bob:example.org` is a usage error; pass the
localpart `bob`.

`stats media` lists local users by how much they uploaded, largest first; `--since` and `--until` count only media
from that window, which shows who filled the disk last month. `stats rooms` lists the 10 rooms that take the most
database space. It needs PostgreSQL, and media files aren't counted. `users delete-media` then removes what one user
uploaded, newest first unless you pass `--order-by`: up to `--limit` files (default 100), or everything with
`--all`. `users find` answers who owns
an email address, a phone number (`--msisdn 15551234567`) or an SSO login (`--provider oidc-google --external-id ...`),
and exits with 3 when nobody does.

A room with a lot of forward extremities gets slow to send into, since Synapse has to work out the room state across
all of them. `rooms extremities` shows them, and `rooms delete-extremities` deletes the extra ones. Synapse advises
against running that on a schedule (see synapse issue 1760), so it's for one slow room at a time.
`server tasks` shows the background jobs Synapse still remembers, such as room deletes, history purges and
redactions, with their status and errors (Synapse 1.130+; filtering on more than one action or status needs 1.160+).

`rooms purge-history` keeps events sent by local users unless you add `--delete-local`, so on a server that
mostly talks to itself it frees little without it. Room state and the latest message are always kept.

`reports` covers abuse reports users file from their clients: `list`, `show` and `delete` for reported events,
`users`, `user-show` and `user-delete` for reported users (Synapse 1.152+). Deleting a report leaves the event and
the user alone. `rooms make-admin` raises a local user to the level of the room's most powerful local member and invites
it to private rooms; `rooms join` then accepts that invite for the token's user, or force-joins another local user with
`--user`. `--via` names servers to join a room ID through when this server isn't in it yet; Synapse ignores it for aliases.

`federation destinations` shows the servers this one has talked to. When a server stops answering, Synapse waits
longer and longer between retries; `--failing` lists those servers, and `reset` clears the wait once the other side
is back, so the next send goes out right away instead of waiting out the interval. Synapse marks this admin API as
experimental.

`users lock` keeps the account and its sessions, but every API call fails with `M_USER_LOCKED` until it's unlocked.
`users suspend` is softer: the user can still log in and read, but can't send, join, knock, invite, change their
profile or redact other people's messages. Only local users can be suspended.

`users redact` redacts a user's messages, encrypted messages and joins in every room they are in or banned from, or
only in `--rooms`. Reactions, stickers and state changes such as room names stay. It runs as a
background job on the server; `--wait` polls until it's done and exits with 1 if any event could not be redacted.
`--since` and `--until` need Synapse 1.157 or newer, since older servers would ignore them and redact everything,
so hsadm checks the server version first and refuses on older servers.

`users register` creates a user with the server's `registration_shared_secret`, the way `register_new_matrix_user`
does, so it works on a fresh server before there is any admin token. The server needs `registration_shared_secret` or
`registration_shared_secret_path` set. The secret comes from `SYNAPSE_SHARED_SECRET`,
`SYNAPSE_SHARED_SECRET_FILE` or `--secret-file`, never from a flag value, and the password from stdin.
`--token-out` logs the new user in and writes the access token to a new file with mode 0600:

```sh
export SYNAPSE_SHARED_SECRET_FILE=/etc/synapse/shared_secret
hsadm users register admin --admin --password-stdin --token-out ~/.config/hsadm/token < admin.pw
```

It does not work when Synapse uses Matrix Authentication Service.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | success |
| 1 | error (network, permission, server error), or a purge or deletion waited on with `--wait` failed |
| 2 | bad usage |
| 3 | the user, room, event, token, media, purge or federation destination wasn't found, there was nothing to purge, or a localpart is taken |

## Tests

Unit tests run against a fake server. The integration suite runs every command group against a real Synapse
(1.167, SQLite and Postgres) in CI:

```sh
SYNAPSE_URL=http://127.0.0.1:8008 SYNAPSE_TOKEN=... go test -tags integration ./...
```

## License

Apache 2.0
