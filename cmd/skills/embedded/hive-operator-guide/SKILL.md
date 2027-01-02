---
name: hive-operator-guide
description: Administer Hive teams, role hierarchies, role documents, agents, pool leases, HuJSON policies, and hvk_ scoped API keys.
---

# Hive Operator Guide

Operators and orchestrators manage team topology, role inheritance, agent pool leases, policy rules, and `hvk_` credentials through the `hive` CLI.

## 1. Teams, Roles, and Role Documents

```bash
hive teams list --json
hive teams create Engineering --slug engineering --sharkfin-handle eng --json
hive teams update <team-id> --display-name "Engineering" --sharkfin-handle ""   # "" clears the handle

hive roles create base-agent --json
hive roles create backend-engineer --parent <base-role-id> --json

cat standards.md | hive docs create --role <role-id> --title "Coding Standards" --content-file -
hive docs list --role <role-id>
```

### Role owners and locks

A role can belong to one team, so the team's lead can maintain it (and its
documents) without write access to org-wide roles or base prompts. Roles without
an owner, built-in roles and base prompts still need a `team: "*"` grant.

```bash
hive roles create team-dev --owner-team tm_abc          # needs role:write on that team
hive roles owner rl_x tm_abc                            # move a role; "none" removes the owner
hive roles lock rl_x locked                             # inherit | locked | unlocked
hive teams update tm_abc --lock-roles=true              # lock the roles that follow the team
```

Policy for a team lead (`role:read` is checked against the caller's own team, so
give it with `"*"`):

```json
{"team": "*",              "principals": ["showrunner-lead"], "capabilities": ["role:read"]},
{"team": "showrunner",     "principals": ["showrunner-lead"], "capabilities": ["role:write"]}
```

While a role is locked (its own `locked`, or `inherit` in a team with locked
roles) every write also needs `role:lock` for that team, and so does changing a
lock, in either direction. Only admins (global `policy:manage`, `policy:admin` or `*`) have `role:lock` unless a rule
grants it (to users or agents); an API key needs it, or an admin scope, in its scopes. A refusal
names whether `role:write` or the lock is the reason. A role with an owner can
only be the parent of roles of the same owner; a team that owns roles cannot be
deleted.

### Roles of people

Grant a role to a person, or to the people of a team, so that other services can
check it. It gives no rights in Hive, agents never get it, and a child role doesn't
include its parent.

```bash
hive roles grant rl_x --user <oidc-sub>
hive roles grant rl_x --team tm_abc       # everyone who can add members to tm_abc can now hand out rl_x
hive roles grants --team tm_abc           # also --user <oidc-sub>: direct grants only
hive roles revoke rl_x --user <oidc-sub>
hive teams directory                      # the roles each person holds, by ID
```

Granting and revoking need the rights to change the role (`role:write` for its
owner, `role:lock` while locked); with `--team` also `team:manage` on that team.

### Team slugs, members and the directory

- The slug is derived from the name unless you pass `--slug`. Choose it with care:
  it is immutable, and a deleted team keeps its name and slug reserved forever.
- An agent has one primary team (`--team`) and may be a member of more teams.
  Primary-team agents are members automatically; add them explicitly only to
  grant `--can-hold-handle`.
- For users, `--principal` is the immutable OIDC `sub` and `--username` the exact
  Sharkfin username. For agents, the principal is the agent ID (the name in its
  certificate), not the display name; renaming an agent keeps its memberships.

```bash
hive teams members add <team-id> --kind agent --principal agent-eng-worker --can-hold-handle
hive teams members add <team-id> --kind user --principal <oidc-sub> --username alice
hive teams members list <team-id>
hive teams members remove <team-id> --kind agent --principal agent-eng-worker
hive teams directory --json                      # every team with its effective members
hive teams directory --if-none-match <etag>      # "Not modified" when unchanged
```

#### Outside testers

One team per tester, with one user member whose principal is the tester's
subject `tester:<sub>` exactly as Sharkfin sees it. It gives the tester no Hive
rights (Hive trusts only the main issuer). Slugs and names are never reused, so
a returning tester with the same name needs a new name such as `tester-ana-2`.

```bash
# Onboard
hive teams create tester-ana --slug tester-ana --json
hive teams members add <team-id> --kind user --principal tester:<sub> --username t-ana
# Remove
hive teams members remove <team-id> --kind user --principal tester:<sub>
hive teams delete <team-id>
```

Reading needs `team:read` (implied by `team:manage`); changes need `team:manage`.
Creating an agent or moving it to another team changes membership, so it needs
`team:manage` as well as `agent:manage`. Renaming an agent needs both too. Before
upgrading, add `team:manage` to the rules of operators who do this. Deploy a Hive
build that knows `team:read` before granting it. Every change is written to the daemon log as an `audit` entry.

`hive directory principals` lists humans and agents with their teams. Any signed-in caller sees itself and those it
shares a team with, and only the shared teams. A service that needs everyone (Flow, Nexus, Pylon, Uplink) needs
`directory:read` on every team; `team:read`, `agent:read` and team-limited grants don't give it:

```bash
hive policy rule create --team '*' --principal agent:<service> --cap directory:read   # needs policy:manage
```

Without it such a service gets a short or empty list, not an error. So grant it before upgrading to the first version
that knows it: run the command above with the new version's CLI and `--db <DSN>`, since the older daemon refuses it. In local mode, `hive admin repair-local-flow-read`
adds it for Flow in an older database.

`hive export` keeps team slugs, display names and handles, tool sets and the agents' references to them, projects,
agents' projects and organization, team and project memory, but not explicit members, base prompts or the images
reported for tool sets.

### Team memory

Documents shared by a team. Members (agents and users) can read them without a rule
and agents get those of their primary team in provisioning. Let a team's agents write
with a `team:memory:write` rule; `team:manage` implies it. Deploy a Hive build that
knows `team:memory:write` before granting it. Deleting a team deletes its memory.

```bash
hive policy rule create --team self --principal group:team-leads --cap team:memory:write
hive memory list --team <team-id>
hive memory create --team <team-id> --title "Conventions" --content-file ./conventions.md
```

### Organization and project memory

Memory has four levels, broadest first: organization, team, project and agent;
provisioning returns them in that order. Every agent reads organization memory;
changing it needs `agent:manage` across all teams. A project (such as `sharkfin`)
belongs to a team; its agents, set with `--project`, share its memory with the
team. Its agents and `agent:manage` holders on its team can change that memory.
Agents that work across projects (for example `workfort-lead`) get no project.

```bash
hive memory create --org --title "House Rules" --content-file ./rules.md
hive project create sharkfin --team <team-id>
hive agents update sharkfin-lead --project sharkfin
hive project suggest          # preview <project>-<role> names; changes nothing
hive project suggest --team <team-id>  # only that team (agent:read on it is enough)
hive memory list --project sharkfin
```

A project's Leads are assigned explicitly, never inferred from agent names. Changing them
needs `project:lead:manage` on the project's team, and an agent can't add itself:

```bash
hive project leads get sharkfin                         # ID, name, revision and Leads (alias: list)
hive project leads set sharkfin sharkfin-lead           # replaces the whole list
hive project leads set prj_abc123 sharkfin-lead sharkfin-dev --revision 3
hive project leads set sharkfin --clear                 # removes every Lead
```

