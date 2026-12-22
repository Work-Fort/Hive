import type { AutoSwitch, HiveClient, ProfileSpec, Rollout, RolloutAgent, RoutingFields } from '../api';
import { APIError } from '../api';

/** The server's cap on auto switch accounts. */
export const MAX_AUTO_SWITCH_ACCOUNTS = 16;

export interface AutoSwitchEntry {
  account: string;
  /** Empty: the agent keeps its model. */
  model: string;
}

export interface AutoSwitchForm {
  enabled: boolean;
  /** Best first. */
  accounts: AutoSwitchEntry[];
}

export function autoSwitchToForm(a: AutoSwitch | undefined): AutoSwitchForm {
  return {
    enabled: !!a?.enabled,
    accounts: (a?.accounts ?? []).map((e) => ({ account: e.account, model: e.model ?? '' })),
  };
}

/** The setting to save, and why it cannot be saved yet. */
export function autoSwitchInput(f: AutoSwitchForm): { value: AutoSwitch; error?: string } {
  const value: AutoSwitch = {
    enabled: f.enabled,
    accounts: f.accounts.map((e) => (e.model ? { account: e.account, model: e.model } : { account: e.account })),
  };
  if (f.enabled && f.accounts.length === 0) return { value, error: 'Add at least one account to switch to.' };
  if (f.accounts.length > MAX_AUTO_SWITCH_ACCOUNTS) {
    return { value, error: `At most ${MAX_AUTO_SWITCH_ACCOUNTS} accounts.` };
  }
  if (new Set(f.accounts.map((e) => e.account)).size !== f.accounts.length) {
    return { value, error: 'Each account can be listed once.' };
  }
  return { value };
}

export function sameAutoSwitch(a: AutoSwitchForm, b: AutoSwitchForm): boolean {
  return JSON.stringify(a) === JSON.stringify(b);
}

/** The list with the entry at index moved by delta places; unchanged at the ends. */
export function moveEntry<T>(list: readonly T[], index: number, delta: number): T[] {
  const to = index + delta;
  if (index < 0 || index >= list.length || to < 0 || to >= list.length) return [...list];
  const next = [...list];
  const [item] = next.splice(index, 1);
  next.splice(to, 0, item);
  return next;
}

/** The routing fields of a stored profile, which a save must keep. */
export function routingOf(spec: ProfileSpec | undefined): RoutingFields {
  if (!spec) return {};
  const out: RoutingFields = {};
  if (spec.canonical_model) out.canonical_model = spec.canonical_model;
  if (spec.strategy) out.strategy = spec.strategy;
  if (spec.avoid_cold_start !== undefined) out.avoid_cold_start = spec.avoid_cold_start;
  if (spec.allowed_accounts?.length) out.allowed_accounts = [...spec.allowed_accounts];
  if (spec.denied_accounts?.length) out.denied_accounts = [...spec.denied_accounts];
  if (spec.allow_overflow !== undefined) out.allow_overflow = spec.allow_overflow;
  return out;
}

export interface AutoRolloutOfAgent {
  rollout: Rollout;
  agent: RolloutAgent;
}

/** How many automatic rollouts are read to find an agent's last one. */
const AUTO_ROLLOUTS_READ = 5;

/**
 * The newest automatic rollout (scope auto) that included the agent, among
 * the last rollouts. Undefined when there is none or rollouts may not be read.
 */
export async function lastAutoRollout(c: HiveClient, agentID: string): Promise<AutoRolloutOfAgent | undefined> {
  let list: Rollout[];
  try {
    list = (await c.listRollouts(50)) ?? [];
  } catch (err) {
    if (err instanceof APIError && (err.status === 401 || err.status === 403 || err.status === 404)) return undefined;
    throw err;
  }
  const auto = list.filter((r) => r.scope === 'auto').slice(0, AUTO_ROLLOUTS_READ);
  for (const summary of auto) {
    const r = await c.getRollout(summary.id).catch(() => undefined);
    const agent = r?.agents?.find((a) => a.agent_id === agentID);
    if (r && agent) return { rollout: r, agent };
  }
  return undefined;
}
