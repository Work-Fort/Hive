export interface HealthCheckResult {
  name: string;
  severity: string;
  message?: string;
}

export interface HealthReport {
  status: string;
  checks: HealthCheckResult[];
}

export interface Team {
  ID: string;
  Name: string;
  /** Immutable cross-service identifier. Older servers omit it. */
  Slug?: string;
  /** Label shown in Sharkfin and Scope; empty falls back to Name. */
  DisplayName?: string;
  /** Sharkfin mention handle, without the @; empty when unset. */
  SharkfinHandle?: string;
  /** True when the team's roles are locked. Older servers omit it. */
  roles_locked?: boolean;
  CreatedAt: string;
  UpdatedAt: string;
}

/** The team details PATCH /v1/teams/{id} changes; a missing field stays as it is. */
export interface TeamUpdate {
  name?: string;
  display_name?: string;
  sharkfin_handle?: string;
}

/** A new team; Hive derives the slug from the name and falls back to it as display name. */
export interface TeamInput {
  name: string;
  slug?: string;
  display_name?: string;
  sharkfin_handle?: string;
}

/** An effective member of a team. */
export interface TeamMember {
  kind: 'agent' | 'user';
  /** The agent ID, or the OIDC subject of a user. */
  principal: string;
  /** Exact Sharkfin username; the agent ID for agents. */
  username: string;
  /** Whether the member may hold the team's Sharkfin handle. */
  can_hold_handle: boolean;
  /** False when the member only comes from the agent's primary team. */
  explicit: boolean;
}

/** How a role is locked: follow its team, or override it. */
export type RoleLock = 'inherit' | 'locked' | 'unlocked';

export interface Role {
  ID: string;
  Name: string;
  ParentID: string;
  builtin?: boolean;
  /** The team that owns the role; empty or missing without an owner. */
  owner_team_id?: string;
  lock?: RoleLock;
  /** True while writes to the role also need role:lock. */
  locked?: boolean;
  locked_reason?: string;
  CreatedAt: string;
  UpdatedAt: string;
}

export interface Document {
  ID: string;
  Kind: string;
  Title: string;
  Content: string;
  RoleID: string;
  AgentID: string;
  /** Set on team memory. */
  TeamID?: string;
  /** Set on project memory. */
  ProjectID?: string;
  /** Who created the document (shared memory only). */
  AuthorID?: string;
  /** Who last changed the document (shared memory only). */
  UpdatedBy?: string;
  /** always: in every provisioning response; reference: only counted, fetched on demand. Older servers omit it (always). */
  Load?: MemoryLoad;
  /** Memory: the person who gave the rule; memory reviews never delete it on their own judgment. */
  GivenBy?: string;
  /** Memory: the lower-level documents a promoted rule was made from. */
  PromotedFrom?: MemorySource[];
  /** The number of its latest version, for a save that must not overwrite a later one. Older servers omit it. */
  Revision?: number;
  CreatedAt: string;
  UpdatedAt: string;
}

/** A lower-level memory document that a promoted rule was made from. */
export interface MemorySource {
  document_id: string;
  level: 'agent' | 'team' | 'project';
  owner_id: string;
}

/** The review marks of a memory document; a missing one stays as it is, an empty one is cleared. */
export interface MemoryMarks {
  given_by?: string;
  promoted_from?: MemorySource[];
}

/** A file attached to a document, without its bytes: a workfort.hive.v1 DocumentAttachment. */
export interface DocumentAttachment {
  id: string;
  document_id: string;
  filename: string;
  /** MIME type, possibly with parameters such as a charset. */
  content_type: string;
  /** ProtoJSON writes an int64 as a string. */
  size_bytes: string;
  /** Left out when nobody verified it, such as for a file in an object storage. */
  sha256?: string;
  /** Left out when unknown. */
  created_by?: string;
  created_at: string;
}

/** Where to send the bytes of a file: a workfort.hive.v1 InitDocumentAttachmentUploadResponse. */
interface AttachmentUploadTarget {
  upload_id: string;
  /** A secret while it works: never log or keep it. */
  upload_url: string;
  method: string;
  headers?: Record<string, string>;
}

/** When agents get a memory document. */
export type MemoryLoad = 'always' | 'reference';

/** Body of every memory write. */
export interface MemoryInput {
  title: string;
  content: string;
  /** Memory documents only; omitted on update keeps the current load. */
  load?: MemoryLoad;
}

/** A memory search hit, without the document's content. */
export interface MemorySearchResult {
  id: string;
  title: string;
  level: 'org' | 'team' | 'project' | 'agent';
  owner_id: string;
  load: MemoryLoad;
  /** Content excerpt, matched words in **bold**. */
  snippet: string;
  updated_at: string;
}

export type MemoryLevelName = 'org' | 'team' | 'project' | 'agent';

/** How many memory documents a level holds, as far as the caller may read them. */
export interface MemoryLevelCount {
  level: MemoryLevelName;
  /** What the caller may read: all, some (only the owners listed) or none. */
  access: 'all' | 'some' | 'none';
  always: number;
  reference: number;
  /** Every readable team, project or agent, also without documents. */
  owners: { id: string; always: number; reference: number }[];
}

export interface MemoryCounts {
  levels: MemoryLevelCount[];
}

export interface Project {
  ID: string;
  Name: string;
  TeamID: string;
  CreatedAt: string;
  UpdatedAt: string;
}

/** The Leads of a project; a change must name the revision it is based on. */
export interface ProjectLeads {
  project_id: string;
  lead_agent_ids: string[];
  /** An int64, so a string in ProtoJSON. */
  revision: string;
}

export interface RoleInput {
  name: string;
  parent_id?: string;
  owner_team_id?: string;
  lock?: RoleLock;
}

/** Who holds a role by a grant: a person (by OIDC subject) or the people of a team. */
export type RoleHolderKind = 'user' | 'team';

export interface BasePrompt {
  id: string;
  name: string;
  provider_pattern: string;
  runtime_pattern: string;
  model_pattern: string;
  priority: number;
  enabled: boolean;
  content: string;
  /** Absent for system-level prompts. */
  team_id?: string;
  created_at: string;
  updated_at: string;
  /** Goes up with every change, for a save that must not overwrite a later one. Older servers omit it. */
  revision?: number;
  /** Who created it or last changed it. */
  updated_by?: string;
}

export interface CreateBasePromptInput {
  name: string;
  provider_pattern?: string;
  runtime_pattern?: string;
  model_pattern?: string;
  priority?: number;
  enabled?: boolean;
  content: string;
  /** Empty or absent for a system-level prompt. */
  team_id?: string;
}

/** Omitted fields are unchanged; team_id "" makes the prompt system-level. */
export type UpdateBasePromptInput = Partial<CreateBasePromptInput>;

export interface UpdateAgentInput {
  name: string;
  team_id: string;
  /** Replaced on every update: pass the current value to keep it. */
  model?: string;
  /** Replaced on every update: pass the current value to keep it. */
  runtime?: string;
  /** Project name; omitted leaves it unchanged, "" clears it. */
  project?: string;
}

export interface Agent {
  ID: string;
  Name: string;
  TeamID: string;
  Model?: string;
  Runtime?: string;
  LeadID?: string;
  /** The Nexus VM the agent runs in. */
  NexusVMID?: string;
  /** Tool set whose images the agent runs on. */
  ToolSet?: string;
  /** Name of the project the agent works on. */
  Project?: string;
  AssignedRole?: string;
  CurrentProject?: string;
  CurrentWorkflowID?: string;
  LeaseExpiresAt?: string;
  CreatedAt: string;
  UpdatedAt: string;
  /** Absent when the server cannot switch agents. */
  Switch?: AgentSwitch;
  /** Whether the agent may act at all; independent of Switch. Older servers omit it. */
  access_state?: AgentAccessState;
}

export type AgentAccessState = 'AGENT_ACCESS_STATE_ACTIVE' | 'AGENT_ACCESS_STATE_DISABLED';

/** A single agent, with the roles assigned to it. */
export interface AgentDetail extends Agent {
  roles?: AgentRole[];
}

export interface AgentRole {
  RoleID: string;
  /** Lower numbers take precedence. */
  Priority: number;
}

export interface CreateAgentInput {
  id: string;
  name: string;
  team_id: string;
  model?: string;
  runtime?: string;
  lead_id?: string;
  /** Needs agent:manage on all teams, as does tool_set. */
  nexus_vm_id?: string;
  tool_set?: string;
  project?: string;
}

/** The answer to a wake that Hive accepted. */
export interface WakeResult {
  status: string;
}

/** The answer to a recovery; reason says why nothing was queued. */
export interface RecoverResult {
  action: 'queued' | 'skipped' | 'noop';
  reason?: string;
}