Without `--revision`, `set` replaces whatever is current. To change a list you read earlier,
pass its revision and the project ID (a name may belong to another project by now): a stale
revision is refused with 409, so read the Leads again and decide again. With `--json` both
commands print `project_id`, `lead_agent_ids` (left out when there are none) and `revision` (a string).

Memory documents have a load: `always` (default) or `reference`. Reference
documents are left out of provisioning (which reports `reference_counts` per
level) and found on demand with `hive memory search` / MCP `search_memory`; use
it for large collections such as a project's 150 research documents
(`hive memory create --project sharkfin --load reference ...`).

`hive export` carries projects (`projects/`), agents' projects and organization, team
and project memory (`documents/org--*.md`, `team-*--*.md`, `project-*--*.md`).
`hive import --upsert` matches memory by kind, owner and title, and refuses a
project that exists in another team: project names and teams never change. An
agent file without `project` clears the agent's project on `--upsert`. Imports
through `--db` keep memory authors and editors; through the API, the importer
becomes the author. Document files carry `load: reference` for reference
documents; files without `load` import (and upsert) as `always`.

### Document attachments

Files can be attached to every kind of document (organization, team, project and agent
memory, and role documents). The daemon's `--attachment-storage` says where new files are
kept: `db` (the database, the default), `fs` (files below `--attachment-dir`) or `s3` (an
S3-compatible object storage, `--attachment-s3-endpoint`). They need no permission of
their own: reading them takes the right to read the document, adding and deleting them
the right to change it. Built-in role documents, and memory while memory is disabled,
take no changes.

```bash
hive docs attachments add <doc-id> ./style-guide.pdf        # also: hive memory attachments
hive docs attachments list <doc-id>
hive docs attachments get <doc-id> <att-id> -o ./style-guide.pdf
hive docs attachments rm <doc-id> <att-id>
```

- Limits: 10 MiB per file (413), and per document 50 files and 50 MiB in total (409).
  With `db`, the database and its backups grow by the size of the files. With `fs`, back up
  the directory together with the database.
- Deleting a document, or its owner, deletes its attachments for good. Restoring the
  document does not bring them back: attachments have no history.
- `hive export` and `hive import` do not carry attachments. To move a fort with them,
  copy the database itself with the database's own tools, and keep the object storage, or
  copy the directory of `fs`.
- Uploads and deletions are in the audit log (`document.attachment.create`,
  `document.attachment.delete`), with name, size and digest but no content.

### Document history

Hive keeps every version of memory and role documents, with who changed it and
when, also after the document or its owner (agent, role, team, project) is
deleted. Use it to find out when a memory went wrong or why an agent behaves
differently.

```bash
hive memory history <doc-id>                 # newest first, without content (hive docs for role documents)
hive memory show <doc-id> 3                  # one version with its content
hive memory restore <doc-id> 3               # write version 3 as a new version; also brings back a deleted document
curl -H "Authorization: Bearer $TOKEN" "$HIVE_URL/v1/documents/deleted?level=team"     # find deleted documents
curl -H "Authorization: Bearer $TOKEN" "$HIVE_URL/v1/documents/<doc-id>/revisions"     # the same through the API
```

To see which versions an agent had loaded at a time (provisioning records them when the set changes):

```bash
hive agents loaded-documents <agent-id> --at 2026-12-01T10:00:00Z   # default now; purged versions show no title
```

Lists return 50 versions (`?limit=`, at most 200); pass `NextBefore` from the answer
as `?before=` for the next page. Whoever may read a document may read its history,
also after its deletion; once its owner is deleted too, that takes `policy:manage`.
A 404 means that the document is unknown or that you may not read it.

- The upgrade that added the history made each document's content its version 1
  (`baseline`). Earlier edits were not kept and cannot be recovered.
- Versions are never deleted automatically, so the database grows with every edit. To
  free space or remove a secret that was saved by mistake, purge old versions. It
  needs `history:purge` (no default grant; admins, with global `policy:manage`, `policy:admin` or `*`, have it). Try with `--dry-run`:

  ```bash
  hive memory purge --document <doc-id> --keep-last 5 --dry-run
  hive memory purge --agent <agent-id> --before 2026-06-01
  hive memory purge --document <doc-id> --revisions 3,4 --reason "secret saved by mistake"
  hive memory purge --org --keep-last 10        # org memory needs a team "*" grant
  hive memory purge --team me --keep-last 10    # also --project; role documents: hive docs purge --role <id>
  hive policy rule create --team '*' --principal group:admins --cap history:purge
  ```

  A purge removes the title and content for good; the row (number, action, actor, time,
  who purged and when) stays. The current version of an existing document is never
  purged, and a purged version cannot be restored. SQLite is opened with
  `secure_delete` and its log truncated after a purge; in PostgreSQL the old text
  stays until `VACUUM` and until backups expire. Deploy a Hive build that knows
  `history:purge` before granting it.
- `hive export` and `hive import` do not carry the history. To move a fort with its
  history, copy the database itself with the database's own tools.

## 2. Agents and Role Composition

```bash
hive agents create --id agent-eng-worker --name agent-eng-worker --team <team-id> --model claude-sonnet-5-5
hive agents set-roles agent-eng-worker --role <backend-role-id>:1 --role <base-role-id>:2
hive agents get agent-eng-worker --json
hive get-provisioning --agent agent-eng-worker --json
```

### Org hierarchy (`lead_id`)

An agent may report to one lead agent (any team). Cycles and self-reference
are rejected (422); an unknown lead is 404. Deleting a lead clears `lead_id`
on its direct reports.

```bash
hive agents create --id agent-eng-worker --name agent-eng-worker --team <team-id> --lead eng-lead
hive agents update agent-eng-worker --lead other-lead   # omit --lead to keep, --lead "" to clear
hive agents list --lead eng-lead                        # direct reports
```

Read-only consumers (e.g. Sharkfin) need only `agent:read` to list and look up
agents; every mutation stays `agent:manage`. Deploy a Hive build that knows
`agent:read` before granting it in policy, since unknown capabilities are
rejected.

### Worker profiles (accounts, presets, agent/team profiles)

Provider accounts are keyless (`--credential-ref` names a secret the runtime
resolves; never paste a raw key). Accounts, presets and team defaults need
`agent:manage`; Team Leads with `agent:configure` may set the profile of any
agent whose lead is them, including `<project>-dev` (the project's default
worker profile). Saving bumps `profile_revision`; `--apply-now` also requests
a runtime restart.

`openai-chatgpt` (a ChatGPT subscription) refuses a base URL and
runtime, harness or provider overrides. Its profiles take `context_window`, `compact_threshold`,
`reasoning_effort` and `compact_reasoning_effort`, and refuse `temperature`, `top_p`,
`max_output_tokens`, `echo_reasoning_content` and `extra_body`.

