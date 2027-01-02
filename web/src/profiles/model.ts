// Pure profile logic shared by the runtime configuration views. The server
// stays authoritative: these helpers only predict and explain what
// internal/domain/profiles.go resolves.
import type {
  Agent,
  AgentProfile,
  AgentReplacements,
  AgentSwitch,
  AutoSwitch,
  Credential,
  DiscoveredModel,
  ModelPreset,
  ModelPresetInput,
  ProfileInput,
  ProfileSpec,
  ProviderAccount,
  ProviderAccountInput,
  ReplacementState,
  Settings,
  SwitchStep,
} from '../api';
import { AutoSwitchForm, MAX_AUTO_SWITCH_ACCOUNTS, autoSwitchToForm, routingOf, sameAutoSwitch } from './autoswitchform';

export interface AccountKind {
  kind: string;
  label: string;
  runtime: string;
  harness: string;
  provider: string;
  credentialRequired: boolean;
  baseURLRequired: boolean;
  /** The server refuses a base URL and runtime, harness or provider overrides. */
  fixed?: boolean;
  /** The server refuses a base URL: the key only goes to the provider's own endpoint. */
  noBaseURL?: boolean;
  /** Signs in with a shared login rather than a secret. */
  sharedLogin?: boolean;
  /** The user signs in from the UI; the server names the credential of a new account. */
  signsIn?: boolean;
  /** Settings the server refuses for this kind. */
  unsupportedSettings?: string[];
  /** Offers the reasoning effort settings. */
  effort?: boolean;
}

export const ACCOUNT_KINDS: AccountKind[] = [
  { kind: 'claude-acp', label: 'Claude (ACP subscription)', runtime: 'adjutant-acp', harness: 'claude-agent-acp', provider: 'anthropic', credentialRequired: true, baseURLRequired: false },
  { kind: 'agy-acp', label: 'Antigravity (ACP subscription)', runtime: 'adjutant-acp', harness: 'agy', provider: 'google', credentialRequired: false, baseURLRequired: false },
  { kind: 'github-copilot', label: 'GitHub Copilot (ACP)', runtime: 'adjutant-acp', harness: 'copilot', provider: 'github-copilot', credentialRequired: false, baseURLRequired: false },
  { kind: 'grok-acp', label: 'Grok (ACP subscription)', runtime: 'adjutant-acp', harness: 'grok', provider: 'xai', credentialRequired: false, baseURLRequired: false },
  { kind: 'anthropic-api', label: 'Anthropic API', runtime: 'adjutant-native', harness: 'anthropic-loop', provider: 'anthropic', credentialRequired: true, baseURLRequired: false },
  { kind: 'google-api', label: 'Google API', runtime: 'adjutant-native', harness: 'openai-loop', provider: 'google', credentialRequired: true, baseURLRequired: false },
  { kind: 'xai-api', label: 'xAI API', runtime: 'adjutant-native', harness: 'responses-loop', provider: 'xai', credentialRequired: true, baseURLRequired: false, noBaseURL: true, effort: true },
  { kind: 'openai-compatible', label: 'OpenAI-compatible endpoint', runtime: 'adjutant-native', harness: 'openai-loop', provider: 'openai-compatible', credentialRequired: false, baseURLRequired: true },
  {
    kind: 'openai-chatgpt', label: 'ChatGPT (subscription)', runtime: 'adjutant-native', harness: 'responses-loop', provider: 'openai-chatgpt', credentialRequired: true, baseURLRequired: false,
    fixed: true, sharedLogin: true, signsIn: true, effort: true,
    unsupportedSettings: ['temperature', 'top_p', 'max_output_tokens', 'echo_reasoning_content', 'extra_body'],
  },
];

/**
 * Kinds that sign in from the account page with their provider's own program.
 * Copilot is left out until the sign-in service supports it: add its line here.
 */
export const SIGN_IN_PROGRAMS: {
  kind: string;
  provider: string;
  /** Suggested name of a new account. */
  accountName: string;
  /** Suggested while the account's model list is empty, where the sign-in service reports no models. */
  fallbackModel?: string;
}[] = [
  { kind: 'claude-acp', provider: 'Claude', accountName: 'claude' },
  { kind: 'agy-acp', provider: 'Antigravity', accountName: 'antigravity', fallbackModel: 'gemini-helium-medium' },
  { kind: 'grok-acp', provider: 'Grok', accountName: 'grok' },
];

export const signInProgram = (kind: string) => SIGN_IN_PROGRAMS.find((p) => p.kind === kind);

/** Whether the account page can sign in to the account itself: an offered kind, and a keeper that runs the program. */
export const startsSignIn = (account: { kind: string; keeper?: string }): boolean =>
  !!signInProgram(account.kind) && !!account.keeper;

/** API key kinds whose key can be entered on this page: a keeper stores it. */
export const KEY_KINDS = ['anthropic-api', 'google-api', 'xai-api', 'openai-compatible'];

/** Whether accounts of the kind can take a key entered on this page. */
export const takesKey = (kind: string): boolean => KEY_KINDS.includes(kind);

/** An API key account whose key a keeper stores: its key is entered on this page. */
export const keptKey = (account: { kind: string; keeper?: string }): boolean => takesKey(account.kind) && !!account.keeper;

export const knownKind = (kind: string): AccountKind | undefined =>
  ACCOUNT_KINDS.find((k) => k.kind === kind);

/** What decides how an account behaves. */
export type AccountRef = { kind: string; runtime?: string };

/** ACP accounts drive a vendor CLI, which owns sampling and endpoint settings. */
export function isACP(account: AccountRef | undefined): boolean {
  if (!account) return false;
  return account.kind.endsWith('-acp') || account.runtime === 'adjutant-acp' || knownKind(account.kind)?.runtime === 'adjutant-acp';
}

/** Whether the account signs in with a shared login rather than a secret. */
export const usesSharedLogin = (account: AccountRef): boolean =>
  isACP(account) || !!knownKind(account.kind)?.sharedLogin;

/** Settings that only the API runtimes understand. */
export const API_ONLY_SETTINGS = ['temperature', 'top_p', 'compact_threshold', 'echo_reasoning_content', 'extra_body'];

/** Settings to hide and drop for an account; none without one. */
export const unsupportedSettings = (account: AccountRef | undefined): string[] =>
  isACP(account) ? API_ONLY_SETTINGS : ((account && knownKind(account.kind)?.unsupportedSettings) ?? []);

/** Settings for the effort fields, which only some kinds show. The form keeps them in `other`. */
export const EFFORT_SETTINGS = ['reasoning_effort', 'compact_reasoning_effort'];

export const hasEffort = (account: AccountRef | undefined): boolean => !!account && !!knownKind(account.kind)?.effort;

const KNOWN_SETTINGS = ['context_window', ...API_ONLY_SETTINGS];

// --- agents ---

export type AgentCategory = 'lead' | 'project' | 'other';

export const CATEGORY_LABEL: Record<AgentCategory, string> = {
  lead: 'Lead',
  project: 'Project default',
  other: 'Agent',
};