export interface WakeDrive {
  id: string;
  read_only?: boolean;
}

/** How Hive recreates an agent's VM. A PUT replaces all of it. */
export interface WakeSpecInput {
  node_url?: string;
  node_id?: string;
  vm_name?: string;
  state_drive?: string;
  secrets_drive?: string;
  secrets_drive_read_only?: boolean;
  drives?: WakeDrive[];
  shares?: string[];
  network_id?: string;
  cores: number;
  memory_gib: number;
  root_size?: string;
  tags?: string[];
  runs_as?: string;
  /** Never secrets. */
  env?: Record<string, string>;
  restart_policy?: string;
  max_idle_minutes?: number;
  max_duration_minutes?: number;
  stopped_ttl_sec?: number;
  allow_root?: boolean;
  allow_root_reason?: string;
}

export interface WakeSpec extends WakeSpecInput {
  agent_id: string;
  updated_by?: string;
  updated_at: string;
}

export interface ToolPackage {
  name: string;
  source?: string;
}

export interface ToolDownload {
  url: string;
  sha256: string;
  path?: string;
}

export interface ToolBinary {
  name: string;
  version: string;
  /** By architecture: amd64, arm64. */
  arch: Record<string, ToolDownload>;
}

export interface ToolCheck {
  name: string;
  script: string;
}

/** What an agent image is built from. A PUT replaces all of it. */
export interface ToolSetInput {
  description?: string;
  packages?: ToolPackage[];
  binaries?: ToolBinary[];
  /** Never secrets. */
  env?: Record<string, string>;
  checks?: ToolCheck[];
}

export interface ToolSet extends ToolSetInput {
  name: string;
  /** Rises when the content changes. */
  revision: number;
  /** The current image per runtime and node. */
  images: { runtime: string; node_id: string; image: string; set_revision: number }[];
}

export type SwitchStep =
  | 'on'
  | 'queued'
  | 'draining'
  | 'stopping'
  | 'off'
  | 'resuming'
  | 'updating'
  | 'starting'
  | 'verifying'
  | 'failed';

export interface AgentSwitch {
  /** The wanted state; `step` is how far Hive is with it. */
  enabled: boolean;
  step: SwitchStep;
  /** It is being stopped without waiting for its turn. */
  now?: boolean;
  /** Why the last switch failed, or why this one takes longer. */
  error?: string;
  changed_by?: string;
  changed_at?: string;
}

export interface Task {
  ID: string;
  TeamID: string;
  AgentID: string;
  Title: string;
  Description: string;
  Status: string;
  FlowTaskRef?: string;
  CreatedAt: string;
  UpdatedAt: string;
}

/** Free-form settings; a JSON null clears an inherited key. */
export type Settings = Record<string, unknown>;

export interface ProviderAccount {
  name: string;
  kind: string;
  /** Returned to agent:manage holders only. */
  base_url?: string;
  /** Bare secret name, never a key. Returned to agent:manage holders only. */
  credential_ref?: string;
  runtime: string;
  harness: string;
  provider: string;
  description?: string;
  /** Sign-in keeper principal (openai-chatgpt). Returned to agent:manage holders only. */
  keeper?: string;
  created_at: string;
  updated_at: string;
}

export interface ProviderAccountInput {
  kind: string;
  base_url: string;
  credential_ref: string;
  runtime: string;
  harness: string;
  provider: string;
  description: string;
  /** Sign-in keeper principal (openai-chatgpt only; empty clears). */
  keeper?: string;
}

/** Sign-in state of an account; waiting_for_receiver is not connected yet. */
export type SignInState = 'sign_in_required' | 'connected' | 'failed' | 'waiting_for_receiver';

/** The keeper's open sign-in request. None of it is secret. */
export interface SignInRequest {
  version: number;
  request_id: string;
  account_id: string;
  public_key: string;
  host_id: string;
  expires_at: string;
  client_id?: string;
  subject?: string;
  /** The page where the user signs in (program kinds). Never logged. */
  url?: string;
  /** A code to enter on that page, if the provider has one. */
  user_code?: string;
  /** Whether the user must send back a code from the provider's page. */
  needs_input?: boolean;
  created_at: string;
}

export interface AccountSignIn {
  state: SignInState;
  /** Whether the keeper has a working sign-in; stays true while signing in again. */
  connected: boolean;
  reason: string;
  updated_at: string | null;
  /** When the user's click asked the keeper's program to start; null when none is pending. */
  start_requested_at?: string | null;
  /** null when no request is open, such as when the keeper is not running. */
  request: SignInRequest | null;
}

/** How this installation keeps subscription sign-ins. */
export interface SignInSettings {
  /** Keeps new accounts that name no keeper; empty when none is configured. */
  default_keeper: string;
  /** Keeps accounts that sign in with their provider's own program; empty or missing when none is set. */
  default_login_keeper?: string;
  /** The team that local workers join; empty or missing outside local mode. */
  local_worker_team_id?: string;
}

/** A credential name that a runtime can resolve. */
export interface Credential {
  source: 'secret' | 'auth_share';
  ref: string;
  last_seen_at?: string;
}

/** The image of one runtime with one tool set. */
export interface RuntimeImage {
  runtime: string;
  tool_set: string;
  image: string;
}

/** The non-secret environment variables that the VMs of one runtime get. */
export interface RuntimeEnv {
  runtime: string;
  /** Missing for an entry without variables. */
  env?: Record<string, string>;
}

/** The default keepers of new accounts. ProtoJSON leaves an empty one out. */
export interface KeeperSettings {
  default_keeper?: string;
  default_login_keeper?: string;
}

export interface ModelPreset {
  name: string;
  provider_pattern: string;
  model_pattern: string;
  priority: number;
  settings: Settings;
  description?: string;
  /** Hides the models the preset matches (an admin's choice). */
  hidden?: boolean;
  created_at: string;
  updated_at: string;
}

export interface ModelPresetInput {
  provider_pattern: string;
  model_pattern: string;
  priority: number;
  settings: Settings;
  description: string;
  hidden?: boolean;
}

export interface DiscoveredModel {
  id: string;
  display_name?: string;
  context_window?: number;
  default_settings?: Settings;
  features?: string[];
  preset?: string;
  settings: Settings;
  discovered_at: string;
  last_seen_at: string;
  /** Set when a complete report left the model out: it is no longer offered. */
  unavailable_since?: string;
  /** A hidden preset matches the model (an admin's choice): it is no longer offered. */
  hidden?: boolean;
}

/** A model in use that is no longer offered on its account (GET /v1/model-issues). */
export interface ModelIssue {
  id: string;
  account: string;
  model: string;
  display_name?: string;
  /** unavailable: gone from the provider's list; hidden: hidden by an admin. */
  reason: 'unavailable' | 'hidden';
  since: string;
  /** The filtered list in Hive's pages (only when Hive knows its public address). */
  url?: string;
  teams: { id: string; name: string; inheriting_agents: number }[];
  agents: { id: string; name: string; team_id: string }[];
}

export interface DiscoveredModelInput {
  id: string;
  display_name?: string;
  context_window?: number;
  default_settings?: Settings;
  features?: string[];
}

export interface CatalogModels {
  account: string;
  added: number;
  models: DiscoveredModel[];
}

export interface ProfileSpec {
  account?: string;
  preset?: string;
  model?: string;
  /** Routes to any account with this model instead of the selected one. */
  canonical_model?: string;
  strategy?: string;
  avoid_cold_start?: boolean;
  allowed_accounts?: string[];
  denied_accounts?: string[];
  allow_overflow?: boolean;
  /** Agent profiles only: lets Flow move the agent to a listed account by itself. */
  auto_switch?: AutoSwitch;
  settings: Settings;
  updated_by?: string;
  updated_at?: string;
}

/** Routing fields a profile save carries over unchanged. */
export interface RoutingFields {
  canonical_model?: string;
  strategy?: string;
  avoid_cold_start?: boolean;
  allowed_accounts?: string[];
  denied_accounts?: string[];
  allow_overflow?: boolean;
}

export interface ProfileInput extends RoutingFields {
  account?: string;
  preset?: string;
  model?: string;
  settings: Settings;
  /** Omitted: the stored setting stays. Saving it alone never restarts the agent. */
  auto_switch?: AutoSwitch;
  apply_immediately: boolean;
}

/** One account of an auto switch list; without a model the agent keeps its own. */
export interface AutoSwitchAccount {
  account: string;
  model?: string;
}

/** The per-agent auto switch setting. Accounts are best first. */
export interface AutoSwitch {
  enabled: boolean;
  accounts?: AutoSwitchAccount[];
}