Users add one in Hive's page, inside the WorkFort desktop app: Accounts & Models > Add account > ChatGPT >
"Continue with ChatGPT". Its sign-in is kept by one principal, the account's `--keeper`. New accounts get the daemon's
the default keeper (for example the Adjutant keeper; `hive settings keepers set --default-keeper <name>`) and a credential named after the account;
explicit `--keeper` and `--credential-ref` values win, but a credential name that another account or the `auth_share`
inventory already has is refused (409). Without a default keeper the page says sign-in isn't available.
The last step sets a model on the account as the default profile of the chosen teams; until a team or agent selects the
account, nothing runs on it.
`anthropic-api`, `google-api`, `xai-api` and `openai-compatible` accounts can use the same sign-in to take an API key through the
keeper, but only when you set `--keeper` (the default keeper is never applied to them). Without a keeper they keep
reading the key from the agents' secrets directory. With one, the credential is a folder in the auth share named by
`--credential-ref` (default: the account name; 409 when taken).
`claude-acp`, `agy-acp`, `github-copilot` and `grok-acp` accounts with a `--keeper` sign in with their own program, run by the
keeper: the user's click calls `POST /v1/catalog/accounts/{account}/sign-in/start` (global `agent:manage`), the keeper
sees `start_id` in `GET /v1/catalog/sign-ins` and answers with `PUT .../sign-in/request` carrying `start_id` and the
link `url`. A start expires after 5 minutes. Setting a keeper on an existing `claude-acp`, `agy-acp` or `grok-acp` account keeps its `credential_ref`
(its login folder is already in the inventory); `github-copilot` gets the full 409 check. The suggested login keeper (`hive settings keepers set --default-login-keeper <name>`) is only shown
to the app (`default_login_keeper`); Hive never fills it in. Without a keeper nothing changes, and a keeper may still
report and read the account's models.
The keeper lists its accounts with `GET /v1/catalog/sign-ins` and may push their models.
Changing the keeper or the kind signs the account out. A scoped API key for the keeper needs
`account:keep`.

`github-copilot` runs the GitHub Copilot CLI over ACP (`adjutant-acp`/`copilot`/`github-copilot`).
`--credential-ref` is optional: name a secret holding a PAT (`/run/secrets/<ref>`), name a shared
device-flow login (`/run/workfort-auth/<ref>`, used as `COPILOT_HOME`), or leave it empty.

Grok has two kinds, and neither falls back to the other:

- `grok-acp` is a Grok subscription. It runs the Grok Build CLI over ACP (`adjutant-acp`/`grok`/`xai`).
  `--credential-ref` names a shared login (`/run/workfort-auth/<ref>`) and is optional. It never uses an API key.
- `xai-api` is a pay-as-you-go key from the xAI Console (`adjutant-native`/`responses-loop`/`xai`).
  `--credential-ref` is required. It refuses a base URL, so the key only goes to xAI; use `openai-compatible` for another
  host. Its profiles take `reasoning_effort` (`low`, `medium`, `high` or `max`, as the model allows).

```bash
hive catalog accounts create claude-work --kind claude-acp --credential-ref claude-work
hive catalog accounts create copilot --kind github-copilot --credential-ref copilot-token   # PAT secret
hive catalog accounts create copilot-shared --kind github-copilot --credential-ref copilot-login  # shared login
hive catalog accounts create grok --kind grok-acp --keeper <keeper>   # subscription, sign in from the page
hive catalog accounts create xai --kind xai-api --credential-ref xai-api-key --tier overflow   # API key secret
hive catalog accounts create local --kind openai-compatible --base-url http://127.0.0.1:8000/v1
hive catalog accounts create chatgpt --kind openai-chatgpt   # default keeper and credential name
hive catalog presets create kimi --provider openai-compatible --model '*kimi*' --settings '{"echo_reasoning_content":true}'
hive catalog models add local moonshot/kimi-k3
hive catalog models add claude-work claude-sonnet-5-5 --complete   # the whole current list: others become unavailable
hive catalog presets create hide-old --model 'claude-haiku-4-5' --hidden   # an admin hides a model; a report cannot bring it back
hive catalog models list claude-work --all   # also unavailable and hidden models
hive profile set hive-dev --account claude-work --model claude-opus-5-5 --settings '{"context_window":200000}' --apply-now
hive profile get hive-dev
hive profile card hive-dev                      # public view, no base_url/credential_ref
hive profile issues                              # models in use that are no longer offered (--json)
hive get-provisioning --project hive --work-item wi_123 --json
```

#### Multi-account routing

Hive filters and orders the accounts a dispatcher (Flow) may run an agent's work on; Allot picks among them by
quota. Accounts take `--tier subscription|overflow` (`api` is an alias of `overflow`), `--routable=false` (only
pinned profiles use the account), `--allot-provider` and `--allot-account`. Discovered models map native IDs to a
`--canonical-model` and an Allot `--allot-group`; both are kept when a later refresh leaves them out. Profiles take
`--canonical-model`, `--strategy`, `--avoid-cold-start`, `--allowed-accounts`, `--denied-accounts` and
`--allow-overflow`. Dispatchers need `profile:resolve`; deploy a Hive build that knows it before granting it.

```bash
hive catalog accounts create anthropic-key --kind anthropic-api --credential-ref anthropic-key --tier overflow
hive catalog accounts update claude-work --allot-account work
hive catalog models add agy agy-opus-native --canonical-model claude-opus-5-5 --allot-group 3p
hive profile set flow-dev --account claude-work --model claude-opus-5-5 --canonical-model claude-opus-5-5 \
  --allowed-accounts claude-work,agy --allow-overflow
hive profiles resolve-candidates flow-dev --model claude-opus-5-5
hive policy rule create --team '*' --principal <flow-identity> --cap profile:resolve
```

#### Device access (Scope Device Bridge)

Owners manage who may use their devices with `hive devices grants` (signed in with OIDC). The allow-list is
sufficient: the agents and teams on it need no `device:use` policy rule. Disabled agents are refused even when listed.
Nexus asks `POST /v1/authz/check` on behalf of the agent and needs `authz:check`.

```bash
hive policy rule create --team '*' --principal <nexus-identity> --cap authz:check
hive devices grants add android R58M123 --agent dev-claude --team mobile
hive devices grants list   # every device of yours that has grants
```

Three more things need `authz:check` on `--team '*'`, and only a service gets them (an identity that is neither a
person nor a registered agent; those get 403 even with `*`):

- `"owner_lend": true` in `POST /v1/authz/check`: may the owner lend the device to this principal for one lease? The
  borrower needs a `device:use` policy rule (nobody has one by default) but no standing grant, and none is made:
  `hive policy rule create --team self --principal group:device-users --cap device:use`.
- `"session_grants": {"agent_ids": [], "team_ids": []}` in the same request: may this principal use a device that is
  shared for one session only? Only the list in the request counts, not the stored grants, and an empty one denies
  everyone. No `device:use` policy rule is needed, and nothing is stored.
- `GET /v1/authz/invalidations/stream`: server-sent events when a grant, an agent's access, a team or the policy
  changes, so that Nexus can end device leases at once. A proxy in front of Hive must not buffer it or cut it off
  while keepalives arrive (every 10 seconds).

Upgrade every instance before you rely on the stream: older ones announce nothing. After you restore a database from
a backup, give the log a new epoch before you start Hive, or a service could take new events for ones it already has:

```sql
UPDATE authz_invalidation_state SET stream_epoch = lower(hex(randomblob(16)));               -- SQLite
UPDATE authz_invalidation_state SET stream_epoch = replace(gen_random_uuid()::text, '-', ''); -- PostgreSQL
```

#### Replacing agents through Nexus

With `--nexus-url` set on the daemon, `--apply-now` also replaces the agent: it finishes its turn, then its VM is
stopped, updated in place and started again. Register the VM first (needs `agent:manage` across all teams). The
VM's saved environment variable `ADJUTANT_AGENT_NAME` must be exactly the agent's ID; the VM's name does not matter.