/** A `<project>-dev` agent's profile is that project's default worker profile. */
export function categorize(agent: Agent, leadIDs: ReadonlySet<string>): AgentCategory {
  const names = [agent.ID, agent.Name];
  if (names.some((n) => n.endsWith('-dev'))) return 'project';
  if (names.some((n) => n.endsWith('-lead')) || leadIDs.has(agent.ID)) return 'lead';
  return 'other';
}

export interface AgentRow {
  agent: Agent;
  teamName: string;
  category: AgentCategory;
  editable: boolean;
  /** agent:manage on the agent's team (a lead may edit without it). */
  manageable?: boolean;
  profile?: AgentProfile;
  /** Why the profile could not be read. */
  error?: string;
  /** Read only for agents with a registered VM. */
  replacements?: AgentReplacements;
}

/** Whether a replacement is queued or running, so that its status still changes. */
export function isReplacing(row: AgentRow): boolean {
  const state = row.replacements?.replacements[0]?.state;
  return state !== undefined && state !== 'applied' && state !== 'failed';
}

/** Runtime names Adjutant treats as the same runtime. */
const RUNTIME_ALIASES: Record<string, string> = {
  'adjutant-openai': 'adjutant-native',
  openai: 'native',
};

/** Runtime names that all mean Adjutant's OpenAI-compatible runtime. */
const OPENAI_RUNTIMES = new Set(['adjutant-openai', 'adjutant-native', 'openai', 'native']);

/**
 * Whether a and b name the same runtime, by Hive's rule
 * (domain.RuntimesEquivalent): equal apart from case, or both one of
 * adjutant-openai, adjutant-native, openai and native.
 */
export function runtimesEquivalent(a: string, b: string): boolean {
  const la = a.trim().toLowerCase();
  const lb = b.trim().toLowerCase();
  return la === lb || (OPENAI_RUNTIMES.has(la) && OPENAI_RUNTIMES.has(lb));
}

function sameRuntime(a: string, b: string): boolean {
  const norm = (r: string) => {
    const l = r.trim().toLowerCase();
    return RUNTIME_ALIASES[l] ?? l;
  };
  return norm(a) === norm(b);
}

/**
 * How the profile an agent runs differs from its target: `pending` when a
 * turn-boundary reload picks it up, `replace` when the runtime or ACP harness
 * changes and only a replacement applies it, `failed` when the replacement for
 * the saved profile failed (it stays saved and pending; `reason` says why),
 * and `asleep` when a sleeping agent was switched and starts on the new image
 * at its next wake (not verified until it reports).
 */
export interface ProfileDrift {
  kind: 'pending' | 'replace' | 'failed' | 'asleep';
  applied: number;
  target: number;
  reason?: string;
}

/**
 * The drift between what the agent last reported running and its current
 * profile revision. Undefined when in sync, unknown, or while a replacement
 * is underway.
 */
export function profileDrift(row: AgentRow): ProfileDrift | undefined {
  const eff = row.profile?.effective;
  const applied = eff?.applied_profile_revision;
  if (!eff || applied == null || applied >= eff.profile_revision || isReplacing(row)) return undefined;
  const target = eff.profile_revision;
  if (!needsReplacement(eff)) return { kind: 'pending', applied, target };
  // The latest replacement was for this revision (or a later one).
  const last = row.replacements?.replacements[0];
  if (last && last.target_revision >= target) {
    if (last.state === 'failed') return { kind: 'failed', applied, target, reason: last.error };
    if (last.state === 'applied') return { kind: 'asleep', applied, target };
  }
  return { kind: 'replace', applied, target };
}

/** Badge, colour, tooltip and caption of a drift. */
export function driftView(d: ProfileDrift): { badge: string; color: 'info' | 'warning' | 'error'; title: string; caption: string } {
  switch (d.kind) {
    case 'pending':
      return {
        badge: `Pending rev ${d.target}`,
        color: 'info',
        title: `Runs rev ${d.applied}; picks up rev ${d.target} at its next turn.`,
        caption: 'It picks up the new profile at its next turn.',
      };
    case 'asleep':
      return {
        badge: 'Switches at wake',
        color: 'info',
        title: `Switched while asleep; starts on rev ${d.target} at its next wake (not verified).`,
        caption: 'Switched while asleep: it starts on the new image at its next wake (not verified until it reports).',
      };
    case 'failed':
      return {
        badge: `Pending rev ${d.target}`,
        color: 'error',
        title: `Runs rev ${d.applied}; the replacement to rev ${d.target} failed${d.reason ? `: ${d.reason}` : ''}.`,
        caption:
          `Saved, but not running: the replacement failed${d.reason ? ` (${d.reason})` : ''}. ` +
          `It stays on rev ${d.applied}; save again or use Replace to retry.`,
      };
    default:
      return {
        badge: 'Replace needed',
        color: 'warning',
        title: `Runs rev ${d.applied}; rev ${d.target} changes the runtime or harness and needs Replace.`,
        caption: `The runtime or ACP harness changes: it stays on rev ${d.applied} until it is replaced.`,
      };
  }
}

/** Whether the target profile changes the runtime or ACP harness the agent reported running. */
export function needsReplacement(
  eff: { runtime: string; harness: string; applied_runtime?: string; applied_harness?: string },
  next?: { runtime: string; harness: string },
): boolean {
  const target = next ?? eff;
  const runtime = eff.applied_runtime;
  if (!runtime) return false;
  if (!sameRuntime(runtime, target.runtime)) return true;
  // An unreported harness is unknown, not a change.
  return target.runtime === 'adjutant-acp' && !!eff.applied_harness && eff.applied_harness !== target.harness;
}

export const REPLACEMENT_VIEW: Record<ReplacementState, { label: string; color: 'info' | 'notice' | 'success' | 'error' }> = {
  pending: { label: 'Replacement queued', color: 'info' },
  draining: { label: 'Finishing its turn', color: 'info' },
  stopping: { label: 'Stopping', color: 'info' },
  updating: { label: 'Updating', color: 'info' },
  starting: { label: 'Starting', color: 'info' },
  verifying: { label: 'Checking the new profile', color: 'info' },
  applied: { label: 'Replaced', color: 'success' },
  rolling_back: { label: 'Rolling back', color: 'notice' },
  failed: { label: 'Replacement failed', color: 'error' },
};

/** Whether the agent is being switched on or off. */
export function isSwitching(row: AgentRow): boolean {
  const step = row.agent.Switch?.step;
  return step !== undefined && step !== 'on' && step !== 'off' && step !== 'failed';
}

/** Why the agent cannot be switched, or undefined when it can. */
export function switchBlocked(row: AgentRow): string | undefined {
  if (!row.agent.NexusVMID) return 'No registered VM';
  if (!row.editable) return 'No permission';
  if (!row.replacements) return 'VM status unknown';
  if (!row.replacements.available) return 'No Compute access';
  return undefined;
}

/** What the row says about its switch; nothing for an agent that is simply on. */
export function switchView(
  sw: AgentSwitch,
): { label: string; color: 'default' | 'info' | 'error' } | undefined {
  if (sw.step === 'on') return sw.error ? { label: 'Not disabled', color: 'error' } : undefined;
  return SWITCH_VIEW[sw.step];
}