/** A listed account of an agent and whether a switch to it can work now. */
export interface AutoSwitchTarget {
  account: string;
  model: string;
  usable: boolean;
  reason?: string;
}

/** An agent with auto switch on, from GET /v1/auto-switch/agents. */
export interface AutoSwitchAgent {
  id: string;
  name: string;
  account: string;
  model: string;
  /** An account rollout is running for it. */
  switching: boolean;
  /** Its account is not in its own list (moved outside it by hand): an auto switch leaves it where it is. */
  off_list?: boolean;
  accounts: AutoSwitchTarget[];
}

export interface EffectiveProfile {
  account: string;
  account_kind: string;
  runtime: string;
  harness: string;
  provider: string;
  model: string;
  /** The model is no longer offered on the account (left out of a live report, or hidden): choose another. */
  model_unavailable?: boolean;
  preset?: string;
  base_url?: string;
  credential_ref?: string;
  settings: Settings;
  profile_revision: number;
  restart_requested_revision: number;
  /** Effective Allot provider slug of the account. */
  allot_provider?: string;
  /** Effective Allot fleet account slug of the account. */
  allot_account?: string;
  /** Revision the agent's runtime last reported running; absent when unknown. */
  applied_profile_revision?: number;
  applied_runtime?: string;
  applied_harness?: string;
  applied_model?: string;
  applied_at?: string;
}

export interface AgentProfile {
  agent_id: string;
  team_id: string;
  profile?: ProfileSpec;
  team_default?: ProfileSpec;
  effective?: EffectiveProfile;
  /** Advisory notes on a change saved without apply_immediately that does not reach the running agent. */
  warnings?: string[];
  /** Auto switch is on, but the effective account is not in its list: a switch would move the agent back. */
  auto_switch_off_list?: boolean;
  /** Save answers only: the change needs a new image and Hive queued a graceful replacement by itself. */
  replacement_queued?: boolean;
  /** Save answers only: why a change that needs a new image waits instead (no VM, switched off, ...). */
  pending_reason?: string;
  /** Hive can replace the agent with a new image, so every runtime works. False: only served_runtimes can take effect. */
  runtime_switchable?: boolean;
  /** Runtimes the agent's running image serves, from its last report; absent when unknown. */
  served_runtimes?: string[];
}

export interface TeamProfile {
  team_id: string;
  profile?: ProfileSpec;
  /** The default profile's model is no longer offered on its account: choose another. */
  model_unavailable?: boolean;
  warnings?: string[];
}

export type ReplacementState =
  | 'pending'
  | 'draining'
  | 'stopping'
  | 'updating'
  | 'starting'
  | 'verifying'
  | 'applied'
  | 'rolling_back'
  | 'failed';

/** One graceful replacement of an agent's VM contents. */
export interface Replacement {
  id: string;
  agent_id: string;
  target_revision: number;
  state: ReplacementState;
  error?: string;
  actor?: string;
  source: string;
  created_at: string;
  updated_at: string;
}

export interface AgentReplacements {
  /** Hive can replace this agent. */
  available: boolean;
  /** Whoever may drain or stop the VM at the moment. */
  lock?: { holder: string; reason?: string; expires_at: string };
  /** Newest first. */
  replacements: Replacement[];
}

export type RolloutAction = 'switch' | 'update' | 'skip';

export interface RolloutRequest {
  /** Agent IDs or names; exactly one of agents, team_id and all. */
  agents?: string[];
  team_id?: string;
  all?: boolean;
  /** Agents to leave on their account, e.g. as a fallback. */
  exclude?: string[];
  account: string;
  /** Default: each agent keeps its model when the account offers it, else gets the account's default. */
  model?: string;
  /** Default: auto-match. */
  preset?: string;
  dry_run?: boolean;
  /** Start although no agent would be left on another account. */
  confirm_all_agents?: boolean;
}

export interface RolloutPreviewAgent {
  agent_id: string;
  agent_name: string;
  team_id?: string;
  team_name?: string;
  action: RolloutAction;
  /** Why the agent is skipped or only updated. */
  reason?: string;
  from_account?: string;
  from_model?: string;
  to_model?: string;
  from_runtime?: string;
  to_runtime?: string;
  warnings?: string[];
}

export interface RolloutPreview {
  account: string;
  account_kind: string;
  runtime: string;
  harness: string;
  model?: string;
  preset?: string;
  default_model?: string;
  /** In the order they are switched. */
  agents: RolloutPreviewAgent[];
  switch: number;
  update: number;
  skip: number;
  warnings?: string[];
  /** Set when no agent would be left on another account. */
  danger?: string;
  requires_confirmation: boolean;
  /** Agent IDs worth keeping on their account. */
  fallback_candidates?: string[];
}

export type RolloutState = 'running' | 'paused' | 'cancelling' | 'done' | 'cancelled' | 'failed';

export type RolloutAgentStatus =
  | 'waiting'
  | 'draining'
  | 'restarting'
  | 'switched'
  | 'updated'
  | 'pending'
  | 'failed'
  | 'skipped'
  | 'cancelled';

export interface RolloutAgent {
  agent_id: string;
  agent_name: string;
  team_id?: string;
  action: RolloutAction;
  status: RolloutAgentStatus;
  reason?: string;
  from_account?: string;
  from_model?: string;
  to_model?: string;
  replacement_id?: string;
  /** Profile revision a pending agent must report applied. */
  to_revision?: number;
  /** When the agent began waiting for its next turn. */
  pending_since?: string;
  updated_at: string;
}

/** Switches many agents to an account, one at a time. */
export interface Rollout {
  id: string;
  state: RolloutState;
  account: string;
  model?: string;
  preset?: string;
  /** auto: started by the auto switch call; it never pauses. */
  scope: 'all' | 'team' | 'agents' | 'auto';
  team_id?: string;
  actor?: string;
  /** Why it paused, failed or ended. */
  message?: string;
  confirmed_all_agents?: boolean;
  /** Agents on the new account so far. */
  switched: number;
  /** Agents the rollout switches, skipped ones excluded. */
  total: number;
  created_at: string;
  updated_at: string;
  finished_at?: string;
  /** Absent in lists. */
  agents?: RolloutAgent[];
}

export interface RolloutStart {
  preview: RolloutPreview;
  /** Absent for a dry run. */
  rollout?: Rollout;
}

/** One link of a role's inheritance chain, leaf first. */
export interface ProvisioningChainEntry {
  role: string;
  documents: Document[];
}

export interface ProvisioningRoleGroup {
  priority: number;
  chain: ProvisioningChainEntry[];
}

export interface ProvisioningBasePrompt {
  id: string;
  name: string;
  priority: number;
  content: string;
}

/** What Hive composes for an agent at the start of its turn. */
export interface Provisioning {
  agent: { id: string; name: string; team_id: string; model?: string; runtime?: string; provider?: string; lead_id?: string; project?: string };
  current_assignment?: { role: string; project: string; workflow_id: string; lease_expires_at: string };
  base_prompts: ProvisioningBasePrompt[] | null;
  roles: ProvisioningRoleGroup[] | null;
  org_memory?: Document[] | null;
  team_memory?: Document[] | null;
  project_memory?: Document[] | null;
  memory: Document[] | null;
  /** Reference memory documents left out of the levels above. Older servers omit it. */
  reference_counts?: { org: number; team: number; project: number; memory: number };
  profile?: Record<string, unknown>;
  handoff?: { content: string; updated_at: string };
  shutdown_handoff_prompt?: string;
}

/** A version of a document, without content unless fetched singly. */
export interface Revision {
  DocumentID: string;
  Number: number;
  Kind: string;
  OwnerID?: string;
  Title: string;
  Load: MemoryLoad;
  Action: 'create' | 'update' | 'delete' | 'restore' | 'import' | 'baseline';
  Actor: string;
  CreatedAt: string;
  /** Present on a single version. */
  Content?: string;
  /** Title and content were removed for good. */
  Purged?: boolean;
  PurgedAt?: string;
  PurgedBy?: string;
}

export interface RevisionPage {
  Revisions: Revision[];
  NextBefore?: number;
}

/** A deleted document, from its deleting version. */
export interface DeletedDocument {
  DocumentID: string;
  Kind: string;
  OwnerID?: string;
  /** False when the owner is gone too: it cannot be restored. */
  OwnerExists: boolean;
  Title: string;
  Load: MemoryLoad;
  Number: number;
  DeletedAt: string;
  DeletedBy: string;
  Purged?: boolean;
}

export interface DeletedPage {
  Documents: DeletedDocument[];
  NextCursor?: number;
}