```bash
hive agents update hive-dev --nexus-vm-id <vm-id>   # "" clears it
hive agents replace hive-dev                        # replace without a profile change
hive agents replacements hive-dev                   # progress, failure reasons and the current lock
```

- One agent is replaced at a time. An agent that does not become idle within 35 minutes keeps running and the
  replacement fails. If the new version does not come up, Hive restores the previous image and environment.
- Daemon settings: `--nexus-client-cert`, `--nexus-client-key` and `--nexus-ca-cert` (or `--nexus-token-file`),
  and `--nexus-auth-share` (below). `--runtime-images`, `--runtime-env`, `--default-keeper` and `--default-login-keeper` are
  deprecated: see below.
- The environment variables that the VMs of a runtime get live in Hive's database: `hive runtime-env list`,
  `hive runtime-env set <runtime> KEY=VALUE...` (replaces all of them; `--empty` for none) and
  `hive runtime-env delete <runtime>` (agent:manage on every team), or Accounts & Models → Runtime environment. A change
  needs no restart of Hive and reaches a VM at its next wake, switch-on or replacement; a removed variable stays on
  an existing VM until that is created again. They are never for secrets: Hive refuses secret-like names (such as
  `API_KEY`, `GITHUB_TOKEN` or `DB_PASSWORD`) and `ADJUTANT_AGENT_NAME`. Without an entry a runtime uses that of its
  alias (see `adjutant-native` below).
- The default keepers live there too: `hive settings keepers get` and `hive settings keepers set` (policy:manage), or
  Accounts & Models → Default keepers. A flag that is left out stays, an empty value clears that keeper.
- `--runtime-env`, and `--default-keeper` with `--default-login-keeper`, are imported once, on the first start that has
  them, unless the setting was changed before. Then they are ignored with a warning, and deleted or cleared values never
  come back: remove the flags. When the first import has a refused variable name Hive does not start: take the
  variable out of the flag, and mount secrets instead.
- `--nexus-auth-share <share>` (`HIVE_NEXUS_AUTH_SHARE`, for example `workfort-auth`) lets Hive manage the accounts'
  login folders: every replacement makes `<share>/<credential_ref>` the VM's only folder of that share, or removes them
  all when the profile uses an API key, a local model or no credential. Other shares stay, and a failed start puts the
  old folder back. Hive reads the VM back and never starts it with other login folders than that.
  It needs Nexus `v0.57.0` or later, `allow_subpaths: true` (best with `subpaths_only: true`) on that share in Nexus,
  and `vm:launch` on the agents' VMs for Hive's identity. Empty (default): Hive never changes shares, and an operator
  mounts each account. It is only for shared logins; API key secrets still need to be mounted by an operator.
- "ambiguous login share": the VM has a share such as `<share>/a/b` or `<share>/`. Detach it in Nexus, then replace the
  agent again. "it is unknown whether credential_ref ...": sync the credential inventory. The agent was left as it was.
- "the VM's login folders are not verified": the VM stays stopped. Check its shares in Nexus before you start it.
- "this Nexus cannot change the shares of a VM": update Nexus, or mount the folder yourself. The agent was left as it was.
- An agent whose account changed while it was switched off may fail to start because the folder is not mounted. Run
  `hive agents replace <agent>`, which attaches it.
- In a wake spec, name one account's folder as `<share>/<credential_ref>`. The bare auth share is refused, because it holds
  every account's login. Hive updates the folder there after a successful switch.
- The runtime images map runtime to tool set (variant) to image. They live in Hive's database and take effect without
  a restart; change them with `hive runtime-images set <runtime> <tool-set> <image>` and
  `hive runtime-images delete <runtime> <tool-set>` (agent:manage on every team), or under Accounts & Models →
  Runtime images. Give the images with the same tools the same tool set name under each runtime, and list every image
  agents run on. An image may belong to one runtime and tool set only. The old `--runtime-images` flag is imported
  once, while the database has none, then ignored with a warning: remove it.
  An agent keeps its image unless its runtime changes; then it gets the same variant of the new runtime. Tags are
  ignored when Hive looks up the current image. The new image must already be on the VM's node.
- Agents without a profile use the runtime of their agent record. Keep Adjutant's names there (`acp`, `claude`,
  `claude-agent-acp`, `agy`, `antigravity`, `openai`, `native`), because Adjutant does not start on `adjutant-acp`.
  Hive looks them up as `adjutant-acp`, `adjutant-openai` or `adjutant-native`, unless the runtime images or
  the runtime environment list the name itself.
- `adjutant-native` (`native`) is Adjutant's newer name for `adjutant-openai` (`openai`); the two are aliases both
  ways. When the runtime images or the runtime environment list only one of them, agents of the other use it. Once both
  are listed, each agent uses its own exactly, so an `adjutant-native` agent moves from an `adjutant-openai` image
  to the `adjutant-native` one. Tool-set images reported for one also serve agents of the other until an image for
  their own runtime is reported, which then wins.
- "is not listed in the runtime images" or "no image is configured for variant": add the image with
  `hive runtime-images set`; no restart is needed. The agent was left running.
- "nexus has no VM with this ID" or "belongs to another agent": correct the mapping with `--nexus-vm-id`. Hive
  never searches for a VM.
- "ADJUTANT_AGENT_NAME ... is missing or not readable": set it to the agent's ID in the VM's environment, or give
  Hive `vm:launch` or `vm:exec` on that VM; without either, Nexus hides the environment.
- Rollout tools must hold the agent's lock before they drain, stop or update its VM:
  `POST /v1/agents/<id>/replacement-lock` with `{"holder":"<run>","ttl_seconds":600}`. Repeat the call to renew,
  and `DELETE` with `?holder=<run>` when done. A 409 names the holder and `expires_at`.

#### Automatic recovery to the last verified state

Hive remembers the last image and own profile each agent was verified to run with (never secrets or VM environment):
after a verified replacement, switch-on or recovery, or when a rollout tool reports it. A monitor that sees an agent
fail to start asks Hive to put it back there:

```bash
hive agents recover hive-dev                          # queued (202), or skipped/noop with the reason (200)
hive agents verified-state hive-dev                   # image, own profile, source and the last recovery
hive agents verified-state hive-dev --set-image <ref> # record an image you verified, with the current own profile
hive agents verified-state hive-dev --set-current     # the same with the image Nexus reports for the VM
```

- API: `POST /v1/agents/<id>/recover`, `PUT /v1/agents/<id>/verified-state` with `{"image":"<ref>","source":"<label>"}`
  (both optional; `source` defaults to `external`), `GET /v1/agents/<id>/verified-state` (404 while none is
  recorded). `GET /v1/agents/<id>/replacements` includes `verified_state`. Recover and PUT need the same rights as the
  replacement lock; GET also `agent:read`. Hive does not poll: recovery only happens on this call.
- Hive checks the agent itself and never trusts the caller: it recovers only when Nexus gave up restarting the VM
  (`health.gave_up`) and Adjutant reports `unhealthy_reason: start_failed`. `sign_in`, `provider_limit`,
  `prompt_failed`, `starting` and healthy agents are skipped with `ineligible_reason`; `not_gave_up` while Nexus still
  restarts it.
- Also skipped: `disabled` (switched off), `locked` (with `lock_holder`), `replacement_in_progress`,
  `no_verified_state`, `image_missing` (the verified image is not on the node; Hive logs an `ALERT`) and
  `already_attempted`: each change of image and profile is recovered from at most once, until a new state is
  verified. `noop` with `already_on_verified_state` means there is nothing to go back to.
