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

```bash
hive handoff get --json
hive handoff clear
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
