# Local WorkFort mode

In local mode Hive sets itself up from the seed file that Pylon writes for each
service (`workfort.local-seed/v1`, specified in `docs/local-seed-schema.md` in
the Pylon repo). Nobody has to import a policy or create keys.

```bash
hive daemon --local-mode --seed-file /seed/seed.json
```

| Flag | Environment | Default | Meaning |
|---|---|---|---|
| `--local-mode` | `HIVE_LOCAL_MODE` | `false` | Import the seed on the first start, and refuse to run without a policy |
| `--seed-file` | `HIVE_SEED_FILE` | `/seed/seed.json` | Seed to import. An error without `--local-mode` |
| `--oidc-jwks-url` | `HIVE_OIDC_JWKS_URL` | none | Fetch signing keys from here instead of through discovery |
| `--wake-backend` | `HIVE_WAKE_BACKEND` | `flow` with `--local-mode`, else `nexus` | Agent runtime that wakes persistent agents |
| `--flow-runtime-url` | `HIVE_FLOW_RUNTIME_URL` | from the seed | Flow's local agent runtime; the `flow` backend needs it from here or the seed |
| `--default-keeper` | `HIVE_DEFAULT_KEEPER` | none | Identity of the service that keeps ChatGPT sign-ins. Without it the Add account form says that ChatGPT sign-in isn't available. Imported into the database once; change it afterwards with `hive settings keepers set` or in the app |
| `--default-login-keeper` | `HIVE_DEFAULT_LOGIN_KEEPER` | none | Keeper the app offers for claude-acp, agy-acp, github-copilot and grok-acp accounts. Hive never fills it in. Imported once, together with `--default-keeper` |