const SWITCH_VIEW: Record<Exclude<SwitchStep, 'on'>, { label: string; color: 'default' | 'info' | 'error' }> = {
  queued: { label: 'Waiting to stop', color: 'info' },
  draining: { label: 'Finishing turn', color: 'info' },
  stopping: { label: 'Stopping', color: 'info' },
  off: { label: 'Disabled', color: 'default' },
  resuming: { label: 'Returning to work', color: 'info' },
  updating: { label: 'Updating', color: 'info' },
  starting: { label: 'Starting', color: 'info' },
  verifying: { label: 'Starting', color: 'info' },
  failed: { label: 'Failed', color: 'error' },
};

const CATEGORY_ORDER: AgentCategory[] = ['lead', 'project', 'other'];

export function sortRows(rows: AgentRow[]): AgentRow[] {
  return [...rows].sort(
    (a, b) =>
      CATEGORY_ORDER.indexOf(a.category) - CATEGORY_ORDER.indexOf(b.category) ||
      a.agent.Name.localeCompare(b.agent.Name),
  );
}

/** The model an agent runs: its effective profile's, else the one it reports; empty when neither is known. */
export function rowModel(row: AgentRow): string {
  return row.profile?.effective?.model || row.agent.Model || '';
}

/** The provider an agent runs on, from its effective profile or its account's kind. */
export function rowProvider(row: AgentRow): string | undefined {
  const eff = row.profile?.effective;
  return eff?.provider || (eff && knownKind(eff.account_kind)?.provider) || undefined;
}

/**
 * The credential name behind an agent's effective account. Undefined when the
 * account has none, and when the server redacted it for this caller.
 */
export function rowCredential(row: AgentRow, accounts: ProviderAccount[]): string | undefined {
  const eff = row.profile?.effective;
  if (!eff) return undefined;
  return accounts.find((a) => a.name === eff.account)?.credential_ref || eff.credential_ref || undefined;
}

/** The Lifecycle switcher of the agent list. */
export type Lifecycle = 'all' | 'active' | AgentCategory | 'ondemand';

export const LIFECYCLES: { value: Lifecycle; label: string }[] = [
  { value: 'all', label: 'All' },
  { value: 'active', label: 'Active' },
  { value: 'lead', label: 'Leads' },
  { value: 'project', label: 'Project defaults' },
  { value: 'ondemand', label: 'On-demand' },
];

/** An agent with a registered Nexus VM is persistent; the others start on demand. */
export const isPersistent = (row: AgentRow): boolean => !!row.agent.NexusVMID;

/** A worker without a VM of its own, started for a lease and gone after it. */
export const isOnDemand = (row: AgentRow): boolean => row.category === 'other' && !isPersistent(row);

/** Holding a lease: working on a Flow workflow right now. */
export const isLeased = (row: AgentRow): boolean => !!row.agent.CurrentWorkflowID;

export function matchesLifecycle(row: AgentRow, lifecycle: Lifecycle): boolean {
  switch (lifecycle) {
    case 'all':
      return true;
    case 'active':
      return isLeased(row) || isSwitching(row) || isReplacing(row);
    case 'ondemand':
      return isOnDemand(row);
    default:
      return row.category === lifecycle;
  }
}

export type SwitchFilter = '' | 'on' | 'off' | 'changing' | 'failed';

export const SWITCH_FILTERS: { value: SwitchFilter; label: string }[] = [
  { value: '', label: 'Any state' },
  { value: 'on', label: 'Enabled' },
  { value: 'off', label: 'Disabled' },
  { value: 'changing', label: 'Switching or replacing' },
  { value: 'failed', label: 'Failed' },
];

function matchesSwitch(row: AgentRow, f: SwitchFilter): boolean {
  const sw = row.agent.Switch;
  const replacement = row.replacements?.replacements[0]?.state;
  switch (f) {
    case '':
      return true;
    case 'on':
      return sw?.enabled !== false && !isSwitching(row);
    case 'off':
      return sw?.step === 'off';
    case 'changing':
      return isSwitching(row) || isReplacing(row);
    case 'failed':
      return sw?.step === 'failed' || !!sw?.error || replacement === 'failed';
  }
}

/** By the agent's auto switch setting (automatic account switching). */
export type AutoSwitchFilter = '' | 'on' | 'off';

export const AUTO_SWITCH_FILTERS: { value: AutoSwitchFilter; label: string }[] = [
  { value: '', label: 'Auto switch: All' },
  { value: 'on', label: 'Auto switch: On' },
  { value: 'off', label: 'Auto switch: Off' },
];

/** Whether auto switch is on for the agent; undefined when its profile could not be read. */
export function autoSwitchState(row: AgentRow): 'on' | 'off' | undefined {
  if (!row.profile) return undefined;
  return row.profile.profile?.auto_switch?.enabled ? 'on' : 'off';
}

export type Persistence = '' | 'persistent' | 'ondemand';

/** Filters combine with AND; an empty value does not filter. */
export interface AgentFilters {
  /** Space-separated words that must all appear in the row. */
  search: string;
  category: Lifecycle;
  team: string;
  account: string;
  /** The agent's effective model (see rowModel), or empty. */
  model: string;
  autoSwitch: AutoSwitchFilter;
  provider: string;
  credential: string;
  switchState: SwitchFilter;
  /** A ProfileState, or empty. */
  source: '' | ProfileState;
  persistence: Persistence;
}

export const NO_FILTERS: AgentFilters = {
  search: '',
  category: 'all',
  team: '',
  account: '',
  model: '',
  autoSwitch: '',
  provider: '',
  credential: '',
  switchState: '',
  source: '',
  persistence: '',
};

/** The filters behind the Filters popover, counted on its button. */
export const POPOVER_FILTERS = [
  'account', 'model', 'autoSwitch', 'category', 'provider', 'credential', 'switchState', 'source', 'persistence',
] as const;

export const popoverFilterCount = (f: AgentFilters): number => POPOVER_FILTERS.filter((k) => f[k] !== NO_FILTERS[k]).length;

export const hasFilters = (f: AgentFilters): boolean =>
  f.search.trim() !== '' ||
  f.category !== 'all' ||
  !!(f.team || f.account || f.model || f.autoSwitch || f.provider || f.credential || f.switchState || f.source || f.persistence);

/** The words a search matches for a row. */
function searchText(r: AgentRow, provider: string | undefined, credential: string | undefined): string {
  const eff = r.profile?.effective;
  return [
    r.agent.ID, r.agent.Name, r.teamName, r.agent.Project, r.agent.AssignedRole, roleOf(r),
    eff?.account, eff?.account_kind, eff?.model ?? r.agent.Model, eff?.runtime ?? r.agent.Runtime, provider, credential,
  ]
    .join(' ')
    .toLowerCase();
}

