---
name: hive-operator-guide
description: Administer Hive teams, role hierarchies, role documents, agents, pool leases, HuJSON policies, and hvk_ scoped API keys.
---

# Hive Operator Guide

Operators and orchestrators manage team topology, role inheritance, agent pool leases, policy rules, and `hvk_` credentials through the `hive` CLI.

## 1. Teams, Roles, and Role Documents

```bash
hive teams list --json
hive teams create engineering --json

hive roles create base-agent --json
hive roles create backend-engineer --parent <base-role-id> --json

cat standards.md | hive docs create --role <role-id> --title "Coding Standards" --content-file -
hive docs list --role <role-id>
```

## 2. Agents and Role Composition

```bash
hive agents create --id agent-eng-worker --name agent-eng-worker --team <team-id> --model claude-sonnet-4-6
hive agents set-roles agent-eng-worker --role <backend-role-id>:1 --role <base-role-id>:2
hive agents get agent-eng-worker --json
hive get-provisioning --agent agent-eng-worker --json
```

### Base prompt profiles

`base_prompts` are global guardrails prepended to the provisioning of every
matching agent, whether free or claimed. Each profile matches on
`provider_pattern` (inferred from the model: `anthropic`, `google`, `openai`),
`runtime_pattern` and `model_pattern`. Patterns are case-insensitive globs,
`|` separates alternatives, and an empty pattern matches everything. Matching
enabled profiles come back in `base_prompts` ordered by `priority` (lowest
first), then by name. Seeded profiles: `global-bounded-execution` (all agents)
and `team-lead-neon` (runtime `agy|antigravity*`: WorkFort-only dispatch).

```bash
hive base-prompts list
hive base-prompts get bp_team_lead_neon
hive base-prompts create opus-workers --model 'claude-opus-*' --priority 50 --content-file ./opus.md
hive base-prompts update bp_team_lead_neon --disable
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
