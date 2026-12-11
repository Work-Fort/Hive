# OIDC, mTLS, and HuJSON Policy Integration Design

**Goal:** Replace Passport authentication with generic OpenID Connect (OIDC) for people and a dedicated mutual-TLS (mTLS) listener for agents and services, paired with a hot-reloaded HuJSON policy file for fine-grained RBAC.

All deployment-specific values (OIDC issuer, CA bundles, SAN suffix, policy file path) are configurable via CLI flags, `HIVE_*` environment variables, or config YAML.

---

## 1. Authentication

### People — OIDC Bearer JWT (Main Listener)
- Configured via `--oidc-issuer`, `--oidc-client-id`, `--oidc-audiences`, `--oidc-groups-claim` (default `"groups"`), `--oidc-ca-cert`, and `--jwks-cache-file`.
- Uses `coreos/go-oidc/v3` + `go-jose/v4` with disk-cached discovery metadata and JWKS (`0600`), allowing Hive to validate tokens even when the IdP is temporarily unreachable.
- Canonical identity resolves `preferred_username` first, then `sub` (falling back to `username`/`email` only if both are empty).
- Coarse groups (such as `admin`, `human`, `agent-operations`, `agent-build` from LLDAP/IdP) are read from the configured `groups` claim.

### Agents & Services — Dedicated TLS 1.3 mTLS Listener
- Configured via `--mtls-addr`, `--mtls-cert`, `--mtls-key`, `--mtls-client-ca`, and `--mtls-san-suffix`.
- Separate listener from the OIDC endpoint so browsers are never prompted for client certificates and agent client CAs remain isolated.
- `MTLSReloader` dynamically reloads server cert/key and client CA bundle on disk changes via `GetConfigForClient`.
- `ExtractMTLSIdentity` verifies the client certificate chain and extracts the single-label DNS SAN under `--mtls-san-suffix` (falling back to `Subject.CommonName` if `--mtls-san-suffix` is empty). That canonical name is used as `agents.id`.

### Public Endpoints
`/v1/health`, `/openapi`, and `/docs*` bypass authentication middleware on both listeners.

---

## 2. Authorization (LLDAP Groups + HuJSON Policy File)

- **LLDAP / IdP:** Owns user identities and coarse groups, surfaced through the OIDC `groups` claim. Hive never queries LDAP directly.
- **HuJSON Policy File (`--policy-file`):**
  - Unknown top-level keys (e.g. `"channels"`, `"acls"` for sibling services in a shared `permissions.hujson`) are ignored, while `"groups"` and `"hive"` are validated strictly.
  - `"groups"` maps coarse group names to member lists (used for mTLS principals whose certs carry only their name, and for pre-LLDAP deployments); merged with OIDC token `groups`.
  - `"hive"` holds ordered rules:
    ```hujson
    {
      "groups": {
        "admin": ["alice"],
        "agent-operations": ["agent-alpha-claude"],
      },
      "hive": [
        {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
        {"team": "self", "principals": ["group:agent-operations"], "capabilities": ["role:read", "memory:read", "memory:write", "task:read", "task:write"]},
      ],
    }
    ```
  - `team: "self"` matches the caller's own team when the caller is an assigned agent; unassigned callers (`team == ""`) receive **no** team rights from `"self"`.
  - Default deny when `--policy-file` is set; enforced across **both** REST (`/v1/*`) and MCP (`/mcp`), overriding DB RBAC tables.
  - Hot-reloaded via `fsnotify` on the parent directory (atomic renames) and `SIGHUP`.
  - Validated offline via `hive policy check <policy-file> [tests-file]`.
- **Fallback Mode:** When `--policy-file` is not set, Hive preserves database-backed RBAC (`permissions` / `agent_permissions`) for MCP tools.
- **Hive Domain Data:** Teams, hierarchical provisioning roles (inheritance + priorities + Markdown role docs), memory docs, tasks, and Flow agent-pool leases remain in Hive's SQLite (WAL mode) or PostgreSQL store.