- Only the agent's own profile is restored, never a team profile. The image goes back only when the VM still runs the
  last image Hive placed there. A rollout tool that changes images itself must report each verified image with
  `PUT .../verified-state`; otherwise Hive leaves the image alone (`unmanaged_image`, audit
  `agent.recovery.unmanaged_image`) and restores only the own profile.
- A recovery does not drain (the agent has no turn to lose) and does not wait for someone else's lock. If the agent
  still does not come up, it is not rolled back: the VM is left running for inspection, and Hive logs
  `ALERT recovery: ...` and audits `agent.recovery.failed`. Other audit events: `agent.recovery.triggered`,
  `agent.recovery.applied`, `agent.verified_state.put`.

#### Tool sets

A tool set lists the tools that a group of agents needs: RPM packages, downloaded binaries, environment variables and
checks. Hive only stores it. A build script builds the images and reports them, and Hive then replaces the set's agents
one at a time. Changes need `agent:manage` across all teams.

```yaml
# media.yaml
description: Audio and video tools
packages:
  - name: ffmpeg-free
  - {name: x264, source: rpmfusion-free}   # a source the build script knows
binaries:
  - name: tool
    version: "1.10"                        # quoted: YAML reads 1.10 as 1.1
    arch:
      amd64: {url: "https://example.com/tool-amd64.tar.gz", sha256: <64 hex>, path: tool/bin/tool}
      arm64: {url: "https://example.com/tool-arm64", sha256: <64 hex>}   # no path: the download is the program
env: {TOOL_HOME: /opt/tool}                # never secrets; not PATH, LD_*, ADJUTANT_* or HIVE_*
checks:
  - name: tool-runs
    script: tool --version
```

```bash
hive tool-sets apply media --file media.yaml        # create or replace
hive tool-sets list
hive tool-sets get media                            # revision and current images
hive agents update hive-dev --tool-set media        # applied by the next replacement; "" clears it
hive tool-sets delete media                         # refused while an agent uses it
```

What the build script does:

1. Read the sets with `hive tool-sets list --json`. For each runtime and node, build when `images` has no entry or its
   `set_revision` is lower than `revision`.
2. Install `packages` and `binaries` (check `sha256`), set `env`, and run `checks` in the finished image. Use a new image
   name or tag for every build: a name belongs to one set and runtime, and must not be among the runtime images.
3. Load the image on the node, then report it with the `revision` it read in step 1:

```bash
hive tool-sets report-image media --runtime adjutant-acp --node <node-id> --image localhost/adjutant-acp-media:7 --revision 3
```

The output lists the agents that are `queued`, and those `skipped` with the reason. Follow a rollout with
`hive agents replacements <id>`.

- `--runtime` is the name used in the runtime images, also for agents whose record says `claude` or `openai`.
- If an agent does not come up on the image, it gets its old image back, the image is marked as failed and the
  remaining agents are not touched ("Not started: image ... failed on agent ..."). Agents that were replaced before
  that stay on it until their next replacement. Report a fixed image.
- Report an older image again to go back to it, or a failed one to retry it.
- An agent that is switched off is skipped. It starts on the image it has, and is replaced once it is on.
- "belongs to tool set ..., but the agent has no tool set any more": set a generic image on the VM, or assign the set
  again.
- "no image of tool set ... is reported for runtime": build and report one for that runtime and node first.

#### Switching many agents to another account

```bash
hive rollout create --account agy-work --all --dry-run          # preview: old -> new account/model, skips, warnings
hive rollout create --account agy-work --team team-a            # start and follow it; exit 0 only when done
hive rollout create --account agy-work --all --exclude infrastructure-ops --async
hive rollout status --follow                                    # N of M switched and each agent's status
hive rollout pause | resume | cancel                            # without an ID: the active rollout
hive rollout skip <agent>                                       # then resume
```

- One agent at a time: its profile is saved, it finishes its turn, restarts and must report the new profile revision
  before the next one starts. The web UI does the same from the agent list (select agents, "Switch account").
- Only one rollout may be active; previews always work. Ctrl-C stops watching, not the rollout.
- At the first failure the agent gets its previous profile back and the rollout pauses: fix the cause (for example the
  login folder in its VM), then `resume` to retry it, or `skip` it, or `cancel`. Cancel keeps switched agents.
- Agents without a VM of their own (Flow worker identities) and switched-off agents only get the profile; it applies
  to the next worker or the next start. The caller and agents already on the account are skipped.
- When no agent would be left on another account, the preview warns that everything may stop answering, including
  the helper you would use to fix it. Keep one (ideally the infrastructure agent) with `--exclude`; starting anyway
  needs `--i-understand-all-agents`.

#### Pausing and stopping agents

To pause agents, or stop them in an emergency:

```bash
hive fleet pause-status                                                    # what is paused, and the revision
hive fleet pause --team tm_1 --mode after-turn --reason "Maintenance"      # running turns finish, no new ones start
hive fleet pause --all --mode immediate --reason "Emergency stop"          # cancels running turns too
hive fleet resume --all                                                    # the Fort's pause only: paused teams and agents stay paused
```

`--team` and `--agent` can be repeated and combined, and need `agent:manage` on every target; `--all` needs it for all
teams, or `policy:manage` or `policy:admin`, and is refused for agents. A pause stays until somebody resumes that scope. While an agent is
paused, wakes answer 409 `held` with `hold_check: paused`, and replacements end as deferred: request them again after
the resume.

#### Quarantining an agent

```bash
hive agents access set hive-dev --state disabled --reason "credential review"
hive agents access get hive-dev                   # also access=disabled in `hive agents get`
hive agents access set hive-dev --state active
```

Hive then refuses every request of the agent, whatever it authenticates with, and drops its handoff. Needs
`agent:manage` on the agent's team; `policy:admin` for an agent that is a super-admin. This isn't the switch below:
`disable` leaves the agent's access as it is, and `enable` never ends a quarantine.

#### Taking agents offline

```bash
hive agents disable hive-dev         # after its current turn, however long that takes
hive agents disable hive-dev --now   # at once, the turn is lost; also while it is still finishing
hive agents enable hive-dev          # start it on its current profile and image, or cancel the switch-off
hive agents get hive-dev             # progress: switch=<step> and switch_error=<reason>
```

Nothing is deleted. The commands return at once, and the same switch is in the web UI under Accounts & Models. It
needs the same setup and rights as a replacement.

- While an agent is off, profile changes are saved and used at the next start. Replace and `--apply-now` do not start
  it, and the pool does not claim it.
- Rollout tools and monitors must skip agents whose `Switch.enabled` is false (`hive agents list --json`). Any start
  call in Nexus turns the VM back on.
- "an operator must tag it do-not-reap first": Nexus would delete the stopped VM. Add the tag and try again.
- `switch=on` with "no image is configured for variant" or "is not listed in the runtime images": Hive did not switch
  the agent off, because it could not start it again. Add the image, restart Hive and try again.
- `switch=failed`: the agent did not become ready. Fix the reason, then run `enable` again.
- "Still waiting, because the agent does not answer": Hive never forces this stop. Use `--now` if it is stuck.

#### Waking persistent agents

```bash
hive agents wake hive-dev --reason "mention"   # returns at once; exits non-zero unless waking or already_running
```