export function filterRows(rows: AgentRow[], accounts: ProviderAccount[], f: AgentFilters): AgentRow[] {
  const words = f.search.toLowerCase().split(/\s+/).filter(Boolean);
  return rows.filter((r) => {
    const eff = r.profile?.effective;
    if (!matchesLifecycle(r, f.category)) return false;
    if (f.team && r.agent.TeamID !== f.team) return false;
    if (f.account && eff?.account !== f.account) return false;
    if (f.model && rowModel(r) !== f.model) return false;
    if (f.autoSwitch && autoSwitchState(r) !== f.autoSwitch) return false;
    const provider = rowProvider(r);
    if (f.provider && provider !== f.provider) return false;
    const credential = rowCredential(r, accounts);
    if (f.credential && credential !== f.credential) return false;
    if (!matchesSwitch(r, f.switchState)) return false;
    if (f.source && (r.error ? 'unresolved' : profileState(r.profile)) !== f.source) return false;
    if (f.persistence === 'persistent' && !isPersistent(r)) return false;
    if (f.persistence === 'ondemand' && isPersistent(r)) return false;
    return words.length === 0 || words.every((w) => searchText(r, provider, credential).includes(w));
  });
}

/** The role an agent fills: its lease's role, else what its name says it is. */
export function roleOf(row: AgentRow): string {
  if (row.agent.AssignedRole) return row.agent.AssignedRole;
  return row.category === 'other' ? (isPersistent(row) ? 'Agent' : 'Worker') : CATEGORY_LABEL[row.category];
}

export interface Page<T> {
  items: T[];
  /** 1-based, clamped to the pages there are. */
  page: number;
  pages: number;
  /** 1-based index of the first item shown; 0 when there is none. */
  first: number;
  last: number;
  total: number;
}

export const PAGE_SIZES = [25, 50, 100] as const;

/** One page of a list; a page past the end shows the last one. */
export function paginate<T>(items: T[], page: number, size: number): Page<T> {
  const pages = Math.max(1, Math.ceil(items.length / size));
  const p = Math.min(Math.max(1, Math.floor(page) || 1), pages);
  const start = (p - 1) * size;
  const shown = items.slice(start, start + size);
  return { items: shown, page: p, pages, first: shown.length ? start + 1 : 0, last: start + shown.length, total: items.length };
}

/** What the State column says about an agent, most pressing first. */
export function agentState(row: AgentRow): { label: string; color: 'default' | 'success' | 'info' | 'notice' | 'error' } {
  if (row.error) return { label: 'Profile unreadable', color: 'error' };
  const sw = row.agent.Switch;
  if (sw) {
    const view = switchView(sw);
    if (view) return view;
  }
  const latest = row.replacements?.replacements[0];
  if (latest && (isReplacing(row) || latest.state === 'failed')) return REPLACEMENT_VIEW[latest.state];
  if (isLeased(row)) return { label: 'Leased', color: 'info' };
  if (profileState(row.profile) === 'unresolved') return { label: 'No profile', color: 'error' };
  if (isPersistent(row)) return { label: 'Online', color: 'success' };
  return { label: 'Idle', color: 'default' };
}

export interface FilterChoices {
  providers: string[];
  /** Empty when every credential name is redacted for this caller. */
  credentials: string[];
}

/**
 * Values the agent filters offer. Unused accounts count too, so that a
 * credential no agent uses can be confirmed as such.
 */
export function filterChoices(rows: AgentRow[], accounts: ProviderAccount[]): FilterChoices {
  const distinct = (values: (string | undefined)[]) =>
    [...new Set(values.filter((v): v is string => !!v))].sort((a, b) => a.localeCompare(b));
  return {
    providers: distinct([...accounts.map((a) => a.provider), ...rows.map(rowProvider)]),
    credentials: distinct([...accounts.map((a) => a.credential_ref), ...rows.map((r) => rowCredential(r, accounts))]),
  };
}

export interface ModelFilterChoices {
  /** Models the Model filter offers: those used on the chosen account, else every model in use. */
  models: string[];
  /** Accounts the Account filter offers: those serving an agent on the chosen model, else every account. */
  accounts: string[];
}

/**
 * The Model and Account filter options, each narrowed by the other's choice
 * so that the two never combine into a filter no agent matches.
 */
export function modelFilterChoices(
  rows: AgentRow[],
  accounts: ProviderAccount[],
  chosen: { model: string; account: string },
): ModelFilterChoices {
  const models = new Set<string>();
  const serving = new Set<string>();
  for (const r of rows) {
    const m = rowModel(r);
    const a = r.profile?.effective?.account;
    if (m && (!chosen.account || a === chosen.account)) models.add(m);
    if (chosen.model && a && m === chosen.model) serving.add(a);
  }
  const sort = (v: Iterable<string>) => [...v].sort((x, y) => x.localeCompare(y));
  return {
    models: sort(models),
    accounts: chosen.model ? sort(serving) : accounts.map((a) => a.name),
  };
}

export type ProfileState = 'own' | 'partial' | 'inherited' | 'unresolved' | 'none';

/** Where the effective account and model of an agent come from. */
export function profileState(p: AgentProfile | undefined): ProfileState {
  if (!p || (!p.profile && !p.team_default)) return 'none';
  if (!p.effective) return 'unresolved';
  if (!p.profile) return 'inherited';
  return p.profile.account && p.profile.model ? 'own' : 'partial';
}

export type FieldSource = 'agent' | 'team' | 'none';

export function fieldSource(
  p: AgentProfile | undefined,
  field: 'account' | 'model' | 'preset',
): FieldSource {
  if (p?.profile?.[field]) return 'agent';
  if (p?.team_default?.[field]) return 'team';
  return 'none';
}

/** Runs task over items with at most limit in flight, keeping order. */
export async function mapLimit<T, R>(
  items: T[],
  limit: number,
  task: (item: T) => Promise<R>,
): Promise<R[]> {
  const out = new Array<R>(items.length);
  let next = 0;
  const worker = async () => {
    while (next < items.length) {
      const i = next++;
      out[i] = await task(items[i]);
    }
  };
  await Promise.all(Array.from({ length: Math.min(limit, items.length) }, worker));
  return out;
}

// --- presets and models ---

const GLOB_CHARS = /[*?[\]\\]/;

function globToRegExp(glob: string): RegExp | null {
  let re = '';
  for (let i = 0; i < glob.length; i++) {
    const c = glob[i];
    if (c === '*') re += '[^]*';
    else if (c === '?') re += '[^]';
    else if (c === '[') {
      const end = glob.indexOf(']', i + 2);
      if (end < 0) return null;
      re += `[${glob.slice(i + 1, end)}]`;
      i = end;
    } else {
      const literal = c === '\\' ? glob[++i] : c;
      if (literal === undefined) return null;
      re += literal.replace(/[.*+?^${}()|[\]\\/]/g, '\\$&');
    }
  }
  try {
    return new RegExp(`^${re}$`);
  } catch {
    return null;
  }
}

const alternatives = (pattern: string): string[] =>
  pattern.split('|').map((s) => s.trim()).filter(Boolean);

/** Case-insensitive `|`-separated globs; an empty pattern matches anything. */
export function matchPattern(pattern: string, value: string): boolean {
  if (pattern.trim() === '') return true;
  const v = value.trim().toLowerCase();
  return alternatives(pattern).some((g) => globToRegExp(g.toLowerCase())?.test(v) ?? false);
}