/** What a purge removes: exactly one rule. */
export interface PurgeRequest {
  target: { document?: string };
  before?: string;
  keep_last?: number;
  revisions?: number[];
  reason?: string;
  dry_run?: boolean;
}

export interface PurgeResult {
  Documents: number;
  Revisions: number;
  DryRun: boolean;
}

/** Lets an agent, or every member of a team, use a device. */
export interface DeviceGrant {
  kind: 'agent' | 'team';
  id: string;
  created_by?: string;
  created_at?: string;
}

/** The agents and teams that may use one device of the caller. */
export interface DeviceGrants {
  owner: string;
  kind: string;
  serial: string;
  grants: DeviceGrant[];
}

/** An entry of the principal directory. */
export interface DirectoryPrincipal {
  kind: 'user' | 'agent';
  /** The agent ID, or the OIDC subject of a user. */
  principal: string;
  /** Empty when unknown. */
  display_name: string;
  /** Exact Sharkfin username, when known. */
  username?: string;
}

/** An entry of the team directory. */
export interface DirectoryTeam {
  id: string;
  slug: string;
  display_name: string;
}

/** Who changed something, in workfort.common.v1. */
export interface ActorRef {
  id?: string;
  username?: string;
  kind?: string;
}

/** An opt-in that gives a service a grant on each team created from then on. int64 values are strings in ProtoJSON. */
export interface SetupGrantRule {
  service_principal: string;
  operation: string;
  /** SETUP_GRANT_RULE_STATE_ENABLED, _DISABLED or _SUSPENDED; any other value issues nothing. */
  state?: string;
  cutoff?: { directory_epoch?: string; opt_in_after_seq?: string; cutoff_digest?: string };
  suspension_reason?: string;
  revision?: string;
  updated_by?: ActorRef;
  updated_at?: string;
  active_grant_count?: number;
}

export interface SetupGrantRules {
  rules: SetupGrantRule[];
  /** Every operation that can be opted in to. */
  operations: string[];
  /** The base_revision of the next change. */
  revision: string;
}

/** Enables or disables rules. */
export interface SetupGrantRuleChange {
  idempotency_key: string;
  service_principal: string;
  operations: string[];
  base_revision: string;
  note?: string;
}

/** A grant issued to a service for one operation on one team. */
export interface SetupGrant {
  service_principal: string;
  operation: string;
  team_id: string;
  /** SETUP_GRANT_STATE_ACTIVE or _REVOKED; any other value allows nothing. */
  state?: string;
  rule_revision?: string;
  issued_at?: string;
  revoked_at?: string;
  revoked_by?: ActorRef;
}

export interface SetupGrantFilter {
  service_principal?: string;
  operation?: string;
  team_id?: string;
  include_revoked?: boolean;
  page_token?: string;
}

export interface SetupGrantPage {
  grants: SetupGrant[];
  next_page_token?: string;
}

/** Exactly one of team_ids and all_teams is set. */
export interface SetupGrantBulkRevocation {
  service_principal: string;
  operations: string[];
  team_ids?: string[];
  all_teams?: boolean;
  note?: string;
}

/** After the running turn, or at once: an emergency stop. */
export type PauseMode = 'AGENT_PAUSE_MODE_AFTER_TURN' | 'AGENT_PAUSE_MODE_IMMEDIATE';

export interface PauseState {
  paused: boolean;
  mode?: PauseMode;
  /** The revision of the change that made it. */
  revision?: string;
  reason?: string;
  paused_at?: string;
  updated_by?: string;
}

/** The active pauses that the caller may see. */
export interface FleetPause {
  /** Goes up with every change of any pause. */
  revision: string;
  fort: PauseState;
  teams: { target_id: string; state: PauseState }[];
  agents: { target_id: string; state: PauseState }[];
}

/** The whole Fort, or teams and agents. */
export type PauseTargets = { all: true } | { all?: undefined; team_ids?: string[]; agent_ids?: string[] };

/** ProtoJSON leaves false, zero and empty lists out. */
const withPauses = (p: Partial<FleetPause>): FleetPause => {
  const scoped = (list: FleetPause['teams'] | undefined) => (list ?? []).map((s) => ({ ...s, state: { ...s.state, paused: !!s.state?.paused } }));
  return { revision: p.revision ?? '0', fort: { ...p.fort, paused: !!p.fort?.paused }, teams: scoped(p.teams), agents: scoped(p.agents) };
};

/** Who changed a document or base prompt since the revision that a write was based on. */
export interface RevisionConflict {
  currentRevision: number;
  updatedBy: string;
  updatedAt: string;
}

export class APIError extends Error {
  constructor(
    public readonly status: number,
    message: string,
    /** Tells apart failures that share a status, where Hive names one. */
    public readonly code?: string,
    /** Set when a document or base prompt write was refused because its revision is not current. */
    public readonly conflict?: RevisionConflict,
  ) {
    super(message);
  }
}

const deviceGrantsPath = (kind: string, serial: string) =>
  `/v1/me/devices/${encodeURIComponent(kind)}/${encodeURIComponent(serial)}/grants`;

/** ProtoJSON leaves an empty list out. */
const withLeads = (l: ProjectLeads): ProjectLeads => ({ ...l, lead_agent_ids: l.lead_agent_ids ?? [] });

const memberPath = (teamID: string) => `/v1/teams/${encodeURIComponent(teamID)}/members`;

const roleGrantsPath = (kind: RoleHolderKind, holder: string) =>
  `/v1/${kind === 'team' ? 'teams' : 'users'}/${encodeURIComponent(holder)}/roles`;

export class HiveClient {
  private readonly base: string;

  constructor(apiBase: string) {
    this.base = apiBase.replace(/\/+$/, '');
  }

  private async request<T>(method: string, path: string, body?: unknown, revision?: number): Promise<T> {
    const headers: Record<string, string> = { Accept: 'application/json' };
    // Only for documents and base prompts: refuses the write (409) unless this revision is current.
    if (revision !== undefined) headers['If-Match'] = `"${revision}"`;
    // The browser writes the type of a form itself, with its boundary.
    const form = body instanceof FormData;
    if (body !== undefined && !form) headers['Content-Type'] = 'application/json';
    const resp = await fetch(`${this.base}${path}`, {
      method,
      credentials: 'include',
      headers,
      body: form ? body : body === undefined ? undefined : JSON.stringify(body),
    });
    if (!resp.ok) {
      let detail = `HTTP ${resp.status}`;
      let code: string | undefined;
      let conflict: RevisionConflict | undefined;
      try {
        const problem = (await resp.json()) as {
          code?: string;
          detail?: string;
          error?: string;
          title?: string;
          /** The text of a workfort.common.v1 ProvisioningError. */
          message?: string;
          current_revision?: number;
          updated_by?: string;
          updated_at?: string;
          errors?: { message?: string; location?: string }[];
        };
        code = problem.code;
        if (resp.status === 409 && typeof problem.current_revision === 'number') {
          conflict = { currentRevision: problem.current_revision, updatedBy: problem.updated_by ?? '', updatedAt: problem.updated_at ?? '' };
        }
        detail = problem.detail ?? problem.error ?? problem.title ?? problem.message ?? detail;
        const causes = (problem.errors ?? [])
          .map((e) => [e.location, e.message].filter(Boolean).join(': '))
          .filter(Boolean);
        if (causes.length > 0) detail = `${detail} (${causes.join('; ')})`;
      } catch {
        // leave default HTTP status message
      }
      throw new APIError(resp.status, detail, code, conflict);
    }
    if (resp.status === 204) return undefined as T;
    return (await resp.json()) as T;
  }

  private get<T>(path: string): Promise<T> {
    return this.request<T>('GET', path);
  }

  health(): Promise<HealthReport> {
    return this.get<HealthReport>('/v1/health');
  }

  async getFleetPause(): Promise<FleetPause> {
    return withPauses(await this.get<Partial<FleetPause>>('/v1/fleet/pause'));
  }

  async pauseFleet(targets: PauseTargets, mode: PauseMode): Promise<FleetPause> {
    return withPauses(await this.request<Partial<FleetPause>>('POST', '/v1/fleet/pause', { ...targets, mode }));
  }

  /** Clears the pauses of the targets only; 409 when any pause changed since expectedRevision. */
  async resumeFleet(targets: PauseTargets, expectedRevision: string): Promise<FleetPause> {
    return withPauses(await this.request<Partial<FleetPause>>('POST', '/v1/fleet/resume', { ...targets, expected_revision: expectedRevision }));
  }