On a cluster Nexus runs the agent: Hive starts its stopped VM, or recreates a reaped one from its wake spec (set with
`PUT /v1/agents/{id}/wake-spec` or `hive agents wake-spec set`). List every persistent drive the VM must come back with:
`--state-drive`, `--secrets-drive` and one `--drive <id>[:ro]` for each further drive (a workspace, a cache), or a
recreated VM comes up without it. In local mode Flow's local agent runtime runs it instead. The daemon picks the
backend with `--wake-backend` / `HIVE_WAKE_BACKEND` (`flow` with `--local-mode`, else `nexus`). The `flow` backend
needs `--flow-runtime-url` / `HIVE_FLOW_RUNTIME_URL` and Hive's service identity for Flow
(`--flow-runtime-client-cert` and `--flow-runtime-client-key`, or `--flow-runtime-token-file`;
`--flow-runtime-ca-cert` to verify Flow). In local mode both normally come from the seed.

The wake spec's `--cores` and `--memory` apply at the next wake or replacement: Hive resizes the stopped VM in place
before it starts it (it keeps its ID and drives). This is how a Lead VM, which is never reaped, changes size. If Nexus
refuses the size (quota, policy limit), the agent still starts at its old size. The answer's `resize.resize_failed`
gives Nexus's reason.

- `runtime_unavailable` with "not configured": local mode has neither Flow settings from the seed nor `--flow-runtime-url`, or the saved file is unusable (the log says so). Set the flag and Flow credentials, or fix the file, and restart Hive.
- `runtime_unavailable`: Hive could not reach Flow's agent runtime, or Flow answered something unexpected. A 404 means
  Flow is not in local mode; a 401 or 403 means Hive's identity lacks `runtime:agents:write` in Flow's policy.
- `capacity_exceeded`: Nexus or Flow is full; try again after `retry_after_seconds`.
- `not_wakeable`: the runtime cannot run the agent (for Nexus: no VM and no wake spec, or its image is unknown).

#### Agent enrollments

Agents that Flow provisions on a cluster get certificates that their node requests. These commands need access to
Hive's database (`--db` or `HIVE_DB`):

```bash
hive admin enrollment list --agent hive-dev            # enrollments, the CA operations, serials and expiry
hive admin enrollment reconcile <enrollment-id> --yes  # settle UNKNOWN_OUTCOME
hive admin enrollment sessions-closed <enrollment-id> --yes
```

- `unknown_outcome`: Hive asked the CA for a certificate and lost the answer. Look for it at the CA by the agent's name
  and the time, revoke it there if it exists, then `reconcile`. Without that, Hive waits until it would have expired.
- `revocation_pending`: the agent can't be woken, enrolled, switched on, replaced or created again. Confirm
  `sessions-closed` only when no service accepts the old certificates and none has a session left that they opened.
  Hive refuses it while a certificate is neither revoked at the CA nor expired.
- An `ALERT` in the log about a certificate that was not asked for: revoke it at the CA, then `reconcile`.

Hive accepts a node's enrollment certificate only with a pinned key. `--node-enrollment-spki-pins`
(`HIVE_NODE_ENROLLMENT_SPKI_PINS`) has one entry for each node of `--node-enrollment-nodes`,
`<node id>=<sha256>[+<sha256>]`, comma-separated. Hive does not start when an entry is missing, extra or malformed, or
when only some of the `--node-enrollment-*` and `--agent-ca-*` flags are set. Get the pin from the node's certificate:

```bash
openssl x509 -in node.crt -noout -pubkey | openssl pkey -pubin -outform DER | sha256sum | cut -d' ' -f1
```

A renewal with the same key needs no change. To replace a node's key:

1. Make the new key and certificate on the node, but don't use them yet.
2. Set both pins, `<node id>=<old>+<new>`, and restart Hive.
3. Switch the node to the new certificate and check that it can enroll or renew an agent.
4. Set only the new pin and restart Hive. The old key is refused from then on.

If a key leaked, skip the overlap: set only the new pin. `node enrollment refused` in the log with "a key that isn't
pinned" means that the node uses a key without a pin.

#### Worker certificates

Flow requests a short-lived certificate for each attempt of an ephemeral worker. To allow it for an agent:

1. In the policy, name Flow's identity in a rule with `agent:worker-enroll` for the agent's team. `*`, wildcard
   principals and bundles don't give this capability.
2. With `policy:manage`, put the agent into the worker pool. An agent with a wake spec or a super-admin is refused:

```bash
curl -X PUT "$HIVE_URL/v1/agents/<agent-id>/worker-pool-eligibility" -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"agent_id":"<agent-id>","worker_pool_eligible":true}'
```

Hive needs `--flow-url` with `https`, a client certificate, and the right to read leases in Flow. Otherwise requests
answer 503. List every worker node in `--provisioning-nodes` as `<url>=<node id>`. The CA's template must issue
certificates for client authentication only; Hive refuses and revokes any other. `--worker-ca-max-cert-ttl` limits the
lifetime (4h, at most 24h).

An enrollment that stays `RETIREMENT_PENDING` waits for the CA or the node; Hive tries again every minute.
Taking an agent out of the pool stops new certificates. Existing ones stay valid until Flow retires them or they expire.

#### Credential inventory

`hive catalog credentials` (`agent:manage`) tracks which names can be used as
`--credential-ref`. `sync` replaces the whole list of one source and leaves the
other alone, so always pass every ref; with no refs it clears the source. Send
file or directory names only, never secret values.

```bash
hive catalog credentials sync --source secret gemini-api-key openai-api-key     # /run/secrets/<ref>
ls /run/workfort-auth | hive catalog credentials sync --source auth_share --refs-stdin
hive catalog credentials list --source secret
```

Deploy a Hive build that knows `agent:configure` before granting it in policy.

### Base prompt profiles

`base_prompts` are guardrails prepended to the provisioning of every
matching agent, whether free or claimed. Each profile matches on
`provider_pattern` (inferred from the model: `anthropic`, `google`, `openai`),
`runtime_pattern` and `model_pattern`. Patterns are case-insensitive globs,
`|` separates alternatives, and an empty pattern matches everything. Matching
enabled profiles come back in `base_prompts` ordered by `priority` (lowest
first), then by name. Seeded profiles: `global-bounded-execution` (all agents)
and `team-lead-neon` (runtime `agy|antigravity*`: WorkFort-only dispatch).

For agents with a resolved `profile`, patterns match the profile's attributes,
falling back to the legacy `agent` fields: `provider_pattern` matches
`profile.provider` (else inferred from the model), `model_pattern` matches
`profile.model` (else `agent.model`), and `runtime_pattern` matches if any of
`profile.harness`, `profile.runtime`, `profile.account_kind` or
`agent.runtime` matches. So an `agy-acp` Lead (`agent.runtime` `acp`, harness
`agy`) gets `team-lead-neon`. Agents without a profile match as before.
Runtime patterns also match the alias of each candidate: `adjutant-openai` and
`adjutant-native` match each other's patterns, as do `openai` and `native`.

```bash
hive base-prompts list
hive base-prompts get bp_team_lead_neon
hive base-prompts create opus-workers --model 'claude-opus-*' --priority 50 --content-file ./opus.md
hive base-prompts update bp_team_lead_neon --disable
```

With `--team` a profile applies only to members of that team, including explicit
members. Team profiles always come after all system-level ones, whatever their
priority, so provisioning shows a different `priority` for them. `team:manage` on
the team is enough to manage them; system-level profiles need global `role:write`.
Names are unique across all teams, so start them with the team slug.