/** The preset that auto-matches: lowest priority, then name. */
export function matchPreset(
  presets: ModelPreset[],
  provider: string,
  model: string,
): ModelPreset | undefined {
  return presets
    .filter((p) => matchPattern(p.provider_pattern, provider) && matchPattern(p.model_pattern, model))
    .sort((a, b) => a.priority - b.priority || (a.name < b.name ? -1 : 1))[0];
}

/** A model a live report left out or an admin hid: never offered or preselected. */
export const notOffered = (m: DiscoveredModel): boolean => !!m.unavailable_since || !!m.hidden;

export interface ModelChoices {
  curated: string[];
  /** Offered models only: one that is no longer offered is never listed. */
  discovered: DiscoveredModel[];
  inUse: string[];
  /** Models no longer offered on the account: left out of a complete report, or hidden. */
  retired: string[];
  /** When the account's list was last reported (ISO time), if it was. */
  refreshedAt?: string;
}

/**
 * Models offered for an account. Curated presets match by glob, so only
 * patterns that name an exact model ID contribute a choice.
 */
export function modelChoices(
  account: ProviderAccount | undefined,
  presets: ModelPreset[],
  discovered: DiscoveredModel[],
  inUse: string[],
): ModelChoices {
  if (!account) return { curated: [], discovered: [], inUse: [], retired: [] };
  // IDs no longer offered count as seen, so Curated and "Used by other agents" skip them too.
  const seen = new Set(discovered.map((m) => m.id));
  const live = discovered.filter((m) => !notOffered(m));
  const retired = discovered.filter(notOffered).map((m) => m.id);
  const refreshedAt = discovered.map((m) => m.last_seen_at).filter(Boolean).sort().pop();
  const curated: string[] = [];
  const hides = (id: string) =>
    presets.some((p) => p.hidden && matchPattern(p.provider_pattern, account.provider) && matchPattern(p.model_pattern, id));
  const add = (list: string[], id: string) => {
    if (seen.has(id)) return;
    seen.add(id);
    // Any matching hidden preset hides the model, whatever the priorities.
    if (hides(id)) retired.push(id);
    else list.push(id);
  };
  for (const p of presets) {
    if (!matchPattern(p.provider_pattern, account.provider)) continue;
    alternatives(p.model_pattern).filter((g) => !GLOB_CHARS.test(g)).forEach((g) => add(curated, g));
  }
  const used: string[] = [];
  inUse.forEach((id) => add(used, id));
  return { curated, discovered: live, inUse: used, retired, refreshedAt };
}

export const hasModel = (c: ModelChoices, id: string): boolean =>
  c.curated.includes(id) || c.inUse.includes(id) || c.discovered.some((m) => m.id === id);

/** Cannot hold a conversation. */
const NOT_CHAT = /embed|whisper|tts|transcri|audio|realtime|image|moderation|rerank/i;
/** Smaller or narrower than the model they are named after. */
const SMALL = /(^|[^a-z])(mini|nano|lite|flash|haiku|spark|small)([^a-z]|$)/i;

/** The numbers of a model ID, such as [5, 5] of gpt-5.5 and claude-opus-5-5; dates and sizes do not count. */
const modelVersion = (id: string): number[] =>
  id.split(/[-_/:@ ]/).filter((t) => /^\d{1,3}(\.\d{1,3})*$/.test(t)).flatMap((t) => t.split('.').map(Number));

function compareVersions(a: number[], b: number[]): number {
  for (let i = 0; i < Math.max(a.length, b.length); i++) {
    const d = (a[i] ?? -1) - (b[i] ?? -1);
    if (d !== 0) return d;
  }
  return 0;
}

/**
 * The model to preselect for an account: one that agents already run on it,
 * else the newest full-size one, the plainest name first.
 */
export function suggestModel(discovered: DiscoveredModel[], inUse: string[] = []): string | undefined {
  const ids = discovered.filter((m) => !notOffered(m)).map((m) => m.id);
  const used = inUse.find((id) => ids.includes(id));
  if (used) return used;
  const rank = (id: string) => (NOT_CHAT.test(id) ? 2 : SMALL.test(id) ? 1 : 0);
  return ids.sort(
    (a, b) =>
      rank(a) - rank(b) || compareVersions(modelVersion(b), modelVersion(a)) || a.length - b.length || (a < b ? -1 : 1),
  )[0];
}

// --- settings form ---

export interface NumberKnob {
  value: number | null;
  /** Saved as null: ignore the inherited value and use the provider default. */
  clear: boolean;
}

export type Toggle = 'inherit' | 'on' | 'off' | 'clear';

export interface SettingsForm {
  contextWindow: NumberKnob;
  temperature: NumberKnob;
  topP: NumberKnob;
  compactThreshold: NumberKnob;
  echo: Toggle;
  extraBody: string;
  extraBodyClear: boolean;
  /** Settings this form has no control for, saved back untouched. */
  other: Settings;
}

const knob = (v: unknown): NumberKnob => ({
  value: typeof v === 'number' ? v : null,
  clear: v === null,
});

export function settingsToForm(s: Settings | undefined): SettingsForm {
  const src = s ?? {};
  const echo = src.echo_reasoning_content;
  const extra = src.extra_body;
  return {
    contextWindow: knob(src.context_window),
    temperature: knob(src.temperature),
    topP: knob(src.top_p),
    compactThreshold: knob(src.compact_threshold),
    echo: echo === null ? 'clear' : echo === true ? 'on' : echo === false ? 'off' : 'inherit',
    extraBody: extra ? JSON.stringify(extra, null, 2) : '',
    extraBodyClear: extra === null,
    other: Object.fromEntries(Object.entries(src).filter(([k]) => !KNOWN_SETTINGS.includes(k))),
  };
}

export type Errors = Partial<Record<string, string>>;

const validWindow = (n: unknown): n is number => typeof n === 'number' && Number.isInteger(n) && n > 0;
const validThreshold = (n: unknown): n is number => typeof n === 'number' && n > 0 && n <= 1;

/** What the runtime uses unless its ADJUTANT_COMPACT_THRESHOLD says otherwise. */
export const DEFAULT_COMPACT_THRESHOLD = 0.75;

/**
 * The compaction trigger in words, such as "0.75 × 200,000 = 150,000 tokens".
 * Undefined while the context window is unknown or either value is invalid.
 */
export function compactionTrigger(f: SettingsForm, inherited: Settings = {}): string | undefined {
  const value = (k: NumberKnob, key: string) => (k.clear ? undefined : (k.value ?? inherited[key]));
  const window = value(f.contextWindow, 'context_window');
  const threshold = value(f.compactThreshold, 'compact_threshold') ?? DEFAULT_COMPACT_THRESHOLD;
  if (!validWindow(window) || !validThreshold(threshold)) return undefined;
  return `${formatSetting(threshold)} × ${formatSetting(window)} = ${formatSetting(Math.round(threshold * window))} tokens`;
}