  /** The caller's devices with saved grants, by kind and serial. Not a list of the devices themselves. */
  async listMyDeviceGrants(): Promise<DeviceGrants[]> {
    // ProtoJSON leaves empty lists out.
    const out = await this.get<{ devices?: DeviceGrants[] }>('/v1/me/devices/grants');
    return (out.devices ?? []).map((d) => ({ ...d, grants: d.grants ?? [] }));
  }

  async getDeviceGrants(kind: string, serial: string): Promise<DeviceGrants> {
    const out = await this.get<DeviceGrants>(deviceGrantsPath(kind, serial));
    return { ...out, grants: out.grants ?? [] };
  }

  /** Replaces every grant of the device. */
  putDeviceGrants(kind: string, serial: string, grants: Pick<DeviceGrant, 'kind' | 'id'>[]): Promise<DeviceGrants> {
    return this.request<DeviceGrants>('PUT', deviceGrantsPath(kind, serial), { grants });
  }

  /** Removes every grant of the device; 404 when it has none. */
  deleteDeviceGrants(kind: string, serial: string): Promise<void> {
    return this.request<void>('DELETE', deviceGrantsPath(kind, serial));
  }

  async listDirectoryAgents(): Promise<DirectoryPrincipal[]> {
    return (await this.get<{ principals?: DirectoryPrincipal[] }>('/v1/directory/principals?kind=agent')).principals ?? [];
  }

  async listDirectoryUsers(): Promise<DirectoryPrincipal[]> {
    return (await this.get<{ principals?: DirectoryPrincipal[] }>('/v1/directory/principals?kind=user')).principals ?? [];
  }

  async listDirectoryTeams(): Promise<DirectoryTeam[]> {
    return (await this.get<{ teams?: DirectoryTeam[] }>('/v1/directory/teams')).teams ?? [];
  }

  listTeams(): Promise<Team[]> {
    return this.get<Team[]>('/v1/teams');
  }

  createTeam(input: TeamInput): Promise<Team> {
    return this.request<Team>('POST', '/v1/teams', input);
  }

  /** Refused with 409 while the team has agents or tasks. */
  deleteTeam(teamID: string): Promise<void> {
    return this.request<void>('DELETE', `/v1/teams/${encodeURIComponent(teamID)}`);
  }

  /** The effective members, including agents whose primary team it is. */
  listTeamMembers(teamID: string): Promise<TeamMember[]> {
    return this.get<TeamMember[]>(memberPath(teamID));
  }

  /** Adds a member, or replaces its username and handle permission. */
  putTeamMember(teamID: string, member: Omit<TeamMember, 'explicit' | 'username'> & { username?: string }): Promise<TeamMember> {
    return this.request<TeamMember>('PUT', memberPath(teamID), member);
  }

  /** Removes an explicit member; an agent stays a member of its primary team. */
  removeTeamMember(teamID: string, kind: TeamMember['kind'], principal: string): Promise<void> {
    return this.request<void>('DELETE', `${memberPath(teamID)}/${kind}/${encodeURIComponent(principal)}`);
  }

  createRole(input: RoleInput): Promise<Role> {
    return this.request<Role>('POST', '/v1/roles', input);
  }

  /** Replaces the name and the parent; an empty parent_id clears it. */
  updateRole(roleID: string, input: { name: string; parent_id: string }): Promise<Role> {
    return this.request<Role>('PUT', `/v1/roles/${encodeURIComponent(roleID)}`, input);
  }

  deleteRole(roleID: string): Promise<void> {
    return this.request<void>('DELETE', `/v1/roles/${encodeURIComponent(roleID)}`);
  }

  /** The roles granted directly to a person, or to the people of a team. */
  listRoleGrants(kind: RoleHolderKind, holder: string): Promise<Role[]> {
    return this.get<Role[]>(roleGrantsPath(kind, holder));
  }

  grantRole(kind: RoleHolderKind, holder: string, roleID: string): Promise<void> {
    return this.request<void>('PUT', `${roleGrantsPath(kind, holder)}/${encodeURIComponent(roleID)}`);
  }

  revokeRole(kind: RoleHolderKind, holder: string, roleID: string): Promise<void> {
    return this.request<void>('DELETE', `${roleGrantsPath(kind, holder)}/${encodeURIComponent(roleID)}`);
  }

  setRoleOwner(roleID: string, ownerTeamID: string): Promise<Role> {
    return this.request<Role>('PUT', `/v1/roles/${encodeURIComponent(roleID)}/owner`, { owner_team_id: ownerTeamID });
  }

  setRoleLock(roleID: string, lock: RoleLock): Promise<Role> {
    return this.request<Role>('PUT', `/v1/roles/${encodeURIComponent(roleID)}/lock`, { lock });
  }

  /** Changes the given team details; the slug never changes. An empty sharkfin_handle clears it. */
  updateTeam(teamID: string, input: TeamUpdate): Promise<Team> {
    return this.request<Team>('PATCH', `/v1/teams/${encodeURIComponent(teamID)}`, input);
  }

  setTeamRolesLocked(teamID: string, locked: boolean): Promise<Team> {
    return this.request<Team>('PATCH', `/v1/teams/${encodeURIComponent(teamID)}`, { roles_locked: locked });
  }

  /** Whether the signed-in user holds the capability, on a team or globally. */
  async can(capability: string, teamID?: string): Promise<boolean> {
    const body: Record<string, unknown> = { capability };
    if (teamID) body.resource = { type: 'team', team: teamID };
    const out = await this.request<{ allowed: boolean }>('POST', '/v1/authz/check', body);
    return out.allowed;
  }

  listRoles(): Promise<Role[]> {
    return this.get<Role[]>('/v1/roles');
  }

  listRoleDocuments(roleID: string): Promise<Document[]> {
    return this.get<Document[]>(`/v1/roles/${encodeURIComponent(roleID)}/documents`);
  }

  createRoleDocument(roleID: string, body: MemoryInput): Promise<Document> {
    return this.request<Document>('POST', `/v1/roles/${encodeURIComponent(roleID)}/documents`, body);
  }

  async listModelIssues(): Promise<ModelIssue[]> {
    const out = await this.get<{ issues?: ModelIssue[] }>('/v1/model-issues');
    return out.issues ?? [];
  }

  listAgents(): Promise<Agent[]> {
    return this.get<Agent[]>('/v1/agents');
  }

  getAgent(agentID: string): Promise<AgentDetail> {
    return this.get<AgentDetail>(agentPath(agentID));
  }

  createAgent(input: CreateAgentInput): Promise<Agent> {
    return this.request<Agent>('POST', '/v1/agents', input);
  }

  /**
   * Deletes the agent with its VM. Fails with the code nexus_unreachable when Nexus doesn't answer;
   * force then removes the agent anyway.
   */
  deleteAgent(agentID: string, force = false): Promise<void> {
    return this.request<void>('DELETE', `${agentPath(agentID)}${force ? '?force=true' : ''}`);
  }

  /** Replaces every role assignment of the agent. */
  setAgentRoles(agentID: string, roles: AgentRole[]): Promise<AgentRole[]> {
    return this.request<AgentRole[]>('PUT', `${agentPath(agentID)}/roles`, {
      roles: roles.map((r) => ({ role_id: r.RoleID, priority: r.Priority })),
    });
  }

  setAgentAccess(agentID: string, state: AgentAccessState, reason = ''): Promise<{ access_state?: AgentAccessState }> {
    return this.request('PUT', `${agentPath(agentID)}/access`, { access_state: state, ...(reason ? { reason } : {}) });
  }

  /** Starts the agent's VM or recreates it from its wake spec; returns at once. */
  wakeAgent(agentID: string): Promise<WakeResult> {
    return this.request<WakeResult>('POST', `${agentPath(agentID)}/wake`);
  }

  /** Returns a broken agent to its last verified image and profile, if Hive finds it broken. */
  recoverAgent(agentID: string): Promise<RecoverResult> {
    return this.request<RecoverResult>('POST', `${agentPath(agentID)}/recover`);
  }

  /** Undefined while the agent has no wake spec. */
  async getWakeSpec(agentID: string): Promise<WakeSpec | undefined> {
    try {
      return await this.get<WakeSpec>(`${agentPath(agentID)}/wake-spec`);
    } catch (err) {
      if (err instanceof APIError && err.status === 404) return undefined;
      throw err;
    }
  }

  putWakeSpec(agentID: string, spec: WakeSpecInput): Promise<WakeSpec> {
    return this.request<WakeSpec>('PUT', `${agentPath(agentID)}/wake-spec`, spec);
  }

  deleteWakeSpec(agentID: string): Promise<void> {
    return this.request<void>('DELETE', `${agentPath(agentID)}/wake-spec`);
  }

  async listToolSets(): Promise<ToolSet[]> {
    return (await this.get<ToolSet[] | null>('/v1/tool-sets')) ?? [];
  }