```bash
hive base-prompts create eng-rules --team <team-id> --content-file ./rules.md
hive base-prompts list --team <team-id>
hive base-prompts update <id> --team ""          # make it system-level
```

`shutdown-handoff` (`bp_shutdown_handoff`) is the exception: it never appears in
`base_prompts`. Runtimes receive it as `shutdown_handoff_prompt` and give it to
the agent right before a planned restart. Edits apply without a release, and
disabling it removes the field:

```bash
hive base-prompts update bp_shutdown_handoff --content-file ./shutdown.md
hive handoff get --agent agent-eng-worker
hive handoff clear --agent agent-eng-worker --if-match <note_version>
```

Hive removes an agent's handoff itself when the agent loses access: it is
disabled or moved, loses a role or membership, or a policy or shared memory
changes. When that could affect anyone, it removes the handoffs of all agents.
Handoffs from runtimes that don't send `context_ref` yet are never returned.
Once every runtime sends it, refuse the others (`policy:manage`; `DELETE` undoes
it, and `GET` answers 204 when it is on and 404 when it is off):

```bash
curl -X PUT -H "Authorization: Bearer $TOKEN" "$HIVE_URL/v1/settings/handoff-proof-required"
```

## 3. Workflow Agent Pool Leases

Orchestrators claim free agents atomically with TTL leases:

```bash
hive pool list --assigned false --json
hive pool claim --role backend-engineer --project service-a --workflow wf-123 --ttl 3600 --json
hive pool renew agent-eng-worker --workflow wf-123 --ttl 3600
hive pool release agent-eng-worker --workflow wf-123
```

## 4. Authorization Policies & `hvk_` Keys

### DB-backed runtime policy (Decision 0047)

Groups, memberships, and capability rules live in the database and take effect on the next REST or MCP request, with no restart. REST and MCP both deny by default: a request is allowed only if a rule grants it. Static config is limited to bootstrap settings (`--bind`, `--port`, `--db`, TLS/mTLS, OIDC, `--bootstrap-admin`).

- `--bootstrap-admin` / `HIVE_BOOTSTRAP_ADMIN` (comma-separated principals, for example `alice`) holds every capability before any DB rule is checked. API key scopes still narrow it, and nothing in the API can revoke it, even on an empty or wiped policy DB.
- Every runtime command accepts `--db <dsn>` for direct offline access (which needs DB credentials, so it bypasses the tier checks). Without `--db`, commands go through REST using `--url` / `.hive/`.

```bash
hive policy show [--json]
hive policy eval --user agent-eng-worker --cap task:write --team alpha --caller-team alpha
hive policy group list|create|update|delete|add-member|remove-member ...
hive policy rule create --team self --principal group:workers --cap task:read --cap task:write
hive policy rule create --team self --principal 'local-worker-*' --cap task:read   # every name with this prefix
hive policy rule create --team '*' --principal user:alice --cap team:read           # only alice's OIDC logins
hive policy rule create --team '*' --principal agent:flow --cap agent:manage        # only flow's mTLS cert / API keys
hive policy eval --user alice --auth-method oidc --cap team:read
hive policy rule list|update|delete ...
```

`*` is only allowed alone or at the end of a rule principal. Group members must be exact names.

Shared bundles (`hive policy bundles`) and Hive's central assignments (`hive policy assignments`) also grant Hive capabilities, in addition to the rules (the two only add):