/** Serializes the form without the settings the account does not support. */
export function formToSettings(f: SettingsForm, account?: AccountRef): { settings: Settings; errors: Errors } {
  const drop = unsupportedSettings(account);
  const settings: Settings = Object.fromEntries(Object.entries(f.other).filter(([k]) => !drop.includes(k)));
  const errors: Errors = {};
  const put = (key: string, k: NumberKnob, ok: (n: number) => boolean, message: string) => {
    if (drop.includes(key)) return;
    if (k.clear) settings[key] = null;
    else if (k.value !== null) {
      settings[key] = k.value;
      if (!ok(k.value)) errors[key] = message;
    }
  };
  put('context_window', f.contextWindow, validWindow, 'Enter a positive whole number.');
  put('temperature', f.temperature, (n) => n >= 0 && n <= 2, 'Enter a number from 0 to 2.');
  put('top_p', f.topP, (n) => n >= 0 && n <= 1, 'Enter a number from 0 to 1.');
  put('compact_threshold', f.compactThreshold, validThreshold, 'Enter a number above 0, up to 1.');
  if (hasEffort(account)) {
    for (const key of EFFORT_SETTINGS) {
      const v = settings[key];
      if (v === undefined || v === null) continue;
      const error = typeof v === 'string' ? validateSlug(v, 32) : 'Enter a word such as high.';
      if (error) errors[key] = error;
    }
  }

  if (!drop.includes('echo_reasoning_content') && f.echo !== 'inherit') {
    settings.echo_reasoning_content = f.echo === 'clear' ? null : f.echo === 'on';
  }

  if (drop.includes('extra_body')) return { settings, errors };
  if (f.extraBodyClear) settings.extra_body = null;
  else if (f.extraBody.trim() !== '') {
    const { value, error } = parseExtraBody(f.extraBody);
    if (error) errors.extra_body = error;
    else settings.extra_body = value;
  }
  return { settings, errors };
}

const RESERVED_EXTRA_BODY = ['model', 'messages', 'tools'];

export function parseExtraBody(text: string): { value?: Settings; error?: string } {
  let value: unknown;
  try {
    value = JSON.parse(text);
  } catch {
    return { error: 'Enter valid JSON.' };
  }
  if (typeof value !== 'object' || value === null || Array.isArray(value)) {
    return { error: 'Enter a JSON object, such as {"top_k": 40}.' };
  }
  const reserved = RESERVED_EXTRA_BODY.filter((k) => k in value);
  if (reserved.length > 0) return { error: `Teams sets ${reserved.join(', ')}; remove it here.` };
  return { value: value as Settings };
}

/** Merges layers like the server: later wins, null clears, extra_body merges per key. */
export function mergeSettings(...layers: (Settings | undefined)[]): Settings {
  const out: Settings = {};
  let extra: Settings = {};
  for (const layer of layers) {
    for (const [k, v] of Object.entries(layer ?? {})) {
      if (k === 'extra_body') {
        if (v === null) extra = {};
        else if (typeof v === 'object' && !Array.isArray(v)) {
          for (const [ek, ev] of Object.entries(v as Settings)) {
            if (ev === null) delete extra[ek];
            else extra[ek] = ev;
          }
        }
      } else if (v === null) delete out[k];
      else out[k] = v;
    }
  }
  if (Object.keys(extra).length > 0) out.extra_body = extra;
  return out;
}

// --- profile form ---

/** Sentinel: a model must still be chosen. The space keeps it out of the model ID space. */
export const NO_MODEL = ' none';
/** Value of the option that returns to the team default. The line break cannot be typed. */
export const INHERIT_OPTION = '\ninherit';

export interface ProfileForm {
  /** Empty inherits the team default. */
  account: string;
  /** A model ID, empty to inherit, or NO_MODEL. */
  model: string;
  preset: string;
  settings: SettingsForm;
}

export function specToForm(spec: ProfileSpec | undefined, team: ProfileSpec | undefined): ProfileForm {
  return {
    account: spec?.account ?? '',
    model: spec?.model || (team?.model ? '' : NO_MODEL),
    preset: spec?.preset ?? '',
    settings: settingsToForm(spec?.settings),
  };
}

export interface ModelOption {
  value: string;
  label: string;
}

export interface ModelOptionGroup {
  /** The group's heading. The team default stands alone, without one. */
  label?: string;
  options: ModelOption[];
}

const CLAUDE_FAMILY = /claude-(opus|sonnet|haiku|fable)/i;

/** The newest model of each Claude family, and the older ones of those families. */
export function splitClaudeFamilies(models: DiscoveredModel[]): { latest: DiscoveredModel[]; older: DiscoveredModel[]; other: DiscoveredModel[] } {
  const best = new Map<string, DiscoveredModel>();
  const other: DiscoveredModel[] = [];
  for (const m of models) {
    const family = CLAUDE_FAMILY.exec(m.id)?.[1]?.toLowerCase();
    if (!family) {
      other.push(m);
      continue;
    }
    const cur = best.get(family);
    if (!cur || compareVersions(modelVersion(m.id), modelVersion(cur.id)) > 0) best.set(family, m);
  }
  const latest = [...best.values()];
  const older = models.filter((m) => CLAUDE_FAMILY.test(m.id) && !latest.includes(m));
  const newestFirst = (a: DiscoveredModel, b: DiscoveredModel) =>
    compareVersions(modelVersion(b.id), modelVersion(a.id)) || (a.id < b.id ? -1 : 1);
  return { latest: latest.sort((a, b) => (a.id < b.id ? -1 : 1)), older: older.sort(newestFirst), other };
}

/** Options of the model field in display order, without empty groups. */
export function modelOptionGroups(c: ModelChoices, inheritedModel?: string): ModelOptionGroup[] {
  const ids = (list: string[]) => list.map((id) => ({ value: id, label: id }));
  const opts = (list: DiscoveredModel[]) =>
    list.map((m) => ({
      value: m.id,
      label: m.display_name && m.display_name !== m.id ? `${m.display_name} (${m.id})` : m.id,
    }));
  const { latest, older, other } = splitClaudeFamilies(c.discovered);
  const groups: ModelOptionGroup[] = [
    { options: inheritedModel ? [{ value: INHERIT_OPTION, label: `Team default (${inheritedModel})` }] : [] },
    { label: 'Newest of each family', options: opts(latest) },
    { label: 'Curated', options: ids(c.curated) },
    { label: 'Discovered on this account', options: opts(other) },
    { label: 'Used by other agents', options: ids(c.inUse) },
    { label: 'Older versions', options: opts(older) },
  ];
  return groups.filter((g) => g.options.length > 0);
}

/**
 * The form's model for an option value or typed text. A typed label means its
 * option in any case, but text that differs from a model ID only by case is an
 * ID of its own. An emptied field returns to the team default if there is one.
 */
export function modelFromText(text: string, options: ModelOption[], current: string): string {
  const inheritable = options.some((o) => o.value === INHERIT_OPTION);
  if (text === INHERIT_OPTION) return '';
  const typed = text.trim();
  if (typed === '') return inheritable && current !== NO_MODEL ? '' : NO_MODEL;
  const folded = typed.toLowerCase();
  const option =
    options.find((o) => o.value === typed) ??
    options.find((o) => o.label.toLowerCase() === folded && o.value.toLowerCase() !== folded);
  if (!option) return typed;
  return option.value === INHERIT_OPTION ? '' : option.value;
}