  /** Creates the tool set or replaces it. */
  putToolSet(name: string, input: ToolSetInput): Promise<ToolSet> {
    return this.request<ToolSet>('PUT', `/v1/tool-sets/${encodeURIComponent(name)}`, input);
  }

  /** Refused with 409 while an agent uses the set. */
  deleteToolSet(name: string): Promise<void> {
    return this.request<void>('DELETE', `/v1/tool-sets/${encodeURIComponent(name)}`);
  }

  setMemoryMarks(docID: string, marks: MemoryMarks): Promise<Document> {
    return this.request<Document>('PATCH', `/v1/memory/${encodeURIComponent(docID)}/marks`, marks);
  }

  /** Returns at once; the agent's `Switch.step` tells the progress. */
  switchAgent(agentID: string, enabled: boolean, now = false): Promise<Agent> {
    return this.request<Agent>('PUT', `/v1/agents/${encodeURIComponent(agentID)}/switch`, now ? { enabled, now } : { enabled });
  }

  listAgentMemory(agentID: string): Promise<Document[]> {
    return this.get<Document[]>(`/v1/agents/${encodeURIComponent(agentID)}/memory`);
  }

  createAgentMemory(agentID: string, body: MemoryInput): Promise<Document> {
    return this.request<Document>('POST', `/v1/agents/${encodeURIComponent(agentID)}/memory`, body);
  }

  /** Full-text search of the memory the caller may read, best match first. */
  searchMemory(q: string, opts: { level?: string; owner?: string; limit?: number } = {}): Promise<MemorySearchResult[]> {
    const params = new URLSearchParams({ q });
    if (opts.level) params.set('level', opts.level);
    if (opts.owner) params.set('owner', opts.owner);
    if (opts.limit) params.set('limit', String(opts.limit));
    return this.get<MemorySearchResult[]>(`/v1/memory/search?${params.toString()}`);
  }

  /** Memory document counts per level and owner, without reading the documents. */
  async countMemory(): Promise<MemoryCounts> {
    return { levels: (await this.get<MemoryCounts>('/v1/memory/counts'))?.levels ?? [] };
  }

  /** Versions of a document, newest first, without content. */
  listRevisions(docID: string, before?: number): Promise<RevisionPage> {
    const q = before ? `?before=${before}` : '';
    return this.get<RevisionPage>(`${documentPath(docID)}/revisions${q}`);
  }

  getRevision(docID: string, number: number): Promise<Revision> {
    return this.get<Revision>(`${documentPath(docID)}/revisions/${number}`);
  }

  /** Writes a version as a new version; a deleted document comes back. `revision` must be the latest version, if given. */
  restoreRevision(docID: string, number: number, revision?: number): Promise<Document> {
    return this.request<Document>('POST', `${documentPath(docID)}/revisions/${number}/restore`, undefined, revision);
  }

  purgeRevisions(body: PurgeRequest): Promise<PurgeResult> {
    return this.request<PurgeResult>('POST', '/v1/document-revisions/purge', body);
  }

  listDeletedDocuments(opts: { level?: string; owner?: string; cursor?: number } = {}): Promise<DeletedPage> {
    const params = new URLSearchParams();
    if (opts.level) params.set('level', opts.level);
    if (opts.owner) params.set('owner', opts.owner);
    if (opts.cursor) params.set('cursor', String(opts.cursor));
    const q = params.toString();
    return this.get<DeletedPage>(`/v1/documents/deleted${q ? `?${q}` : ''}`);
  }


  /** Reads any document the caller may read, such as a deep-linked one. */
  getDocument(docID: string): Promise<Document> {
    return this.get<Document>(documentPath(docID));
  }

  /** Updates any document, such as an agent's memory. `revision`, here and below, must be its current one, if given. */
  updateDocument(docID: string, body: MemoryInput, revision?: number): Promise<Document> {
    return this.request<Document>('PUT', documentPath(docID), body, revision);
  }

  deleteDocument(docID: string): Promise<void> {
    return this.request<void>('DELETE', documentPath(docID));
  }

  /** The files attached to a document, oldest first. */
  async listDocumentAttachments(docID: string): Promise<DocumentAttachment[]> {
    // An empty list is omitted from the answer.
    return (await this.get<{ attachments?: DocumentAttachment[] }>(attachmentPath(docID))).attachments ?? [];
  }

  /**
   * Sends the file directly to Hive's object storage, or to Hive itself when it
   * has none or is older than direct uploads.
   */
  async uploadDocumentAttachment(docID: string, file: File): Promise<DocumentAttachment> {
    const uploads = `${attachmentPath(docID)}/uploads`;
    let target: AttachmentUploadTarget;
    try {
      target = await this.request<AttachmentUploadTarget>('POST', uploads, {
        filename: file.name,
        content_type: file.type,
        size_bytes: String(file.size),
      });
    } catch (err) {
      if (err instanceof APIError && (err.status === 405 || err.status === 404)) return this.uploadAttachmentForm(docID, file);
      throw err;
    }
    // The browser sets Content-Length itself, to the size of the file.
    const headers = Object.fromEntries(Object.entries(target.headers ?? {}).filter(([k]) => k.toLowerCase() !== 'content-length'));
    const sent = await fetch(target.upload_url, {
      method: target.method,
      headers,
      body: file,
      credentials: 'omit',
      cache: 'no-store',
      referrerPolicy: 'no-referrer',
    });
    if (!sent.ok) throw new APIError(sent.status, `HTTP ${sent.status}`);
    const commit = () => this.request<DocumentAttachment>('POST', `${uploads}/${encodeURIComponent(target.upload_id)}/commit`, {});
    try {
      return await commit();
    } catch (err) {
      // Sent again after a lost answer or a temporary failure, it gives the same attachment.
      if (err instanceof APIError && err.status < 500) throw err;
      return commit();
    }
  }

  private uploadAttachmentForm(docID: string, file: File): Promise<DocumentAttachment> {
    const form = new FormData();
    // The file part's own name gets escaped by browsers; the field is exact.
    form.append('filename', file.name);
    form.append('file', file);
    return this.request<DocumentAttachment>('POST', attachmentPath(docID), form);
  }

  deleteDocumentAttachment(docID: string, attID: string): Promise<void> {
    return this.request<void>('DELETE', attachmentPath(docID, attID));
  }

  /**
   * Where the browser gets the file: as a download or, with inline, to show in
   * place, which Hive only allows for PNG, JPEG, WebP and GIF images.
   */
  documentAttachmentUrl(docID: string, attID: string, opts: { inline?: boolean } = {}): string {
    return `${this.base}${attachmentPath(docID, attID)}${opts.inline ? '?inline=1' : ''}`;
  }

  /** Replaces name, team, model and runtime; project is tri-state. */
  updateAgent(agentID: string, body: UpdateAgentInput): Promise<Agent> {
    return this.request<Agent>('PUT', `/v1/agents/${encodeURIComponent(agentID)}`, body);
  }

  listOrgMemory(): Promise<Document[]> {
    return this.get<Document[]>('/v1/org/memory');
  }

  createOrgMemory(body: MemoryInput): Promise<Document> {
    return this.request<Document>('POST', '/v1/org/memory', body);
  }

  updateOrgMemory(docID: string, body: MemoryInput, revision?: number): Promise<Document> {
    return this.request<Document>('PUT', `/v1/org/memory/${encodeURIComponent(docID)}`, body, revision);
  }

  deleteOrgMemory(docID: string): Promise<void> {
    return this.request<void>('DELETE', `/v1/org/memory/${encodeURIComponent(docID)}`);
  }

  listTeamMemory(teamID: string): Promise<Document[]> {
    return this.get<Document[]>(scopedMemoryPath('teams', teamID));
  }

  createTeamMemory(teamID: string, body: MemoryInput): Promise<Document> {
    return this.request<Document>('POST', scopedMemoryPath('teams', teamID), body);
  }

  updateTeamMemory(teamID: string, docID: string, body: MemoryInput, revision?: number): Promise<Document> {
    return this.request<Document>('PUT', scopedMemoryPath('teams', teamID, docID), body, revision);
  }

  deleteTeamMemory(teamID: string, docID: string): Promise<void> {
    return this.request<void>('DELETE', scopedMemoryPath('teams', teamID, docID));
  }

  listProjectMemory(projectID: string): Promise<Document[]> {
    return this.get<Document[]>(scopedMemoryPath('projects', projectID));
  }

  createProjectMemory(projectID: string, body: MemoryInput): Promise<Document> {
    return this.request<Document>('POST', scopedMemoryPath('projects', projectID), body);
  }