- A bundle grant applies to Hive when its service part is `hive` or `*`. `hive:<capability>` and the two-part name are the same capability (`hive:team:memory:write` = `team:memory:write`); rules and API key scopes accept both.
- An assignment targets `team:<slug>` (the team's effective members), `role:<name>` (agents holding that role) or an agent name.
- Hive's scope key is `team` (`*`, `self` or `team:<id or slug>`, `*` globs allowed). The assignment scope and the grant scope both apply; a grant with another scope key gives nothing in Hive. `policy:manage`, `policy:admin` and `directory:read` come only from unscoped assignments.
- A wildcard resource (`*:*:read`, `hive:*:manage`) never covers `policy:admin`, `policy:manage`, `agent:manage`, `agent:wake`, `role:lock`, `profile:resolve`, `history:purge`, `device:use`, `directory:read`, `project:lead:manage`, or `role:write` on unnamed teams: name them. `*:policy:admin` covers `policy:admin`. Naming `hive:policy:manage` or `hive:policy:admin` (or `*:` instead of `hive:`) without a scope gives the whole admin tier, see [below](#two-tier-admin-boundary). API key scopes still narrow bundle grants.
- `hive policy eval` names an allowing assignment as `hive:<assignment id>` with its bundle.

Principals are bare (`alice`, `local-worker-*`), typed, or `group:<name>`. A bare principal matches every auth method, as before. `user:<name>` matches only OIDC callers (humans) and `agent:<name>` only mTLS and API key callers (agents), by subject or username; both allow a trailing `*` in rules (`user:*`, `agent:ops-*`) and can be group members without `*` (`user:alice`). `POST /v1/policy/evaluate` and `hive policy eval` take an optional `auth_method` / `--auth-method` (`oidc`, `mtls`, `api_key`); without it typed principals do not match.

### Setup grants for new teams

A setup grant lets a service run one setup operation on one team created after the service was opted in. `policy:manage` and `policy:admin` may manage them, with these commands or in the web UI under Policy:

```bash
hive policy setup-grants rules [--json]              # rules, and the operations that can be enabled
hive policy setup-grants enable --service service-flow --operation provisioning:delegate_preview --note "why"
hive policy setup-grants disable --service service-flow --operation provisioning:delegate_preview
hive policy setup-grants list [--service S] [--team T] [--operation OP] [--include-revoked] [--json]
hive policy setup-grants revoke --service service-flow --team <team-id> --operation provisioning:delegate_preview
hive policy setup-grants bulk-revoke --service service-flow --operation provisioning:delegate_preview --all-teams   # or --team, repeatable
```

- `enable` reads the current revision by itself. When someone else changes the rules in between, it fails with `409`: run it again.
- `disable` only stops new grants. Issued grants work until they are revoked, and revoking is final.
- `bulk-revoke` leaves the rules on: `disable` them first to stop new grants.

### Two-tier admin boundary

| Capability | Who | May |
|---|---|---|
| `policy:read` | auditors | `GET /v1/policy*`, `POST /v1/policy/evaluate` |
| `policy:manage` | delegated operators (`group:agent-operations`) | Everything except granting, changing or revoking super-admin rights: all other rules, groups, bundles, assignments, imports, bundle rollbacks, API keys, setup grants and settings |
| `policy:admin` (or `*`) | super-admins (`group:admin`, `--bootstrap-admin`) | Everything above plus super-admin rights: rules, bundles and keys with `policy:admin` or `*`, protected groups, and the keys, teams, roles and agent records of super-admins |

- A super-admin is a bootstrap admin or anyone holding `policy:admin`, through a rule, a group, a token group or a central bundle assignment.
- Held globally, by a rule with `team: "*"` or an unscoped bundle grant and assignment, `policy:manage` gives every Hive capability except `policy:admin` and the explicit-only ones, on every team, and `policy:admin` gives every one except the explicit-only ones. That includes capabilities that later Hive versions add, so admin rules need no change after an upgrade and needn't list anything else. On one team (`team: "team-a"`, `self`), `policy:manage` gives nothing but itself.
- API key scopes work the same way: a key with the scope `policy:manage`, `policy:admin` or `*` may use what that tier includes, as far as its principal holds it. A key with other scopes only has those.
- `policy:manage` may grant every other capability, also to super-admins, itself and wildcard principals, and also `policy:manage`. `provisioning:delegate` and `agent:worker-enroll` are explicit-only: only a rule that names the capability and the caller (or a group of the caller) gives it, never `*`, `policy:manage`, `policy:admin`, a wildcard principal, a bundle or a bootstrap admin.
- A protected group is `admin`, any group with `protected: true`, or any group referenced by a rule that grants `policy:admin` or `*` (this covers OIDC-only groups that have no DB row). Groups marked by an older Hive because of another capability keep the flag until a super-admin clears it.
- Callers without `policy:admin` get `403` when they try to change a protected group or its members, or create, edit, or delete a rule, a bundle or an assignment that grants `policy:admin` or `*`. An import or a bundle rollback is refused as a whole when it would do so.
- Joining a team or role counts as getting what central assignments give it. Without `policy:admin`, nobody may join, leave, rename or delete a team or role that carries a privileged bundle (roles, team members, an agent's primary team), change the teams and roles of a super-admin, or delete a super-admin's agent record.
- `/v1/api-keys` takes `policy:manage` or `agent:manage`. `policy:manage` creates, lists, reads and revokes any key, scoped or not, except keys of super-admins and known humans, and keys with the scope `policy:admin` or `*`: those need `policy:admin`, and listings leave them out. With only `agent:manage` a key can be issued to local workers in local mode, and as the first key ever (revoked keys count) of a registered agent without any rule, group or bundle assignment; both need explicit scopes (`403 requires policy:manage: unscoped key` otherwise).
- Hive records every human that authenticates with an OIDC token (sub, username, token groups; the `oidc_principals` table, refreshed at most once a minute unless they change). Protection counts those observed token groups, so a human who is a super-admin only through an OIDC group claim (for example `groups: [admin]`) is protected once they have signed in, by sub and by username. Someone who never signed in is only known by the DB policy; set `--bootstrap-admin` for super-admins who must be protected from the start.
- Agents and humans have separate names:
  - `POST /v1/agents` refuses IDs containing `*` or starting with `group:`, `user:`, `agent:` or `oidc:` (`400`), and IDs of a bootstrap admin or a known human (observed OIDC sub or username, the local-mode human, a `user` team member) for every caller (`403`). Without `policy:admin`, it also refuses super-admins, and with only `agent:manage` names that a policy rule, group or central assignment names exactly, so nobody can take over a human's direct grants by registering an agent with their name.
  - Callers without `policy:admin` cannot mint, list, or revoke keys for a known human.
  - An OIDC caller is never resolved as the agent with the same name: it gets no team (`self` rules), team membership, or agent-only access from such a row. User team memberships still apply.
- The guard check and the policy or key write are not one transaction. A super-admin promoting a principal at the same moment as a delegated write can race it. The window is small and accepted for now.

### Local WorkFort mode

`--local-mode` / `HIVE_LOCAL_MODE` imports Pylon's seed from `--seed-file` / `HIVE_SEED_FILE` (default `/seed/seed.json`) if the database never had a policy. Without a valid seed the daemon exits and saves nothing. Later starts ignore the file. It cannot be combined with `--policy-file` or `--bootstrap-admin`.

- The human, matched only by token `sub`, gets every capability. Flow gets `agent:manage`. `local-worker-*` gets `role:read`, `memory:read|write` and `task:read|write` on its own team.
- `POST /v1/api-keys` for a new `local-worker-…` principal also registers the agent, in the `local-workers` team. An optional `runtime` (for example `acp`) is saved on the agent; it is refused with `400` for other principals and outside local mode.
- `--oidc-jwks-url` / `HIVE_OIDC_JWKS_URL` fetches signing keys without contacting the issuer. It also works without local mode.
- No API key or client certificate works under the human's `sub`.
- Persistent agents wake through Flow's local agent runtime (`--wake-backend flow`, the default here), with the URL and key from the seed's `peers.flow`. The first start saves them to `<database file>.flow-runtime.json`, or with PostgreSQL to `flow-runtime.json` in the state directory. `--flow-runtime-url` / `HIVE_FLOW_RUNTIME_URL` replaces them. See *Waking persistent agents*.

### Zero-downtime cutover from `--policy-file`

`--policy-file` is deprecated. While it is set, the daemon serves the file and every mutating `/v1/policy/*` call returns `409`, except those under `/v1/policy/setup-grants`.

```bash
hive policy import permissions.hujson --db "$HIVE_DB" --replace --tests hive-policy-tests.hujson --dry-run
hive policy import permissions.hujson --db "$HIVE_DB" --replace --tests hive-policy-tests.hujson
hive policy diff permissions.hujson --db "$HIVE_DB" --tests hive-policy-tests.hujson
# restart the daemon without --policy-file (keep --bootstrap-admin); the DB policy is now authoritative
```

Import works as follows:
- It ignores non-Hive sections such as `channels`.
- It auto-protects `admin` and every group that a rule granting `policy:admin` or `*` references.
- It aborts with nothing written if any decision diverges between the file and the resulting DB policy. The check covers `--tests` plus a synthesized matrix of every principal, group, team, and capability in the policy.

The running daemon picks up offline `--db` writes within about 5s (`--policy-poll-interval`), or immediately on `SIGHUP`.

Validate shared or standalone HuJSON policy files offline:

```bash
hive policy check permissions.hujson hive-policy-tests.hujson
```

Provision, inspect, and revoke scoped `hvk_` API keys (direct DB bootstrap via `--db` / `HIVE_DB`, or remote REST via `--url` / `.hive/`):

```bash
hive admin key create --db /path/to/hive.db --principal agent-eng-worker \
  --scope role:read --scope memory:read --scope memory:write --scope task:read --scope task:write \
  --output-file .hive/identities/agent-eng-worker --json

hive admin key list --principal agent-eng-worker
hive admin key revoke <key-id>
```

## 5. Prometheus Metrics

Off by default. Set a listen address to serve `GET /metrics` on a separate listener:

```bash
HIVE_METRICS_LISTEN_ADDR=127.0.0.1:9464 hive daemon   # or --metrics-listen-addr, or metrics.listen_addr in config.yaml
curl -s http://127.0.0.1:9464/metrics | grep '^hive_'
```

The listener has no authentication or TLS: bind it to localhost or a private address that only the scraper reaches.

| Watch | Metrics |
|---|---|
| Daemon and database | `hive_up`, `hive_build_info{version}`, `hive_database_up`, `hive_database_ping_duration_seconds`, `hive_health_status` (0 ok, 1 degraded, 2 down) |
| API | `hive_http_requests_total{route,method,code}`, `hive_http_request_duration_seconds{route}`, `hive_authz_denials_total{capability}` |
| Provisioning | `hive_provisioning_requests_total{result}` |
| Leases | `hive_agent_leases_active`, `hive_agent_leases_expired_total`, `hive_lease_sweeper_runs_total{result}` |
| Replacements | `hive_replacement_queue_depth`, `hive_replacement_failures_total` |

Suggested alerts: `hive_database_up == 0`, `hive_health_status == 2`, and the share of `5xx` codes in `hive_http_requests_total`. Leave `route="/v1/health"` out of the last one, because it answers `503` while Hive is unhealthy.