export function validateModelID(id: string): string | undefined {
  if (id === '') return 'Enter a model ID.';
  if (new TextEncoder().encode(id).length > 256) return 'Use at most 256 characters.';
  if (/[\s\p{Cc}]/u.test(id)) return 'Model IDs cannot contain spaces.';
  return undefined;
}

export function formToInput(
  form: ProfileForm,
  opts: { team?: ProfileSpec; account?: ProviderAccount; applyImmediately: boolean },
): { input: ProfileInput; errors: Errors } {
  const { settings, errors } = formToSettings(form.settings, opts.account);
  if (!form.account && !opts.team?.account) errors.account = 'Choose an account.';
  let model = form.model;
  if (model === NO_MODEL || (model === '' && !opts.team?.model)) {
    model = '';
    errors.model = 'Choose a model.';
  } else if (model !== '') {
    errors.model = validateModelID(model);
  }
  if (errors.model === undefined) delete errors.model;
  return {
    input: {
      ...(form.account ? { account: form.account } : {}),
      ...(form.preset ? { preset: form.preset } : {}),
      ...(model ? { model } : {}),
      settings,
      apply_immediately: opts.applyImmediately,
    },
    errors,
  };
}

/**
 * The profile one agent gets from a bulk switch: new account and model, with
 * the agent's own setting overrides carried over when asked and supported.
 */
export function bulkInput(
  current: ProfileSpec | undefined,
  target: { account: ProviderAccount; model: string; preset: string; keepSettings: boolean; applyImmediately: boolean },
): ProfileInput {
  return {
    ...routingOf(current),
    account: target.account.name,
    model: target.model,
    ...(target.preset ? { preset: target.preset } : {}),
    settings: keptSettings(current, target.account, target.keepSettings),
    apply_immediately: target.applyImmediately,
  };
}

/** What a bulk edit changes on every selected agent. */
export type BulkMode = 'model' | 'account' | 'both' | 'auto_switch';

export const BULK_MODES: { value: BulkMode; label: string }[] = [
  { value: 'model', label: 'Model' },
  { value: 'account', label: 'Account' },
  { value: 'both', label: 'Account & model' },
  { value: 'auto_switch', label: 'Auto switch' },
];

/** Whether the selected agents can change only their model or only their account. */
export interface BulkCompatibility {
  /** True when every agent runs on an account of one kind and provider. */
  compatible: boolean;
  /** The shared kind and provider, when compatible. */
  kind?: string;
  provider?: string;
  /** The distinct effective accounts, in order of first use. */
  accounts: string[];
  /** The distinct effective models, in order of first use. */
  models: string[];
  /** Why only Account & model is possible; empty when compatible. */
  reason: string;
}

/**
 * Checks a bulk selection: changing only the model, or only the account, is
 * safe only when every agent already runs on an account of the same kind and
 * provider (a Claude model never lands on a Gemini account).
 */
export function bulkCompatibility(rows: AgentRow[], accounts: ProviderAccount[]): BulkCompatibility {
  const used: string[] = [];
  const models: string[] = [];
  const unresolved: string[] = [];
  const noModel: string[] = [];
  const providers: string[] = [];
  const kinds: string[] = [];
  const add = (list: string[], v: string) => {
    if (!list.includes(v)) list.push(v);
  };
  for (const row of rows) {
    const e = row.profile?.effective;
    const a = e?.account ? accounts.find((x) => x.name === e.account) : undefined;
    if (!e || !a) {
      unresolved.push(row.agent.Name);
      continue;
    }
    add(used, a.name);
    add(providers, a.provider);
    add(kinds, a.kind);
    if (e.model) add(models, e.model);
    else noModel.push(row.agent.Name);
  }
  const base = { accounts: used, models };
  if (unresolved.length > 0) {
    return {
      ...base,
      compatible: false,
      reason: `No account is resolved for ${unresolved.join(', ')}. Change model or account alone only on agents with a known account, or use Account & model.`,
    };
  }
  if (providers.length > 1 || kinds.length > 1) {
    const what = providers.length > 1 ? `providers (${providers.join(', ')})` : `account kinds (${kinds.join(', ')})`;
    return {
      ...base,
      compatible: false,
      reason: `Selected agents span multiple ${what}. Filter to one provider/model to change model or account alone, or use Account & model.`,
    };
  }
  if (noModel.length > 0) {
    return {
      ...base,
      compatible: false,
      reason: `No model is resolved for ${noModel.join(', ')}. Use Account & model.`,
    };
  }
  return { ...base, compatible: rows.length > 0, kind: kinds[0], provider: providers[0], reason: '' };
}

/**
 * Models offered on every one of several accounts: the discovered models that
 * all accounts with a catalog share. Accounts without a catalog do not narrow
 * the list; when none has one, the list is empty and presets or models in use
 * fill the choice.
 */
export function sharedModels(catalogs: DiscoveredModel[][]): DiscoveredModel[] {
  const known = catalogs.filter((c) => c.length > 0);
  if (known.length === 0) return [];
  const [first, ...rest] = known;
  return first.filter((m) => rest.every((c) => c.some((o) => o.id === m.id)));
}

/** Settings kept for an account, when asked to keep them. */
function keptSettings(current: ProfileSpec | undefined, account: ProviderAccount | undefined, keep: boolean): Settings {
  const settings: Settings = keep ? { ...current?.settings } : {};
  unsupportedSettings(account).forEach((k) => delete settings[k]);
  return settings;
}

/**
 * A bulk change of model alone: the agent keeps its own account (or keeps
 * inheriting the team's) and its routing; auto switch is not sent, so it stays.
 */
export function bulkModelInput(
  current: ProfileSpec | undefined,
  target: { account: ProviderAccount | undefined; model: string; preset: string; keepSettings: boolean; applyImmediately: boolean },
): ProfileInput {
  return {
    ...routingOf(current),
    ...(current?.account ? { account: current.account } : {}),
    model: target.model,
    ...(target.preset ? { preset: target.preset } : {}),
    settings: keptSettings(current, target.account, target.keepSettings),
    apply_immediately: target.applyImmediately,
  };
}

/**
 * A bulk change of account alone: the agent keeps its own model and preset
 * (or keeps inheriting the team's; the account is of the same kind and
 * provider, so the model still runs) and its routing.
 */
export function bulkAccountInput(
  current: ProfileSpec | undefined,
  target: { account: ProviderAccount; keepSettings: boolean; applyImmediately: boolean },
): ProfileInput {
  return {
    ...routingOf(current),
    account: target.account.name,
    ...(current?.model ? { model: current.model } : {}),
    ...(current?.preset ? { preset: current.preset } : {}),
    settings: keptSettings(current, target.account, target.keepSettings),
    apply_immediately: target.applyImmediately,
  };
}

/**
 * A bulk change of the auto switch setting alone: everything else the agent
 * sets itself is sent back as it is, and what it inherits stays inherited.
 * Never asks for a restart.
 */
export function bulkAutoSwitchInput(current: ProfileSpec | undefined, autoSwitch: AutoSwitch): ProfileInput {
  return {
    ...routingOf(current),
    ...(current?.account ? { account: current.account } : {}),
    ...(current?.model ? { model: current.model } : {}),
    ...(current?.preset ? { preset: current.preset } : {}),
    settings: { ...current?.settings },
    auto_switch: autoSwitch,
    apply_immediately: false,
  };
}