  updateProjectMemory(projectID: string, docID: string, body: MemoryInput, revision?: number): Promise<Document> {
    return this.request<Document>('PUT', scopedMemoryPath('projects', projectID, docID), body, revision);
  }

  deleteProjectMemory(projectID: string, docID: string): Promise<void> {
    return this.request<void>('DELETE', scopedMemoryPath('projects', projectID, docID));
  }

  listProjects(teamID?: string): Promise<Project[]> {
    return this.get<Project[]>(`/v1/projects${teamQuery(teamID)}`);
  }

  createProject(input: { name: string; team_id: string }): Promise<Project> {
    return this.request<Project>('POST', '/v1/projects', input);
  }

  /** Renames a project or moves it to another team; a missing field stays as it is. */
  updateProject(id: string, input: { name?: string; team_id?: string }): Promise<Project> {
    return this.request<Project>('PATCH', `/v1/projects/${encodeURIComponent(id)}`, input);
  }

  async getProjectLeads(id: string): Promise<ProjectLeads> {
    return withLeads(await this.get<ProjectLeads>(`/v1/projects/${encodeURIComponent(id)}/leads`));
  }

  /** Replaces the Leads; refused with 409 when they changed since `revision`. */
  async setProjectLeads(id: string, revision: string, agentIDs: string[]): Promise<ProjectLeads> {
    const body = {
      expected_revision: revision,
      ...(agentIDs.length > 0 ? { lead_agent_ids: agentIDs } : { clear_all: true }),
    };
    return withLeads(await this.request<ProjectLeads>('PUT', `/v1/projects/${encodeURIComponent(id)}/leads`, body));
  }

  deleteProject(id: string): Promise<void> {
    return this.request<void>('DELETE', `/v1/projects/${encodeURIComponent(id)}`);
  }

  listBasePrompts(teamID?: string): Promise<BasePrompt[]> {
    return this.get<BasePrompt[]>(`/v1/base-prompts${teamQuery(teamID)}`);
  }

  createBasePrompt(input: CreateBasePromptInput): Promise<BasePrompt> {
    return this.request<BasePrompt>('POST', '/v1/base-prompts', input);
  }

  getBasePrompt(id: string): Promise<BasePrompt> {
    return this.get<BasePrompt>(`/v1/base-prompts/${encodeURIComponent(id)}`);
  }

  /** `revision` must be its current one, if given. */
  updateBasePrompt(id: string, input: UpdateBasePromptInput, revision?: number): Promise<BasePrompt> {
    return this.request<BasePrompt>('PATCH', `/v1/base-prompts/${encodeURIComponent(id)}`, input, revision);
  }

  deleteBasePrompt(id: string): Promise<void> {
    return this.request<void>('DELETE', `/v1/base-prompts/${encodeURIComponent(id)}`);
  }

  listTeamTasks(teamID: string): Promise<Task[]> {
    return this.get<Task[]>(`/v1/teams/${encodeURIComponent(teamID)}/tasks`);
  }

  /** The caller's own agent record; 404 for callers that are not agents. */
  getMe(): Promise<Agent> {
    return this.get<Agent>('/v1/agents/me');
  }

  /** Resolves true only for holders of agent:manage across all teams. */
  canManageCatalog(): Promise<boolean> {
    return this.allowed('/v1/api-keys');
  }

  /** Resolves true only for holders of agent:manage on the agent's team. */
  canManageAgent(agentID: string): Promise<boolean> {
    return this.allowed(`/v1/agents/${encodeURIComponent(agentID)}/permissions`);
  }

  /**
   * Reports whether a read guarded by a capability is permitted. Other
   * failures count as permitted: the server still authorizes every write, so
   * an unrelated error must not lock an admin out of switching accounts.
   */
  private async allowed(path: string): Promise<boolean> {
    try {
      await this.get<unknown>(path);
      return true;
    } catch (err) {
      return !(err instanceof APIError && (err.status === 401 || err.status === 403));
    }
  }

  listAccounts(): Promise<ProviderAccount[]> {
    return this.get<ProviderAccount[]>('/v1/catalog/accounts');
  }

  createAccount(name: string, input: ProviderAccountInput): Promise<ProviderAccount> {
    return this.request<ProviderAccount>('POST', '/v1/catalog/accounts', { name, ...input });
  }

  updateAccount(name: string, input: ProviderAccountInput): Promise<ProviderAccount> {
    return this.request<ProviderAccount>('PATCH', accountPath(name), input);
  }

  deleteAccount(name: string): Promise<void> {
    return this.request<void>('DELETE', accountPath(name));
  }

  getSignIn(account: string): Promise<AccountSignIn> {
    return this.get<AccountSignIn>(`${accountPath(account)}/sign-in`);
  }

  /** Asks the keeper to run the provider's program; the link comes later. */
  startSignIn(account: string): Promise<unknown> {
    return this.request<unknown>('POST', `${accountPath(account)}/sign-in/start`);
  }

  /** Posts the encrypted answer. The content is a secret: never put it in a URL or a message. */
  sendSealed(account: string, requestID: string, sealed: string): Promise<unknown> {
    return this.request<unknown>('POST', `${accountPath(account)}/sign-in/sealed`, { request_id: requestID, sealed });
  }

  getSignInSettings(): Promise<SignInSettings> {
    return this.get<SignInSettings>('/v1/catalog/sign-in-settings');
  }

  /** Credential names known to Hive; empty when the server has no such endpoint. */
  async listCredentials(): Promise<Credential[]> {
    try {
      const body = await this.get<{ credentials?: Credential[] | null } | undefined>('/v1/catalog/credentials');
      return body?.credentials ?? [];
    } catch (err) {
      if (err instanceof APIError && err.status === 404) return [];
      throw err;
    }
  }

  listModels(account: string): Promise<CatalogModels> {
    return this.get<CatalogModels>(`${accountPath(account)}/models`);
  }

  addModels(account: string, models: DiscoveredModelInput[]): Promise<CatalogModels> {
    return this.request<CatalogModels>('PUT', `${accountPath(account)}/models`, { models });
  }

  listPresets(): Promise<ModelPreset[]> {
    return this.get<ModelPreset[]>('/v1/catalog/presets');
  }

  createPreset(name: string, input: ModelPresetInput): Promise<ModelPreset> {
    return this.request<ModelPreset>('POST', '/v1/catalog/presets', { name, ...input });
  }

  updatePreset(name: string, input: ModelPresetInput): Promise<ModelPreset> {
    return this.request<ModelPreset>('PATCH', presetPath(name), input);
  }

  deletePreset(name: string): Promise<void> {
    return this.request<void>('DELETE', presetPath(name));
  }

  async listRuntimeImages(): Promise<RuntimeImage[]> {
    // An empty list is omitted from the answer.
    return (await this.get<{ images?: RuntimeImage[] }>('/v1/runtime-images')).images ?? [];
  }

  /** Sets the image of a runtime and tool set, adding or changing the entry. */
  putRuntimeImage(runtime: string, toolSet: string, image: string): Promise<RuntimeImage> {
    return this.request<RuntimeImage>('PUT', runtimeImagePath(runtime, toolSet), { image });
  }

  deleteRuntimeImage(runtime: string, toolSet: string): Promise<void> {
    return this.request<void>('DELETE', runtimeImagePath(runtime, toolSet));
  }

  async listRuntimeEnv(): Promise<RuntimeEnv[]> {
    // An empty list is omitted from the answer.
    return (await this.get<{ runtimes?: RuntimeEnv[] }>('/v1/runtime-env')).runtimes ?? [];
  }

  /** Replaces all variables of a runtime, adding or changing the entry. */
  putRuntimeEnv(runtime: string, env: Record<string, string>): Promise<RuntimeEnv> {
    return this.request<RuntimeEnv>('PUT', runtimeEnvPath(runtime), { env });
  }

  deleteRuntimeEnv(runtime: string): Promise<void> {
    return this.request<void>('DELETE', runtimeEnvPath(runtime));
  }

  /** Resolves true only for holders of policy:manage or policy:admin. */
  canManageKeepers(): Promise<boolean> {
    return this.allowed(KEEPERS_PATH);
  }

  /** Resolves true only for holders of policy:manage or policy:admin, on a Hive that has setup grants and a policy. */
  async canManageSetupGrants(): Promise<boolean> {
    const held = await Promise.all([this.can('policy:manage').catch(() => false), this.can('policy:admin').catch(() => false)]);
    return held.includes(true) && this.allowed(`${SETUP_GRANTS_PATH}/rules`);
  }

