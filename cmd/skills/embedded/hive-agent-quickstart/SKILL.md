---
name: hive-agent-quickstart
description: Authenticate and operate Hive from Bash using zero-argv credentials, composed role provisioning, memory documents, restart handoffs, and team tasks.
---

# Hive Agent Quickstart

Hive is the team, role, memory, and task service. Drive it directly with `hive` subcommands from Bash (use `--json` when parsing output).

## 1. Authentication (Zero Secrets in `argv`)

Never pass raw tokens or API keys on the command line. Hive resolves credentials automatically in this order:

1. `--token-file <path>` / `--credentials-file <path>`
2. Environment variables: `HIVE_TOKEN`, `HIVE_TOKEN_FILE`, `HIVE_CREDENTIALS_FILE`
3. Workspace walk-up from the current directory: `.hive/config.yaml` (`url`, `identity`, optional `ca_cert`) paired with `.hive/identities/<name>` (`0600`)
4. XDG fallback: `~/.config/hive/config.yaml` and `~/.config/hive/identities/<name>`

For mutual TLS agents, set `HIVE_CLIENT_CERT`, `HIVE_CLIENT_KEY`, and `HIVE_CA_CERT` (plus `HIVE_URL`) instead of bearer credentials.

## 2. Session Startup

Fetch your composed roles, active pool lease, and organization, team, project and personal memory at the start of a session:

```bash
hive agents me --json
hive get-provisioning
hive get-provisioning --json
```

## 3. Agent Memory

Memory documents persist across sessions for your agent ID (omit `--agent` to default to the authenticated caller):

```bash
hive memory list --json
hive memory get <doc-id>
hive memory create --title "Workspace Notes" --content "Short note"
cat notes.md | hive memory create --title "Runbook" --content-file -
hive memory update <doc-id> --content-file ./updated.md
hive memory update <doc-id> --content-file ./updated.md --base-revision 12  # refused if the document changed since "Revision: 12" in hive memory get
hive memory delete <doc-id>
```

### Team memory

`--team` switches to the memory your team shares. Without a value (or with `me`) it means your own team. Every member can read it, and your team's documents appear under `## Team Memory` in `hive get-provisioning`. Changing it needs `team:memory:write` or `team:manage`:

```bash
hive memory list --team
hive memory get <doc-id>                         # works for agent and team documents
hive memory create --team --title "Conventions" --content-file ./conventions.md
hive memory update <doc-id> --team --content-file ./conventions.md
hive memory delete <doc-id> --team=<team-id>     # another team
```

Put only what every teammate should know there, and no secrets.

### Organization and project memory

`--org` is the memory every agent shares; only admins change it. `--project <name>` (or `--project me` for your own project, shown as `project` in `hive agents me`) is the memory of a project's agents; you can change your own project's memory. Both appear in `hive get-provisioning`, under `## Organization Memory` and `## Project Memory`:

```bash
hive memory list --org
hive memory list --project me
hive memory create --project me --title "Release Notes" --content-file ./notes.md
hive memory update <doc-id> --project me --content-file ./notes.md
```

### Reference documents and search

Large collections (bibles, research, scripts) can be stored with `--load reference`: they stay out of `hive get-provisioning`, which only counts them per level (`reference_counts`). Find them with `hive memory search` (title and content, every level you may read, best match first), then read one with `hive memory get`:

```bash
hive memory create --project me --load reference --title "Series bible" --content-file ./bible.md
hive memory update <doc-id> --load always          # provision it again
hive memory search "character arc" --level project
hive memory get <doc-id>
```

### Attached files

Files of any type (images, PDFs, data, scripts) can be attached to a document. `hive memory get` lists them under `Attachments:`, and the MCP tool `get_memory` under `attachments`; read the ones that matter for your task. The same commands exist under `hive docs`, and both work on every kind of document:

```bash
hive memory attachments list <doc-id>
hive memory attachments add <doc-id> ./diagram.png          # --name, --content-type to override
hive memory attachments get <doc-id> <att-id>               # writes ./<filename>; --force replaces a file
hive memory attachments get <doc-id> <att-id> -o -          # to stdout
hive memory attachments rm <doc-id> <att-id>
```

You may attach files where you may change the document. A file may have at most 10 MiB, and a document 50 files with 50 MiB in total. Attach no secrets. Over MCP: `list_document_attachments`, `get_document_attachment` (up to 2 MiB; use the CLI for larger files), `upload_document_attachment` and `delete_document_attachment`. Where files are in an object storage, the MCP tools can't transfer them: use the CLI.

## 4. Restart Handoff

You have one handoff slot for passing your active task to your next session. When you are told that a restart is coming, save your task, key decisions and exact next steps (max 32768 bytes, no secrets):

```bash
hive handoff set --content-file - <<'HANDOFF_EOF'
**Active task:** ...
**Key decisions:** ...
**Next steps:** ...
HANDOFF_EOF
```

Saving replaces the previous handoff. After the restart it appears under `## Pending Handoff` in `hive get-provisioning`: continue from it. Your runtime normally clears it once you have resumed.

`set` proves which session writes with the secret in `HIVE_HANDOFF_CONTEXT_REF`, which your runtime sets. Never print it or pass it as an argument. If `set` warns that there is no proof, your next session will not get the handoff. If Hive refuses the handoff (409 or 412), your access has changed since the session started or the proof is missing: discard the text, and don't save it again.

`clear` removes only the version that you read (`note_version`), so that a newer handoff stays:

```bash
hive handoff get --json
hive handoff clear --if-match <note_version>
```

## 5. Team Tasks

Team scope defaults to your own team when `--team` is omitted:

```bash
hive tasks list --status pending --json
hive tasks get <task-id>
hive tasks create --title "Investigate test failure" --description "Check CI logs"
hive tasks update <task-id> --status in_progress --agent "$(hive agents me --json | jq -r .ID)"
hive tasks update <task-id> --status completed
hive tasks update <task-id> --unassign
```

Run `hive <command> --help` for full flag and example details on any subcommand.
