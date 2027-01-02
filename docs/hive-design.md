# Hive Design

Agent provisioning microservice that dynamically serves role definitions, memory
documents, and task lists to AI agents. Agents connect via MCP to receive their
composed roles and manage their own memory and tasks at runtime.

## Architecture

Go binary, hexagonal architecture matching Sharkfin and Nexus conventions.
Single binary serves as both the HTTP daemon (REST + MCP) and a stdio MCP
bridge for Claude Code integration.

### Binary Structure

```
hive daemon  [--bind 127.0.0.1] [--port 17000] [--oidc-issuer URL] [--policy-file PATH] [--mtls-addr ADDR]
hive mcp-bridge [--url URL | --host 127.0.0.1 --port 17000] [--client-cert CERT --client-key KEY --ca-cert CA | --identity NAME | --token-file PATH | --credentials-file PATH]
hive skills list|show <name>
hive get-provisioning [--agent ID] [--json]
hive health [--json]
hive teams|roles|docs|memory|handoff|tasks|agents|tool-sets|project|pool <subcommand> [...]
hive admin key create|list|revoke [--db DSN | --url URL ...]
hive admin enrollment list|reconcile|sessions-closed [--db DSN]
hive admin repair-local-flow-read [--db DSN] [--apply]
hive policy check <policy-file> [tests-file]
hive export <dir> [--db DSN | --url URL ...]
hive import <dir> [--db DSN | --url URL ...]
hive schema <entity>
hive --version
```

Global flags: `--log-level disabled|debug|info|warn|error`

Config hierarchy: CLI flags > env vars (`HIVE_*`) > workspace walk-up (`.hive/config.yaml`) > XDG config file (`$XDG_CONFIG_HOME/hive/config.yaml`) > defaults.

### Route Layout

```
/v1/*                         REST API (JSON, OIDC Bearer JWT, hvk_ scoped API key, or mTLS client certificate)
/v1/agents/me/provisioning    Composed provisioning bundle (roles, assignment, memory) for authenticated caller
/v1/agents/{id}/provisioning  Composed provisioning bundle for target agent
/v1/agents/me/applied-profile PUT: the calling agent reports the profile revision it runs (agents only)
/v1/agents/me/handoff         Single-slot handoff the caller leaves for its next session (also /v1/agents/{id}/handoff)
/v1/settings/handoff-proof-required  Whether every handoff needs a context_ref (GET, PUT, DELETE; policy:manage)
/v1/memory/search             Full-text search of the memory documents the caller may read (?q=&level=&owner=&limit=)
/v1/memory/counts             Memory document counts per level and owner the caller may read
/v1/memory/review             Memory of a level with the levels below it, for memory reviews (?level=&owner=&content=)
/v1/memory/{id}/marks         PATCH: review marks of a memory document (given_by, promoted_from)
/v1/documents/{id}/revisions  Every version of a memory or role document (also /{number}, with its content;
                              POST /{number}/restore writes a version as a new one)
/v1/documents/{id}/attachments  Files attached to a document (GET list, POST multipart upload; GET and DELETE /{att_id}; POST /uploads and /uploads/{upload_id}/commit: direct upload)
/v1/document-revisions/purge  POST: remove the title and content of old versions (history:purge)
/v1/documents/deleted         Deleted documents the caller could read while they existed (?level=&owner=&cursor=&limit=), newest deletion first
/v1/me/preferences            The caller's own namespaced preferences (GET all; GET/PATCH/PUT/DELETE /{namespace})
/v1/usage/snapshot            Range of the number of configured agents, for opt-in telemetry (global usage:read)
/mcp                          MCP server (JSON-RPC 2.0, OIDC Bearer JWT, hvk_ scoped API key, or mTLS client certificate)
/v1/health                    Health check (unauthenticated)
/ui/health                    Pylon/Scope UI manifest (200 with -tags ui, 267 headless; unauthenticated)
/ui/*                         Voidable SolidJS Module Federation micro-UI remote (-tags ui; unauthenticated)
```

## Data Model

### ID Strategy