In local mode Flow's local runtime runs persistent agents and plays Nexus's
part: `POST /v1/agents/{id}/wake` asks Flow to start the agent (see *Waking
Persistent Agents* in `hive-design.md`). Its URL and key come from the seed (see
*Flow's URL and key*) or from `--flow-runtime-url`. Without either Hive still
starts, logs a warning and answers every wake `runtime_unavailable`; with an
explicit `--wake-backend flow` it refuses to start. A wake spec needs no
`node_url` in local mode: there is no Nexus node, and Flow ignores the field.

### Profile changes

With Flow's runtime configured, every local agent has `runtime_switchable: true`.
A profile change with `apply_immediately` restarts the agent through Flow before
Hive answers:

1. Hive checks the agent's hold. A held agent is not stopped; the answer says so
   (`pending_reason` and `warnings`, or `held_agents` for a team default).
2. Hive asks Flow to stop the agent and reads `was_running` from the answer.
   - `true`: Hive asks Flow to start it again, up to three times. It never
     repeats the stop. If every start fails, the answer is 502 and says that the
     agent is stopped and why; the profile stays saved.
   - `false`: the agent stays asleep and gets the change at its next wake.
   - absent (an older Flow): Hive does not start the agent, and warns that the
     restart could not be confirmed.

A team default restarts up to four agents at a time and lists failed restarts in
`warnings`. Without `apply_immediately`, a runtime or ACP harness change waits
for the agent's next restart or wake.

`--local-mode` cannot be combined with `--policy-file` or `--bootstrap-admin`,
which would override the seeded policy.

## Starting

- **First start:** if the database never had a policy, Hive checks the seed and
  imports all of it in one transaction. If the seed is missing or invalid,
  nothing is saved and the daemon exits with an error.
- **Later starts** do not read the file, which may be gone, and log
  `seed ignored: already initialized`. This also holds after someone empties the
  policy, so a later seed cannot regain access. To start over, use a new database.
- Daemons that start together on one PostgreSQL database wait for each other,
  and one of them imports the seed.

Hive refuses a seed with another `schema` or `service`, one that the group or
others can access, and malformed or duplicate keys. Unknown fields are ignored.
The database stores keys as hashes, and logs and errors never contain any.

The seed's issuer, JWKS URL and audience are saved in the database. Each applies
only with `--local-mode`, and only if its flag is not set: `--oidc-issuer`,
`--oidc-jwks-url`, and for the audience `--oidc-client-id` or `--oidc-audiences`.

## Flow's URL and key

The seed can say how to reach Flow's local agent runtime:

```json
"peers": {"flow": {"base_url": "http://flow:17200", "key": "flk_<64 lowercase hex digits>"}}
```

The seed is gone after the first start, so the import saves these two values,
and nothing else from the seed, in plaintext in a file with mode `0600`:

| Database | File |
|---|---|
| SQLite | `<database file>.flow-runtime.json`, next to the database |
| PostgreSQL | `flow-runtime.json` in Hive's state directory (`$XDG_STATE_HOME/hive`), which must survive restarts |

- The file is written just before the import commits. If the import then fails,
  the next start replaces the file. Later starts read only the file.
- A malformed `peers.flow` refuses the whole seed: `base_url` must be an http or
  https URL without credentials, query or fragment.
- If the saved file is malformed, or the group or others can access it, Hive
  logs a warning, does not use it, and answers every wake `runtime_unavailable`.
- `--flow-runtime-url` replaces the file. The saved key is never sent to a URL
  from a flag, so set credentials for that URL too. `--flow-runtime-token-file`
  or a client certificate without `--flow-runtime-url` replaces only the key.
- Daemons that share a PostgreSQL database but not a state directory: only the
  one that imported the seed has the file. Give the others the flags.
- A database that was set up before the seed had `peers.flow` gets no file. Set
  the flags, or start over with a new database.

## Access

| Who | Access |
|---|---|
| `human`, by token `sub` | Everything, on every team. Only `policy:admin` holders can change their rights |
| `identities` with the role `admin` | `agent:manage`: agents, the API keys of local workers, and the first key of an agent without any rights |
| The Flow service: exactly `username` `flow`, `type` `service`, `role` `admin` | `agent:manage` as above, `team:read`: teams, their members and `GET /v1/directory/teams`, and `directory:read`: everyone in `GET /v1/directory/principals`. It has its own policy rule, so no other `admin` gets these reads |
| `identities` with the role `auth-keeper` (the ChatGPT keeper) | `account:keep`: the sign-ins and models of the accounts whose `keeper` it is, and nothing else. Set `--default-keeper` to the same username before the first start |
| `<principal_prefix>*`, and `identities` with the role `local-worker` | `role:read`, `memory:read`, `memory:write`, `task:read`, `task:write` on their own team |

- **The human's `sub` is reserved.** Policy rules match subjects and usernames
  alike, so Hive refuses (`401`) any API key, client certificate or other user
  that goes by the human's `sub`. This stays on if the daemon later runs without
  `--local-mode`. The human's username grants nothing.
- Services and workers are matched by name, so the issuer must not give people
  usernames such as `flow` or `local-worker-…`.
- Seeded keys are also limited by their scopes to the access above.
- An identity with a role that this Hive does not know is skipped with a warning:
  its keys do not work. The rest of the seed is imported.

### Give Flow its directory reads in an older database

Databases that were set up before Flow's seed included `team:read` answer Flow's
`GET /v1/directory/teams` with `403`. Those from before it included
`directory:read` answer its `GET /v1/directory/principals` with an empty list. Hive never widens access on its own at a
start, so an operator repairs them, with access to the database:

```bash
hive admin repair-local-flow-read --db /path/to/hive.db          # shows the change, saves nothing
hive admin repair-local-flow-read --db /path/to/hive.db --apply  # saves it
```

Without `--db` it uses `HIVE_DB`, else Hive's own database. A running daemon
follows within seconds (`--policy-poll-interval`).

- It adds `team:read` and `directory:read`, where missing, to the scopes of Flow's active seeded keys (`seed:flow:*`)
  and to the policy: to Flow's own rule, or, if that rule also names anyone else,
  in a new rule for `flow` alone. Everything else stays as it is.
- It never creates or reactivates a key, and does not restore a removed rule. It
  refuses if Flow has no active seeded key, if no rule gives Flow `agent:manage`
  on every team, or if the database was not set up by a seed.
- Running it again changes nothing.
- The database does not record an identity's `type`. If your seed's `flow` was an
  `agent` and not the Flow service, don't apply it.

## Worker keys

Flow asks for a key for each worker with `POST /v1/api-keys`. In local mode, if
the principal starts with the seeded prefix and is not an agent yet, Hive
registers it in the `local-workers` team in the same transaction. Existing
agents keep their team. The caller still needs `agent:manage` or `policy:manage`.
Without `policy:admin`, the principal can't be a super-admin and the scopes can't
include `policy:admin`; with only `agent:manage`, the scopes must be explicit.

Flow can send `runtime` with the request, for example `acp` or `openai`, to say
which Adjutant it starts. Hive saves it on the worker's agent together with the
key, replacing another runtime. Without it, or if it is blank, the stored runtime
stays. For any other principal, or outside local mode, a `runtime` is refused
with `400`.

New workers have no account until the `local-workers` team has a default profile.
The last step of Add account sets it: there the team is preselected while it has
no default.

Listing the keys of a worker that does not exist returns an empty list.

## Signing keys without discovery

`--oidc-jwks-url` also works without local mode. Hive then never contacts the
issuer, which helps if it cannot reach the issuer at the address in the tokens,
as in a container network. Tokens must still name `--oidc-issuer` exactly,
including any trailing slash, and the audience is still checked. The key cache on
disk is used only for the issuer and JWKS URL that filled it.

## Prefix principals

A policy rule can name a prefix, with or without local mode:

```bash
hive policy rule create --team self --principal 'local-worker-*' --cap task:read
```

It covers every subject or username that starts with the text before `*`. A `*`
anywhere else is rejected, as are group members that contain one. Only
a rule that grants `policy:admin` or `*` needs `policy:admin`, whoever it covers.

Before this, a principal such as `agent-*` was accepted but matched only that
literal name. Such a rule takes effect as a prefix after the upgrade, so check
`hive policy show` for any. A `--policy-file` with another use of `*` in a
principal or group member no longer loads.
