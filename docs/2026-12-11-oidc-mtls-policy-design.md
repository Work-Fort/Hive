# OIDC, mTLS, `hvk_` Keys, and HuJSON Policy Integration Design

**Goal:** Authenticate humans via generic OpenID Connect (OIDC), agents/services via dedicated mutual TLS (mTLS), and pre-Step-B or fallback automation via SHA-256-hashed `hvk_` scoped API keys, paired with a hot-reloaded HuJSON policy file for fine-grained RBAC.

All deployment-specific values (OIDC issuer, CA bundles, SAN suffix, policy file path) are configurable via CLI flags, `HIVE_*` environment variables, or config YAML.

---

## 1. Authentication

### People — OIDC Bearer JWT (Main Listener)
- Configured via `--oidc-issuer`, `--oidc-client-id`, `--oidc-audiences`, `--oidc-groups-claim` (default `"groups"`), `--oidc-ca-cert`, and `--jwks-cache-file`. `--oidc-jwks-url` replaces discovery (see [local-mode.md](local-mode.md)).
- Uses `coreos/go-oidc/v3` + `go-jose/v4` with disk-cached discovery metadata and JWKS (`0600`), allowing Hive to validate tokens even when the IdP is temporarily unreachable.
- Outbound discovery/JWKS TLS requests enforce TLS 1.3 (`X25519MLKEM768` enabled via Go 1.26 defaults) and dynamically reload multi-root PEM bundles from `--oidc-ca-cert` when the file changes on disk.
- Canonical identity resolves `preferred_username` first, then `sub` (falling back to `username`/`email` only if both are empty).
- Coarse groups (from LLDAP/IdP) are read from the configured `groups` claim.

### Scoped API Keys — `hvk_` Bearer Fallback (Main Listener)
- Format: `hvk_<64-hex>` (32 bytes from `crypto/rand`), returned in plaintext once upon creation and stored only as lowercase SHA-256 hex digests in the `api_keys` table (SQLite and Postgres).
- Presented as `Authorization: Bearer hvk_...`. The main listener dispatches strictly by `hvk_` prefix: `hvk_` credentials go exclusively to `APIKeyValidator` and non-`hvk_` tokens go exclusively to `OIDCProvider`, with zero cross-fallthrough.
- Managed via `hive admin key create|list|revoke` (direct `--db` / `HIVE_DB` for bootstrap, or authenticated remote REST) and `/v1/api-keys*` (requires global `agent:manage`).
- Optional key scopes (`scopes`) strictly **narrow** (intersect with) the caller's policy permissions and can never escalate past `"hive"` rules.

### Agents & Services — Dedicated TLS 1.3 mTLS Listener
- Configured via `--mtls-addr`, `--mtls-cert`, `--mtls-key`, `--mtls-client-ca`, and `--mtls-san-suffix`.
- Enforces `MinVersion: tls.VersionTLS13` with Go 1.26 default curve preferences (`X25519MLKEM768`).
- `MTLSReloader` dynamically reloads server cert/key and multi-root client CA bundles via `GetConfigForClient` (and exposes `Reload()`), detecting modtime, size, and inode changes.
- `ExtractMTLSIdentity` verifies the client certificate chain and extracts the single-label DNS SAN under `--mtls-san-suffix` (falling back to `Subject.CommonName` when unset) as the canonical `agents.id`.

### Client Credentials Discovery (Zero-`argv` Secrets)
- Raw secret flags (`--token`, `--api-key`) are not exposed in CLI `argv`.
- Precedence: `--token-file` > `--credentials-file` > `HIVE_TOKEN` > `HIVE_TOKEN_FILE` > `HIVE_CREDENTIALS_FILE` > workspace walk-up `.hive/config.yaml` + `.hive/identities/<name>` (`0600`) > XDG `~/.config/hive/config.yaml` + `~/.config/hive/identities/<name>`.

### Public Endpoints
`/v1/health`, `/openapi`, and `/docs*` bypass authentication middleware on both listeners.

---

## 2. Authorization (LLDAP Groups + HuJSON Policy File)

- **LLDAP / IdP:** Owns user identities and coarse groups, surfaced through the OIDC `groups` claim. Hive never queries LDAP directly.
- **HuJSON Policy File (`--policy-file`):**
  - Unknown top-level keys (e.g. `"channels"`, `"acls"` for sibling services in a shared `permissions.hujson`) are ignored, while `"groups"` and `"hive"` are validated strictly.
  - `"groups"` maps coarse group names to member lists (used for mTLS and `hvk_` principals whose credentials carry only their principal name, and for pre-LLDAP deployments); merged with OIDC token `groups`.
  - `"hive"` holds ordered rules (`team`: `"*"`, `"self"`, or glob; `principals`: `"*"`, `"group:<name>"`, a name prefix such as `"local-worker-*"`, or literal principal; `capabilities`: `["*"]` or known capability names):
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
- **Fallback Mode:** When `--policy-file` is not set, Hive preserves database-backed RBAC (`permissions` / `agent_permissions`) for MCP tools (still intersected with any `hvk_` key scopes).
- **Hive Domain Data:** Teams, hierarchical provisioning roles (inheritance + priorities + Markdown role docs), memory docs, tasks, and Flow agent-pool leases remain in Hive's SQLite (WAL mode) or PostgreSQL store.