  async listSetupGrantRules(): Promise<SetupGrantRules> {
    // ProtoJSON leaves empty lists out.
    const out = await this.get<Partial<SetupGrantRules>>(`${SETUP_GRANTS_PATH}/rules`);
    return { rules: out.rules ?? [], operations: out.operations ?? [], revision: out.revision ?? '0' };
  }

  /** Issues grants for teams created from now on; 409 when base_revision isn't the current revision. */
  enableSetupGrants(change: SetupGrantRuleChange): Promise<unknown> {
    return this.request('POST', `${SETUP_GRANTS_PATH}/rules/enable`, change);
  }

  /** Stops issuing grants; issued ones keep working. */
  disableSetupGrants(change: SetupGrantRuleChange): Promise<unknown> {
    return this.request('POST', `${SETUP_GRANTS_PATH}/rules/disable`, change);
  }

  /** One page of the issued grants. */
  async listSetupGrants(filter: SetupGrantFilter = {}): Promise<SetupGrantPage> {
    const q = new URLSearchParams();
    for (const [k, v] of Object.entries(filter)) if (v) q.set(k, String(v));
    const query = q.toString();
    const out = await this.get<Partial<SetupGrantPage>>(`${SETUP_GRANTS_PATH}/grants${query ? `?${query}` : ''}`);
    return { ...out, grants: out.grants ?? [] };
  }

  /** Revokes one grant for good. */
  revokeSetupGrant(grant: Pick<SetupGrant, 'service_principal' | 'operation' | 'team_id'> & { note?: string }): Promise<unknown> {
    return this.request('POST', `${SETUP_GRANTS_PATH}/grants/revoke`, grant);
  }

  /** Revokes grants for good and returns how many. Rules stay as they are. */
  async bulkRevokeSetupGrants(revocation: SetupGrantBulkRevocation): Promise<number> {
    const out = await this.request<{ revoked_count?: number }>('POST', `${SETUP_GRANTS_PATH}/grants/bulk-revoke`, revocation);
    return out.revoked_count ?? 0;
  }

  getKeeperSettings(): Promise<KeeperSettings> {
    return this.get<KeeperSettings>(KEEPERS_PATH);
  }

  /** Changes the given keepers; an empty one is cleared. */
  putKeeperSettings(change: KeeperSettings): Promise<KeeperSettings> {
    return this.request<KeeperSettings>('PUT', KEEPERS_PATH, change);
  }

  /**
   * Every readable agent's profile in one request. Undefined when the server
   * predates the endpoint, so the caller can read them one by one.
   */
  async listAgentProfiles(): Promise<AgentProfile[] | undefined> {
    try {
      return (await this.get<AgentProfile[]>('/v1/agent-profiles')) ?? [];
    } catch (err) {
      if (err instanceof APIError && (err.status === 404 || err.status === 405)) return undefined;
      throw err;
    }
  }

  /** The prompts, roles, memory and profile Hive composes for the agent. */
  getProvisioning(agentID: string): Promise<Provisioning> {
    return this.get<Provisioning>(`/v1/agents/${encodeURIComponent(agentID)}/provisioning`);
  }

  /**
   * observeApplied asks Hive to check the agent's running VM for its applied
   * revision when the stored one is missing or stale (single-agent views only).
   */
  getAgentProfile(agentID: string, opts: { observeApplied?: boolean } = {}): Promise<AgentProfile> {
    return this.get<AgentProfile>(`${profilePath('agents', agentID)}${opts.observeApplied ? '?observe_applied=true' : ''}`);
  }

  putAgentProfile(agentID: string, input: ProfileInput): Promise<AgentProfile> {
    return this.request<AgentProfile>('PUT', profilePath('agents', agentID), input);
  }

  deleteAgentProfile(agentID: string, applyImmediately: boolean): Promise<AgentProfile> {
    return this.request<AgentProfile>(
      'DELETE',
      `${profilePath('agents', agentID)}?apply_immediately=${applyImmediately}`,
    );
  }

  /** The agent's latest replacement; undefined when the server has no such endpoint. */
  async getReplacements(agentID: string): Promise<AgentReplacements | undefined> {
    try {
      return await this.get<AgentReplacements>(`/v1/agents/${encodeURIComponent(agentID)}/replacements?limit=1`);
    } catch (err) {
      if (err instanceof APIError && err.status === 404) return undefined;
      throw err;
    }
  }

  /** Queues a graceful replacement: the agent finishes its turn first. */
  replaceAgent(agentID: string): Promise<Replacement> {
    return this.request<Replacement>('POST', `/v1/agents/${encodeURIComponent(agentID)}/replace`);
  }

  getTeamProfile(teamID: string): Promise<TeamProfile> {
    return this.get<TeamProfile>(profilePath('teams', teamID));
  }

  putTeamProfile(teamID: string, input: ProfileInput): Promise<TeamProfile> {
    return this.request<TeamProfile>('PUT', profilePath('teams', teamID), input);
  }

  deleteTeamProfile(teamID: string, applyImmediately: boolean): Promise<TeamProfile> {
    return this.request<TeamProfile>(
      'DELETE',
      `${profilePath('teams', teamID)}?apply_immediately=${applyImmediately}`,
    );
  }
  /** Previews (dry_run) or starts an account rollout. */
  createRollout(input: RolloutRequest): Promise<RolloutStart> {
    return this.request<RolloutStart>('POST', '/v1/account-rollouts', input);
  }

  listRollouts(limit = 20): Promise<Rollout[]> {
    return this.get<Rollout[]>(`/v1/account-rollouts?limit=${limit}`);
  }

  /** The rollout, or the active one; undefined when there is none. */
  async getRollout(id: string | 'active'): Promise<Rollout | undefined> {
    try {
      return await this.get<Rollout>(rolloutPath(id));
    } catch (err) {
      if (err instanceof APIError && err.status === 404) return undefined;
      throw err;
    }
  }

  /** The agents with auto switch on that the caller may switch (agent:auto-switch or agent:manage). */
  async listAutoSwitchAgents(): Promise<AutoSwitchAgent[]> {
    return (await this.get<{ agents?: AutoSwitchAgent[] }>('/v1/auto-switch/agents'))?.agents ?? [];
  }

  pauseRollout(id: string): Promise<Rollout> {
    return this.request<Rollout>('POST', `${rolloutPath(id)}/pause`);
  }

  /** Continues a paused rollout and retries its failed agents. */
  resumeRollout(id: string): Promise<Rollout> {
    return this.request<Rollout>('POST', `${rolloutPath(id)}/resume`);
  }

  /** Agents already switched stay switched; the rest are left unchanged. */
  cancelRollout(id: string): Promise<Rollout> {
    return this.request<Rollout>('POST', `${rolloutPath(id)}/cancel`);
  }

  /** Leaves out a waiting or failed agent; a paused rollout stays paused. */
  skipRolloutAgent(id: string, agentID: string): Promise<Rollout> {
    return this.request<Rollout>('POST', `${rolloutPath(id)}/skip/${encodeURIComponent(agentID)}`);
  }
}

function agentPath(id: string): string {
  return `/v1/agents/${encodeURIComponent(id)}`;
}

function documentPath(id: string): string {
  return `/v1/documents/${encodeURIComponent(id)}`;
}

function attachmentPath(docID: string, attID?: string): string {
  const base = `${documentPath(docID)}/attachments`;
  return attID === undefined ? base : `${base}/${encodeURIComponent(attID)}`;
}

function scopedMemoryPath(scope: 'teams' | 'projects', id: string, docID?: string): string {
  const base = `/v1/${scope}/${encodeURIComponent(id)}/memory`;
  return docID === undefined ? base : `${base}/${encodeURIComponent(docID)}`;
}

function teamQuery(teamID?: string): string {
  return teamID ? `?team_id=${encodeURIComponent(teamID)}` : '';
}

function rolloutPath(id: string): string {
  return `/v1/account-rollouts/${encodeURIComponent(id)}`;
}

function accountPath(name: string): string {
  return `/v1/catalog/accounts/${encodeURIComponent(name)}`;
}

function presetPath(name: string): string {
  return `/v1/catalog/presets/${encodeURIComponent(name)}`;
}

const SETUP_GRANTS_PATH = '/v1/policy/setup-grants';

const KEEPERS_PATH = '/v1/settings/keepers';

function runtimeEnvPath(runtime: string): string {
  return `/v1/runtime-env/${encodeURIComponent(runtime)}`;
}

function runtimeImagePath(runtime: string, toolSet: string): string {
  return `/v1/runtime-images/${encodeURIComponent(runtime)}/${encodeURIComponent(toolSet)}`;
}

function profilePath(scope: 'agents' | 'teams', id: string): string {
  return `/v1/${scope}/${encodeURIComponent(id)}/profile`;
}