/** The auto switch setting all the agents share, or undefined when they differ or have none. */
function sharedAutoSwitch(rows: AgentRow[]): AutoSwitchForm | undefined {
  const [first, ...rest] = rows.map((r) => r.profile?.profile?.auto_switch);
  if (!first) return undefined;
  const form = autoSwitchToForm(first);
  return rest.every((a) => a && sameAutoSwitch(autoSwitchToForm(a), form)) ? form : undefined;
}

/**
 * What a bulk auto switch edit starts from: the setting the agents share, or
 * on with the accounts they are on now.
 */
export function bulkAutoSwitchForm(rows: AgentRow[], accounts: ProviderAccount[]): AutoSwitchForm {
  return (
    sharedAutoSwitch(rows) ?? {
      enabled: true,
      accounts: bulkCompatibility(rows, accounts)
        .accounts.slice(0, MAX_AUTO_SWITCH_ACCOUNTS)
        .map((account) => ({ account, model: '' })),
    }
  );
}

/** The accounts agents are on that the list leaves out, with how many agents are on each. */
export function offListAccounts(rows: AgentRow[], form: AutoSwitchForm): { account: string; agents: number }[] {
  const listed = new Set(form.accounts.map((e) => e.account));
  const counts = new Map<string, number>();
  for (const row of rows) {
    const account = row.profile?.effective?.account;
    if (account && !listed.has(account)) counts.set(account, (counts.get(account) ?? 0) + 1);
  }
  return [...counts].map(([account, agents]) => ({ account, agents }));
}

/** Limits that belong to a model; without them Hive uses the ones it knows for the model. */
const MODEL_LIMITS = ['context_window', 'max_output_tokens'];

/**
 * A team's default on the given account and model. The team's settings stay
 * where the account supports them; a preset and the model's limits stay only
 * with their model.
 */
export function teamInput(current: ProfileSpec | undefined, account: ProviderAccount, model: string): ProfileInput {
  const same = current?.account === account.name && current.model === model;
  // A team default is chosen afresh here: its routing fields are not carried over.
  const input = bulkInput(current && { settings: current.settings }, {
    account,
    model,
    preset: (same && current.preset) || '',
    keepSettings: true,
    applyImmediately: false,
  });
  if (!same) MODEL_LIMITS.forEach((k) => delete input.settings[k]);
  return input;
}

// --- catalog forms ---

const SLUG = /^[a-z0-9][a-z0-9._-]*$/;

export function validateSlug(v: string, max = 64): string | undefined {
  if (v === '') return 'Required.';
  if (v.length > max) return `Use at most ${max} characters.`;
  if (!SLUG.test(v)) return 'Use lowercase letters, digits, dots, dashes and underscores.';
  return undefined;
}

export function validateBaseURL(raw: string): string | undefined {
  let url: URL;
  try {
    url = new URL(raw);
  } catch {
    return 'Enter a URL such as http://host:8000/v1.';
  }
  if (!/^https?:\/\//i.test(raw)) return 'Use an http:// or https:// URL.';
  if (url.username || url.password) return 'Do not put credentials in the URL; use a credential name.';
  return undefined;
}

/**
 * Catches the common mistake of pasting a key where its secret's name goes. An xAI key has one long
 * part after `xai-`, so names such as xai-api-key pass.
 */
const looksLikeKey = (v: string): boolean => /^(sk|pk|gsk|sfk|flk)[-_]|^xai-[A-Za-z0-9]{20}|^AIza/.test(v);

/** A name for a new account that no account, credential or shared login uses yet: base, base-2, base-3... */
export function suggestName(
  base: string,
  accounts: Pick<ProviderAccount, 'name' | 'credential_ref'>[],
  credentials: Pick<Credential, 'source' | 'ref'>[] = [],
): string {
  const shared = credentials.filter((c) => c.source === 'auth_share').map((c) => c.ref);
  const taken = new Set([...accounts.flatMap((a) => [a.name, a.credential_ref]), ...shared]);
  let name = base;
  for (let n = 2; taken.has(name); n++) name = `${base}-${n}`;
  return name;
}

/** Validates a new account, or a change to `existing`. */
export function validateAccount(name: string, input: ProviderAccountInput, existing?: Pick<ProviderAccount, 'kind'>): Errors {
  const errors: Errors = { name: validateSlug(name), kind: validateSlug(input.kind) };
  const known = knownKind(input.kind);
  const generated = !!known?.signsIn && existing?.kind !== input.kind;
  if (looksLikeKey(input.credential_ref)) {
    errors.credential_ref = 'This looks like a raw key. Enter the name of the secret that holds it.';
  } else if (input.credential_ref || (known?.credentialRequired && !generated)) {
    errors.credential_ref = validateSlug(input.credential_ref, 128);
  }
  if (input.base_url) errors.base_url = validateBaseURL(input.base_url);
  else if (known?.baseURLRequired) errors.base_url = 'Required for this kind.';
  for (const field of ['runtime', 'harness', 'provider'] as const) {
    if (input[field] || !known) errors[field] = validateSlug(input[field]);
  }
  if (input.keeper && !/^[\x21-\x7e]{1,256}$/.test(input.keeper)) {
    errors.keeper = 'Use the identity name: up to 256 characters without spaces.';
  }
  return compact(errors);
}

export interface CredentialChoices {
  /** Credentials of the source this account normally uses. */
  preferred: Credential[];
  other: Credential[];
}

/** Some accounts sign in with a shared login; the others read a secret. */
export function credentialChoices(credentials: Credential[], sharedLogin: boolean): CredentialChoices {
  const source = sharedLogin ? 'auth_share' : 'secret';
  const seen = new Set<string>();
  const pick = (match: (c: Credential) => boolean) =>
    credentials
      .filter(match)
      .sort((a, b) => a.ref.localeCompare(b.ref))
      .filter((c) => !seen.has(c.ref) && seen.add(c.ref));
  return { preferred: pick((c) => c.source === source), other: pick((c) => c.source !== source) };
}

export function validatePreset(name: string, input: ModelPresetInput): Errors {
  const errors: Errors = { name: validateSlug(name) };
  for (const field of ['provider_pattern', 'model_pattern'] as const) {
    if (alternatives(input[field]).some((g) => globToRegExp(g) === null)) {
      errors[field] = 'Invalid pattern.';
    }
  }
  return compact(errors);
}

const compact = (errors: Errors): Errors =>
  Object.fromEntries(Object.entries(errors).filter(([, v]) => v !== undefined));

export const isEmpty = (errors: Errors): boolean => Object.keys(errors).length === 0;

/** Short text for a setting value in lists and hints. */
export function formatSetting(v: unknown): string {
  if (typeof v === 'boolean') return v ? 'on' : 'off';
  if (typeof v === 'number') return v.toLocaleString('en-US', { maximumFractionDigits: 6 });
  if (v === null) return 'provider default';
  return typeof v === 'string' ? v : JSON.stringify(v);
}