Team, role, document, and task IDs are randomly generated text IDs (`tm_`, `rl_`, `doc_`, `tk_` prefix + random component) generated at the application layer. Agent IDs (`agents.id`) are canonical agent/service names (e.g., `agent-<project>-<runtime>[-<role>]`) matching the agent certificate SAN label, API key principal, or the username of an OIDC token with the agent claim (see [Main Listener](#main-listener-oidc-bearer-jwt)).

### Teams

```sql
teams (id TEXT PRIMARY KEY, name TEXT UNIQUE NOT NULL, slug TEXT UNIQUE, display_name,
       sharkfin_handle NULLABLE, created_seq UNIQUE, creation_history_digest,
       deleted_at NULLABLE, created_at, updated_at)
team_members (team_id REFERENCES teams, kind 'agent'|'user', principal, username, can_hold_handle, created_at,
              PRIMARY KEY (team_id, kind, principal))
directory_meta (id = 1, epoch, revision, team_creation_seq, team_creation_digest)
```

Organizational unit. Every agent has exactly one primary team (`agents.team_id`)
and may be an explicit member (`team_members`) of others.

- `slug` (`^[a-z0-9][a-z0-9-]*$`) identifies the team across services. It is
  derived from the name unless given, immutable, and never reused: deleting a
  team only sets `deleted_at`, so a new team cannot inherit policy grants
  written for the old slug. The name stays reserved too, because Hive policy
  rules match team names.
- `sharkfin_handle` (`^[a-z0-9][a-z0-9_-]*$`) is unique among live teams.
- A member's `principal` is the agent's ID (`agents.id`, its mTLS certificate name) or
  the user's immutable OIDC `sub`. An agent's `username` equals its principal. The
  display name (`agents.name`) is never used, so a rename does not affect
  memberships. Agent principals must be existing agents, and explicit memberships
  go away when the agent is deleted.
- **Effective members** are the explicit rows plus every agent whose primary
  team it is. The latter have `can_hold_handle: false` unless an explicit row
  grants it.
- `directory_meta.revision` is bumped in the same transaction as every team,
  membership or `agents.team_id` change, including agent create and delete. An
  agent rename does not bump it.
- `teams.created_seq` and `creation_history_digest` are the team's place in the
  [team creation history](#team-creation-history-migration-071). They never
  change, and a deleted team keeps them.

#### Tester teams

Outside testers (decision 0064) use the existing model; no schema or API is
specific to them. Each tester gets one team, `tester-<name>`, with one explicit
`user` member:

```json
{"kind": "user", "principal": "tester:<sub>", "username": "t-<name>", "can_hold_handle": false}
```

- `principal` is the tester's subject as Sharkfin sees it, `tester:<sub>`
  (#workfort#2665). Sharkfin reads `GET /v1/directory/teams` and matches people
  on the exact subject, so store it verbatim. Percent-encode it in
  `DELETE /v1/teams/{id}/members/user/tester%3A<sub>`.
- Offboarding removes the member and deletes the team. Like every team, its
  slug and name are never reused, so a later tester with the same name gets a
  new name (for example `tester-ana-2`) and inherits nothing.
- A membership gives no Hive rights. Hive trusts only the main OIDC issuer and
  has no tester issuer, so a tester never authenticates to Hive; the record only
  tells other services which team the subject belongs to.

### Roles

```sql
roles (id, name, parent_id NULLABLE REFERENCES roles, builtin, builtin_version,
       owner_team_id NULLABLE, lock_mode, created_at, updated_at)   -- 042: owner_team_id, lock_mode
```

Reusable capability definitions with optional single-parent inheritance.
Examples: `developer`, `frontend-developer` (parent: `developer`),
`security-reviewer`.

**Built-in roles (migration 035).** Some roles ship inside the Hive binary as
versioned instruction bundles (`internal/builtinroles`), analogous to Flow's
`tpl_builtin_*` templates. The first is `onboarding`, the role of a fort's
first-run onboarding agent (#workfort-product#192): it introduces itself in
#general, asks what the user wants WorkFort for in a `sharkfin ask` card, reads
details from the live docs (`<cli> skills list|show`), and at the end offers to
stay as the Fort Guide or retire. On every start (local mode and cluster forts
alike, after the local seed import) Hive creates missing built-in roles and,
when the embedded version is newer than `builtin_version`, updates the role's
documents in place (same role ID, so agents and child roles keep pointing at
it). An older binary never downgrades a role, and an ordinary role an operator
already created under a built-in name is left alone with a warning. Built-in
roles are read-only through the API; operators customise them with a child
role or memory. `hive export` skips them, since every fort has them.

#### Roles of people (migration 065)

```sql
user_roles (principal, role_id REFERENCES roles ON DELETE CASCADE, created_at, updated_by, PRIMARY KEY (principal, role_id))
team_roles (team_id REFERENCES teams ON DELETE CASCADE, role_id REFERENCES roles ON DELETE CASCADE,
            created_at, updated_by, PRIMARY KEY (team_id, role_id))
```

Other services (Pylon, for example) can ask whether a person holds a Hive role.
A role is granted to a person by exact OIDC `sub` (`user_roles`), or to a team
(`team_roles`), whose `user` members then hold it for as long as they are in the
team. A future sync of LDAP groups to teams needs nothing more.

- **People only.** Agents keep their own roles (`agent_roles`) and never get one
  from a team grant. Granting to the ID of an agent is refused with 422.
- **No rights in Hive.** A grant gives no capability and no policy bundle, also
  when a bundle is assigned to `role:<name>`.
- **Exact roles only.** Holding a child role doesn't mean holding its parent. The
  hierarchy only composes instructions, and a team can give its role any parent
  without an owner, so inheriting would let it hand out roles it can't write.
- **Who may grant.** Granting and revoking take the rights for changing the role:
  `role:write` on its owning team (`"*"` without an owner), and `role:lock` while
  it is locked. For a team, `team:manage` on that team is needed as well.
- **Granting a role to a team lets anyone who can add members to that team
  (`team:manage`) hand out the role.** Grant a sensitive role to people directly,
  or to a team whose managers may decide about it.
- Services read `role_ids` in `GET /v1/directory/teams`: sorted role IDs, never
  names, that are the same on every team entry of the person. The field is left out
  for agents and for people without roles; missing grants nothing. A person in no
  live team isn't in the directory, so their roles can't be read there.
- Every grant, revoke, role deletion, team deletion and membership change bumps the
  directory revision in the same transaction, so an ETag from before it never gets a
  `304`. Deleting a role or a team ends its grants.
- Audit log: `role.user.grant`, `role.user.revoke`, `role.team.grant`,
  `role.team.revoke` and `role.delete`, with `role_id`.
- `hive export` contains neither team members nor these grants.

### Agents

```sql
agents (id, name, team_id REFERENCES teams, nexus_vm_id, tool_set REFERENCES tool_sets, created_at, updated_at)
```

A provisioned identity. Belongs to one team. `nexus_vm_id` (optional, unique, migration 017) registers the
Nexus VM the agent runs in; see [Agent Replacement](#agent-replacement-migration-017). `enabled` and `switch_*` (migration 019) are
described in [Agent Switch](#agent-switch-migration-019), `access_*` (migration 067) in
[Agent Access](#agent-access-migration-067), `tool_set` in [Tool Sets](#tool-sets-migration-021).

**Role owner and lock (migration 042).** A role can belong to one team
(`owner_team_id`). `role:write` for the role, its documents, its creation and
deletion is checked against the owning team; roles without an owner, built-in
roles and base prompts keep needing a rule with `team: "*"`. Existing roles
have no owner, so nothing changes until an owner is assigned. One function
(`authorizeRoleWrite`) is used by every write path (role create, update,
delete, owner, lock, and role document create, update, delete).

The lock is a setting, not a fixed rule. Each team has `roles_locked`
(default off), and each role has `lock_mode`: `inherit` (follow the owning
team, the default), `locked` or `unlocked`. A role without an owner is locked
only by its own `locked`. While a role is locked, every write to it and its
documents also needs `role:lock` on the same team, and so does changing the
lock itself (of a role or a team) in either direction. `role:lock` is held by
`*` and by whoever a policy rule grants it to (users or agents alike: the code
never asks what the caller is); an API key needs it in its scopes. In local
mode the user holds `*`, Flow and workers do not. Built-in role updates by
Hive itself ignore the lock.

- Creating a role with a scoped grant only works with that team as the owner;
  if the team's roles are locked, or `lock` is `locked` or `unlocked`, it needs
  `role:lock`. An unlocked role is exempt from its team's lock, so moving one to
  another team needs `role:lock` there too.
- Changing the owner needs `role:write` for the old and the new owner (`"*"`
  for "no owner"), and `role:lock` where the role is locked.
- A role with an owner can only be the parent of roles with the same owner,
  so one team's edit never changes another team's agents. A role may always
  have a parent without an owner. Violations return 422.
- A team that owns roles cannot be deleted (409) until they are moved or deleted.
- A refusal says whether `role:write` or the lock is the reason, and that
  holders of `role:lock` can help. Lock and owner changes are in the audit
  log (`role.lock`, `role.owner`, `role.create`, `team.update`).
- Export and import keep `owner` (team name) and `lock` of roles and
  `roles_locked` of teams. Files of older exports don't have them; an import then
  leaves the owner and the locks of existing roles and teams as they are. The same
  goes for `org_memory` of teams; an import through the API stops when the server
  doesn't confirm `none`.

Reading roles is unchanged: `role:read`, checked against the caller's own
team, so a team lead needs a `role:read` rule too (for example with `"*"`).

### Agent-Role Assignments

```sql
agent_roles (
  agent_id REFERENCES agents,
  role_id REFERENCES roles,
  priority INTEGER NOT NULL,
  PRIMARY KEY (agent_id, role_id),
  UNIQUE (agent_id, priority)
)
```

Many-to-many with explicit ordering. Lower priority number = higher precedence.
Each agent-role pair is unique, and no two roles can share the same priority
for a given agent.

### Documents

```sql
documents (
  id, kind TEXT, title TEXT, content TEXT,
  role_id NULLABLE REFERENCES roles,
  agent_id NULLABLE REFERENCES agents,
  team_id NULLABLE REFERENCES teams,
  project_id NULLABLE REFERENCES projects,
  author_id, updated_by,
  load_mode TEXT NOT NULL DEFAULT 'always',  -- always | reference | scaffold (migrations 035, 046)
  created_at, updated_at
)
```

- `kind`: `role` (attached to a role via `role_id`), `memory` (attached to an
  agent via `agent_id`), `team_memory` (shared by a team via `team_id`,
  migration 016), `org_memory` (shared by every agent, no owner) or
  `project_memory` (shared by a project's agents via `project_id`); the last two
  came with migration 024
- `content` is markdown text
- CHECK constraints: exactly one of `role_id`, `agent_id`, `team_id` or
  `project_id` is set (none for `org_memory`), `team_id` only for `team_memory`
  and `project_id` only for `project_memory`
- `author_id` and `updated_by` hold the canonical names of the callers who created
  and last changed a shared (`org_memory`, `team_memory` or `project_memory`)
  document; they are empty for other kinds
- `load_mode` (`Load` in the API, `load` in request bodies, MCP and exports):
  `always` (the default) puts a memory document in every provisioning response;
  `reference` leaves it out, and provisioning only counts it in
  `reference_counts`. Agents fetch reference documents on demand through memory
  search and `GET /v1/memory/{id}`. Role documents are always `always`. An update
  that omits `load` keeps the current one; title and content are still replaced
  whole
- Full-text search (migration 035): SQLite keeps a `documents_fts` FTS5 table
  (porter stemming, its own copy of id, title and content, kept in step by
  triggers on `documents`); PostgreSQL a generated, GIN-indexed `search_vector`
  (`english`, title weighted above content)

### Document attachments (migrations 060, 076)

```sql
document_attachments (id TEXT PRIMARY KEY, document_id REFERENCES documents ON DELETE CASCADE,
                      filename, content_type, size_bytes, sha256, created_by, created_at,
                      storage_key, data BLOB|BYTEA)   -- index (document_id, created_at, id); either of the two
```

Files of any type attached to a document of any kind, stored in the database, in files on
the local disk or in an object storage (see "Where attachments are kept"). `data` is
the last column: SQLite then reads the others without walking the pages of the file.

- **API**: `GET /v1/documents/{id}/attachments` lists them oldest first (Proto
  `ListDocumentAttachmentsResponse`), never reading `data`. `POST` takes
  `multipart/form-data` with a `file` part and optional `filename` and `content_type`
  fields, which win over those of the part, and answers `201` with a
  `DocumentAttachment`. `GET .../{att_id}` returns the bytes, `DELETE .../{att_id}` `204`.
  An attachment is only found through its own document
- **Permissions**: those of the document (`authorizeDocument`), read for list and
  download, write for upload and delete; there is no capability of its own. The caller is
  authorized before the file is read. Built-in role documents and memory with the memory
  switch off refuse changes (409)
- **Limits**: 10 MiB per file (`ServerConfig.MaxAttachmentBytes`; 413), 50 attachments and
  50 MiB in total per document (409, checked in the transaction of the upload with the
  document locked). Empty files are refused (422)
- **Names and types**: only the base name is kept, at most 255 bytes; control characters
  are refused. A missing type, or `application/octet-stream`, is detected from the
  content, then from the extension
- **Download headers**: `nosniff`, `Cache-Control: private, max-age=3600` and the SHA-256
  digest as `ETag` (`If-None-Match` gives 304). `Content-Disposition` is `attachment`;
  `?inline=1` makes it `inline` for PNG, JPEG, WebP and GIF only, since a browser could
  run scripts in SVG, HTML, XML and PDF files on Hive's origin
- **Lifetime**: deleted with the document or its owner. They have no versions: restoring a
  deleted document does not bring them back, and `hive export`/`import` do not carry them
- **Audit**: `document.attachment.create` and `document.attachment.delete`
- **MCP**: `list_document_attachments`, `get_document_attachment` (text, or base64 for
  binary files; at most 2 MiB), `upload_document_attachment` and
  `delete_document_attachment`; `get_memory` lists them in `attachments`. **CLI**:
  `attachments list|add|get|rm` under `hive memory` and `hive docs`, and a summary in their
  `get`. **Go client**: `ListDocumentAttachments`, `UploadDocumentAttachment`,
  `DownloadDocumentAttachment`, `DeleteDocumentAttachment`
- **Web UI**: `web/src/attachments`, shown in the document viewer and editor of Memory and
  Roles. It previews the four inline types only, and refuses files over 10 MiB itself; a
  server with a lower `MaxAttachmentBytes` answers 413, which the UI shows

### Where attachments are kept

| `embed.Config.AttachmentBackend` / `--attachment-storage` | New files are in |
|---|---|
| `db` (default) | the database |
| `fs` | files below `AttachmentDir` / `--attachment-dir` |
| `s3` (default when an object storage is configured) | an object storage, see the next section |

Files from before in the database stay there and work with every backend. Files outside the
database are found by `storage_key`, which the keys of `fs` (`files/<att_id>`) and `s3`
(`<prefix>/hive/blobs/<att_id>`) never share, so no backend touches files of the other.
After a switch away from `fs` or `s3`, downloads of the files there answer 503 and their
deletions wait in the queue until that backend is configured again.

With `fs` (`internal/infra/attachmentfs`), everything works as with `db`: clients send the
file to `POST .../attachments`, direct uploads answer 405, and downloads stream the file
through Hive with the same rights, headers and `ETag`. MCP tools work too.

- **Directory**: by default `attachments` in `DataDir`, or in the daemon's state directory.
  With PostgreSQL outside local mode there is no such directory, so `fs` needs an explicit
  one. `NoLocalDisk` refuses `fs`. Back the directory up together with the database
- **Writes**: to a temporary file, synced and renamed. Keys are checked and all access goes
  through an `os.Root`, so neither a key nor a symbolic link leads out of the directory
- **Cleanup**: as with `s3`, the deletion of a file is queued before it is written and
  dropped with the transaction that stores the attachment; a trigger queues it again when
  the attachment goes. The sweeper (`SweeperInterval`) works the queue off, and removes the
  temporary file of an interrupted write too

### Attachments in an object storage (migration 076)

With `s3`, an S3-compatible object storage such as Cloudflare R2, clients transfer the files
themselves with presigned URLs (Proto `document_api.proto`, "Direct uploads"). Their bytes
pass neither through Hive nor to its disk.

| `embed.Config.AttachmentStorage` | Flag / environment | Meaning |
|---|---|---|
| `Endpoint` | `--attachment-s3-endpoint` / `HIVE_ATTACHMENT_S3_ENDPOINT` | Base URL without the bucket, which clients must reach too |
| `Region`, `Bucket` | `--attachment-s3-region` (default `auto`), `--attachment-s3-bucket` | |
| `FortPrefix` | `--attachment-s3-prefix` | Start of every key. Required, and different for each Hive that shares the bucket |
| `AccessKeyID`, `SecretAccessKey`, `SessionToken` | `--attachment-s3-access-key-id`, `--attachment-s3-secret-key-file` | The daemon reads the secret from a file |
| `PresignTTL` | `--attachment-s3-presign-ttl` | Lifetime of the URLs, 15 minutes by default |
| `IfNoneMatch` | `--attachment-s3-if-none-match` | Signs `If-None-Match: *`, so that a URL takes one upload only. R2 supports it |

```sql
pending_document_attachment_uploads (upload_id PRIMARY KEY, document_id, owner_actor, filename, declared_content_type,
                                     size_bytes, sha256, staging_key, committed_attachment_id, state, expires_at, created_at)
object_deletions (id PRIMARY KEY, storage_key, size_bytes, created_at, attempts, last_error, next_attempt_at)
```

- **Init** (`POST .../attachments/uploads`): the rights and limits of an upload, where
  pending uploads count for the document too; at most 120 a minute per caller (429). It
  stores the upload, reserves the quota and answers with a `PUT` URL for
  `<prefix>/hive/pending/<upload_id>` that signs the exact `Content-Length` and a neutral
  `Content-Type`. Without an object storage it answers 405, as an older Hive does, and
  clients send the file to `POST .../attachments`; with one, that route refuses (409)
- **Commit** (`POST .../uploads/{upload_id}/commit`): only for the caller who started it,
  whose rights are checked again. Hive checks existence and size (`HEAD`), reads at most
  4 KiB of files declared as PNG, JPEG, WebP or GIF to check that they are (otherwise they
  become `application/octet-stream`), has the storage copy the object to
  `<prefix>/hive/blobs/<att_id>` if its ETag still is the checked one, and stores the
  attachment. No URL ever allows a write to `blobs/`. Sent again, a commit answers with the
  same attachment. `sha256` stays empty: nobody verified it
- **Errors of a commit**: 409 not uploaded yet, or changed meanwhile; 410 expired; 422
  another size; 503 the storage can't answer. None of them removes the upload or gives back
  its quota
- **Interrupted copies**: every attempt has an attachment ID of its own, and queues the
  deletion of its object, due in an hour, before it copies. The transaction that stores the
  attachment drops that deletion, and fails once it has started
- **Download**: 307 with `Cache-Control: no-store` and `Referrer-Policy: no-referrer` to a
  URL that signs the type and the disposition, `inline` only for checked images
- **Cleanup**: a sweeper (`SweeperInterval`) removes uploads 15 minutes after their URL
  ended, and works off `object_deletions`, which a trigger on `document_attachments` fills,
  also when a document or its owner is deleted. Failures are tried again after 5 minutes
- **Quota**: `embed.Config.AttachmentQuota` reserves at init, commits, releases abandoned
  uploads, and gets the bytes back after an object is deleted. Calls can be repeated after a
  crash. A quota that also implements `embed.AttachmentQuotaDeleter` gets the ID of the
  deletion (`odel_<att_id>`, the same in every retry) with the bytes, and can so give them
  back exactly once
- **MCP**: `upload_document_attachment` and `get_document_attachment` refuse and name the
  CLI command, since the bytes would pass through Hive
- **Operation**: browsers need a CORS rule of the bucket for the Fort's origin: `PUT` with
  `Content-Type` and `If-None-Match`, and `GET`. Files from before stay in the database and
  work. Keep the configuration while there are files in the storage: without it their
  downloads answer 503, and deletions wait in the queue

### Document revisions

```sql
document_revisions (        -- migration 038
  document_id, number,      -- 1, 2, 3... per document; PRIMARY KEY (document_id, number)
  kind, owner_id,           -- role, agent, team or project ID, depending on kind; '' for org_memory
  title, content, load_mode,
  action,                   -- create | update | delete | restore | import | baseline
  actor, created_at,
  purged_at, purged_by      -- NULL until the title and content were purged
)
```

Hive keeps every version of every memory and role document and deletes none by
itself. The store writes the version in the transaction of the change, and its
write methods require an actor, so no write path can skip it:

- The actor is the caller's canonical name, `system` for Hive itself (built-in
  roles), `import` for `hive import --db`, or `unknown` for a caller without a name
- A save that changes neither title, content nor load writes no version (it still
  updates `updated_at`). Text and load changed in one save are one version
- Deleting a document writes a `delete` version with its last title and content.
  Deleting an agent, role, project or team first does so for each of its documents
  (for a team also those of its projects)
- The table has no foreign keys: versions outlive the document and its owner
- The row of the document is locked during a change, so concurrent edits get
  consecutive numbers
- Migration 038 made the content of each existing document its version 1, with
  action `baseline`, the document's `updated_at` and its last known editor
  (`unknown` for agent memory and role documents). Earlier edits were not kept
- `hive export` and `hive import` do not carry the history. An imported document
  starts its own: with action `import` through `--db`, and as ordinary `create`
  and `update` versions by the importer through the API

#### Restore and purge

**Restore** (`POST /v1/documents/{id}/revisions/{number}/restore`) writes the title,
content and load of a version as a new version with action `restore`; history is
never rewritten. It needs the write permission of the document (and the right to read
its history). A deleted document comes back under its ID, with the next number, if its
owner still exists; otherwise 409. A purged version cannot be restored (409). Built-in
roles stay read-only.

**Deleted documents** (`GET /v1/documents/deleted`) are those whose last version is
their deletion. The list has their title, owner, who deleted them and when, but no
content, and shows only what the caller could read while the document existed;
documents whose owner is gone need `policy:manage`, and `OwnerExists` is false. A page
can hold fewer documents than `limit` and still have a `NextCursor`.

**Purge** (`POST /v1/document-revisions/purge`) removes the **title and content** of old
versions for good. The row stays (number, action, actor, time) and gets `purged_at` and
`purged_by`. The body names one target and exactly one rule:

```json
{"target": {"document": "doc_x"},   // or agent, team, project, role (an ID), or "org": true
 "keep_last": 5,                    // or "before": "2026-06-01T00:00:00Z", or "revisions": [3, 4]
 "reason": "secret saved by mistake", "dry_run": true}
```

- `before` purges versions made before the time, `keep_last` (at least 1) keeps the
  newest N of each document, `revisions` purges the named versions of one document
- The current version of an existing document is never purged; naming it in `revisions`
  is refused (422) with the advice to edit the document first. All versions of a
  deleted document, also its `delete` version, may be purged
- An unknown target is 404, so a mistyped ID doesn't look like a purge that worked
- A target covers the documents that were deleted as well. `agent` covers the agent's
  memory, `team` the team's shared memory, `project` the project's, `role` the role's
  documents, `org` the organization memory
- `dry_run` answers with the same counts and changes nothing. The answer has
  `Documents` (with at least one purged version) and `Revisions`
- Each purge writes one `audit` log line with actor, target, rule, counts and reason,
  never content (dry runs write none)
- Permission: capability `history:purge`, checked against the team of the target, like
  the write permission of the document: the team of the agent, the team or the
  project's team. Organization memory, roles and documents whose owner is gone need a
  grant with `team: "*"`. An agent restricted from organization memory can't purge it.
  A scoped API key needs it in its scopes. Nobody has it by default except holders of `*`; in local mode the user has it, Flow and workers don't
- MCP: `list_memory_revisions`, `get_memory_revision`, `restore_memory_revision` and
  `purge_memory_revisions` (memory documents only; purge also needs `history:purge`).
  CLI: `hive memory history|show|restore|purge` and the same under `hive docs` for role
  documents; `hive history deleted` lists the deleted documents of every level

**What an agent had loaded.** Provisioning records which versions of which documents it
served to an agent (role chain, organization, team, project and agent memory; reference
documents and the synthetic current-project note are not served or not versioned, so not
recorded):

- Only document IDs and version numbers are kept, never content or titles, in
  `agent_loaded_sets` (one row per change) and `agent_loaded_documents` (migration 043).
  A set is recorded when it differs from the last one recorded for that agent, so the
  growth follows changes, not provisioning calls; an empty set is recorded after a
  non-empty one. Rows have no foreign keys: they outlive the agent and the documents, and
  a purge does not touch them
- Only what the agent fetches itself counts (REST or MCP). Someone else reading its
  provisioning, such as the web UI's agent page, records nothing
- Recording costs two small indexed reads per provisioning call, runs after the response
  is built with a 2 s limit, and only logs a failure: provisioning never fails because
  of it. The version number is read right after the documents, so a document edited in
  between can be recorded one version ahead of what was served
- `GET /v1/agents/{id}/loaded-documents?at=<RFC 3339 time>` (default now) returns the set
  that held at that time: `RecordedAt`, and per document `DocumentID`, `Number`, `Kind`,
  `Title` and `HasContent`. A purged version has `HasContent: false` and no title, never
  its old one. Documents the caller may not read (as for reading their history) are left
  out and counted in `Hidden`; organization memory, and versions whose kind is no longer
  known, are left out without a count when the caller may not read organization memory. 404 when nothing was recorded by then. Permissions are
  those of `GET /v1/agents/{id}/provisioning`
- CLI: `hive agents loaded-documents <id> [--at <date|time>]`; Go client:
  `GetLoadedDocuments`

**Is the purged text gone from the database file?** As far as the engine allows:

- **SQLite**: Hive opens the database with `secure_delete`, so pages and cells that
  held the text are overwritten with zeroes. After a purge it rebuilds the search
  index, which otherwise keeps words of earlier versions, and truncates the
  write-ahead log (`wal_checkpoint(TRUNCATE)`), unless a reader keeps the checkpoint
  from finishing; the next checkpoint does it. Copies made earlier (backups, snapshots,
  file copies) keep the text
- **PostgreSQL**: a purge is an `UPDATE`, so the old row, and its TOAST data for large
  content, stays as a dead tuple until `VACUUM` removes it (autovacuum does, eventually;
  run `VACUUM document_revisions` to be sure). The write-ahead log, replicas and backups
  keep the text until they are rotated or expire. Disk blocks are not overwritten

### Projects

```sql
projects (
  id PRIMARY KEY,
  name UNIQUE,              -- e.g. "sharkfin"; lowercase, never changes
  team_id REFERENCES teams,
  created_at, updated_at
)
agents.project NULLABLE REFERENCES projects(name)
```

A project is an application or service that some agents of a team work on. An
agent belongs to at most one (a lead and its `*-dev` worker identity share it);
agents that work across projects have none. A project cannot be deleted while
agents belong to it; deleting it deletes its memory. Deleting a team deletes its
projects, and is refused while agents (of any team) belong to them. Hive never
assigns projects from agent names: `hive project suggest` only previews the
`<project>-<role>` prefixes for an operator to confirm (`--team <team-id>`
limits it to one team, so agent:read on that team is enough). The name `me` is
reserved: the CLI and MCP tools use it for the caller's own project.

### Base Prompts

```sql
base_prompts (
  id, name UNIQUE, provider_pattern, runtime_pattern, model_pattern,
  priority, enabled, content,
  team_id NULLABLE REFERENCES teams,  -- migration 016
  created_at, updated_at,
  revision, updated_by                -- migration 075
)
```

`revision` starts at 1 and goes up with every change, which `updated_by` made. Old versions are not kept.

Guardrails for every agent whose provider, runtime and model match. A prompt with
no `team_id` is system-level; one with a `team_id` applies only to effective
members of that team. Names are unique across all teams.

### Agent Handoffs (migrations 014 and 066)

```sql
agent_handoffs (
  agent_id PRIMARY KEY REFERENCES agents ON DELETE CASCADE,
  content TEXT NOT NULL, updated_at NOT NULL,
  verified, verified_generation, note_version   -- CHECKs: only verified notes
)
agent_authz (agent_id PRIMARY KEY, authz_generation NOT NULL DEFAULT 1)
handoff_context_refs (ref_hash PRIMARY KEY, agent_id, source_session, authz_generation, created_at)
agent_handoffs_unverified (agent_id PRIMARY KEY, content, updated_at)
handoff_settings (id = 1, require_proof NOT NULL DEFAULT FALSE, updated_at, updated_by)
```

One slot per agent for what it was doing when it was last restarted. See
[Restart Handoff](#restart-handoff-migration-014) and
[Handoffs and lost access](#handoffs-and-lost-access-migration-066).

### Tasks

```sql
tasks (
  id, team_id REFERENCES teams, agent_id NULLABLE REFERENCES agents,
  title TEXT, description TEXT, status TEXT,
  created_at, updated_at
)
```

- `status`: `pending`, `in_progress`, `completed`
- Team-scoped visibility — agents see their team's tasks
- `agent_id` nullable — tasks can be unassigned

### RBAC

```sql
permissions (id, name TEXT UNIQUE)
```

Seeded permissions:

| Permission | Description |
|---|---|
| `role:read` | Read role documents |
| `role:write` | Edit role documents (on the owning team of the role) |
| `role:lock` | Needed besides `role:write` to change a locked role, and to change a lock |
| `memory:read` | Read memory documents |
| `memory:write` | Edit memory documents |
| `task:read` | Read tasks |
| `task:write` | Create/update tasks |
| `agent:read` | List and look up agents (`GET /v1/agents`, `/v1/agents/{id}`, `/v1/agents/me`); read-only |
| `agent:manage` | Create, update, and delete agents; assign roles; pool claims; mint API keys; manage provider accounts, curated presets, team default profiles and all agent profiles |
| `agent:configure` | Team Leads: set worker profiles (select existing accounts/presets, adjust settings, apply immediately) of agents whose `lead_id` is the caller; read the catalog without `base_url`/`credential_ref` |
| `agent:auto-switch` | Flow's service identity: `GET /v1/auto-switch/agents` and `POST /v1/auto-switch`, and only for agents whose profile has `auto_switch.enabled` (the setting itself needs `agent:manage` or `agent:configure` to change). `agent:manage` allows the two calls too. Granted by @infrastructure to Flow's identity after release |
| `catalog:report` | Model reporters (the catalog refresh job): list the provider accounts (`GET /v1/catalog/accounts`, without `base_url`/`credential_ref`/`keeper`) and read and report each account's models (`GET`/`PUT /v1/catalog/accounts/{account}/models`). Global only: a grant on a team other than `*` allows nothing. Grants no profiles, presets, account changes or sign-ins |
| `usage:read` | The opt-in telemetry sender: `GET /v1/usage/snapshot`, the range of the number of configured agents, never IDs, names or exact counts. Read-only and global only: a grant on a team other than `*` allows nothing. Does not include `agent:read`, nor the other way round |
| `profile:resolve` | Dispatchers (Flow's service identity): `POST /v1/profiles/resolve-candidates`, the routing candidates of an agent including `credential_ref` and `base_url`; read-only, grants no agent management |
| `team:read` | Read teams, team members and the team directory |
| `directory:read` | Services that need everyone (Flow, Nexus, Pylon, Uplink): the whole [principal directory](#principal-directory) instead of the caller's own part. Global only: a grant on a team other than `*` allows nothing. Only the admin tier (global `policy:manage` or `policy:admin`) implies it, and wildcard bundle grants (`*:*:read`) don't give it |
| `team:memory:write` | Create, change and delete the shared memory of target teams (implied by `team:manage`). Members need no permission to read it |
| `team:manage` | Everything in `team:read`, plus manage target teams, their members, memory and base prompts. Also needed, on top of `agent:manage`, to create an agent, change its `team_id` (on both teams) or rename it, since these change team membership |
| `device:use` | Borrow a device of another owner for one lease (`owner_lend`, Scope Device Bridge). Not needed by the owner, nor by agents and teams on the owner's allow-list, which is sufficient by itself. An API key with scopes needs it among them to use a listed device. Team-scoped: evaluated on the principal's own team, so `team: "self"` and team globs apply. No default grant |
| `provisioning:delegate` | Provision projects, roles and agents of a team for a person (`/v1/provisioning`, below). Explicit-only: a rule must name it and the caller or its group; `*`, wildcard principals, bundles and bootstrap admins never give it. The person's own rights still decide |
| `agent:worker-enroll` | Flow's service identity: request, read and retire the certificates of ephemeral worker attempts (`/v1/worker-enrollments`, below) for agents of the team that are in the worker pool. Explicit-only like `provisioning:delegate`, and neither gives the other. No default grant |
| `project:lead:manage` | Choose the Leads of the projects of target teams (`PUT /v1/projects/{id}/leads`, and `is_project_lead` when provisioning an agent, below). Neither `agent:manage` nor `team:manage` implies it, only global `policy:manage` and `policy:admin` do, and an agent can never add itself |
| `history:purge` | Purge the old versions of documents (title and content removed for good), checked against the team of the target; organization memory, roles and documents whose owner is gone need `team: "*"`. No default grant; global `policy:manage` and `policy:admin` include it |
| `authz:check` | Services (Nexus's service identity): `POST /v1/authz/check` with a `principal`, i.e. on behalf of someone else. Services alone, and only with a global grant: `owner_lend`, `session_grants` and `GET /v1/authz/invalidations/stream`. Checking oneself needs no capability |

```sql
agent_permissions (
  agent_id REFERENCES agents,
  permission_id REFERENCES permissions,
  scope_team_id NULLABLE REFERENCES teams,
  PRIMARY KEY (agent_id, permission_id, scope_team_id)
)
```

- `scope_team_id = NULL` means global scope
- `scope_team_id` set means permission applies only to that team
- All permission checks are per-agent, per-scope — no blanket team-level grants

**No self-change.** An agent cannot change or restart its own container, whatever its permissions: Hive answers 403
when the caller's agent ID is the target's for replace, switch, the replacement lock (also with `force`), setting or
clearing its profile, deleting it, and an update that changes its `nexus_vm_id`, `tool_set`, `runtime`, `model`,
`team_id` or `lead_id`. Another agent or a person has to do it. An image report for a tool set skips the reporting
agent. Shared settings (team default profile, provider accounts, tool set contents) are not restricted, and callers
that are not agents are not affected. This is a safety net in Hive's API only; direct access to Nexus is not covered.

## Provisioning Resolution

The core operation: when an agent calls `get_provisioning`, Hive composes all
role documents and memory into a hierarchical response.

### Algorithm

1. Resolve agent's role assignments ordered by priority
2. For each role, walk the inheritance chain to root (recursive CTE)
3. Collect documents per role, grouped hierarchically
4. Add the base prompts that match the agent: system-level ones first, then those
   of every team the agent is a member of, each group by `(priority, name)`.
   The model they match is the one the caller reports (`?model=`), else the
   profile's, else the agent's. When the reported model is of another provider
   family than the profile's model, the provider is inferred from the reported
   model, so provider-matched prompts follow it; the runtime candidates stay
   the profile's harness, runtime and account kind, then the agent's runtime
5. Add the memory levels, broadest first: the organization memory (`org_memory`,
   left out for [teams without it](#teams-without-organization-memory)),
   the memory of the agent's primary team (`team_memory`), the memory of the
   agent's project (`project_memory`) and the agent's own memory documents
   (`memory`). While the agent is claimed, `project_memory` also carries the
   memory of the project named by `current_assignment.project` when that is
   another known project, both projects' documents sorted together. Shared
   levels are most recently updated first. Documents with load `reference` are
   left out of every level and counted per level in `reference_counts`.
   Documents with load `scaffold` (worked examples, procedures) depend on the
   model: frontier models get them as reference; standard and basic models get
   them loaded with the always documents, within a budget of
   `floor(context_window * memory-budget-share)` estimated tokens (chars/4,
   share default 0.25) over all memory loaded at start. Over budget, scaffold
   documents are dropped lowest priority first (org, team, project, agent
   level; oldest first within a level), counted as reference and listed in
   `scaffold_dropped`; always documents are never dropped. The model is the
   one the caller reports (`?model=`, `?context_window=`), else the profile's,
   else the agent's; its tier comes from the matching model preset (`tier`,
   unset = standard) and its window from the report, else the resolved settings for
   that model, else the catalog. A known provider ceiling caps the selected window. The
   response echoes `model`, `tier`, `context_window`, `memory_budget_tokens`,
   `memory_tokens` and `scaffold_dropped`
6. Add `wakeable` and `wake_blocker` (see [Waking Persistent Agents](#waking-persistent-agents))
7. Return structured response

Runtimes sort `base_prompts` by `priority`, so the `priority` returned for a team
prompt is not the stored one: team prompts are numbered from one above the highest
system priority (at least 1), in order. `team_memory` is absent when empty and
carries every document in full; like `memory`, it has no size cap in Hive. The same
holds for `org_memory` and `project_memory`. `agent.project` names the agent's
project. Runtimes render the levels in the order org, team, project, agent; ones
that do not know the new fields keep working with `team_memory` and `memory`.

`reference_counts` (`{"org":N,"team":N,"project":N,"memory":N}`, always present)
tells the agent how many reference documents each level holds beyond what it
received, so runtimes can mention them in the prompt. Clients that ignore the
field see the same response as before, minus the reference documents.

### Memory switch

Teams and projects carry a memory switch, `memory`: `enabled` (the default) or
`disabled` (migration 057; stored in the database, decision 0047). It is for teams
whose rules forbid an agent memory system, where everything lives in the repo.
When an agent's primary team, its project or the project of its current
assignment has memory disabled:

- provisioning returns no memory at any level (org, team, project, agent), all
  `reference_counts` are zero, and `memory_disabled` is `true`, so the runtime
  leaves memory guidance out of the prompt. Role documents and base prompts are
  instructions, not memory, and are unchanged;
- memory writes (create, update, restore, delete) from that agent, by REST or
  MCP, are refused with 409;
- writes into that team's memory, that project's memory (also when its team has
  memory disabled) or the memory of an agent of that team or project are refused
  with 409, whoever makes them. Turn memory back on to clean up old documents.

Every REST and MCP route writes through one guard in the store, so no path skips
the switch. Only `team:manage` on the team changes it: `PATCH /v1/teams/{id}` or
`PATCH /v1/projects/{id}` with `{"memory":"disabled"}` (CLI: `hive teams update
<id> --memory disabled`, `hive project update <name> --memory disabled`). Changes
are audited as `team.memory` and `project.memory`.

`wakeable` (always present) is true only when `POST /v1/agents/{id}/wake` could bring
the agent back after its VM stops; `wake_blocker` (always present, empty when
wakeable) says why not. An agent's runner sleeps only when `wakeable` is true
(decision 0071, #workfort#3173). Both are JSON only until provisioning gets its
Proto type; `hive get-provisioning` shows them as `- Wakeable:`.

### Pausing agents

An admin can pause the whole Fort, teams or single agents (migration 074). The contract is Proto's `workfort.hive.v1`
`agent_pause.proto`; each agent's runner acts on it. The three scopes are independent and never expire. An agent is
paused while any scope that covers it is; `immediate` (an emergency stop, which cancels running turns) wins over
`after_turn`.

- One revision for the whole Fort goes up with each change. A resume that finds nothing paused changes nothing.
- `last_stop_revision` goes up only with `immediate`, also when that escalates a pause. A scope's row keeps it after a
  resume, so a runner that missed a quick stop and resume still cancels the turns it started before the stop. What an
  agent sees is the highest of its three scopes.
- `POST /v1/fleet/pause` and `/v1/fleet/resume` take either `all`, or `team_ids` and `agent_ids`. `all` needs a global
  `agent:manage`, `policy:manage` or `policy:admin` and is refused for agents; targets need `agent:manage` on each one's team. The checks
  and the change are one guarded write, so a refusal (400, 403, 404, or 409 for a stale `expected_revision`) changes
  nothing. A resume clears only the scopes it names. Audit: `fleet.pause`, `fleet.resume`.
- `GET /v1/fleet/pause` and `/v1/fleet/pause/watch` show the Fort's pause to every authenticated caller, and those of
  teams and agents to who may list the team's agents.
- `GET /v1/agents/me/pause/watch` gives an agent its own resolved state only, and needs no capability, so that no policy
  can keep a stop from it. `agent_pause` in provisioning is the same state at boot.
- The watches are long polls: they answer when the revision is above `after_revision`, or after 20 seconds with the
  current state. On PostgreSQL a change made through another Hive instance is seen within a second.
- Hive itself doesn't wake, start or replace a paused agent (see the hold checks).

CLI: `hive fleet pause-status`, `hive fleet pause`, `hive fleet resume`.

### Teams without organization memory

A team has the setting `org_memory`: `full` (the default) or `none` (migration 070).
It is for testers, whose work must not depend on, or leak, what the organization
knows. The contract is in Proto's `workfort.hive.v1` `team_api.proto`; the cases of
`contract-tests/hive_team_org_memory.json` run against both stores.

An agent is *restricted* unless its primary team is known to have `full`: a team that
is missing, can't be read or has an unknown value restricts too. Other memberships of
the agent never matter, in either direction.

- **Provisioning** of a restricted agent has no organization memory and says nothing
  about it: `reference_counts.org` is 0, and the budget, `memory_tokens` and
  `scaffold_dropped` are as if there were none. A grant never puts it back. The other
  levels are unchanged, and a disabled memory switch still removes them all.
- **Reading** organization memory needs an explicit rule or bundle with `memory:read`,
  `agent:read` or `agent:manage` for all teams (`team: "*"`). Being registered, a rule
  for the own team and the scopes of an API key are not enough. Without a policy
  nothing is granted, so a restricted agent is refused.
- **Refusals.** The collection and the review of organization memory answer 403. A
  document by its ID answers exactly like an ID that doesn't exist, by REST and MCP,
  also for attachments, versions, restores, marks and purges. Searches, lists of
  deleted documents, counts (`access: "none"`) and `loaded-documents` leave it out.
  `history:purge` is no right to read: a purge of one document answers 404, also as a
  dry run, and one of all organization memory 403, without counts.

**Who may change it.** `team:manage` on a team is enough to restrict it. Giving
organization memory to restricted agents takes `team:manage` for all teams, whichever
way it is done: setting the team to `full`, moving a restricted agent to a team that
isn't `none` (also when that agent may read organization memory by a rule of its own),
or creating an agent with the ID of a deleted restricted one, whose credentials may
still work. Hive remembers those IDs in `restricted_agent_ids`. The check runs in the
transaction of the write, a refusal (403) changes nothing at all, and without a policy
nobody can widen. Changes are audited as `team.org_memory`.

**Setting up a tester team.** Create it with `{"org_memory":"none"}` (CLI:
`hive teams create testers --org-memory none`; for an existing team `hive teams update
<id> --org-memory none`). Then, before adding any agent, callers must read the team
back with `GET /v1/teams/{id}` and see `org_memory` exactly `"none"`. An older Hive
may ignore the field and still answer with success, so neither that success nor an
answer without `org_memory` means that the team is restricted: stop, and provision
nobody. The CLI does this check itself; in Go it is `Team.WithoutOrgMemory`.

### Memory search

`GET /v1/memory/search?q=&level=&owner=&limit=` (MCP `search_memory`, CLI
`hive memory search`) full-text searches the title and content of memory
documents of both loads and returns
`[{id,title,level,owner_id,load,snippet,updated_at}]`, best match first (title
matches above content matches). Every word of `q` must match, as a stemmed word
or a prefix; query syntax is not interpreted. `level` is `org`, `team`,
`project` or `agent`; `owner` is a team, project or agent ID or name (not with
`org`; an unknown owner matches nothing). Only documents the caller may read are
returned, with the read rule of each level (MCP: the agent's own agent memory
and the shared memory it may read). `snippet` is an excerpt of the content with
the matched words in `**bold**`. `limit` defaults to 20, at most 100.

### Memory reviews (migration 051)

Memory reviews ("nap time", run by Flow on quota resets) go bottom up: each
agent reviews its own memory, then each team, project and finally the
organization reviews its memory together with the level below. Hive supports
them with a listing and two marks; versions, restore and search do the rest.

`GET /v1/memory/review?level=&owner=&content=` (MCP `review_memory`, CLI
`hive memory review`) lists what a reviewer at `level` sees:

| level | lists |
|---|---|
| `org` | organization memory, then every project's and team's memory |
| `project` | the project's memory, then the memory of the agents working on it (`agents.project`) |
| `team` | the team's memory, then the memory of the agents whose primary team it is |
| `agent` | the agent's own memory |

`owner` is the project, team or agent (ID or name; the CLI and MCP default to
the caller's own) and is refused with `org`. The caller needs read access to
the level's own memory (403 otherwise); documents below it are checked with
the read rule of their level, and those the caller may not read are left out
and only counted in `unreadable`. Through MCP the same REST rules apply, so a
Lead with `memory:read` on its team sees its agents' memory there too. Each
document carries `id, title, level, owner_id, owner_name, load, given_by,
promoted_from, author_id, updated_by, updated_at`, and `content` with
`content=true`. The level's own memory comes first by title, then the levels
below grouped by owner name.

`PATCH /v1/memory/{id}/marks` (MCP `mark_memory`, CLI `hive memory mark`)
sets the review marks of a memory document the caller may write:

- `given_by`: the person who gave the rule. Reviews never delete such a rule on
  their own judgment; conflicting rules from that person go back to them.
- `promoted_from`: `[{document_id, level, owner_id}]`, the lower-level
  documents (agent, team or project) a promoted rule was made from, so later
  reviews do not move it back down. The sources are usually deleted after the
  promotion; their versions stay readable.

Omitted marks are kept; `""` and `[]` clear them. Marks are stored on the
document and in every version (`given_by`, `promoted_from` columns), so a
change of marks is a new version and a restore brings them back. Content
updates keep them. Hive does not block deletes of marked documents: the
guardrail is the reviewers' procedure, with restore as the safety net.

### Memory counts

`GET /v1/memory/counts` returns how many memory documents each level and owner
holds, without titles or content, for overviews:

```json
{"levels":[
  {"level":"org","access":"all","always":2,"reference":0,"owners":[]},
  {"level":"team","access":"some","always":3,"reference":1,
   "owners":[{"id":"tm_1","always":3,"reference":1}]},
  {"level":"project","access":"none","always":0,"reference":0,"owners":[]},
  {"level":"agent","access":"none","always":0,"reference":0,"owners":[]}
]}
```

Each owner is checked with the read rule of its level. `owners` lists every
owner whose memory the caller may read, also those without documents, and the
level counts are their sums. `access` describes the caller's own grants: `all`
(the level's read capability across all teams), `some` (only the owners
listed) or `none`. Owners the caller may not read are never mentioned, not even
as a number.

### Depth Limit

Configurable via `max_role_depth` (config file) or `HIVE_MAX_ROLE_DEPTH` (env).
Default: 10.

Enforced in two places:

- **On write** — role creation/update rejects if adding a parent would exceed
  the limit
- **On read** — recursive CTE includes a depth counter, stops at the limit as a
  safety net

### Response Structure

```json
{
  "roles": [
    {
      "priority": 1,
      "chain": [
        {
          "role": "frontend-specialist",
          "documents": [{"title": "Frontend Standards", "content": "..."}]
        },
        {
          "role": "developer",
          "documents": [{"title": "Dev Practices", "content": "..."}]
        }
      ]
    },
    {
      "priority": 2,
      "chain": [
        {
          "role": "security-reviewer",
          "documents": [{"title": "Security Checklist", "content": "..."}]
        }
      ]
    }
  ],
  "org_memory": [
    {"ID": "doc_...", "Kind": "org_memory", "Title": "House Rules", "Content": "...", "AuthorID": "kaz", "UpdatedBy": "kaz"}
  ],
  "team_memory": [
    {"ID": "doc_...", "Kind": "team_memory", "Title": "Conventions", "Content": "...", "TeamID": "tm_...", "AuthorID": "eng-lead", "UpdatedBy": "eng-lead"}
  ],
  "project_memory": [
    {"ID": "doc_...", "Kind": "project_memory", "Title": "Releases", "Content": "...", "ProjectID": "prj_...", "AuthorID": "sharkfin-lead", "UpdatedBy": "sharkfin-lead"}
  ],
  "memory": [
    {"title": "Learned Patterns", "content": "..."},
    {"title": "Project Notes", "content": "..."}
  ],
  "reference_counts": {"org": 0, "team": 0, "project": 150, "memory": 0}
}
```

### Rules

- **Priority ordering** — lower number = higher precedence, resolved first
- **Chain order is leaf-to-root** — the `chain` array starts at the leaf role
  (index 0) and walks toward the root ancestor (last element). Most specific
  documents appear first.
- **Cycle detection** — enforced on role creation/update, not at query time
- **No deduplication** — if two role chains share an ancestor, its documents
  appear in both chains

### Worker Profiles (migration 011)

- **Provider accounts** (`/v1/catalog/accounts`) are keyless: `credential_ref` is the bare
  name (`^[a-z0-9][a-z0-9._-]*$`) of a secret the runtime resolves; Hive never stores raw keys
  and never calls providers. `kind` is open-ended; well-known kinds map to provisioning:
  `claude-acp` → `adjutant-acp`/`claude-agent-acp`/`anthropic`, `agy-acp` → `adjutant-acp`/`agy`/`google`,
  `github-copilot` → `adjutant-acp`/`copilot`/`github-copilot` (optional `credential_ref`: a PAT secret or a shared login),
  `grok-acp` (a Grok subscription) → `adjutant-acp`/`grok`/`xai` (optional `credential_ref`: a shared login),
  `anthropic-api` → `adjutant-native`/`anthropic-loop`/`anthropic`, `google-api` →
  `adjutant-native`/`openai-loop`/`google`, `xai-api` (an xAI Console API key) →
  `adjutant-native`/`responses-loop`/`xai`, `openai-compatible` → `adjutant-native`/`openai-loop`/`openai-compatible`,
  `openai-chatgpt` (a ChatGPT subscription) → `adjutant-native`/`responses-loop`/`openai-chatgpt`.
  `adjutant-native` is the newer name of `adjutant-openai`; accounts that still name `adjutant-openai` keep it,
  and the two are aliases both ways.
  Custom kinds supply `runtime`, `harness` and `provider`. `base_url` is any http(s) URL (no allowlist,
  no embedded credentials); required for `openai-compatible`.
  `xai-api` refuses `base_url` and any `provider` but `xai` (422), so that the key only goes to xAI's own endpoint; use
  `openai-compatible` for another host. `grok-acp` and `xai-api` never stand in for each other: the subscription's
  credential is always in the `auth_share` (the runtime ignores `XAI_API_KEY` for it), and the API account takes only a key.
  `openai-chatgpt` refuses `base_url`, `runtime`, `harness` and `provider` (422). On creation, or when an account changes
  to this kind, an empty `credential_ref` becomes the account name and an empty `keeper` becomes the
  [default keeper](#default-keepers-migration-068).
  A new `credential_ref`, generated or explicit, is refused (409) when another account uses it or the `auth_share`
  inventory lists it, because the keeper stores each sign-in in a folder of that name next to other logins.
  Other updates fill in nothing, so existing accounts keep their values.
- **Sign-in** (`/v1/catalog/accounts/{account}/sign-in`, kinds `openai-chatgpt`, and `anthropic-api`, `google-api`, `xai-api` and `openai-compatible` that name a `keeper`): the keeper (Adjutant)
  creates the request and key pair and stores and renews the sign-in; the WorkFort desktop app signs the user
  in and encrypts the result to the request's `age` key; Hive passes the encrypted data on and never sees a
  token. The optional account field `keeper` (set with global `agent:manage`) names the one principal whose
  canonical name may make the keeper calls; no policy grant is needed and it gives no other access, and a
  scoped API key needs `account:keep`. Changing `keeper` or the kind deletes the sign-in.
  The four API key kinds are opt-in: the default keeper is never filled in for them, on creation or on a kind change,
  and an account without a keeper behaves as before (the key is a file in the agents' secrets directory, credential
  source `secret`). With a keeper the same encrypted delivery carries an API key
  (`{"version":1,"kind":"api-key","request_id","account_id","host_id","api_key"}`; Hive never checks the content), the
  credential source is `auth_share`, an empty `credential_ref` becomes the account name, and a new or newly kept
  `credential_ref` gets the same 409 check as ChatGPT. `GET /v1/catalog/sign-ins` lists these accounts too and adds
  `base_url` (omitted when empty) so the keeper can try a key before storing it. `domain.KindHasSignIn` and
  `ProviderAccount.HasSignIn` are the one place that says which accounts have a sign-in.
  **Program kinds** (migration 044): `claude-acp`, `agy-acp`, `github-copilot` and `grok-acp` with a `keeper` sign in with their
  own program, run by the keeper. The link exists only while it runs, so the user's click starts it:
  `POST .../sign-in/start` (global `agent:manage`; 422 for other kinds and without a keeper;
  `domain.KindSignInStartedByUser`) stores a random `start_id` and `start_requested_at`, drops an open request and an
  uncollected delivery (an old link is never shown) and keeps `state`, `connected` and `reason`. A start expires after
  5 minutes. `GET /v1/catalog/sign-ins` carries `start_id` and `start_requested_at` while a start is pending;
  `GET .../sign-in` carries `start_requested_at` (null when none). The keeper answers with `PUT .../request`, which
  takes `start_id` and `url` (required; `start_id` must be the pending start, else 409) and optional `user_code` and
  `needs_input`; the URL is https with a host and no user info (4096 characters), `user_code` at most 64 printable
  characters, `expires_at` at most 1 hour ahead. Opening the request uses the start up; the same request again for the
  same `start_id` succeeds. Other kinds refuse the four fields (422). `GET .../sign-in` returns `url`, `user_code` and
  `needs_input` in `request`; they are never logged and never in the keeper's list. `POST .../sealed` is 409 when
  `needs_input` is false. `connected` is whatever the keeper reports, also when an attempt failed.
  `PUT .../state` takes an optional `start_id`, the start the report is about: it ends that start, also when the program
  failed before it printed a link, or closes the request that answered it; 409 with nothing changed when the user has
  started again or the start has expired, 422 for other kinds. A report with neither `start_id` nor `request_id`, such
  as a failed renewal, only updates the state and leaves a pending start and an open request alone. A keeper set
  on an existing `claude-acp`, `agy-acp` or `grok-acp` account without changing its `credential_ref` skips the `auth_share` inventory
  check (its login folder is there); `github-copilot` gets the full check (without a keeper its `credential_ref` names a
  secret file). Another account's use of the name is 409 for all four.
  The suggested login keeper is returned as `default_login_keeper` in `GET /v1/catalog/sign-in-settings`; Hive never
  fills it in. The keeper of a program account may also report and read its models.
  One principal may keep many accounts: `GET /v1/catalog/sign-ins` returns the caller's, and no others, as
  `[{account, kind, credential_ref, state, connected}]`. Deleted and reassigned accounts drop off it; a failure is an
  error, never a shorter list, so a keeper may remove a stored sign-in after a successful answer without the account.
  The default keeper names the keeper of new accounts (none by default, see [Default keepers](#default-keepers-migration-068));
  `GET /v1/catalog/sign-in-settings` (global `agent:manage`) returns it as
  `{default_keeper, default_login_keeper, local_worker_team_id}`; the last is the team local workers join, empty outside local mode.
  Keeper: `PUT /request` (open or replace; `account_id` = account name, `public_key` `age1...`, expiry at
  most 48 h; replacing drops an uncollected delivery), `GET /sealed` (`{request_id, sealed}` or 204; reading
  does not delete), `PUT /state` (`sign_in_required`, `connected` or `failed` with `connected`, `reason` and
  optional `request_id`, which closes that request if it is the open one and deletes its encrypted data).
  App (global `agent:manage`): `GET` (`{state, connected, reason, updated_at, request}`) and `POST /sealed`
  (standard base64 of a binary `age` file, at most 64 KiB, only checked as base64; 202; 409 when the request
  is not open, expired or already has a delivery). The state is `waiting_for_receiver` while a delivery
  waits; an uncollected delivery is deleted after 10 minutes (on read and by the sweeper) and the request can
  be used again. `connected` is the keeper's own report and stays true while a new attempt runs or fails.
  One row per account (`account_sign_ins`), removed with the account; the encrypted data is never logged,
  exported, or returned to anyone but the keeper.
- **Curated presets** (`/v1/catalog/presets`) match `(provider, model)` globs (`*` also spans `/`);
  the lowest-priority match applies unless a profile names a preset explicitly. A preset has `hidden`
  (default false, migration 039, `agent:manage` like the rest of a preset): a model is hidden when **any**
  matching preset is hidden, whatever the priorities (the settings still come from the first match). Which
  models are hidden is an admin's choice stored on the instance; no model names live in the code.
- **Discovered models** (`PUT /v1/catalog/accounts/{account}/models`) are additive unless the body
  carries `complete: true` (below), capped at
  200 per request and 1000 per account, and never touch accounts or presets. Besides `display_name` and
  `context_window`, an entry may report `default_settings` (migration 013; the same knobs as any settings
  object, e.g. `max_output_tokens`, `temperature`, `extra_body`) and `features` (up to 32 slugs of at most
  64 characters). `max_output_tokens` exists only inside settings; `context_window` is top-level only and
  refused in `default_settings`. The optional top-level numeric context fields are `context_window`
  (provider default), `max_context_window` (override ceiling, never a fallback default),
  `auto_compact_token_limit` (absolute cap) and `effective_context_window_percent` (usable percentage).
  Resolved profiles carry the original values in `model_context`, separate from the selected
  `settings.context_window`. Null and omitted context fields both mean unknown: a complete report keeps
  each previous value independently, while an additive push clears it. Each additive push replaces all of a model's reported metadata, so omitted
  fields reset and values a provider drops do not linger; with `complete: true` an omitted `display_name`,
  `context_window`, `default_settings` or `features` keeps the stored value (Adjutant's Claude reports carry
  only `id` and `display_name`). One invalid entry rejects the whole request (422).
  **Reporters.** An account has one reporter: an identity with `agent:configure` (cluster) or the account's
  `keeper` (single host; set explicitly, kinds `openai-chatgpt`, `anthropic-api`, `google-api`, `xai-api`, `openai-compatible` and `claude-acp`, `agy-acp`, `github-copilot`, `grok-acp`). The keeper of a program account
  may report and read that account's models; with a keeper those accounts also have the sign-in described above (before
  that, no sign-in route accepted them). The default keeper still applies to `openai-chatgpt`
  alone. Ordinary agents do not report. The keeper (or any reader) may `GET` the models of its own account; the
  response carries the account's `kind`, since a keeper cannot list accounts.
  **Complete reports** (migration 039): `complete: true` says the body is the account's whole current list. In
  the same transaction every other model gets `unavailable_since` (kept, never deleted, so a profile that
  uses it keeps its metadata and running agents are untouched); a model that is reported again, complete or not,
  is available again. An empty complete list is refused (422) so a failed lookup cannot empty an account.
  **No longer offered** means unavailable (`unavailable_since`) or hidden (a hidden preset matches). Such models
  are skipped by `resolve-candidates` (a pinned profile still resolves), cannot be newly selected in an agent
  or team profile (422; saving other fields of a profile that already uses one works and warns), and are never
  offered by the web UI (picker, Add account, Curated, "Used by other agents"); an agent or team that uses one is
  flagged (`model_unavailable`). `GET` always returns them, with `unavailable_since` or `hidden: true`, so a
  reporter can keep reporting them; a live report never brings a hidden model back. The source of the live list
  is the keeper or reporter (Adjutant for `claude-acp`, from ACP `_providers/models`); Hive never calls a provider.
- **Credential inventory** (migration 012, `/v1/catalog/credentials`, `agent:manage` for both reads and
  writes) lists the bare names usable as `credential_ref`, so new keys show up without hardcoding.
  Each entry is `{source, ref, last_seen_at}`; `source` is `secret` (API keys, `/run/secrets/<ref>`) or
  `auth_share` (ACP/OAuth directories, `/run/workfort-auth/<ref>`). `GET` takes an optional `?source=`.
  `PUT {"source", "refs"}` atomically replaces that source only (max 500 refs, deduplicated; `[]` clears
  it). Hive never receives secret values, and errors name a rejected ref by index, not by value.
  Accounts may reference names that are not listed; only a new `openai-chatgpt` credential must not be listed under
  `auth_share` (see above).
- **Profiles**: `/v1/agents/{id}/profile` (the `<project>-dev` agent's profile is the project's default
  worker profile) layered over the optional `/v1/teams/{id}/profile` default. `GET /v1/agent-profiles` (optional
  `?team_id=`) returns the same view for every agent the caller may read in one request. Settings merge
  discovered `default_settings` and `context_window` < preset < team < agent; `extra_body` merges per key
  and may not set `model`, `messages` or `tools`; JSON `null` clears an inherited key, a key inside
  `extra_body`, or the whole `extra_body`. Every layer is validated: `context_window` and
  `max_output_tokens` are positive integers, `compact_threshold` is above 0 and up to 1,
  `reasoning_effort` and `compact_reasoning_effort` are slugs of at most 32 characters (the model decides
  which values it accepts), and `extra_body` is an object.
- **Unsupported settings**: `openai-chatgpt` does not support `temperature`, `top_p`, `max_output_tokens`,
  `echo_reasoning_content` or `extra_body`. Saving a profile whose own settings hold one of them with a
  non-null value is refused (422); inherited values are dropped from the resolved profile.
- **Revisions** (int64, per agent, from 0): every agent-profile save bumps `profile_revision`;
  `apply_immediately` also sets `restart_requested_revision` to it. Any other change of the resolved
  profile (team default, account or preset edits) bumps `profile_revision` (lazily, via a stored hash).
  With Nexus configured, `apply_immediately` also queues a replacement of every affected agent that has a
  `nexus_vm_id`. In local mode Hive instead restarts the agent through Flow before it answers (see
  *Profile changes* in `local-mode.md`).
- **Staged changes** (no `apply_immediately`): running agents re-fetch provisioning at each turn boundary and
  reload compatible same-runtime model, settings and mounted-credential changes in place. An agent without a
  `nexus_vm_id` whose image serves `adjutant-acp` also switches ACP harnesses in place. Otherwise a runtime change, a
  different ACP harness or a `credential_ref` the running VM does not mount needs `apply_immediately` or a
  replacement (which can [attach the login folder](#attaching-an-accounts-login-folder-migration-037)); `PUT`/`DELETE /v1/agents/{id}/profile` still save such a change but return advisory `warnings`.
- **Applied revision** (migration 029): Adjutant reports what it runs with
  `PUT /v1/agents/me/applied-profile` (`applied_profile_revision`, optional `runtime`, `harness`, `model`) on a ready
  boot and after a turn-boundary reload; the answer carries `profile_revision` and `in_sync`. For older Adjutant
  releases Hive records it after a verified replacement or switch-on, and `GET /v1/agents/{id}/profile` asks the
  running VM's drain status once when the stored value is missing or stale (never the fleet list). Profile views show
  `applied_profile_revision`, `applied_runtime`, `applied_harness`, `applied_model` and `applied_at` in `effective`;
  the UI flags agents whose applied revision is below `profile_revision` (*Pending rev N*, or *Replace needed* when
  the runtime or ACP harness differs).
- **Multi-account routing** (migration 026). Hive stays quota-blind: it filters and orders candidates by
  policy, and Allot picks among them.
  - Accounts carry `tier` (`subscription`, the default, or `overflow`; input `api` is an alias of `overflow`),
    `routable` (default `true`; `false` excludes the account from dynamic routing, while profiles that pin it
    still work), `allot_provider` (default derived from the kind: `claude-acp` → `claude`, `agy-acp` → `agy`,
    `grok-acp` → `grok`, otherwise the kind without a trailing `-acp`) and `allot_account` (default: the account name). Responses
    show the effective values.
  - Discovered models carry `canonical_model` (the logical model a native ID serves; empty means the native ID
    is canonical, and responses show the effective value) and `allot_group` (Allot quota group, e.g. `3p`,
    `gemini`). Unlike the other metadata, both are kept when a refresh omits them.
  - Profiles (agent over team, unset fields inherit) take an optional routing policy: `canonical_model`,
    `strategy` (`drain_soonest_reset` default, `sequential`, `balance`), `avoid_cold_start` (passed to Allot
    verbatim; omitted when unset so Allot applies its default), `allowed_accounts` (ordered allowlist, also the
    preference order), `denied_accounts` and `allow_overflow` (default `false`). The policy does not change the
    resolved (pinned) profile, its revisions or provisioning.
  - **Auto switch** (agent profile only; a team default with it is refused with 422): `auto_switch: {enabled, accounts:
    [{account, model?}]}`, best first (at most 16, no duplicate account, every account exists and offers the model
    when one is given). Default off; with it off nothing changes anywhere. It is stored in the `routing` JSON column
    (no migration) but is **not** part of the merged policy, the resolved profile or `OwnProfileHash`: a `PUT` that
    only changes it (`apply_immediately` not set) stores it without bumping `profile_revision` or
    `restart_requested_revision` and without queuing a replacement, also for an agent that had no profile of its own
    (it keeps following the team default). Omitted on a `PUT`: the current setting stays; send
    `enabled: false` to turn it off. Restoring an earlier own profile (automatic recovery, a rolled back
    replacement or account rollout) also keeps the current setting, and recovery does not count a change of only
    this setting as a profile change. `hive profile set <agent> --auto-switch-account claude-work[:model] ...
    [--auto-switch on|off]` sets it, keeping the rest of the profile when no other profile flag is given.
  - `POST /v1/profiles/resolve-candidates {"agent": "<id or name>", "model": "<canonical override>"}`
    (`profile:resolve` or `agent:manage` on the agent's team) returns `agent_id`, `canonical_model`, `strategy`,
    `avoid_cold_start` and `candidates[]`: every discovered model whose effective canonical model matches, on
    accounts that are routable, not denied, allowed (when an allowlist is set) and not overflow unless
    `allow_overflow`. Order: subscription before overflow, then `allowed_accounts` order, then account name.
    Each candidate has `id` (`<account>:<native model id>`), `tier`, `credential_source` (`auth_share`,
    `secret` or empty), `credential_share` (the Nexus share the runtime mounts for the account's credential, so
    dispatchers never derive it from names: for an `auth_share` account `<nexus-auth-share>/<credential_ref>`, for
    example `workfort-auth/claude-work`, or the share named `credential_ref` itself, for example `claude-work`, when
    Hive has no `--nexus-auth-share`; empty for `secret`, unknown sources and accounts without a `credential_ref`;
    always present), `allot` (`provider`, `account`, `group`) and `profile` (the provisioning profile shape
    without revisions, settings merged as for the pinned profile; an explicit preset applies only to the
    pinned account and model). Without a canonical model the pinned profile is the only candidate (none
    when no profile resolves), also when its account is not routable.
- Provisioning carries the resolved `profile` block (absent when none resolves).
  `GET /v1/agents/me/provisioning?project=<p>&work_item=<wi>`: `project` must match the caller's lead
  (`<p>-lead`), else 403; `work_item` is logged only.
- **Web UI** (`web/src`, on Voidable 0.82): a left sidebar with six domains and no top bar of its own (Scope owns it).
  *Fleet*: **Agents** (the default), **Teams** (team default profiles and projects), **Roles & Prompts** (role
  documents along each inheritance chain, and base prompts), **Memory** (org, team, project and agent) and
  **My devices** (`/devices`: the caller's saved device grants, for OIDC users);
  *Providers*: **Accounts & Models** (accounts and presets), shown to `agent:manage` holders only. Every earlier
  route still lands in its domain: `/agents`, `/pool`, `/profiles` and `/tasks` (retired) show the agents;
  `/teams` and `/team-defaults` the teams; `/roles`, `/docs`, `/base-prompts` and `/prompts` roles and prompts;
  `/accounts` and `/presets` the providers; `/documents/<id>` and `/memory/<id>` open that document in its domain.
  The agent list reads every profile with one `GET /v1/agent-profiles` (agents it leaves out, or a server without it,
  are read one by one), reads replacement status only for persistent agents in view, and pages in the browser
  (25, 50 or 100 rows) with search, team, account and lifecycle filters (All, Active, Leads, Project defaults,
  On-demand) and a Filters popover (provider, credential, switch state, profile source, persistence). A row opens a
  wide inspector with the effective model, prompt layers and hydrated memory from `GET /v1/agents/{id}/provisioning`,
  and edits the profile, project, override, switch and replacement there. Markdown is rendered escaped first, so no
  HTML from a document reaches the page.
  It finds out what the caller may edit by probing reads guarded by `agent:manage` and by comparing `lead_id` with
  `/v1/agents/me`; the server authorizes every write. The credential filter is left out when the server redacts
  every `credential_ref`.
  The account form offers names from `GET /v1/catalog/credentials` (shared logins first for ACP kinds and
  `openai-chatgpt`, secrets first for API kinds) and takes any other name as free text, which is all it shows when that list is empty or 404.
  Adding an `openai-chatgpt` account starts with the sign-in: the form suggests a free name, shows a taken one on the Name field, keeps Credential and Keeper
  under Advanced, and "Continue with ChatGPT" creates the account and opens its "Sign in" drawer. Before anything is
  created, the form says when the installation has no default keeper (`GET /v1/catalog/sign-in-settings`) or when the
  page is open outside the desktop app; then only an account with an explicit credential or keeper can be saved.
  The drawer shows the state and reason, reads the state every 3 seconds, and calls
  `window.__WORKFORT_PROVIDER_SIGNIN__.start({provider: "openai-chatgpt", account})` when the desktop app's bridge lists
  `openai-chatgpt`. For a new account it does so by itself once the keeper opens the request, for up to a minute;
  otherwise its "Continue with ChatGPT" button does. The button is disabled while no request is open and while a
  delivery waits: `delivered` is not `connected`, so the drawer keeps reading until the keeper reports. `cancelled` and
  `failed` allow another try, closing the drawer calls the bridge's `cancel()`, and `connected` leads on to the
  model and teams. When the keeper reports `failed` with a reason and no request, only the reason is shown and nothing
  starts by itself.
  **Claude, Antigravity and Grok** (`claude-acp`, `agy-acp`, `grok-acp`; one constant, `SIGN_IN_PROGRAMS` in `web/src/profiles/model.ts`, lists
  the offered kinds, so Copilot is added with one line once the keeper supports it) sign in from the account page with
  their provider's own program, run by the keeper. Adding one: when `GET /v1/catalog/sign-in-settings` returns a
  `default_login_keeper`, the form offers "Sign in here" (creates the account with `keeper: <default_login_keeper>` and no
  `credential_ref`, then opens the drawer and starts) and "Use an existing sign-in" (today's form, no keeper). Without one,
  or on a server that does not send it, the form is today's form with a short hint; Hive never fills this keeper in, so the
  page sends it. An existing account shows "Sign in" / "Sign in again" only when it has a `keeper` (a connected one only in its menu); the page never sets
  or changes the keeper of an existing account, and saving another field omits it. The drawer's button calls
  `POST .../sign-in/start` (nothing starts by itself except right after "Sign in here"), polls `GET .../sign-in` every
  3 seconds and shows "Preparing the sign-in" until `request.url` arrives. The link is shown only when it is `https:`
  (checked in the page), as a normal link (`target="_blank"`, `rel="noopener noreferrer"`) plus "Copy link", and is never
  opened automatically or logged; `user_code` is shown with "Copy code". With `needs_input`, one field takes the code (or,
  for Antigravity, the whole address of the page the user ends on); "Send" trims it, encrypts
  `{"version":1,"kind":"login-answer","request_id","account_id","host_id","answer"}` with
  `window.__WORKFORT_SEAL__.seal({publicKey, content})` (WorkFort app v0.63.0) and posts `{request_id, sealed}` to
  `POST .../sign-in/sealed`. Without that helper there is no field, nothing is sent unencrypted, and a start is refused
  before it begins so nobody signs in at the provider for nothing. The answer is cleared after sending, on a new request and
  on closing. Waiting: after 1 minute without a link or report the drawer says the service is not answering and offers
  "Try again" while it keeps polling (a late link is shown); a start stops being waited for after 5 minutes; a request
  past `expires_at` hides the link and the field; Hive then leaves the start or request out of its answer, so the drawer
  remembers what ran out and says so until a new start or report; a different request while typing drops the old link and the answer.
  409 on start or sealed reads the state again and explains; 403 names the missing permission. After `failed` the reason
  is shown, with "Your current sign-in still works." when `connected` is true, and "Try again" starts anew. After
  `connected` the drawer offers "Choose a model".
  After the code is sent the drawer says "Checking the code. This can take up to 2 minutes." (a wrong code can take that
  long), hides the link and offers no second answer; after 3 minutes without a report it offers "Try again"; the 1 minute limit is only for waiting for the link, and a link stays open until
  `expires_at` (up to 15 minutes). The answer must be one line: line breaks are refused before sealing. The keeper's
  `reason` is shown as sent with a capital first letter, never compared, mapped or used to decide anything (an empty one
  gets the page's own text); only `state`, `connected` and `request` decide. A failure without a start by the user (a
  renewal) shows in the list and the drawer with "Sign in again".
  Adding any account ends with "Choose a model" and "Use it for": a drawer that looks for the account's models for up to a
  minute, preselects one, and saves it as the default profile of the chosen teams (`PUT /v1/teams/{id}/profile`, one
  request per team; only those that failed stay selected for another try). Only the local workers' team is preselected, and
  only while it has no default. A replaced default keeps the settings that the account supports, except the old model's `context_window` and
  `max_output_tokens`, and loses its routing rules. The keeper reports no models for Antigravity accounts, so while such an
  account's list is empty the drawer suggests the `fallbackModel` from `SIGN_IN_PROGRAMS` and says so; a list that
  arrives replaces the suggestion. Hive cannot check whether the account may use that model.
  "Finish later" leaves a "Choose a model" button on the account's row until a team or agent uses the account. The accounts list shows each sign-in state, with a "Sign in" button unless it is connected or
  waiting for confirmation.
  `settings.compact_threshold` (above 0, up to 1; API accounts only) is left out when blank, so the runtime's
  `ADJUTANT_COMPACT_THRESHOLD` (normally 0.75) applies.
- `GET /v1/agents/by-identity/{handle}/card` (`agent:read`) returns the public card with the resolved
  profile, never the account name, `base_url`, `credential_ref` or `extra_body`.

### Restart Handoff (migration 014)

Lets a runtime restart an agent (a rolling update, for example) without losing its active task:

1. Before the restart, the runtime gives the agent `shutdown_handoff_prompt` from its provisioning.
2. The agent saves its task, decisions and next steps with `hive handoff set --content-file -`.
   Each save replaces the previous handoff.
3. After the restart, provisioning carries `handoff: {agent_id, content, updated_at, note_version}`, separate from `memory`.
4. The runtime clears the handoff by its `note_version` once the agent's first turn after the restart succeeds. Hive never
   clears it on read, so a failed start can try again.

Both provisioning fields are optional. `handoff` is absent when there is none. `shutdown_handoff_prompt` is
the content of the `bp_shutdown_handoff` base prompt, absent when that row is missing or disabled. Edit it live
with `PATCH /v1/base-prompts/bp_shutdown_handoff`; its patterns and priority have no effect, and it never
appears in `base_prompts`.

### Handoffs and lost access (migration 066)

A handoff written with access that the agent has since lost must not reach a later session, on any host.
The contract is in Proto (`workfort.hive.v1` `agent_api.proto`, "Handoff notes").

**Generation.** `agent_authz.authz_generation` counts the changes that take something away from an agent. It only
goes up, and it outlives the notes, so granting the access again never makes an old proof valid. Database triggers
advance it in the transaction of the change, whichever code path makes it, and the same step deletes the agent's
notes and proofs. These changes count:

- for the agent: disabling or renaming it, moving it to another team or project, the end of its pool assignment, and losing a
  role, a team membership, a project lead, a legacy permission or its own memory document; also revoking or deleting an API key of the agent, or changing its scopes;
- for the agents of the team or project: disabling its memory, taking organization memory from the team (`org_memory: none`), and renaming or deleting the project;
- for every agent, because it isn't certain whom it affects: changing or deleting policy rules, bundles or
  assignments, removing group members, renaming or deleting a team, moving a project to another team, renaming a role or changing its parent,
  changing organization memory, and deleting or moving any shared document.

Edits of a `--policy-file` (deprecated) are not in the database, so they don't advance the generation. Handoffs written
before such an edit stay until something else invalidates them. The database policy has no such gap.

**Writer proof.** Each `GET /v1/agents/me/provisioning` returns a new `handoff_context_ref`, bound to the agent and its
generation before anything else is read. It is a secret: Hive stores only its SHA-256 hash, `get-provisioning`
doesn't print it, and nobody else's provisioning has it. The runtime keeps the one from boot and gives it to
`hive handoff set` in `HIVE_HANDOFF_CONTEXT_REF`. Proofs expire after 90 days.

**Writes.** Hive checks the caller's permissions, the proof and the version in the transaction of the write. A stale
proof gets 409. Without a proof, a handoff never replaces a verified one (412); otherwise it is kept in
`agent_handoffs_unverified`, which nothing returns. Each write gets a new `note_version`, and `DELETE` needs it in
`If-Match`.

**Rollout.** Notes from before the migration move to `agent_handoffs_unverified` and are never marked as verified. An
older Hive on the same database can't write to `agent_handoffs` or serve anything withheld. Until its runtime sends
the proof, an agent therefore starts without its last handoff. Once all runtimes send it,
`PUT /v1/settings/handoff-proof-required` refuses every handoff without one.

### Agent Replacement (migration 017)

Hive can restart an agent with its current profile, and with another image when its runtime changes, without
cutting off a turn. It updates the agent's existing Nexus VM in place. The feature is off unless `--nexus-url`
is set; `apply_immediately` then only sets `restart_requested_revision`.

A replacement starts from a profile change with `apply_immediately` (`source: profile`), from
`POST /v1/agents/:id/replace` (`source: manual`) or from a new image of the agent's
[tool set](#tool-sets-migration-021) (`source: tool_set`). `internal/replace` works off one replacement at a time across
all agents, which a unique index enforces, and stores every step in `agent_replacements`:

| State | What Hive does |
|---|---|
| `pending` | Waits for its turn and the agent's lock. Then checks, while the agent still works: the VM exists, its saved `ADJUTANT_AGENT_NAME` is the agent's ID, it runs, reports its profile, and its node has the target image |
| `draining` | `adjutant drain`, then reads the status once a minute. After 35 minutes it cancels the drain and fails |
| `stopping` | Checks again that the agent is drained (it resumes by itself after 15 minutes), then stops the VM with 10 s grace and waits until it is `stopped` |
| `updating` | `PATCH /shares` (only to attach an account's login folder), `PUT /image` and `PATCH /env`, only for what differs. Checks right before that the node still has the image, because Nexus deletes the old container first; if not, it rolls back. Then resizes the VM to the agent's wake spec (see [Resizing to the wake spec](#resizing-to-the-wake-spec)); a refused resize never fails the replacement |
| `starting` | Starts the VM |
| `verifying` | Waits up to 10 minutes for `ready == true` and `profile_revision >= target_revision` |
| `rolling_back` | Drains the agent first if it may be in a turn. Restores the previous own profile (see below), login folder, image and environment, starts the VM, and keeps trying while Nexus is unreachable |
| `applied`, `failed` | Final. `error` says why it failed |

Hive saves each step before it acts and every step can be repeated, so a restarted Hive continues where it
stopped. A failure before the stop leaves the agent running as it was.

- **Guardrails**: the Nexus client (`internal/infra/nexus`) can run only `adjutant drain`,
  `adjutant drain --status --json` and `adjutant drain --cancel`, and checks their `exit_code`. It has no calls for
  drives or for creating and deleting VMs. Hive targets only the registered `nexus_vm_id` and never searches for
  a VM: an unknown ID fails until an operator corrects the mapping. Changing the mapping needs `agent:manage`
  across all teams.
- **VM identity**: the VM's saved environment variable `ADJUTANT_AGENT_NAME` must equal the agent's Hive ID
  exactly; the VM's name does not matter. Another value means that the VM belongs to another agent. A missing or
  empty one is refused as "missing or not readable", because Nexus (from `v0.36.0`) omits `env` unless Hive has
  `vm:launch` or `vm:exec` on the VM. Hive checks this before the drain and before it compares any other variable.
- **Flow hold target**: every VM Hive starts for a persistent agent also gets `FLOW_HOLD_TARGET=agent:<Hive agent ID>`,
  so the Adjutant runner can send `hold_target` on Flow hold cards. The agent's ID wins over a value in the wake spec's
  `env` or in the runtime environment. Hive keeps it like the runtime's variables: a wake, a switch-on or a replacement sets it
  when it is missing or wrong, a rollback restores the previous value (or removes it), and running VMs are not patched
  outside these.
- **Stops are async**: Hive sends `{"async": true, "grace_sec": 10}`, gets a 202 and reads the VM until it is no longer
  `draining` but `stopped`; only then it changes or starts it. Nexus kills the VM after the grace period. A VM stopped
  this way stays stopped until it is started explicitly, whatever its restart policy. After a plain stop, a VM with
  restart policy `always` starts again when Nexus or its host restarts, which could be in the middle of a
  replacement. A VM that exited or crashed by itself gets the same stop, so that Nexus does not restart it meanwhile.
- **Profile rollback** (migration 025): a change of the agent's own profile with `apply_immediately` (save or delete,
  and an account rollout's switch) records the own profile from before it in `prev_profile` (keyless JSON, `NULL` when
  the agent had none) with `prev_profile_saved`. A pending replacement that a later change reuses keeps the profile it
  recorded first. A rollback puts that profile back (`ProfileService.RestoreAgentProfile`) before the VM starts again,
  also when the VM already runs its previous image and environment. It does so only while the agent's profile revision
  is still `target_revision`: a higher one means that it was restored already (a resumed rollback, or an account
  rollout's hook) or that someone saved a newer profile, which is not undone. So the revision moves once. An agent
  that stays at work on the new image keeps the new profile too. If restoring fails three times, the VM is still
  started and `error` asks an operator to fix the profile.
- **Secrets**: `prev_env` holds the previous values of the changed keys only. It never appears in logs, responses or
  `error`, and a CHECK constraint keeps it out of finished rows.
- **Images**: one runtime runs on several images with different tools, so the runtime images (stored in the
  database, see [Runtime images](#runtime-images-migration-052); formerly `--runtime-images`) map a runtime to
  variants (tool sets) and each variant to its image. It must list every image that agents run on, except those of tool sets.
  Hive decides before the drain:

  | The agent's current image is | Hive |
  |---|---|
  | a variant of the wanted runtime | keeps it |
  | a variant of another runtime | changes to the same variant of the wanted runtime, or fails if that is not listed |
  | not listed | fails, because it cannot tell which runtime the image is for |

  An exact match counts first, then the repository alone, so Hive keeps a newer tag that a rollout installed.
  Without runtime images, or when neither the profile nor the agent names a runtime, Hive never changes the
  image. An image may be listed only once. Runtime and variant names are case-insensitive.
- **Runtime names**: a profile's runtime is used as it is. Without a profile Hive uses the agent record's `Runtime`,
  which has Adjutant's own names, and looks up images and environment under `adjutant-acp` for `acp`, `claude`,
  `claude-agent-acp`, `agy` and `antigravity`, under `adjutant-openai` for `openai`, and under `adjutant-native` for
  `native` (the two are aliases both ways). If the runtime images or the runtime environment list the record's own name,
  that one is used for both. Any other name is used as it is. The record never changes, because Adjutant refuses to start on a name it does not know.
- **Lock**: whoever drains, stops or updates an agent's VM, Hive or a rollout tool, holds its expiring lock in
  `agent_replacement_locks`. Hive waits while someone else holds it.
- **Audit**: requests, final outcomes, lock changes and mapping changes are written to the log as `audit` entries.
- **Requirements**: the agent's Adjutant must report `state`, `ready` and `profile_revision` in its drain status.
  Hive refuses to replace an agent whose Adjutant cannot. Async stops need Nexus `v0.34.0` or later.
- **Web UI**: the agent list shows the latest replacement with its failure reason, refreshes it while it runs,
  and offers Replace.

| Flag (`HIVE_*` env or config file) | Purpose |
|---|---|
| `--nexus-url` | Nexus base URL; enables the feature |
| `--nexus-client-cert`, `--nexus-client-key`, `--nexus-ca-cert` | mTLS identity (`service-hive`) and CA |
| `--nexus-token-file` | Bearer token file, as an alternative to mTLS |
| `--nexus-auth-share` | Nexus share whose folders are the accounts' logins, for example `workfort-auth` (see below). Empty, the default: Hive never changes a VM's shares |
| `--provisioning-nodes` | Nexus nodes that provisioned agents may use, `<url>` or `<url>=<node id>`, comma-separated; the first is the default. Empty: only `--nexus-url` |
| `--provisioning-shares`, `--provisioning-runs-as` | Shares and `runs_as` values that a provisioned agent may ask for, comma-separated. Empty: none, besides the login of the team's default account |
| `--provisioning-max-cores`, `--provisioning-max-memory-gib`, `--provisioning-max-drive-gib` | Largest VM and drive of a provisioned agent (8, 32, 200) |
| `--node-enrollment-ca`, `--node-enrollment-namespace`, `--node-enrollment-nodes` | Which nodes may enroll agents (see [Agent enrollment](#agent-enrollment-migration-063)): the CA of their enrollment certificates, the DNS name that is reserved for them, and `<node id>=<client DNS name>/<server DNS name>`, comma-separated |
| `--node-enrollment-spki-pins` | The keys of those nodes' enrollment certificates, `<node id>=<sha256>` or `<node id>=<sha256>+<sha256>`, comma-separated: exactly one entry for each node, with one pin, or two while a key is replaced. A pin is the SHA-256 of the DER SubjectPublicKeyInfo, as 64 lowercase hex characters |
| `--agent-ca-url`, `--agent-ca-root`, `--agent-ca-provisioner`, `--agent-ca-cert`, `--agent-ca-key` | The step-ca that issues agents' certificates, its X5C provisioner, and Hive's credential for it. All of these and the four `--node-enrollment` flags above, or none: Hive does not start with only some of the nine |
| `--agent-cert-lifetime` | Lifetime of agents' certificates (24h) |
| `--agent-session-grace` | How long after a certificate's expiry every service has closed the sessions it opened. 0, the default: an operator confirms it |
| `--worker-ca-max-cert-ttl` | Longest lifetime of a worker attempt's certificate (4h, at most 24h). It ends with the attempt's lease if that is earlier |
| `--worker-ca-min-cert-ttl` | Shortest lifetime that the CA issues (5m). An attempt whose lease ends sooner gets no certificate |
| `--runtime-images` | **Deprecated.** Runtime to variant to image, as a JSON object or a map in the config file. Imported into the database once (see below), then ignored with a warning; remove it after that start |
| `--runtime-env` | **Deprecated.** JSON object of runtime to the VM environment variables it needs. Imported into the database once (see [Runtime environment](#runtime-environment-migration-068)), then ignored with a warning; remove it after that start |
| `--default-keeper`, `--default-login-keeper` | **Deprecated.** Imported into the database once, together (see [Default keepers](#default-keepers-migration-068)), then ignored with a warning; remove them after that start |

#### Runtime images (migration 052)

The runtime → tool set (variant) → image map lives in the `runtime_images` table (SQLite and PostgreSQL), one row per
runtime and tool set. The rules of the old flag stay: names are case-insensitive and stored in lower case, neither
may be empty or contain `/`, an image has no whitespace, and an image belongs to one runtime and tool set only (a
UNIQUE index; a second entry with it is refused with 409).

- **Import**: on start, while the table is empty and `--runtime-images` is set, Hive imports the flag in one
  transaction and logs that the flag is now ignored and can be removed. Once the table has rows, the flag is ignored
  with a warning on every start. An invalid flag still stops the start.
- **Live**: every lookup (replacements, switches, wakes, tool set images, the rollout preview and the API) reads the
  table through a cache of 10 seconds. Changes through this Hive invalidate it at once, so they take effect without a
  restart; changes made through another Hive instance show within the cache time. When the table cannot be read, the
  last map read is used.
- **Audit**: each change is logged as an `audit` entry, `runtime_image.put` or `runtime_image.delete`, with the
  runtime, tool set and image.
- **Permissions**: reading needs `profile:resolve`, `agent:read` or `agent:manage`, each on every team; changes need
  `agent:manage` on every team, as for tool sets.

| Endpoint | |
|---|---|
| `GET /v1/runtime-images` | `workfort.hive.v1.ListRuntimeImagesResponse`, ordered by runtime and tool set |
| `GET /v1/runtime-images/resolve?runtime=&tool_set=` or `&current_image=` | one `workfort.hive.v1.RuntimeImage`; 404 `RuntimeImageNotFound` |
| `PUT /v1/runtime-images/{runtime}/{tool_set}` | body `workfort.hive.v1.RuntimeImage` (only `image` is needed; `runtime` and `tool_set`, when set, must match the path); returns the stored entry. 409 when another entry has the image, 422 for empty names or a bad image |
| `DELETE /v1/runtime-images/{runtime}/{tool_set}` | 204; 404 without the entry |

CLI: `hive runtime-images` (list or resolve), `hive runtime-images set <runtime> <tool-set> <image>`,
`hive runtime-images delete <runtime> <tool-set>`. MCP: `list_runtime_images`, `set_runtime_image`,
`delete_runtime_image` (agents with `agent:manage` on every team). Web: **Accounts & Models → Runtime images**, a table
to add, edit and remove entries, for `agent:manage` holders.

#### Runtime environment (migration 068)

The environment variables that the VMs of each runtime get live in `runtime_env` and `runtime_env_vars` (SQLite and
PostgreSQL). They are settings, never secrets. Hive reads them each time it wakes, switches on or replaces an agent, so
a change needs no restart of Hive; it reaches a VM at its next wake, switch-on or replacement. Hive sets variables on
an existing VM but doesn't take any away: a removed one is gone once the VM is created again. A change made through
another Hive on the same database counts within 10 seconds.

- **Names**: runtimes are stored trimmed and in lower case. Every route works on the exact name. Only the lookup for a
  VM uses the entry of the alias (`adjutant-openai` and `adjutant-native`, `openai` and `native`), and only when the
  runtime itself has no entry. The two are never merged, and an entry without variables stops the alias.
- **Refused variables** (422, and the import stops the start): names that don't match `[A-Za-z_][A-Za-z0-9_]{0,127}`,
  `ADJUTANT_AGENT_NAME` in any case, and secret-like names: with `SECRET`, `PASSWORD`, `PASSWD`, `PASSPHRASE`,
  `CREDENTIAL`, `APIKEY`, `ACCESSKEY` or `PRIVATEKEY` in them once the `_` are gone, with a word that is `PAT`
  or ends with `TOKEN`, or with `KEY` as the last of several words. The rules are those of Proto's
  `runtime_env.proto`. `AUTH` alone is allowed, as in `ADJUTANT_AUTH_SHARE_DIR`.
- **Values** never appear in errors, logs or audit events (`runtime_env.put`, `runtime_env.delete`), which have the
  runtime and the variable names.
- **Import**: the first start with `--runtime-env` imports it in one transaction, unless the runtime environment was
  changed before. The import, or the first change, is recorded in `setting_imports`; from then on the flag is ignored
  with a warning, also when every entry is deleted. A bad flag stops that first start and stores nothing.

| Route (`agent:manage` on every team) | |
|---|---|
| `GET /v1/runtime-env` | `workfort.hive.v1.ListRuntimeEnvResponse`, ordered by runtime |
| `PUT /v1/runtime-env/{runtime}` | body `PutRuntimeEnvRequest`: replaces all variables; an empty `env` keeps an entry without any. Returns the `RuntimeEnv`. 422 for a refused variable or an unknown field |
| `DELETE /v1/runtime-env/{runtime}` | 204; 404 without the entry |

`profile:resolve`, `agent:read` and `policy:admin` alone are not enough. CLI: `hive runtime-env list`,
`hive runtime-env set <runtime> KEY=VALUE...` (replaces all; `--empty` for none), `hive runtime-env delete <runtime>`.
MCP: `list_runtime_env`, `set_runtime_env`, `delete_runtime_env` (`agent:manage` on every team). Web: **Accounts &
Models → Runtime environment**.

#### Default keepers (migration 068)

`keeper_settings` holds `default_keeper`, the keeper of new `openai-chatgpt` accounts that name none, and
`default_login_keeper`, which apps suggest for `claude-acp`, `agy-acp`, `github-copilot` and `grok-acp` accounts and Hive never
fills in. Accounts and the sign-in settings read them each time, so a change needs no restart. Accounts that have a
keeper keep it.

`GET /v1/settings/keepers` returns a `workfort.hive.v1.KeeperSettings`. `PUT` takes a `PutKeeperSettingsRequest`: a
field that is left out stays and an empty one is cleared; when one is not a principal name (1 to 256 printable
characters without spaces) nothing changes (422). Both need `policy:manage`. The first start with `--default-keeper` or
`--default-login-keeper` imports both, unless they were changed before; from then on the flags are ignored, so a
cleared keeper never comes back. CLI: `hive settings keepers get` and
`hive settings keepers set [--default-keeper <name>] [--default-login-keeper <name>]`. MCP: `get_keeper_settings`,
`set_keeper_settings`. Web: **Accounts & Models → Default keepers**.

#### Attaching an account's login folder (migration 037)

An account whose `credential_ref` is a shared login (`auth_share`) needs the folder `/run/workfort-auth/<credential_ref>`
in the agent's VM. With `--nexus-auth-share <parent>` set, every replacement of a running or sleeping agent, also one of
an account rollout or a recovery, makes the VM's login shares (`<parent>` and `<parent>/<folder>`) exactly what the
resolved profile needs: `<parent>/<credential_ref>` for an `auth_share` account, and none for an API key, a local model
or no `credential_ref`:

- **Preflight**: when the running Adjutant reports that the folder is not mounted, Hive checks that Nexus can change
  shares and lets Hive do it: it asks to detach that folder, which changes nothing. If so, the change is accepted. Otherwise it is
  refused before anything is saved or drained: an older Nexus (404 or 405) with a message that names the release needed,
  a missing permission with Nexus's answer. Secrets, and refs whose source is unknown, are refused as before. A change
  saved without a restart touches no shares; its warning says that applying it restarts the agent.
- **Unknown is not empty**: the replacement ends before the drain, with nothing changed, when the profile does not
  resolve, when it is unknown whether its `credential_ref` is a login folder or a secret (neither the account kind, the
  credential inventory nor the running agent tells), or when the VM has an ambiguous share under `<parent>`, such as
  `<parent>/a/b`, `<parent>/` or one with `..`.
- **Change**: in `updating`, before the image, one `PATCH` adds the wanted folder if it is missing and removes all other
  login shares, also when the target stays the same. Every other share stays, including older fixed shares per account.
  When the running agent has the folder from such a fixed share, Hive does not attach it a second time, which Nexus would
  refuse, and only removes the other login shares. Nexus answers 409 while the VM is not stopped; Hive tries three times
  and then rolls back.
- **Readback**: Hive reads the VM again after the `PATCH` and right before it starts the VM (or ends the switch of a
  sleeping one). With any other login shares than the wanted ones it does not start the VM and rolls back.
- **Rollback**: `target_share` and `prev_shares` are stored with the replacement (an empty target with `prev_shares` set
  means none), so a restarted Hive continues with the same ones. A rollback does not restore `prev_shares` as such:
  after the previous profile, if one was saved, it makes the folder of the agent's current profile the only login share,
  as in **Change**. The bare `<parent>` and folders of other accounts never come back. It does not attach a folder that
  neither the VM had before nor the replacement wanted, because an older fixed share may mount that account. If the
  login shares cannot be set, read back or determined, the image and environment are still restored, but the VM stays
  stopped, and `error` names the previous folders. A VM that something else started meanwhile with other login shares is
  stopped again.
- **Recovery**: sets the folders of the verified profile it restores. If it cannot, the VM stays stopped.
- **Tool sets**: a `tool_set` replacement that also changed the folders does not mark its image as failed, because the
  folder may be the cause.
- **Wake spec**: once the agent is verified, or was switched while asleep, its wake spec gets the same login shares. Wake specs accept
  `<share>/<folder>` with one extra segment (the characters of a `credential_ref`, without `..`).
- **Never the parent**: the bare `<parent>` holds every account's login. Hive never attaches it, refuses it in a wake spec
  (422) and does not recreate a VM from an older spec that has it (`not_wakeable`).
- **Not covered**: switching an agent on and waking its stopped VM do not change shares. An agent whose account changed
  while it was off fails to start with "not mounted"; Replace then attaches the folder.
- **Requirements**: Nexus `v0.57.0` or later, with `PATCH /v1/vms/{id}/shares` and folders of a share allowed
  on the parent (`allow_subpaths`, best with `subpaths_only`), and `vm:launch` on the agents' VMs for Hive's identity.

### Agent Switch (migration 019)

Takes an agent offline for a while and brings it back, for example to move agents off an account or to retire a
duplicate. Switching off stops the VM and deletes nothing. It needs `--nexus-url` and a registered `nexus_vm_id`.

`agents.enabled` is the wanted state and `switch_step` how far Hive is with it. Every agent response carries both as
`Switch`: `{enabled, step, now?, error?, changed_by?, changed_at?}`. **Tools that act on agents must leave an agent
alone while `enabled` is false**; Hive does not hold its lock once it is off, and any start call in Nexus turns it
back on.

| Step | What Hive does |
|---|---|
| `on` | Final. With `error`: why it could not be switched off |
| `queued` | Waits for the agent's lock, then checks the VM and that the image for the next start can be determined |
| `draining` | `adjutant drain`, then reads the status once a minute, without a time limit. Drains again when the drain ends by itself. Skipped with `now` |
| `stopping` | Checks again that the agent is idle, then sends an async stop with 10 s grace (1 s with `now`) and waits for `stopped`. Sends it also to a VM that is down already, so that Nexus does not restart it |
| `off` | Final |
| `resuming` | Switched on before it was off: cancels the drain, or waits for a stop that was sent already and then starts the VM |
| `updating`, `starting`, `verifying` | Apply the current profile's image and environment, start the VM and wait up to 10 minutes for it, as in a replacement |
| `failed` | Final. Wanted on, but not ready; `error` says why. Hive does not switch it off again. Switching it on again retries |

- **Beside replacements**: each agent has its own worker, so a long wait delays nobody else. The worker holds and
  renews the agent's lock as `hive:switch`. A replacement that is still draining is cancelled, a later step is
  finished first, and a queued one ends as `failed`. `apply_immediately` queues nothing for an agent that is off, and
  Replace answers 409: the change is applied when it is switched on.
- **Refusals**: besides the VM identity check, Hive refuses to stop a VM that Nexus would delete afterwards
  (`stopped_ttl_sec` above 0 without the tag `do-not-reap`), and an agent whose image for the next start cannot be
  determined: its profile does not resolve, or `--runtime-images` lacks the runtime, the variant or the current image.
  The agent then stays on.
- **Restarts and outages**: each step is saved before it acts, can be repeated and starts from the real VM state.
  While Nexus cannot be reached, Hive waits.
- **Pool**: `POST /v1/agents/claim` only returns agents in step `on`.
- **Deletion**: an agent can be deleted while it is off, but not while it is being switched. Its `nexus_vm_id` cannot
  be changed then either (409).
- **Audit**: every request and step is an `audit` log entry (`agent.switch.*`).

### Agent Access (migration 067)

Quarantines an agent. `agents.access_state` is `active` (the default) or `disabled`; `access_reason`,
`access_changed_by` and `access_changed_at` tell why, who and when.

- **Independent of the switch**, the lease and the scheduling. Switching an agent off leaves its access `active`, so it
  can still authenticate. Switching it on never ends a quarantine, and neither does an update of the agent.
- **Enforced in authentication**: a caller that isn't a person and whose subject or username is the ID of a disabled agent
  gets 403, by client certificate, API key and OIDC agent token, on REST and MCP. So does an API key whose principal is
  the agent's name. If Hive can't read the state it answers 503. People and services aren't affected. `POST /v1/authz/check` answers `missing_capability` for a
  disabled agent, and it gets no worker certificates.
- **Handoffs**: disabling advances the agent's authorization generation in the same transaction, which removes its note
  and writer proofs (see [Handoffs and lost access](#handoffs-and-lost-access-migration-066)). Enabling restores nothing.
- **Changing it**: `PUT /v1/agents/{id}/access` with `{"access_state": "AGENT_ACCESS_STATE_DISABLED", "reason": "..."}`
  (`workfort.hive.v1.SetAgentAccessRequest`), or `AGENT_ACCESS_STATE_ACTIVE`. The short names `disabled` and `active`
  are accepted too; anything else is 400. It needs `agent:manage` on the agent's team, and `policy:admin` when the agent
  is a super-admin, both checked in the transaction of the change. An agent can't change its own access. CLI:
  `hive agents access set <id> --state disabled --reason "..."`.
- **Reading it**: `access_state` of every agent response and `agent_access_state` of the agents in
  `GET /v1/directory/principals`, both as the Proto enum name. Readers must allow only `AGENT_ACCESS_STATE_ACTIVE`.
- **Export and import** keep a quarantine (`access: disabled`); an import never ends one.
- **Audit**: every change is an `audit` log entry, `agent.access`, with the old and the new state and the reason.

### Waking Persistent Agents

`POST /v1/agents/{id}/wake` brings a persistent agent back after it went idle (Flow's wake controller, Scope bootstrap,
the onboarding agent, Leads). It returns at once and never waits for the agent to be ready. Hive takes the agent's
replacement lock (`hive:wake`), refuses an agent that is switched off (`disabled`) or being switched (`locked`), reads
its wake spec (`PUT /v1/agents/{id}/wake-spec`; env holds only non-secret values; `node_url` is required only by the
`nexus` backend, which answers `not_wakeable` for a spec without one, while the `flow` backend ignores it) and hands the rest to the
**agent runtime** (`replace.AgentRuntime`, #workfort-product#204):

| Backend | Used | What it does |
|---|---|---|
| `nexus` | Default without `--local-mode` | Starts the agent's stopped VM after applying image and environment changes, or recreates the VM that Nexus reaped from the wake spec on the spec's node, attaches its drives and starts it |
| `flow` | Default with `--local-mode` | Flow's local agent runtime plays Nexus's part: `POST {flow}/v1/runtime/agents/{id}/start` with `{agent_id, wake_spec}` (`wake_spec` is the stored spec, `null` without one); `.../stop` with `{agent_id}`. Hive never sends a secret value |

**Wake spec fields.** `node_url`, `node_id` (the node with the drives), `vm_name` (default the agent ID), the drives,
`shares`, `network_id`, `cores`, `memory_gib`, `root_size`, `tags` (must include `agent`, never `do-not-reap`),
`runs_as`, `env` (non-secret only), `restart_policy`, `max_idle_minutes`, `max_duration_minutes`, `stopped_ttl_sec`
(default 600), and `allow_root` with `allow_root_reason`. Nexus refuses a root (`USER 0`) image under
`vm-root-check=enforce` unless both are sent. They come together (the reason is one line, at most 512 bytes; 422
otherwise). With `allow_root`, Hive sends both when it creates the VM (`POST /v1/vms`) and when it moves the VM to a new
image (`PUT /v1/vms/{id}/image`: wake, replacement, recovery, switch). It sends neither without `allow_root`, nor when it
rolls back to the previous image, so Nexus keeps the VM's setting. An agent's VM can carry three kinds of persistent drive:

| Field | Attached | Notes |
|---|---|---|
| `state_drive` | writable | The agent's state |
| `secrets_drive` | read-only unless `secrets_drive_read_only: false` | The agent's secrets; never the same drive as `state_drive` |
| `drives` | writable unless the entry has `read_only: true` | Further drives such as a workspace with clones and unpushed work, or a cache: a list of `{id, read_only}`, at most 8, each a Nexus drive name or ID, no duplicates and none equal to `state_drive` or `secrets_drive` (422 otherwise) |

CLI: `hive agents wake-spec set <id> --drive <id>[:ro]` (repeatable, in attach order; a trailing `:rw` is the default);
`hive agents wake-spec get` shows them as `drives=<id>,<id>:ro`. Flow's local runtime receives `drives` in the wake spec
(always an array). Stored in `agent_wake_specs.drives` as JSON (migration 054).

**Recreating a reaped VM** (`nexus` backend):

1. Check the spec's shares against the allowlist and ask Flow whether the agent is held.
2. Resolve the image (tool set, verified state or runtime image) and check it is on the node.
3. Create the VM with the spec's sizes, tags, shares and environment.
4. Attach `state_drive`, then `secrets_drive`, then every entry of `drives` in the listed order. A drive attached to
   another VM answers `drive_attached`; any other Nexus error `nexus_unavailable`.
5. Register the VM as the agent's `nexus_vm_id` and start it.

When any step after 3 fails, Hive restores the previous `nexus_vm_id`, detaches every drive it attached and deletes the
new VM, so that no stopped VM holds quota or a drive.

Replace and waking a stopped VM don't touch drives: they stay attached to the VM that Nexus kept, so `drives` matters
only when the VM is recreated.

Flow answers a start with a `status`, which maps to wake statuses:

| Flow | Wake | HTTP |
|---|---|---|
| `started` (2xx) | `waking` | 202 |
| `already_running` (2xx) | `already_running` | 200 |
| `capacity_exceeded` | `capacity_exceeded`, with Flow's `retry_after_seconds` (else its `Retry-After`, else 60) | 503 |
| `not_wakeable` | `not_wakeable` | 422 |
| anything else, a transport error, or 404 (Flow in cluster mode) | `runtime_unavailable` | 502 |

`runtime_unavailable` sits beside `nexus_unavailable` (an additive enum value). Flow serves the endpoint only in local
mode and requires `runtime:agents:write` on Hive's service identity (#workfort-product#217). Hive authenticates to
Flow like to Nexus: an mTLS client certificate or a Bearer token file.

| Flag / environment | Meaning |
|---|---|
| `--wake-backend` / `HIVE_WAKE_BACKEND` | `nexus` or `flow`; default `flow` with `--local-mode`, else `nexus` |
| `--flow-runtime-url` / `HIVE_FLOW_RUNTIME_URL` | Flow base URL for the `flow` backend. In local mode the default is the URL and key that the seed import saved (see `local-mode.md`). Without any URL Hive does not start with `--wake-backend flow`; when only `--local-mode` chose `flow`, it starts, logs a warning and answers every wake `runtime_unavailable` |
| `--flow-runtime-client-cert`, `--flow-runtime-client-key`, `--flow-runtime-ca-cert` | mTLS identity and CA for Flow |
| `--flow-runtime-token-file` | Bearer token file, as an alternative to mTLS |

Every wake is an `audit` log entry (`agent.wake`) with its outcome; it never logs environment values.

**Wakeable in provisioning.** Provisioning (`GET /v1/agents/me/provisioning`, `/v1/agents/{id}/provisioning`, MCP
`get_provisioning`) reports `wakeable` and `wake_blocker`, so that an agent's runner sleeps only when Hive can wake it
again. `replace.Service.WakeBlocker` decides it from the checks the wake runs itself (one helper, so the two cannot
drift); holds are left out because they are temporary. The first blocker that applies wins:

| `wake_blocker` | When | Wake answers |
|---|---|---|
| `switched_off` | The agent is switched off, or being switched | `disabled` or `locked` |
| `no_wake_spec` | The agent has no wake spec (a reaped VM cannot come back) | `not_wakeable` |
| `no_node_url` | `nexus` backend: the spec has no `node_url` | `not_wakeable` |
| `backend_unconfigured` | `nexus` backend without `--nexus-url`; `flow` backend without a Flow runtime URL | `nexus_unavailable` or `runtime_unavailable` |
| `spec_not_wakeable` | The spec names the bare login-folder parent share; or, `nexus` backend, it has no `state_drive` | `not_wakeable`; without a state drive the wake still recreates a VM, but without the agent's state, so the agent must not sleep on it |

#### Resizing to the wake spec

The wake spec's `cores` and `memory_gib` (`hive agents wake-spec set --cores --memory`) apply at the next wake or
replacement, not only when a reaped VM is recreated (decision 0071, #workfort#3185). A Lead VM carries `do-not-reap`, so
this is how it changes size. Before a wake starts a stopped VM, and in a replacement's `updating` step, Hive compares
the spec's size with the VM's. When either differs, it calls `PUT /v1/vms/{id}/resources` with
`{"cores": N, "memory_gib": N}` (Nexus #workfort#3189). The VM keeps its ID, drives, environment and root filesystem.
Hive always sends both values: a field that the spec leaves at 0 gets the VM's current value, because 0 means "no
limit" to Nexus. If the VM's memory is not a whole number of GiB and the spec sets no `memory_gib`, Hive leaves the size
alone. A running VM is never resized.

Nexus checks the size against its policy limits and quota, and answers 409 while the VM runs. When it refuses, Hive
**starts the VM at its old size anyway**: a resize never leaves an agent down. Hive logs a warning, and the result
records the resize as `resize: {from, to, resize_failed}`, `resize_failed` holding Nexus's reason. The result is the
wake response, or the replacement (stored in `agent_replacements.resize`, migration 055). The `agent.wake` and
`agent.replacement.*` audit entries carry `resize_from_cores`, `resize_from_memory_gib`, `resize_to_cores`,
`resize_to_memory_gib` and, on a refusal, `resize_failed`. Hive's Nexus identity needs `vm:launch` on the agents' VMs
in its `vm_scope`.

### Holds (Flow hold lookup)

Flow owns holds (`workfort.flow.v1.Hold`, #adjutant#1409): it stores, delegates and releases them, and tells the
runner and Nexus. Hive only **looks a hold up** before it wakes, starts or changes an agent's VM. It never stores,
creates, delegates or releases one, and never resumes an interrupted turn. Hive's service identity needs
`agent_control:read` in Flow's policy and nothing more.

| Flag / environment | Meaning |
|---|---|
| `--flow-url` / `HIVE_FLOW_URL` | Flow base URL for hold lookups. Empty: no hold checks (behaviour as before; one warning at startup) |

Hive authenticates with its existing outbound identity: the `--flow-runtime-*` client certificate, CA or token file
when one is set, else the `--nexus-*` ones.

Each lookup is `GET {flow}/v1/holds?target=agent:<agent ID>&active=true`, decoded as `ActiveHoldResponse`, with a 3s
timeout and no caching. It has three outcomes:

| Outcome | When | Hive |
|---|---|---|
| `clear` | Only an explicit `"active": false` | Goes ahead |
| `held` | `"active": true` with the hold | Does not mutate or start; names the hold |
| `unavailable` | Network error or timeout, any non-2xx (also 404, 401, 403), a malformed body, `active` missing, or a hold naming another target | Defers without mutating |

A **direct Nexus hold** (the VM reports `hold.held`, or Nexus refuses a start because the VM is held) is never
overridden, even when Flow says `clear`; it counts as `held` (`hold_check: nexus_held`).

A **pause** (see *Pausing agents*) blocks at the same places and before Flow is asked, also without a configured Flow;
it counts as `held` (`hold_check: paused`). Unlike a hold it also refuses the wake of a running agent. An agent that is
switched on while paused starts once it is resumed.

Where Hive checks, always right before it acts:

- **Wake**: under the wake lock, only on paths that start or create something: before a stopped VM is changed or
  started (after the direct Nexus hold check), before a reaped VM is recreated, and before Flow's local runtime is
  asked to start the agent; again right before the VM starts when the wake changed its image or environment first. A
  wake of a running agent changes nothing and stays **200 `already_running`** whatever Flow says (on Nexus). `held` answers **409 `held`**, `unavailable` **503 `hold_unavailable`**,
  each with `hold_check` (`held`, `nexus_held`, `paused` or `unavailable`) and, when known, `hold_id`.
- **Replacement start** (and recovery start), before the drain.
- **After the drain**, right before the stop, and again before the stop when Hive resumes a replacement after a
  restart.
- **Every try** of updating and starting the stopped VM (so retries too), and **rollback** before it restores and
  starts the VM or stops a running one.

A replacement stopped by a check ends `failed` with an error that starts `Deferred (held): ...` or
`Deferred (hold lookup unavailable): ...` and says in what state the agent was left. Before the stop, a `held` agent
keeps its drain (it must not take new work) while an `unavailable` one has its drain cancelled and goes back to work.
After the stop the VM stays stopped; a wake brings the agent back once the hold is released, and is checked like any
other. Every deferral is an `audit` entry (`agent.replacement.deferred`, or `agent.wake` with outcome `held` /
`hold_unavailable`) with `hold_check` and `hold_id`.

A deferred replacement records the outcome on itself (`hold_check`, `hold_id` on the replacement, migration 050), so
callers can tell it from a failure.

**Changes that fan out to many agents** skip held agents, each checked on its own, right before Hive would change it;
a held agent or a failed lookup never affects its peers. A skipped agent is never resumed automatically: once its hold
is released, only a fresh admission (the next rollout, profile change or auto switch) picks it up.

- **Account rollouts** (`hive rollout`) and **auto switch** (an auto rollout): right before an agent's profile is
  saved (both `switch` and `update`), Hive looks the hold up. `held` or `unavailable` leaves the agent untouched (no
  profile change, no replacement) and marks it `skipped` with `hold_check` (`held`, `nexus_held`, `paused` or `unavailable`),
  `hold_id` when known, and a reason starting `Held: ...` or `Hold lookup unavailable: ...`. Unlike a failure, it does
  not pause the rollout, and `resume` does not retry it. When the agent's replacement is deferred later (a hold
  appeared during the drain, say), the rollout gives the agent its previous profile back and skips it the same way.
  The final message counts them (`Skipped because of a hold: N held, M lookup unavailable.`). Audit:
  `account_rollout.agent_held` with `hold_check` and `hold_id`.
- **Team profile changes** with `apply_immediately`: before restarting each team agent whose resolved profile changed
  (only agents with a VM that are switched on), Hive looks the hold up. A held agent, or one whose lookup failed, gets
  its new profile revision but no restart request and no replacement; the response lists it in `held_agents`
  (`agent_id`, `agent_name`, `hold_check`, `hold_id`, `detail`). Audit: `agent.profile_restart.held`.

### Tool Sets (migration 021)

```sql
tool_sets (name PRIMARY KEY, description, content JSON, revision, created_at, updated_at)
tool_set_images (id, tool_set REFERENCES tool_sets ON DELETE CASCADE, set_revision, runtime, node_id, image,
                 reported_by, reported_at, failed)
```

A tool set names the tools that a group of agents needs. **Hive stores it and builds nothing**: a build script reads
the sets, builds one image per runtime and node, and reports each image. Hive then moves the set's agents to it. An
agent refers to at most one set (`agents.tool_set`). Changing that does not restart it; its next replacement applies it.

The content is validated strictly. Unknown fields and duplicate names are refused, and there is no field for build
commands. At most 200 entries of each kind and 256 KiB in total.

| Field | Entries |
|---|---|
| `packages` | `{name, source?}`. An RPM package name, never an option, path or URL. `source` is a slug that only the build knows; Hive does not check that it exists |
| `binaries` | `{name, version, arch: {amd64\|arm64: {url, sha256, path?}}}`. An `https` URL without user info. `path` is the program inside the archive, absent when the download is the program |
| `env` | Plain values that are not secret. Not `PATH`, `LD_*`, `ADJUTANT_*` or `HIVE_*` |
| `checks` | `{name, script}`. Scripts (up to 16 KiB) with which the build tests the image. Hive never runs them |

`revision` starts at 1 and rises when the content changes, not when only the description does.

- **Reports**: every report is a new row. The *current* image of a set, runtime and node is the one reported last that
  is not marked as failed. An image name belongs to one set and runtime, and must not be among the runtime images.
  Reporting an image again makes it current again, which is how to go back to an older image or to retry a failed one.
  Deleting a set deletes its reports.
- **Rollout**: a report queues a replacement with `source: tool_set` for every switched-on agent of the set whose
  runtime and node match and whose image differs. The response lists them, and the set's other agents with the reason.
  A pending replacement is reused. If the agent runs the image by the time it is its turn, nothing is restarted. A
  later `manual` or `profile` request takes a pending `tool_set` replacement over, so that it does restart.
- **Target image**: an agent with a set gets the current image for its runtime on its VM's node, in every kind of
  replacement and when it is switched on. Without one, the rules of the runtime images apply as for agents without a
  set, except that an image of the agent's own set and runtime is kept.
- **Bad images**: when a `tool_set` replacement fails after the image was changed, or because Nexus rejected the change,
  the agent is rolled back and the image is marked as failed on all nodes. The pending `tool_set` replacements for it
  end as failed with "Not started" and the reason. Failures before that, such as a drain timeout, an unreachable Nexus
  or an image that is missing on the node, do not mark it.
- **Switching on** has no rollback. The agent therefore keeps an image of its set and runtime that did not fail. Once
  it is on, Hive queues a replacement if another image is current.
- **Cleared reference**: while an agent without a set still runs a set's image, Hive refuses to replace it or to switch
  it off or on, because it cannot tell which generic image it should get. An operator must set one first.
- **Export and import** carry the sets and the agents' references, not the reports. An import does not clear a
  reference. Imported sets get their own revisions.
- **Audit**: `tool_set.put`, `tool_set.delete`, `tool_set.image_report`, `tool_set.image_failed`, `agent.tool_set`.

### Tool Accounts (migration 053)

```sql
tool_accounts (id PRIMARY KEY, tool, name UNIQUE, description, credential_kind, credential_ref, created_at, updated_at)
tool_grants (tool_account_id REFERENCES tool_accounts ON DELETE CASCADE, agent_id REFERENCES agents ON DELETE CASCADE,
             granted_by, granted_at, PRIMARY KEY (tool_account_id, agent_id))
```

A tool account is one set of credentials for one tool (for example a web search provider). It is **not a model
account**: it lives in its own table, so `/v1/catalog/accounts`, profiles, model selection, rollouts and auto-switch
never see it, and it never changes the model an agent runs.

- **ID**: `tac_` + 16 hex, assigned by Hive, never changed or reused. Usage accounting (Allot) keys on it.
- **Tool**: a slug such as `web-search.brave`; it never changes. The tool ID is data, not a type.
- **Credential source**: `{kind, ref}`. `kind` is `file` (the only kind): the runtime mounts the credential as a file,
  read-only, and fails the tool closed when the file is missing. `ref` is a bare credential name (slug, at most 128
  characters). **Hive never stores, returns or logs the secret**: refs that look like keys (`sk-`, `ghp_`, `hvk_`, ...)
  are refused, errors never repeat the ref, and audit entries leave it out.
- **Grants**: an agent (a lead or a worker identity) gets a binding only for the accounts granted to it explicitly.
  Agents without a grant, including all agents from before migration 053, get none. Revoking a grant, deleting the
  account or deleting the agent removes the binding from the next provisioning on.
- **Bindings**: `{tool, tool_account_id, credential_source}` per granted account, ordered by tool, in
  `tool_bindings` of the provisioning response (absent without a grant) and from `/v1/agents/me/tool-bindings`.
- **Proto**: every body is a `workfort.hive.v1` type in snake_case ProtoJSON (Proto `v0.35.0`): `ToolAccount` (also
  the POST and PATCH bodies; PATCH changes only the fields it sets, and `id` and `tool` must match when set),
  `ToolGrant`, and `ListToolBindingsResponse` from both tool-bindings endpoints (`bindings` is left out without a
  grant). The lists of accounts and grants are JSON arrays of `ToolAccount` and `ToolGrant`. Provisioning's
  `tool_bindings` holds `ToolBinding` messages. Empty fields are left out. `proto_contract_test.go` pins all of them.
- **Audit**: `tool_account.create`, `tool_account.update`, `tool_account.delete`, `tool_account.grant`,
  `tool_account.revoke`.

### Account Rollouts (migration 023)

```sql
account_rollouts (id, state, account, model, preset, scope, team_id, actor, message, confirmed, version,
                  created_at, updated_at, finished_at)
account_rollout_agents (rollout_id REFERENCES account_rollouts ON DELETE CASCADE, agent_id, position, agent_name,
                        team_id, action, status, reason, from_account, from_model, to_model, prev_profile JSON,
                        prev_saved, replacement_id, updated_at, hold_check, hold_id, to_revision, pending_since)
```

Migration 056 adds the `pending` status and `to_revision` (the profile revision a pending agent must report) and
`pending_since` (when it began waiting). `agent_id` has no foreign key: a deleted agent stays in the rollout's history (a waiting one is `skipped`).

A rollout switches many agents to another provider account, **one at a time**, for example from a Claude account
to Antigravity when the tokens run out. Hive runs it with its own identity through the existing replacements
(drain, stop, start, verify); Nexus needs nothing new.

- **One at a time**: a partial unique index allows a single rollout in `running`, `paused` or `cancelling`. A second
  one is refused with 409, which names the active one. Previews are always allowed.
- **Plan** (also the preview): each agent keeps its model when the account offers it (discovered models, exact models
  of curated presets for the account's provider, models agents already run on it), else gets the account's default
  model: the one most agents on it run, or its only known model. Without one the rollout is refused, as for an
  unknown account, model or preset; `model` then sets it for every agent. The agent's own profile is moved to the
  account; an explicit preset is dropped unless `preset` is given, and settings the account kind does not support are
  dropped. Helper and infrastructure agents (ID, name or team containing `infrastructure` or `helper`) are switched
  last.
- **Actions**: `switch` saves the profile with a restart request and queues a `profile` replacement. `update` only
  saves the profile: switched-on agents without a `nexus_vm_id` (Flow worker identities such as `*-dev`; restart
  requested, then `pending` until their applied-profile report verifies it, see below), switched-off agents (no
  restart; applies when switched on; not verified) and every agent when Hive has no Nexus (not verified). `skip`:
  the caller itself (an agent cannot switch itself), agents already on the account and model, and agents whose
  profile would not resolve.
- **Danger**: with more than one account in the catalog, a plan that leaves no switched-on agent on another account
  sets `danger` and `requires_confirmation`. Starting it then needs `confirm_all_agents` (`--i-understand-all-agents`),
  else 422. `fallback_candidates` lists the helper agents to keep (add them to `exclude`).
- **Run**: a worker records the agent's own profile (`prev_profile`), saves the new one, queues the replacement and
  follows it. Agent status: `waiting`, `draining` (finishing its turn), `restarting`, `switched`, `updated`, `pending`,
  `failed`, `skipped`, `cancelled`. When a replacement starts rolling back, the agent gets its previous profile back before its
  VM starts again (`replace.Service.OnRollBack`, run again when a restarted Hive resumes the rollback); the rollout marks it `failed` and pauses. **Resume** tries failed
  agents again, **skip** leaves a waiting or failed agent unchanged, **cancel** stops after the agent that is switching
  (state `cancelling`): switched agents stay switched, the rest are marked `cancelled` and left unchanged. A rollout
  whose account is deleted ends `failed`. If restoring the previous profile fails, the agent is still marked `failed`
  with both errors and a request to fix its profile by hand, so the rollout can pause or be cancelled. Every step is
  persisted, so a restarted Hive continues; a replacement queued just before a restart is picked up, not queued again.
- **Pending** (switched-on agents without a VM of their own, Hive with Nexus): the runtime (Adjutant v0.60.0 and
  later) applies a new `profile_revision` in place at its next turn boundary and reports it with `PUT
  /v1/agents/me/applied-profile`. After saving the profile the rollout records `to_revision` and `pending_since`, marks
  the agent `pending` ("waiting for its next turn") and goes on with the next agent at once; a rollout with only
  pending agents left ends `done` (its message counts them). Each report is checked against every pending entry of
  the agent, finished rollouts included: one that reaches `to_revision` makes it `switched` (verified); one sent after
  `pending_since` that still names an older revision makes it `failed` (the runtime reports at the turn where it could
  not apply the revision in place, for example an old image or a runtime change); a report from before the switch is
  ignored. There is no timeout: an idle agent stays `pending`, and the API, CLI and UI show how long. Unlike VM
  agents, a failed pending agent keeps its new profile (the old account may be the one that ran out) and does not
  pause the rollout. A pending agent does not block a new rollout or count as `switching` for auto switch.
- **CLI**: `hive rollout create` follows the rollout until it ends or pauses (exit 0 only when done; `--async` returns
  at once); `hive rollout status --follow` does the same. With `--json` the progress is JSON Lines: one rollout object
  per line at each change, the last line being the final state; hints go to stderr.
- **Audit**: `account_rollout.create`, `.pause`, `.resume`, `.skip`, `.cancel`, `.cancelled`, `.done`, `.failed`, plus
  the per-replacement `agent.replacement.*` events.
- **Not in scope**: checking that the login folder exists in each VM (a failed verification pauses the rollout
  instead) and switching automatically when tokens run out.

## REST API

All endpoints under `/v1`. JSON request/response bodies. Authenticated via OIDC Bearer JWT (`--oidc-issuer`) on the main listener or via TLS 1.3 client certificates (`--mtls-addr`) on the dedicated agent/service mTLS listener. When `--policy-file` is set, the HuJSON policy file is the sole RBAC authority for both REST and MCP; otherwise, DB-backed RBAC is used as fallback for MCP tools.

### Pagination

List endpoints return all results in v1. No pagination. This is acceptable for
the expected scale (tens of teams, hundreds of agents/roles, thousands of
documents/tasks). Pagination will be added if needed.

### Deletion Behavior

All deletes reject when dependencies exist (no cascading):

- **Delete team** → rejected if team has agents or tasks; otherwise a soft delete that clears the Sharkfin handle, members, team default profile, team memory, team base prompts and permissions scoped to the team
- **Delete role** → rejected if role has child roles or agent assignments; otherwise its grants to people and teams end with it
- **Delete agent** → rejected if agent has tasks assigned; cascades
  agent_roles, agent_permissions and the agent's handoff
- **Delete document** → always allowed (orphan cleanup)

Documents deleted directly or with their owner keep their history (see Document revisions).

### Teams

- `GET /v1/teams` — list teams
- `POST /v1/teams` — create team; `org_memory` is `full` (default) or `none`, see [Teams without organization memory](#teams-without-organization-memory)
- `GET /v1/teams/:id` — get team
- `PUT /v1/teams/:id` — update team (`name` required)
- `PATCH /v1/teams/:id` — change `name`, `display_name`, `sharkfin_handle` or the settings `roles_locked`, `memory` and `org_memory`; the slug is immutable
- `DELETE /v1/teams/:id` — soft-delete team
- `GET /v1/teams/:id/members` — effective members; `explicit: false` marks agents that belong only through their primary team
- `PUT /v1/teams/:id/members` — add or replace `{kind, principal, username, can_hold_handle}`
- `DELETE /v1/teams/:id/members/:kind/:principal` — remove an explicit member (percent-encode the principal)
- `GET /v1/directory/teams` — all live teams with effective members and owned projects, ordered by slug
- `GET /v1/directory/teams/history-checkpoint?seq=<k>` — the [team creation history](#team-creation-history-migration-071) at one number (`team:read`)

The directory returns an `ETag` and answers `304` when `If-None-Match` equals it.
Treat the value (`<epoch>-<revision>-<content hash>`) as opaque and compare it for
equality only: after a database restore the revision can go backwards. The hash
separates directories that share an epoch and revision after a restore.

The answer is `{etag, team_count, teams}` plus the fields of the
[team creation history](#team-creation-history-migration-071). `team_count` is the number of entries
in `teams` and is always sent, also when it is 0, so readers can tell an empty
directory from a broken or missing `teams` field. `teams` and every `members`
are `[]` when empty, never `null` or left out; `sharkfin_handle` is `null` when
the team has none. Each team's `projects` lists the projects it owns as
`{id, name}` (Proto `workfort.hive.v1.DirectoryProject`), ordered by name, `[]`
when it owns none; match projects by `id` only. The ETag is computed from the
teams and `team_creation_digest`, so `team_count` does not change it. Adding, renaming, moving or
deleting a project bumps the directory revision, so the ETag changes. `role_ids` of
a `user` member are the roles the person holds, see
[Roles of people](#roles-of-people-migration-065).

Every team and membership change, including agent create, reassign, rename and
delete, writes an `audit` log entry with `actor`, `action`, `team_id`, `principal`
(the agent ID for agents) and `timestamp`.

#### Team creation history (migration 071)

Hive numbers teams in the order they are created and chains the numbers with
hashes (Proto `workfort.hive.v1`, `team_directory.proto`). A service that
remembers a number and its digest can tell whether a team is newer, and whether
the history up to there is still the same.

```
H_0 = sha256("workfort-hive-team-history-v1:" + directory_epoch + ":0")
H_n = sha256(H_(n-1) + ":" + n + ":" + team ID)
```

- `GET /v1/directory/teams` sends `directory_epoch` (`directory_meta.epoch`),
  `team_creation_watermark` (the last number given out, `"0"` when no team was
  ever created) and `team_creation_digest` (H of the watermark). Each team has
  `created_seq` and `creation_history_digest`. Numbers are JSON strings, as in
  ProtoJSON.
- `GET /v1/directory/teams/history-checkpoint?seq=<k>` answers a
  `TeamCreationCheckpoint`: H of `k` as `history_digest`, also when that team was
  deleted, with the current watermark and its digest from the same snapshot. 400
  when `seq` is missing or not a whole number from 0, 404 when it is higher than
  the watermark.
- Creating a team holds the row lock on `directory_meta`, so there are no gaps or
  forks. Deleting a team changes neither the watermark nor any digest.
- Migration 071 numbers existing teams, deleted ones included, by `created_at`
  and then ID. On PostgreSQL an older Hive that still runs during a rolling update
  can't create teams any more: the insert fails instead of leaving the history.

### Device grants and authorization checks

Scope Device Bridge (#workfort#1746): Nexus holds the device list and leases;
Hive only authorizes. Devices are keyed on (owner OIDC subject, kind, serial),
never on Nexus's device ID, which is new on every tunnel connect.

- `GET|PUT|DELETE /v1/me/devices/{kind}/{serial}/grants` — the owner's
  allow-list of one device. Self only: the owner is the calling OIDC user;
  agents and API keys get 403. `PUT` replaces the list with
  `{"grants":[{"kind":"agent","id":"<agent ID>"},{"kind":"team","id":"<team ID or name>"}]}`
  (stored by team ID; `[]` empties it; no limit on the number of grants); unknown agents or teams are 404.
  `DELETE` removes the list (404 when empty). Grants disappear with their
  agent or team. The allow-list is sufficient: the agents and teams on it
  need no `device:use` policy rule (#scope#4859).
  CLI: `hive devices grants list|set|add|remove|clear <kind> <serial>`.
- `GET /v1/me/devices/grants` — every device of the calling OIDC user that has
  grants, with its allow-list, by kind and then serial in byte order
  (`workfort.hive.v1.ListDeviceGrantsResponse`; `{}` when there are none).
  Self only, like the routes above. It lists saved allow-lists, not the
  devices themselves, which only Nexus knows. CLI: `hive devices grants list`.
  Web UI: **My devices** (`/hive/devices`).
- `POST /v1/authz/check` — body
  `{"capability":"device:use","principal":"<optional>","resource":{"type":"device","kind":"android","serial":"R58M123","owner":"<owner sub>"}}`,
  answer `{"allowed":bool,"reason":string}` (a denial is 200). Without
  `principal` the caller is checked; with one (an agent ID or OIDC subject,
  optionally prefixed `agent:` or `user:`) the caller needs `authz:check`
  (403 otherwise). Device resources take `device:use` only and allow the
  owner (`owner`), or a principal on the owner's allow-list by agent ID
  (`granted_agent`) or by one of its teams (`granted_team`), whatever the
  policy says about `device:use`. Otherwise `not_granted` (not on the list), or
  `missing_capability` for a disabled agent, listed or not, and for an API key
  whose scopes leave out `device:use`. Other capabilities use the policy
  evaluator, globally or on `{"type":"team","team":"<ID or name>"}`:
  `policy_allows` or `missing_capability`. An unknown `agent:` principal is
  `unknown_principal`; an unknown capability or malformed resource is 422.
  A check with a `principal` uses every policy and bundle change committed
  before it, also those of another instance.
- **Owner-lend:** `"owner_lend": true` in the same body asks whether the owner
  may lend the device to `principal` for one lease, without a standing grant.
  It goes by the policy instead of the allow-list, and nothing is written:
  `owner_lend` when eligible, `missing_capability` (no `device:use` on its own team, or a
  disabled agent), or `unknown_principal` (no agent, no signed-in user and no
  team member). It says nothing about the owner's consent, which the lending
  service proves itself, and is never a second try after a denial. Only a
  service with a global `authz:check` may set it: people and agents get 403
  whatever they hold. 422 without a device resource, or when `principal` is
  empty or the caller.
- **Session grants:** a session-only device (a shared browser tab, a serial port
  without a hardware ID) has no stored grants. Nexus keeps its list in memory and
  sends it in the same body as
  `"session_grants": {"agent_ids": [...], "team_ids": [...]}` (IDs, never names; no
  limit on their number). When present, also as `{}`, only this list counts: `{}`
  denies everyone, and neither the stored allow-list nor being the owner allows.
  Absent is the standing check above. Answers are `session_agent`, `session_team`,
  `not_granted`, `missing_capability` (a disabled agent) or `unknown_principal`.
  Like the stored allow-list, the list needs no `device:use` policy rule. Nothing
  is written. Same callers and 422s as owner-lend, and 422 together with it or
  with an empty ID. The caller accepts only `session_agent` and `session_team`: an
  older Hive ignores the field and answers from the stored grants.
- `GET /v1/authz/invalidations/stream?after_seq=<n>&epoch=<epoch>` —
  server-sent events that tell a service which answers may no longer hold; see
  below. Same callers as owner-lend.

#### Authorization invalidations

The contract is `workfort.hive.v1` `authz_invalidation.proto`. Each event is an
`AuthzInvalidationEvent` with IDs only, and a hint to ask `/v1/authz/check`
again. Consumers fail closed: on a lost stream or a `GAP` they suspend, open the
stream, and then recheck.

| Kind | Sent for |
|------|----------|
| `DEVICE_GRANT` | A device's allow-list was replaced or removed |
| `AGENT_ACCESS` | An agent was disabled, enabled or deleted |
| `TEAM_MEMBERSHIP` | A member was added or removed, an agent was created or moved to another primary team (two events, the old team first), or a team was deleted. `agent_id` is empty for people and for a deleted team |
| `POLICY` | Any change of rules, groups, bundles or assignments, and of what they go by: roles, the names of agents, teams and roles, and a person's username and groups |
| `GAP` | Hive can't go on from the caller's position: no or another `epoch`, or an `after_seq` that is too old or too high |

- **Log.** `authz_invalidations` (migration 069) keeps the latest 10,000 events,
  and `authz_invalidation_state` has the epoch, the last number and the last
  dropped one. A write adds its events in its own transaction, as the last
  statement: the row of `authz_invalidation_state` is locked from there to the
  end of the commit, so numbers are in commit order and the row can't be part of
  a deadlock. **New writes that can change a check must commit through
  `commitInvalidating`.**
- **Stream.** The handler watches first and then reads the log after its cursor,
  at the start and at every wake-up alike, so nothing is lost or repeated between
  stored and live events. Writes of the same process wake it at once. On
  PostgreSQL it also looks every second for writes of other instances, and
  everywhere every 10 seconds, when it sends a keepalive.
- **End.** Before it sends events and at every keepalive, Hive checks the
  caller's credentials and capability again, and ends the stream when they are
  gone. It also ends at shutdown.
- **Policy file.** With the deprecated `--policy-file`, each instance adds a
  `POLICY` event when it loads a changed file.
- **Upgrade and restore.** During a rolling upgrade, writes through an instance
  older than this feature add no events. After restoring a database backup,
  change the epoch (see the operator guide).

Flow sends the worker agent as the VM-level principal on Nexus VM/job create
(#workfort#1756); Nexus passes it as `principal` with the serial and owner of
the resolved device (#workfort#1753).

### Principal directory

- `GET /v1/directory/principals` — humans and agents with their teams, for any
  authenticated caller. Optional `?kind=user|agent` and `?q=` (case-insensitive
  substring of `principal`, `username` or `display_name`).

What a caller sees:

- With a global `directory:read` (or `policy:manage`, `policy:admin` or `*`, or as a bootstrap admin): every known
  human and agent, with all their teams.
- Otherwise: itself, and the principals it currently shares a live team with.
  Their `teams` list only the shared teams, and an agent's `team_id` is left out
  unless the caller is in that team. The caller's teams are its effective
  memberships in the team directory, by OIDC sub or agent ID; token claims don't
  count. A person without a team sees only itself, and a service that is not a
  registered agent gets an empty list. `team:read` and `agent:read` change nothing.
- `kind` and `q` search only what the caller sees.

**Before upgrading** to the first version with `directory:read`, services that
need everyone must get it, or they receive a short or empty list with `200`. An
older daemon's API refuses the capability as unknown, so save the grant straight
to the database with the new version's CLI; the older daemon ignores it:
`hive policy rule create --db <DSN> --team '*' --principal agent:<service> --cap directory:read`.
Local mode: see
[local-mode.md](local-mode.md#give-flow-its-directory-reads-in-an-older-database).

Users are the union, keyed by OIDC sub, of observed OIDC principals (with the
token's `name` claim as `display_name`), user team members and the local-mode
human. Agents carry their ID as `principal` and `username`, their name as
`display_name` and their primary `team_id`. `teams` lists sorted team slugs;
`is_lead` is true for agents that another agent reports to or that may hold a
team's Sharkfin handle. `agent_access_state` is an agent's
[access](#agent-access-migration-067), whether or not it is switched on; users have none. Users come first, then agents, each ordered by username.
IdP groups are never returned. The `ETag` covers the caller, the filters and the
returned list, so one caller's `ETag` never matches for another, nor after the
caller left a team; `If-None-Match` with the current one answers `304`. Answers
carry `Cache-Control: private, no-store`.

### User preferences (migration 033)

Per-user settings for Scope and other UIs, in named namespaces (#workfort#1729).
Any authenticated caller reads and writes **only its own** settings: no
capability is checked, nobody (not even an admin) can reach another
principal's settings, and writes are not audited.

- `GET /v1/me/preferences` → `{"preferences":{"<ns>":{"namespace":"<ns>","value":{},"revision":N,"updated_at":"..."}}}`,
  every namespace in one round trip (Scope reads it at boot); each entry is
  exactly the single-namespace document, and the map is `{}` when nothing is
  stored. `ETag` is a strong quoted hash of the set: sha256 over the sorted
  `namespace:revision` pairs of the live (non-reset) namespaces joined by
  newlines, hex, truncated to 16 characters (`"empty"` when there are none).
  `If-None-Match` answers `304` with no body. Because revisions never repeat,
  any write or reset of any namespace changes it.
- `GET /v1/me/preferences/{namespace}` → `{"namespace","value","revision","updated_at"}`
  with `ETag: "N"`; `If-None-Match` answers `304`. A namespace never written
  returns `value` `{}`, `revision` 0 and `updated_at` null.
- `PATCH /v1/me/preferences/{namespace}` — RFC 7396 JSON merge patch
  (`Content-Type: application/merge-patch+json`; `application/json` is accepted
  too). The merge runs server-side against the stored value in one transaction,
  so two devices patching different keys never overwrite each other; `null`
  deletes a key. Returns the full document and its ETag.
- `PUT /v1/me/preferences/{namespace}` — replace the whole value
  (`application/json`).
- `DELETE /v1/me/preferences/{namespace}` — reset → `204`.
- Writes take an optional `If-Match: "N"` (`"0"`: never written) and answer
  `412` when the revision moved on.

**Principal key**: OIDC callers are keyed by the token's subject (stable across
username changes), never the username; API-key and mTLS callers by their
canonical name (`Identity.CanonicalName()`: username, falling back to subject).

**Limits**: namespace `^[a-z][a-z0-9-]{0,62}$` (else `400`); the body and the
value must be JSON objects (else `400`); the value after merging at most 16 KiB
(else `413`); at most 64 namespaces per principal (else `409`). Other media types
answer `415`.

**Storage**: `user_preferences(principal, namespace, value, revision, deleted,
updated_at)`, primary key `(principal, namespace)`. `value` is JSON text and
`revision` grows by one per write. Writes read the row (`FOR UPDATE` on
PostgreSQL) and update it only if the revision is unchanged (a concurrent first
insert loses on the primary key), retrying with the fresh value, so merges are
never lost. A reset keeps the row as a tombstone (`deleted`, value `{}`, next
revision) so a revision, and therefore an ETag, never repeats: an old
`If-None-Match` or `If-Match` cannot match a later value. Tombstones are not
listed and do not count towards the 64-namespace limit; a GET of a reset
namespace returns `{}` with its current revision.

**CLI**: `hive prefs list`, `hive prefs get <ns> [--if-none-match N]`,
`hive prefs set <ns> <json|-> [--replace] [--if-match N]` (merge patch unless
`--replace`), `hive prefs reset <ns> [--if-match N]`. Go client:
`ListPreferences(ctx, ifNoneMatch)` (returns the set's `ETag`, unquoted, and
`ErrNotModified` when `ifNoneMatch` is still current), `GetPreference`,
`PatchPreference`, `PutPreference`, `ResetPreference`.

### Roles

- `GET /v1/roles` — list roles (optional `?parent_id=` filter)
- `POST /v1/roles` — create role (with optional `parent_id`)
- `GET /v1/roles/:id` — get role with documents
- `PUT /v1/roles/:id` — update role
- `DELETE /v1/roles/:id` — delete role
- `PUT /v1/roles/:id/owner` — `{"owner_team_id": ""}` moves the role to a team (empty = no owner)
- `PUT /v1/roles/:id/lock` — `{"lock": "inherit|locked|unlocked"}`
- `GET /v1/users/:principal/roles` — roles granted directly to a person (percent-encode the OIDC `sub`); needs `role:read` and, for all teams, `team:read` or `team:manage`
- `PUT|DELETE /v1/users/:principal/roles/:role_id` — grant or revoke one (204)
- `GET /v1/teams/:id/roles` — roles granted to the people of a team, not the roles it owns; needs `role:read`, and `team:read` or `team:manage` on the team
- `PUT|DELETE /v1/teams/:id/roles/:role_id` — grant or revoke one (204). Anyone who can add members to the team can then hand out the role

The last four are described in [Roles of people](#roles-of-people-migration-065).
Granting twice changes nothing; revoking what isn't granted is 404. CLI:
`hive roles grant|revoke <role-id> --user <oidc-sub>|--team <team-id>` and
`hive roles grants --user <oidc-sub>|--team <team-id>`. Go client:
`ListUserRoles`, `GrantUserRole`, `RevokeUserRole`, `ListTeamRoles`,
`GrantTeamRole`, `RevokeTeamRole`.

Role responses also carry `owner_team_id`, `lock`, `locked` (writes need
`role:lock` now) and `locked_reason`. Team responses carry `roles_locked`
(`PATCH /v1/teams/:id` with `roles_locked`, which needs `role:lock` for the team
besides `team:manage`). `POST /v1/roles` takes optional `owner_team_id` and `lock`.

Role responses carry `builtin` and `builtin_version`. `PUT` and `DELETE` on a
built-in role, and creating, changing or deleting one of its documents, return
409; create a child role (`parent_id` = the built-in role) instead. Bootstraps
such as Scope create the onboarding agent through the agent API with the
`onboarding` role; Hive does not start containers (Adjutant does).

### Documents

- `GET /v1/roles/:id/documents` — list role's documents
- `POST /v1/roles/:id/documents` — add document to role
- `GET /v1/documents/:id` — get document
- `PUT /v1/documents/:id` — update document content
- `DELETE /v1/documents/:id` — delete document
- `GET /v1/documents/:id/revisions` (`?before=&limit=`, default 50, at most 200) — the versions of a document, newest
  first and without content: `{"Revisions": [...], "NextBefore": N}`; pass `NextBefore` as `before` for the next page
- `GET /v1/documents/:id/revisions/:number` — one version with its content
- `GET /v1/agents/:id/memory` — list agent's memory docs
- `POST /v1/agents/:id/memory` — add memory doc to agent
- `GET /v1/memory/:id` — get an agent, team, project or organization memory document
- `GET /v1/teams/:id/memory` — list team memory, most recently updated first
- `POST /v1/teams/:id/memory` — add team memory doc; `AuthorID` and `UpdatedBy` come from the caller
- `PUT /v1/teams/:id/memory/:doc_id` — update team memory doc; sets `UpdatedBy`
- `DELETE /v1/teams/:id/memory/:doc_id` — delete team memory doc

Reading versions needs the permission to read the document. After its deletion the same rule applies, from the
stored kind and owner; when the owner is deleted too, it takes `policy:manage`. An unknown document and one the
caller may not read both answer the same 404.

Effective members of the team, and holders of `team:read` or `team:manage` on it, can read team memory.
A scoped API key also needs `memory:read` to read as a member. Changes need `team:memory:write` or
`team:manage` on the team and are audit logged. `/v1/documents/:id` follows the same rules for team memory.

- `GET /v1/org/memory` — list organization memory, most recently updated first
- `POST /v1/org/memory` — add an organization memory doc
- `PUT /v1/org/memory/:doc_id`, `DELETE /v1/org/memory/:doc_id` — change or delete one

Every registered agent can read organization memory (a scoped API key needs `memory:read`), unless it is
restricted by its team (see [Teams without organization memory](#teams-without-organization-memory)), as can holders
of `memory:read`, `agent:read` or `agent:manage` across all teams. Changes need `agent:manage` across all teams.

- `GET /v1/projects` (`?team_id=`), `POST /v1/projects` (`{name, team_id}`) — list readable projects, create one
- `GET /v1/projects/:id`, `DELETE /v1/projects/:id` — `:id` is the project ID or name
- `PATCH /v1/projects/:id` (`{name?, team_id?}`) — rename or move to another team; needs `agent:manage` on the current team and on the new one. A rename is refused with 409 while agents belong to the project (they refer to it by name)
- `GET|PUT /v1/projects/:id/leads` — the project's Leads, see "Project Leads"; `PUT` takes only the project ID
- `GET|POST /v1/projects/:id/memory`, `PUT|DELETE /v1/projects/:id/memory/:doc_id` — project memory

Creating and deleting a project needs `agent:manage` on its team, as does setting an agent's `project` (on
top of the rules for updating the agent; an agent cannot change its own project). Whoever may read the
team's memory, and the project's own agents, can read the project and its memory. The project's agents
(a scoped API key needs `memory:write`) and holders of `agent:manage` on its team can change its memory.
Every change is audit logged; `/v1/documents/:id` follows the same rules.

### Base Prompts

- `GET /v1/base-prompts` — list all prompts (`?team_id=` for those of one team)
- `POST /v1/base-prompts` — create prompt (optional `team_id`)
- `GET /v1/base-prompts/:id` — get prompt
- `PATCH /v1/base-prompts/:id` — change fields; `team_id: ""` makes the prompt system-level
- `DELETE /v1/base-prompts/:id` — delete prompt

Reading needs `role:read` and changing needs global `role:write`. `team:manage` on a team is enough to read and
change that team's prompts; moving a prompt needs access to both its old and new scope.

`GET` of one prompt, `POST` and `PATCH` answer with its revision in `ETag: "<rev>"` and `X-Base-Prompt-Revision`.
`PATCH` and `DELETE` take an optional `If-Match: "<rev>"`, and `PATCH` also `base_revision` in the body; without
either they write in any case. When the prompt has another revision, nothing is changed and the answer is `409` with
the current revision in both headers and `current_revision`, `updated_by` and `updated_at` in the body. Callers are
authorized first, so `403` and `404` say nothing about the revision. `400`: a malformed or negative revision, two
that differ, or either of them on `POST`.

### Handoff

`:id` may be `me` for the authenticated caller. Authorization matches agent memory: `memory:read` or
`memory:write` on the agent's team.

- `PUT /v1/agents/:id/handoff` — save `{"content", "context_ref"}`, replacing any existing handoff (trimmed, not empty, max 32768 bytes). 409: `context_ref` is stale; 412: it is missing and needed. Both are final
- `GET /v1/agents/:id/handoff` — get the handoff with its `note_version`, without clearing it (404 when there is none, or the agent has lost access since)
- `DELETE /v1/agents/:id/handoff` — clear the handoff whose version is in `If-Match: "<note_version>"` (204, also when there is none; 412 when it is another one or the header is missing)
- `GET`, `PUT`, `DELETE /v1/settings/handoff-proof-required` — see (204 or 404), turn on and turn off that every handoff needs a `context_ref` (`policy:manage`)

### Agents

- `GET /v1/agents` — list agents (optional `?team_id=`, `?assigned=`, `?workflow_id=`, `?role=`, `?project=` filters). Without `team_id` it returns the agents of the teams on which the caller holds `agent:read` or `agent:manage`; agents without a team need the permission across all teams. 403 when the caller may read the agents of no team, or not those of the given `team_id`
- `POST /v1/agents` — create agent. A new ID must match `^[A-Za-z0-9._-]{1,128}$` (it is used in Flow and Sharkfin
  hold targets), otherwise 422; existing agents are not checked
- `GET /v1/agents/:id` — get agent with role assignments
- `PUT /v1/agents/:id` — update agent
- `DELETE /v1/agents/:id` — delete the agent with its Nexus VM and credentials (see
  [Deleting an agent](#deleting-an-agent-migration-073)). 409 while it has tasks or is being woken, replaced or switched,
  or while Nexus moves its VM; 502 with `"code": "nexus_unreachable"` when Nexus does not answer. `?force=true` then
  deletes it anyway and needs `agent:manage` on all teams
- `PUT /v1/agents/:id/roles` — set role assignments (with priorities)
- `POST /v1/agents/claim` — atomically claim a free agent for a workflow (returns agent or 409 on pool exhaustion)
- `POST /v1/agents/:id/release` — release a claim (CAS on `workflow_id`)
- `POST /v1/agents/:id/renew` — renew a claim's lease (CAS on `workflow_id`)

### Agent Replacement and Switch

Changes need the same rights as the agent's profile: `agent:manage`, or `agent:configure` for the agent's lead. An
agent can never do them to itself (see **No self-change**).

- `PUT /v1/agents/:id/switch` — `{"enabled": false, "now"?: true}` or `{"enabled": true}`; returns the agent (202) at
  once. `now` stops it without waiting for its turn, also when it is already waiting. 503 when Nexus is not
  configured, 422 without a `nexus_vm_id` or when the VM must not be stopped
- `POST /v1/agents/:id/replace` — queue a replacement (202); an already pending one is returned. 503 when Nexus is
  not configured, 422 without a `nexus_vm_id`, 409 while the agent is switched off
- `GET /v1/agents/:id/replacements` — `{available, lock?, replacements}`, newest first (`?limit=`, also `agent:read`)
- `POST /v1/agents/:id/replacement-lock` — acquire or renew the lock: `{holder?, reason?, ttl_seconds?}` (30 to 7200,
  default 600). The stored holder is `<caller>` or `<caller>/<holder>`. 409 with `holder` and `expires_at` while
  someone else holds it
- `DELETE /v1/agents/:id/replacement-lock` — release it (`?holder=`; `?force=true` releases anyone's and needs
  `agent:manage`)
- `POST /v1/agents/:id/recover` — automatic recovery to the last verified image and own profile. Hive queues a
  `recovery` replacement (202, `{action: "queued", revert_image, revert_profile, target_image, replacement}`) only
  when Nexus reports `health.gave_up` and Adjutant `unhealthy_reason: start_failed`, at most once per change of image
  and profile; otherwise 200 with `{action: "skipped" | "noop", reason}`. A recovery skips the drain, does not wait
  for another lock holder and never rolls back. 503 without Nexus, 422 when the VM is missing or not the agent's
- `PUT /v1/agents/:id/verified-state` — `{image?, source?}`: record the agent's verified image (omitted: the one Nexus
  reports) with its current own profile; for rollout tools that change images themselves. Without it, recovery
  leaves an image swapped from outside alone (`unmanaged_image`)
- `GET /v1/agents/:id/verified-state` — the verified state (404 while none is recorded; also `agent:read`). Stored in
  `agent_verified_states`: image, `last_managed_image`, keyless own profile spec, its hash and revision, source,
  actor and the last recovery key; never secrets or VM environment

### Account Rollouts

Starting, previewing and changing a rollout need `agent:manage` on the team of every agent it covers; reading needs
`agent:read` or `agent:manage`. `{id}` may be `active`.

- `POST /v1/account-rollouts` — `{agents?: [id|name] | team_id? (ID or name) | all?: true, exclude?, account, model?,
  preset?, dry_run?, confirm_all_agents?}`; returns `{preview, rollout?}`: 200 for `dry_run`, 201 when started. 409
  while another rollout is active, 422 for an unknown account, model or preset, without a default model, or without
  the confirmation the preview asks for
- `GET /v1/account-rollouts` (`?limit=`, newest first, without agents), `GET /v1/account-rollouts/{id}` — `switched`
  of `total` plus each agent's status and reason; an agent skipped because of a hold also has `hold_check` and, when
  known, `hold_id` (see Holds); a pending agent has `to_revision` and `pending_since`
- `POST /v1/account-rollouts/{id}/pause|resume|cancel`, `POST /v1/account-rollouts/{id}/skip/{agent}` — 409 when the
  rollout or agent is not in a state that allows it

### Auto Switch

Lets Flow move agents to another account by itself when an account resets. Built on account rollouts; the setting is
described under Worker Profiles. Both calls need `agent:auto-switch` (or `agent:manage`) on the team of every agent
and only cover agents whose profile has `auto_switch.enabled`.

- `GET /v1/auto-switch/agents` — `{agents: [{id, name, account, model, switching, accounts: [{account, model, usable,
  reason?}]}]}`: every opted-in agent (of teams the caller holds the permission for); `account` and `model` are the
  current effective ones, `switching` says an unfinished rollout includes the agent, `accounts` is the agent's list,
  best first (`model` empty when none is listed). `usable` is false when the profile does not resolve on that account,
  the account is unknown, or the credential preflight (`replace.Service.PreflightCredential`) refuses: the
  credential_ref is not mounted in the agent's running VM and Hive cannot attach it. `reason` is a note for people:
  when `usable` is false it says why; when true it may say something about the account (such as `already on <account>
  with <model>` for the one the agent is on)
- `POST /v1/auto-switch {account, model?, agents: [id|name]}` — starts ONE account rollout with exactly those agents
  (no confirmation flag): drain, replace the VM, verify, give the old profile back on failure. Agents without a VM of
  their own get the profile and wait as `pending` until their applied-profile report verifies it (see Account
  Rollouts); they keep the new profile on failure. 201 `{id}`; the
  rollout's actor is the caller. 409 while another rollout is active (checked first); 422 when an agent has not got
  the setting on, or does not list the account (with that exact model, if `model` is given; without `model` the model
  the agents list for the account is used when they agree), or no agent needs a switch. It never asks for the
  all-on-one-account confirmation: the agents opted in, and the rollout records it as confirmed; 403 without the permission for the team of every agent
- **Auto rollouts** (`account_rollouts.auto`, migration 045) show `scope: "auto"`. They never pause: a failed agent
  gets its old profile back, has status `failed` with a `reason`, and the rollout goes on with the next agent and
  ends `done`. Normal rollouts pause as before. `agent:auto-switch` allows `GET /v1/account-rollouts/{id}` for them
  (state and `agents[].status`: `switched` or `updated` moved; `pending` has the new profile and waits for its next
  turn; `failed`, `skipped`, `cancelled` did not, except a `failed` agent that was `pending`, which keeps the new profile) and nothing
  else: not the list, pause, resume, skip or cancel

### Tool Sets

Reading needs `agent:read` or `agent:manage`; changes need `agent:manage` across all teams, as does an agent's `tool_set`
in `POST /v1/agents` and `PUT /v1/agents/:id` (omit it to keep it, `""` clears it).

- `GET /v1/tool-sets`, `GET /v1/tool-sets/:name` — the content, `revision` and the current `images`:
  `{runtime, node_id, image, set_revision, reported_by, reported_at}`
- `PUT /v1/tool-sets/:name` — create or replace: `{description?, packages?, binaries?, env?, checks?}`
- `DELETE /v1/tool-sets/:name` — 409 while an agent refers to it
- `POST /v1/tool-sets/:name/images` — report an image: `{runtime, node_id, image, set_revision}`; returns
  `{image, queued: [{agent_id, replacement_id}], skipped: [{agent_id, reason}]}`. 422 when the image is not on the node
  or the set never had that revision, 409 when the image belongs to another set or runtime or is among the runtime images,
  503 without Nexus or when it cannot be reached

### Tool Accounts

Managing accounts and grants needs `agent:manage` across all teams. An agent reads its own bindings with `role:read`,
`agent:read` or `agent:manage` on its team; another caller needs `agent:manage` on the agent's team.

- `GET /v1/tool-accounts`, `GET /v1/tool-accounts/:id` — `{id, tool, name, description, credential_source: {kind, ref},
  created_at, updated_at}`
- `POST /v1/tool-accounts` — `{tool, name, description?, credential_source}`; 201 with the new ID, 409 when the name
  is taken, 422 for a bad tool, name or credential source
- `PATCH /v1/tool-accounts/:id` — `{name?, description?, credential_source?}`
- `DELETE /v1/tool-accounts/:id` — also deletes its grants
- `GET /v1/tool-accounts/:id/grants` — `[{tool_account_id, agent_id, granted_by, granted_at}]`
- `PUT /v1/tool-accounts/:id/grants/:agent_id` — grant (granting again keeps the first grant); 404 without the account
  or agent
- `DELETE /v1/tool-accounts/:id/grants/:agent_id` — revoke; 404 when there is no grant
- `GET /v1/agents/me/tool-bindings`, `GET /v1/agents/:id/tool-bindings` — `{bindings: [{tool, tool_account_id,
  credential_source}]}`, empty without a grant

### Tasks

- `GET /v1/teams/:id/tasks` — list team's tasks
- `POST /v1/tasks` — create task
- `GET /v1/tasks/:id` — get task
- `PUT /v1/tasks/:id` — update task
- `DELETE /v1/tasks/:id` — delete task

### Permissions

- `GET /v1/agents/:id/permissions` — list agent's permissions
- `PUT /v1/agents/:id/permissions` — set agent's permissions

### Health

- `GET /v1/health` — health check (200 healthy, 218 degraded, 503 unhealthy)

## MCP Tools

Tools exposed to agents via the MCP bridge. The tool list is dynamically
filtered per-session based on the agent's resolved permissions — agents only
see tools they have access to.

Agent identity comes from the mTLS client certificate SAN label/CN, the `hvk_` API key principal, or an OIDC JWT that carries the agent claim (`preferred_username`, then `sub`), resolved to an agent record by `agents.id`. An OIDC token without the agent claim is a person: its MCP session has no agent and every agent tool fails.

| Tool | Description | Permission |
|---|---|---|
| `get_provisioning` | Get composed role docs + memory (hierarchical) | `role:read` + `memory:read` |
| `list_memory` | List memory docs at a `level` (default: own) | `memory:read` |
| `get_memory` | Get a specific memory doc, at any level | `memory:read` |
| `create_memory` | Create a memory doc at a `level` (default: own) | `memory:write` |
| `update_memory` | Update a memory doc, at any level | `memory:write` |
| `delete_memory` | Delete a memory doc, at any level | `memory:write` |
| `list_document_attachments` | List the files attached to a memory or role doc | `memory:read` |
| `get_document_attachment` | Get an attached file (at most 2 MiB) | `memory:read` |
| `upload_document_attachment` | Attach a file to a doc | `memory:write` |
| `delete_document_attachment` | Delete an attached file | `memory:write` |
| `review_memory` | Memory of a level with the levels below it (see Memory reviews) | `memory:read` |
| `mark_memory` | Set `given_by` / `promoted_from` on a memory doc | `memory:write` |
| `list_tasks` | List team tasks | `task:read` |
| `get_task` | Get a specific task | `task:read` |
| `create_task` | Create a task | `task:write` |
| `update_task` | Update task status/details | `task:write` |
| `delete_task` | Delete a task | `task:write` |

`list_memory` and `create_memory` take `level` (`org`, `team`, `project` or
`agent`, the default) and, for `team` and `project`, `team` or `project` (ID or
name; default or `me`: the agent's own). On top of the tool's permission, shared
memory is subject to exactly the REST rules of its level (`authorizeDocument`):
everyone registered reads organization memory, except agents of teams without
it, and only `agent:manage` across
all teams changes it; team memory follows the team memory rules; a project's
memory is read by its team and its agents and changed by its agents and
`agent:manage` holders on its team. Agent memory is only ever the caller's own.
Documents the caller may not read are reported as not found.

Cross-team management tools (for agents with `team:manage` or `role:write`
scoped to other teams) are deferred to a future design iteration. v1 focuses
on self-service provisioning and task management.

## Authentication & Policy

### Main Listener (OIDC Bearer JWT)

Human operators and OIDC clients present `Authorization: Bearer <jwt>` validated via `coreos/go-oidc/v3` against `--oidc-issuer`, with disk-cached discovery and JWKS (`--jwks-cache-file`; off by default with PostgreSQL outside local mode) so Hive stays operational during IdP outages. Claims prefer `preferred_username`, then `sub`, and read coarse groups from `--oidc-groups-claim` (default `"groups"`).

**People and agents.** An OIDC token is a person (`auth_method` `oidc`) unless it carries the agent claim set by `--oidc-agent-claim` as `claim=value` (default `type=agent`, as in Sharkfin; a list claim must contain the value; empty turns OIDC agents off). A token with the claim is an agent (`auth_method` `oidc_agent`): it resolves to the agent record named by its username, `agent:` policy principals match it and `user:` principals do not, like mTLS and API key callers. A person never acts as an agent, even one named like them:

- A person whose `preferred_username` (or fallback username) equals an agent ID loses that username for the request: Hive knows them by their `sub` alone, so bare policy principals, bootstrap admins and every name-based lookup see the `sub`, never the agent's name. Hive logs a warning; the fix is to rename the account in the identity provider.
- A person whose `sub` equals an agent ID is refused (401).
- `GET /v1/agents/me`, `/v1/agents/me/provisioning` and `/v1/agents/me/handoff` answer 404 to people, and `PUT /v1/agents/me/applied-profile` 403.

Agent IDs are checked against the agent table on every person's request; if that lookup fails the request gets 503.

With `--oidc-jwks-url`, Hive fetches the keys from that URL and never contacts the issuer. `--local-mode` sets up a new database from Pylon's seed file. See [local-mode.md](local-mode.md).

### Dedicated mTLS Listener (Agents & Services)

Agents and service callers connect to `--mtls-addr` presenting client certificates signed by `--mtls-client-ca`. When `--mtls-san-suffix` is set, Hive extracts the single-label DNS SAN under that suffix as the canonical agent ID (falling back to `Subject.CommonName` when unset). Server cert/key and client CA bundle reload dynamically on disk changes.

### HuJSON Policy (`--policy-file`)

When `--policy-file` is configured, Hive parses `"groups"` and `"hive"` rules from a shared or dedicated HuJSON policy file (ignoring unknown top-level keys owned by sibling services), merges OIDC token groups with policy `"groups"`, hot-reloads on parent-directory `fsnotify` events and `SIGHUP`, and enforces default-deny authorization across both REST and MCP. `hive policy check <policy-file> [tests-file]` validates policies offline.

**Shared bundles and privileged scope (`workfort.policy.v1`).** Central bundle assignments and bundle grants may carry a scope; Hive's only scope key is `team`, with the values `*` (every team, global checks included), `self` (the caller's own team) and `team:<pattern>` (a team whose ID or slug matches). Global-only permissions (`policy:manage`, `policy:admin`, `directory:read`, `combine:policy:*`, `combine:repo:forge_admin`, `combine:agent-key:manage`, and `policy:admin` and `policy:manage` of every service) come only from unscoped assignments and grants; Hive's other capabilities may be limited to a team. A bundle is privileged, so that only `policy:admin` may change or assign it, when it makes its holder a super-admin of a service: `hive:policy:admin`, and the names of `--privileged-permissions` (by default `nexus:policy:admin`, `sharkfin:policy:admin`, `flow:policy:super_admin`, `allot:policy:admin` and `*:policy:super_admin`; `combine:policy:admin` is Combine's admin tier, so it is not one of them). `*:policy:admin` is privileged as well, since it includes Hive's. Separately from that, a wildcard resource (`hive:*:manage`) never gives `policy:admin`, `policy:manage`, `agent:manage`, `agent:wake`, `role:lock`, `profile:resolve`, `history:purge`, `device:use`, `directory:read`, `project:lead:manage`, or `role:write` unless the grant or assignment is limited to a named team (`self` or `team:<slug>` without globs): a bundle must name them, and `policy:manage` may do so for all but `policy:admin`. Following policy v1 (Proto v0.30.1), a scope whose every value is `*` (`{"team": "*"}`) matches every resource and counts as unscoped, so it keeps global-only permissions; any other value, including `self` and the pattern `team:*`, is scoped. The same rule (`domain.IsUnscoped`) decides evaluation, bundle grant validation, the store's privileged-bundle assignment checks and revision rollback validation.

**Admin tiers.** Global `policy:manage` (a rule with `team: "*"`, or an unscoped grant of `hive:policy:manage` or `*:policy:manage` in an unscoped assignment) authorizes every known Hive capability except `policy:admin` and the explicit-only ones (`provisioning:delegate`, `agent:worker-enroll`), globally and on every team. Global `policy:admin` authorizes every one except the explicit-only ones, like `*`. The check goes by `KnownCapabilities`, not by a list of its own (`policy.AdminTierCovers`), so a capability added in a later version is covered without a policy change. The scopes of an API key follow the same rule: `policy:manage`, `policy:admin` and `*` let the key use what the tier includes, as far as its principal holds it, and any other scope only itself. A `policy:manage` limited to a team, and wildcard resources (`*:*:manage`), make nobody an admin. `policy:manage` never counts as `policy:admin`, so the only thing an admin can't do is grant, change or revoke super-admin rights.

**Version check on bundle saves.** The bundles revision (one counter for all bundles and central assignments, the same one revision history uses) is the version. `GET /v1/policy/bundles` and `/v1/policy/assignments` return it as `revision` in the body and as `ETag: "<rev>"`; the single-item gets and the create and replace answers return it as `revision` too, and every get and write in `ETag` and `X-Bundles-Revision`. Bundle and assignment writes (`POST`/`PUT`/`DELETE` under `/v1/policy/bundles` and `/v1/policy/assignments`) and `POST /v1/policy/bundles/rollback` accept `If-Match: "<rev>"`. Create and replace bodies are `workfort.policy.v1` `CreateBundleRequest`, `UpdateBundleRequest`, `CreateBundleAssignmentRequest` and `UpdateBundleAssignmentRequest` (Proto v0.43.0), whose optional `base_revision` (a JSON string or number) means the same as `If-Match`; when both are set and differ the write is refused with `400` (rollback, older, with `422`). A `base_revision` below 1 is never current and gets `409` like a stale one (it never means no check). A `revision` read with GET and sent back is ignored, so a read item saves back unchanged. The store compares it with the current revision inside the write's transaction, which holds the revision row, so racing saves serialize and exactly one of them wins; the others get `409` with the current revision in `ETag`, `X-Bundles-Revision` and the error detail's `value`, and nothing is saved. Without `If-Match` (or with `*`) writes save unconditionally as before. The CLI passes it with `--base-revision`; the Go client with `client.IfBundlesRevision`.

**Can this caller save a bundle?** Bundle listings and reads (`GET /v1/policy/bundles`, `GET /v1/policy/bundles/{name}`, `GET /v1/policy/shared/bundles`) and the write responses carry the caller's `can_replace` on each bundle; the listings also carry `can_create`. The names and meaning follow `workfort.policy.v1`, and a false value is left out, as in ProtoJSON. Hive works them out once per request with the check the writes run: `policy:manage` or `policy:admin` held globally (API key scopes included) gives `can_create` and `can_replace` on ordinary bundles, whoever they are assigned to, and privileged bundles also need `policy:admin`. Assignments of a privileged bundle need `policy:admin` too, and so does a rollback that changes a privileged bundle or an assignment of one. Hive's bundles belong to no team, so a team-scoped `policy:manage` (`self` or `team:<pattern>`) gives neither, just as the writes refuse it; a `{"team": "*"}` scope counts as unscoped. The shared response's `version` doesn't cover these fields, so it stays the same for every caller.

### MCP Session Lifecycle

One `mcp-bridge` process = one session. The bridge forwards stdio JSON-RPC to `POST /mcp` over mTLS (`--client-cert`/`--client-key`/`--ca-cert`) or Bearer credentials (`--token-file`/`--credentials-file`, `HIVE_TOKEN`/`HIVE_TOKEN_FILE`/`HIVE_CREDENTIALS_FILE`, or `.hive/identities/<name>`). The MCP library (`mcp-go`) manages session IDs via the `Mcp-Session-Id` HTTP header automatically.

### Bash-First CLI & Embedded Skills

All REST/provisioning resources are exposed directly as self-documenting Cobra subcommands (`hive get-provisioning`, `hive health`, `hive teams`, `hive roles`, `hive docs`, `hive memory`, `hive handoff`, `hive tasks`, `hive agents`, `hive pool`) supporting `--json` output, `--content-file -` / `--description-file -` stdin piping, and `.hive/` / `HIVE_*` / mTLS zero-`argv` authentication without opening `$XDG_STATE_HOME/hive/debug.log` on read-only containers. Embedded usage guides (`hive-agent-quickstart`, `hive-operator-guide`) are compiled into the binary via `//go:embed` and inspected with `hive skills list` / `hive skills show <name>`.

### Scope Micro-UI & `/ui/health` (`-tags ui`)

`GET /ui/health` returns `{name: "hive", label: "Hive", route: "/hive", display: "nav", setup_mode: false, admin_only: false, ws_paths: [], notification_path: null, version, ui_hash}` (with `"ui_hash"` a deterministic 16-hex SHA-256 of embedded UI assets, omitted on headless builds) and `Cache-Control: no-cache`, returning HTTP `267` on headless binaries (`!ui`) and HTTP `200` when built with `-tags ui` (`web/embed_ui.go`). The SolidJS + `@voidable/ui` `0.82.1` + `@module-federation/vite` remote in `web/` exposes `./index` (`{manifest, mount, unmount}`) via `/ui/remoteEntry.js` (`Cache-Control: no-cache`) and responds to `workfort:deep-link` navigation events. While any editor or dialog is open, the remote sets `data-wf-busy="true"` on its mount root, so that the host does not reload it and lose unsaved work (`web/src/busy.ts`).

## Health Service

Global health registry that tracks warnings and errors. Checked at daemon boot
and periodically thereafter.

### Boot-Time Checks

- **Role depth audit** — query all role chains, warn if any exceed
  `max_role_depth`
- **Database connectivity** — verify store is reachable

### Health Statuses

- `healthy` — all checks pass
- `degraded` — warnings present (e.g., deep role chains)
- `unhealthy` — critical failures (e.g., database unreachable)

## Prometheus Metrics

Hive serves `GET /metrics` on a listener of its own, never on the API listeners.
It is off by default. Set an address to turn it on:

- flag `--metrics-listen-addr`
- env `HIVE_METRICS_LISTEN_ADDR`
- config file `metrics.listen_addr`

The listener has no authentication or TLS, so bind it to localhost or a private
address that only the scraper reaches (e.g. `127.0.0.1:9464`). If Hive cannot
listen there, it exits.

| Metric | Type | Meaning |
|---|---|---|
| `hive_build_info{version}` | gauge | Always 1 |
| `hive_up` | gauge | Always 1 while the daemon runs |
| `hive_database_up` | gauge | 1 if the database answered a ping during the scrape, else 0 |
| `hive_database_ping_duration_seconds` | gauge | Duration of that ping |
| `hive_health_status` | gauge | Health service: 0 healthy, 1 degraded, 2 unhealthy. Its database check runs every 30s, so it can lag behind `hive_database_up` |
| `hive_http_requests_total{route,method,code}` | counter | API requests, on both API listeners |
| `hive_http_request_duration_seconds{route}` | histogram | API request duration. Event streams on `/mcp` count for as long as they are open |
| `hive_provisioning_requests_total{result}` | counter | Provisioning resolutions over REST and MCP, `ok` or `error`. Requests refused before that are not counted |
| `hive_agent_leases_active` | gauge | Agents with an unexpired lease |
| `hive_lease_sweeper_runs_total{result}` | counter | Lease sweeper runs, `ok` or `error` |
| `hive_agent_leases_expired_total` | counter | Expired leases the sweeper released |
| `hive_replacement_queue_depth` | gauge | Unfinished agent replacements, including the one in progress |
| `hive_replacement_failures_total` | counter | Replacements that ended as `failed`, including those rolled back |
| `hive_authz_denials_total{capability}` | counter | REST requests answered `403` and MCP tool calls refused for a missing capability |

- `route` is the route template (`/v1/agents/{id}`), or `unmatched`. Unknown
  methods are `other`. Raw paths and IDs never become labels.
- `capability` is the first one the request lacked when several would do, and
  `other` for refusals that are not about a capability. Tools hidden from
  `tools/list`, and REST documents reported as `404` because the caller may not
  read them, are not denials.
- Counters start at 0 when the daemon starts.
- When the database does not answer, the lease and queue gauges are missing
  instead of 0.

Suggested alerts:

```promql
hive_database_up == 0
hive_health_status == 2
sum(rate(hive_http_requests_total{code=~"5..",route!="/v1/health"}[5m]))
  / sum(rate(hive_http_requests_total{route!="/v1/health"}[5m])) > 0.05
```

`/v1/health` is left out of the 5xx rate because it answers `503` while Hive is
unhealthy, which the second alert covers.

## Project Layout

```
hive/
├── main.go
├── go.mod                        # github.com/Work-Fort/Hive
├── cmd/
│   ├── root.go
│   ├── daemon/
│   │   └── daemon.go
│   └── mcpbridge/
│       └── mcp_bridge.go
├── client/                       # PUBLIC Go HTTP client (zero internal imports)
│   ├── client.go                 # Client struct, New(), Option funcs
│   ├── errors.go                 # APIError, sentinel errors
│   ├── teams.go                  # Team operations
│   ├── roles.go                  # Role operations
│   ├── agents.go                 # Agent operations
│   ├── documents.go              # Document operations
│   ├── tasks.go                  # Task operations
│   └── permissions.go            # Permission operations
├── pkg/embed/                    # PUBLIC Go module that runs Hive in another process
├── internal/
│   ├── boot/                     # Startup steps shared by cmd/daemon and pkg/embed
│   ├── config/                   # Viper + XDG paths
│   ├── domain/
│   │   ├── types.go              # Team, Role, Agent, Document, Task, Permission
│   │   └── ports.go              # Store interfaces (hexagonal ports)
│   ├── daemon/
│   │   ├── server.go             # HTTP server setup, REST + MCP routing
│   │   ├── rest.go               # REST API handlers
│   │   ├── mcp_server.go         # MCP tool registration + session-aware filtering
│   │   ├── mcp_tools.go          # Tool definitions
│   │   ├── provisioning.go       # Role composition + document resolution logic
│   │   ├── session.go            # Agent session management
│   │   └── health.go             # Health service + checks
│   ├── metrics/                  # Prometheus metrics
│   ├── replace/                  # Agent replacement and switch state machines
│   └── infra/
│       ├── open.go               # DSN → Store router
│       ├── nexus/                # Nexus client: fixed drain commands, stop, start, image, env
│       ├── sqlite/
│       │   ├── store.go
│       │   ├── teams.go, roles.go, agents.go
│       │   ├── documents.go, tasks.go, permissions.go
│       │   └── migrations/
│       └── postgres/
│           └── [mirrors sqlite]
├── tests/e2e/                    # Separate Go module, black-box tests
├── docs/
└── mise.toml
```

### Package Visibility

- `client/` — public, importable as `github.com/Work-Fort/Hive/client`. Defines
  its own response types mirroring API JSON shapes. Zero dependency on `internal/`.
- `pkg/embed` — public, importable as `github.com/Work-Fort/Hive/pkg/embed`. See
  *Embedding*.
- `internal/` — private, Go compiler enforces no external imports. Contains
  domain logic, infrastructure adapters, daemon, and config.
- `cmd/` — CLI wiring only, delegates to `internal/`.

## OpenAPI

The REST API is documented with an OpenAPI 3.1 spec generated at runtime by
[Huma v2](https://huma.rocks/) (`github.com/danielgtaylor/huma/v2`). This
follows the same pattern used in Nexus.

### Library Choice

Huma v2 with the `humago` adapter for Go's stdlib `net/http`. Huma generates
the OpenAPI spec from typed Go structs at startup — no code generation step,
no YAML files to maintain. Input structs use `doc:` tags for field descriptions,
`path:`/`query:` tags for parameter binding.

### Endpoints

- `GET /openapi` — OpenAPI 3.1 JSON spec (served by Huma automatically)
- `GET /docs` — Interactive Swagger UI documentation (served by Huma)

Both endpoints are unauthenticated — they sit outside the OIDC/mTLS auth middleware.

### Handler Pattern

All REST handlers migrate from `func(w http.ResponseWriter, r *http.Request)`
to Huma's typed handler pattern:

```go
huma.Register(api, huma.Operation{
    OperationID: "create-team",
    Method:      http.MethodPost,
    Path:        "/v1/teams",
    Summary:     "Create a team",
    Tags:        []string{"Teams"},
}, func(ctx context.Context, input *CreateTeamInput) (*TeamOutput, error) {
    // ...
})
```

### Exceptions

Two route groups stay as raw `HandleFunc` registrations on the mux:

- **Health** (`GET /v1/health`) — returns conditional status codes
  (200/218/503) from a single handler, which Huma operations don't support.
- **MCP** (`/mcp`) — JSON-RPC 2.0, not REST. Handled by mcp-go.

### Error Mapping

Domain errors map to Huma errors via `huma.NewError()`, replacing the manual
`writeError` helper. Same status code mapping as before (404, 409, 422, 500).

## Deployment

Systemd user service:

- Binary: `~/.local/bin/hive`
- Service: `~/.config/systemd/user/hive.service`
- Database: `~/.local/state/hive/hive.db` (SQLite default)
- Config: `~/.config/hive/config.yaml`
- Logs: `$XDG_STATE_HOME/hive/debug.log`

With PostgreSQL (`--db postgres://...`) and without `--local-mode`, the daemon
is stateless: it creates no directories, logs to stderr instead of `debug.log`,
and keeps the OIDC signing keys only in memory unless `--jwks-cache-file` is set.
`--attachment-storage fs` then needs `--attachment-dir`.

## Embedding

`pkg/embed` runs Hive inside another Go program, for the single-binary Fort:

```go
m, err := embed.Start(ctx, embed.Config{DatabaseDSN: dsn, DataDir: dir, BootstrapAdmins: admins})
// ...
mux.Handle(m.Prefix()+"/", http.StripPrefix(m.Prefix(), m.Handler()))
// ...
err = m.Close(shutdownCtx) // before or while the http.Server shuts down
```

With PostgreSQL and without `LocalMode`, the module ignores `DataDir` and writes
nothing to the local disk unless `JWKSCacheFile` or `AttachmentDir` is set. `NoLocalDisk: true`
makes `Start` refuse every setting that could write there.
`TestCloudModeZeroHostDisk` checks this with read-only directories.

- It opens no listeners, handles no signals and reads no flags, environment
  variables or config files. Several modules can run in one process, each with a
  database of its own.
- `Handler` authenticates with OIDC tokens and API keys. `MTLSHandler` is for
  client certificates and has to be served with `MTLSTLSConfig`.
  `MetricsHandler` has no authentication; keep it off public listeners.
- `Close` refuses new requests (503), ends event streams, waits for requests and
  background work, and closes the database. It stops waiting when its context
  ends.
- `Logger` gets the module's lifecycle messages. Hive's services still log to the
  default logger of `charmbracelet/log`, which the module does not change.
- Agent replacement through Nexus, certificate enrollment and `--policy-file` are
  only in the standalone daemon. Persistent agents wake in local mode only,
  through Flow's runtime that the seed names.
- `FlowURL` turns on hold lookups, with the bearer token in `FlowTokenFile`. The
  `flow_holds` health check first runs during `Start`, so it reports an error
  until its next run (30 s) if Flow does not serve yet.

## Model issues

`GET /v1/model-issues` lists every account and model that is no longer offered
(`unavailable`: a complete report left it out; `hidden`: a hidden preset matches
it, `unavailable` wins when both apply) and that an agent's own profile or a
team's default profile uses. An entry has `id` (derived from account, model and
`since`, so it stays while the model is not offered and is new after it came
back and was dropped again), `since` (the earlier time when both apply; presets
carry `hidden_since`, set when `hidden` is switched on and cleared when it is
switched off), the `teams` that use it as default with `inheriting_agents`, and
the `agents` whose own profile selects it. The answer is always 200 with an empty
list when there is no issue; any failure is an error. `agent:manage`,
`agent:configure` or `agent:read` on a team shows that team; a global
`profile:resolve` shows all teams. With `--public-url` (`HIVE_PUBLIC_URL`, the
address at which a person opens Hive's pages) each entry has `url`, which opens
the filtered list at `<public-url>/model-issues/<id>`. Flow reads the endpoint
and posts the Sharkfin notices; Hive sends no messages. A notice carries the
issue's bare ID (`mi_` plus 16 hex digits), which `POST /v1/refs` resolves next
to `doc_` IDs (same 100-ID limit; unknown, malformed or unreadable IDs are left
out): `kind` `model_issue`, `title` the display name (or the model ID),
`subtitle` the account and who is affected (`claude-work · 3 agents, 1 team`,
agents with their own choice plus inheriting agents, counted over the teams the
caller may read), `status` `no longer offered` or `hidden`, `tone` `warning`, and
`url` `/hive/model-issues/<id>` (always this path, with or without
`--public-url`). Permissions are those of `GET /v1/model-issues`, but a caller
who may read no team gets no entry instead of a 403. A fixed issue no longer
resolves, so old messages show plain text. The issues are worked out at most once
per request, and not when it holds no `mi_` ID. CLI: `hive profile
issues [--json]` (the text form starts each issue with its `mi_` ID).

Links into Hive's pages: in Scope's native app the bare `mi_` ID is the link
(Scope resolves it through `POST /v1/refs` and opens `/hive/model-issues/<id>`
in the app); an `http(s)` link opens the system browser, and no URL scheme opens
the app on every platform, so `--public-url` stays a plain `http(s)` base. It
must point at a hosted Scope web shell (for example `https://<scope>/hive`):
Hive's own page under `/ui/` is no place for people. Its files are served
without sign-in, but the API takes only `Authorization: Bearer` (OIDC JWT or
`hvk_` API key) or mTLS, and the page has no way to get a token: it sends
cookies only and Hive keeps no browser session, so every call from it answers
401. Hence `/ui/` serves files only (deeper paths answer 404) and the page keeps
writing `/hive/...` routes.

## Delegated provisioning

Flow provisions a project with its agents for a person through
`/v1/provisioning/...` (`workfort.hive.v1` `project_provisioning.proto`). Hive
lists `workfort.common.v1.delegation` in the capabilities of `/ui/health`, and
`workfort.hive.v1.project_leads` for the project Leads below.
Refused calls answer a `workfort.common.v1.ProvisioningError`.

Every delegated call is checked again, also a replay:

1. The authenticated caller holds `provisioning:delegate` for the team, or has a
   [setup grant](#setup-grants-for-new-teams-migration-072) for the operation of the
   route on the team.
2. `actor_issuer` is exactly `--oidc-issuer`, and Hive has seen `actor_subject`
   sign in. Groups are those of the last sign-in.
3. The team exists, and a project or agent that the call names belongs to it.
4. The person has the rights that the ordinary route needs. Somebody who isn't a
   member of the team needs them for all teams.

`provisioning_operations` holds each call by (caller, issuer, subject, team,
operation, idempotency key) with a hash of the request and the original answer,
stored in the transaction that creates the resource. For a runtime the operation
and its drives are recorded before Nexus is called. Each drive has a key of its
own, so repeating a call whose outcome is unknown finds the first drive.

The limits of a provisioned runtime are flags and not in the database: no API call
may widen them. Root images, other networks and extra VM tags are never allowed.

**Conditional cleanup.** `projects` and `agents` have a `revision` and an
`ever_used` mark that never go back. Triggers keep them, so every write path
counts. `provisioning_links` records which agents ever belonged to a project or
reported to an agent; only the cleanup of an agent of the same run takes a row
back. An agent's cleanup checks all of this and sets `agents.cleanup_fence` in one
transaction. The fence refuses wakes, leases, memory and new reports. Then the
credentials are retired (`AgentEnrollments`), unused drives are removed, and the
agent goes. The same key resumes a cleanup that was interrupted.

### Deleting an agent (migration 073)

`DELETE /v1/agents/:id` (`agentDeleter`) works in this order:

1. Check the rights, tasks, replacements, the switch and the replacement lock. A
   refusal changes nothing.
2. Set the fence, in the same transaction: a row in `agent_delete_fences` with the
   exact node URL, VM ID, enrollments and drives, plus `agents.cleanup_fence`. From
   then on triggers refuse wakes, replacements, switches, leases and new uses of the
   agent. Its lease ends and its pending replacements are dropped.
3. Revoke its certificates at the CA and its local API key. What the CA can't do now
   goes on in the background; Hive refuses the credentials at once.
4. With a VM: find it on the agent's node, else through `--nexus-url`, and delete it.
   Then have the node retire the drive credentials. 404 counts as done. An agent
   without `nexus_vm_id` needs no call to Nexus.
5. Delete the record. The fence goes in the same transaction.

If step 4 fails, the agent stays fenced and the same call goes on with the targets of
the fence, whatever changed since. `force` skips step 4 only when Nexus gives no
answer or a server error, or when the VM belongs to another agent; the audit log says
what was skipped. Hive never deletes a drive here.

### Setup grants for new teams (migration 072)

`provisioning:delegate` has to be granted by hand for each team. A policy
administrator can instead opt in once per calling service and operation; Hive then
issues that permission by itself for teams created afterwards. Off by default. The
contract is Proto's `workfort.common.v1` `delegation_opt_in.proto`, which
`/ui/health` lists as `workfort.common.v1.delegation_opt_in`.

| Operation | Route under `/v1/provisioning` |
|---|---|
| `provisioning:delegate_preview` | `POST /preview` |
| `provisioning:delegate_project_create` | `POST /projects` |
| `provisioning:delegate_role_create` | `POST /roles` |
| `provisioning:delegate_agent_create` | `POST /agents` |
| `provisioning:delegate_agent_runtime` | `POST /agents/{id}/runtime` |
| `provisioning:delegate_agent_cleanup` | `POST /agents/{id}/conditional-delete` |
| `provisioning:delegate_project_cleanup` | `POST /projects/{id}/conditional-delete` |

The operation of a call comes from its route (`setupOperations`), never from the
body. None implies another, and none is a policy capability: they can't be put in a
rule or bundle. Creating teams, enrollment and policy administration are never
covered.

- **Rules** (`setup_grant_rules`) hold the cutoff: epoch, number and digest of the
  end of the [team creation history](#team-creation-history-migration-071), read in
  the transaction that enables the operation. Enabling one that is on keeps its
  cutoff; adding or enabling again takes a new one for that operation only.
- **Grants** (`setup_grants`) are one row per (service, operation, team ID), issued
  by the first call that needs it, after the person's rights were checked. Only a
  team with a higher number than the cutoff gets one, and only while the history at
  the cutoff is still the same. Otherwise Hive suspends the rule
  (`ProveSetupGrant`) and never moves the cutoff by itself. A team that doesn't exist
  is refused without suspending anything.
- **Stopping.** Disabling and suspending stop new grants only; issued ones work until
  they are revoked. A revoked row stays for good, so no retry or new rule brings the
  grant back. Rows of `policy_rules` are never touched.
- Issuing, disabling and revoking exclude each other through the row lock of
  `setup_grants_meta`. Issuing and enabling lock `directory_meta` first.

All refusals are `403 DELEGATION_DENIED`. A history that can't be read is `503`.

Routes under `/v1/policy/setup-grants`, for `policy:manage` and `policy:admin`. They also work with `--policy-file`, since the rules are not part of the
policy document:

- `GET /rules`, `POST /rules/enable` (needs `base_revision`, `409` when stale),
  `POST /rules/disable` (`base_revision` optional).
- `GET /grants` (filters, `include_revoked`, pages), `POST /grants/revoke`,
  `POST /grants/bulk-revoke` (needs `operations`, and either `team_ids` or
  `all_teams`; an enabled rule stays on). Revoking takes no revision.

`hive policy setup-grants` and the web UI's Policy page (hidden from callers with
neither) call all six. Both read the revision themselves.

### Agent enrollment (migration 063)

`POST /v1/provisioning/agents/{id}/enrollment` gives an agent its credential. The
preview's `enrollment_mode` says how:

| Mode | When | What happens |
|---|---|---|
| `HOST_CSR_ENROLL` | The CA answers, and Hive has verified the node | The node makes the key and the signing request |
| `LOCAL_API_KEY` | `--local-mode` | Hive writes an API key without privileged scopes to `<state dir>/agent-keys/<agent>.key` |
| `MANUAL` | Otherwise | The enrollment waits for a person. The agent is never `ready` |

**Certificates.** Hive sends the agent's node a token for one use, valid for 10
minutes, over a connection whose certificate names exactly the node of the wake spec.
The node makes the key, and sends the signing request to
`POST /v1/node-enrollment/sign` on the mTLS listener with its own enrollment
certificate. Hive has the CA sign (`CSRIssuer`, `internal/infra/stepca`) and never
sees the private key or has the CA's. Renewals go through
`POST /v1/node-enrollment/renew` and the same call of the CA, so that every renewal
checks the assignment again. Hive stores only the token's hash, and Flow never gets
the token.

**Nodes.** A node is known by its certificate and never by the `node_id` of a request.
Its certificate comes from the enrollment CA, has one configured name and is a client
certificate only, and its key is one of the node's pins. It opens the two routes above
and nothing else. A certificate that several nodes share is refused. No agent can be
created, and no certificate signed, with a name in the nodes' namespace.

**Pinned keys.** The CA alone doesn't bind a node's name to its key: step-ca's
`/1.0/rekey` gives the holder of a certificate one with the same name for any other
key, past the provisioner's template. So Hive accepts a node only with a key in
`--node-enrollment-spki-pins`. It checks this for every request, also on open
connections and resumed TLS sessions. A renewal with the same key keeps its pin, also
under a new intermediate CA. No two entries may have the same pin. The pins are
configuration only: they are not in the database, and no API call changes them. There
is no mode without pins. To replace a node's key, configure the old and the new pin,
switch the node, then remove the old one; each step is a restart of Hive.

**Names.** With `--mtls-san-suffix`, the common name and the only DNS name of an
agent's certificate are both `<agent id>.<suffix>`, because the CA's name policy covers
the common name too. Without it both are the agent ID. The principal is the agent ID in
either case. An enrollment keeps the names that it was made with.

**Unknown outcomes.** The token's use and the request to the CA are stored in one
transaction before the CA is called. If the answer is lost, the same request looks
the operation up. step-ca can't do that, so the enrollment becomes `UNKNOWN_OUTCOME`:
Hive asks for no other certificate until an operator reconciles it or the
certificate would have expired.

**Ending.** Revocation, deletion and conditional cleanup first fence the enrollment
in their transaction: no renewal, and Hive itself refuses the certificates, also on
open connections. Then Hive revokes them at the CA and has the node retire its copy,
and repeats that every minute until it works. step-ca's revocation doesn't reach
services that already trust the certificate. So the agent stays blocked
(`reactivation_blocked`: no wake, enrollment, switching on, replacement, or new agent
with the ID) until every certificate is revoked or expired and the sessions are
closed. `--agent-session-grace` sets when they are, or an operator confirms it.

`hive admin enrollment list|reconcile|sessions-closed` works on the database and has
no API counterpart. The nodes' CA file is read at the start only; restart Hive to
change it.

### Worker attempt enrollment (migration 064)

Flow runs ephemeral workers, several at a time for one agent. Each attempt gets a
certificate of its own (`workfort.hive.v1` `worker_enrollment.proto`), separate from
the agent's persistent enrollment above, whose rules stay as they are.

| Route | Who | What |
|---|---|---|
| `POST /v1/worker-enrollments` | `agent:worker-enroll` on the agent's team | Admit an attempt and have its node make a key |
| `POST /v1/worker-enrollments/{id}/status` | The caller that began it | State, and the certificate's fingerprint, serial and end |
| `POST /v1/worker-enrollments/{id}/retire` | The caller that began it | Close it and retire its one certificate |
| `GET`, `PUT /v1/agents/{id}/worker-pool-eligibility` | `agent:read`; `policy:manage` to change | Whether the agent is in the worker pool |

**Worker pool.** Only agents with `agents.worker_pool_eligible` get such certificates.
It is off by default. An agent with a wake spec or a super-admin can't join.
Hive checks the caller's right, the pool, the switch, the wake specs and the agent's
rights in the transaction that admits the attempt, and again in the one that starts
the signing.

**Lease.** Hive asks Flow for the attempt's lease (`GET /v1/worker-attempts/{id}/lease`,
`WorkerLeaseVerifier`, `internal/infra/flow`) before it admits the attempt, before the
CA signs, and before it hands the certificate out. Attempt, agent, lease generation,
node and drive must all match, and the lease must be active. Requests have no field for
an expiry: a certificate ends at the end of the lease or after
`--worker-ca-max-cert-ttl`, whichever is earlier. The lookup needs `--flow-url` with
`https` and a client certificate, and Flow's right to read leases. When Flow doesn't
answer, Hive signs nothing (503).

**Signing.** The node uses the same `POST /v1/node-enrollment/sign` with its token for
one use. The signing is bound to the enrollment, agent, attempt, generation, node, drive
and the fingerprint of the signing request. The same request gets the same certificate
again while the lease runs; any other is refused. There is no renewal. The names are the
agent's, as for persistent agents. Hive refuses a certificate with another key, name or
end, or one that isn't for client authentication only, and has it revoked.

**Isolation.** An attempt has at most one open enrollment, and a lease generation never
gets a second one. Attempts of the same agent don't affect each other: retiring one
revokes only its own serial and has the node retire only its drive.

**Ending.** Retiring closes admission in its transaction: nothing more is signed, and
Hive refuses the certificate from then on, also on open connections. The answer is
`RETIREMENT_PENDING`. In the background Hive revokes the certificate at the CA and has
the node retire the credential, and repeats that every minute until both have confirmed
(`RETIRED`). A certificate that has expired needs no revocation. If the attempt ends
while the CA signs, the certificate is recorded and revoked but never handed out. Hive
also closes enrollments that have expired, and pending ones whose lease has ended.

**Lost answers.** If the CA's answer is lost, the enrollment is `UNKNOWN_OUTCOME` and
Hive asks for no other certificate. Retiring it then waits until the certificate would
have expired. The records outlive the agent, and its ID can't be used again until its
workers' certificates have expired, also when they were revoked.

## Project Leads

A project Lead is an explicit assignment of one agent to one project
(`project_leads`, `workfort.hive.v1` `project_api.proto`). It is made only with
`PUT /v1/projects/{id}/leads` or with `is_project_lead` when an agent is
provisioned. Nothing is inferred from names, roles, `lead_id`, `agents.project` or
handle holders, and nothing that existed before was filled in. `is_lead` in the
principal directory is unrelated.

**Who.** Assigning needs `project:lead:manage` on the project's team. An agent can't
add itself, whatever its rights. A Lead must be an effective member of that team,
switched on, and not being removed.

**Editing.** `PUT` replaces the whole list and needs `expected_revision`, the
`revision` of the last answer: 409 when it isn't current, 400 when it is missing.
Removing everybody takes `clear_all`, because an empty and a missing list look the
same. The path takes only the ID (`prj_...`): a name could belong to another project
by now, with the same revision. `hive project leads get|set` does the same from the
CLI: `set` looks up the ID of a name, and the revision unless `--revision` gives it.

**Ending.** Switching the agent off, deleting or fencing it, or its leaving the team
ends its assignments in the same transaction, and moving a project ends all of the
project's. Undoing the change doesn't restore them. `projects.leads_revision` rises
with every change, and with every move also when there are no Leads. It never goes
down and is separate from `projects.revision`.

**Reading.** `lead_agent_ids` of the projects in `GET /v1/directory/teams`. Every
change of the Leads changes the ETag in the same transaction, so a service that
relies on them asks again with `If-None-Match` right before it acts.

**Cleanup.** Every successful `PUT` marks the project, and every agent it names, as
used for good, so conditional cleanup keeps them. A project that has a Lead is never
cleaned up. An assignment that the same run made and that ended with the cleanup of
its agent doesn't count.
