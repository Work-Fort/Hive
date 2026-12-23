import type { Rollout, RolloutAction, RolloutAgentStatus, RolloutRequest, RolloutState } from '../api';

type Color = 'default' | 'info' | 'notice' | 'success' | 'warning' | 'error';

/** How often an active rollout is read. */
export const ROLLOUT_POLL_MS = 5_000;

export const ROLLOUT_STATE_VIEW: Record<RolloutState, { label: string; color: Color }> = {
  running: { label: 'Running', color: 'info' },
  paused: { label: 'Paused', color: 'warning' },
  cancelling: { label: 'Cancelling', color: 'notice' },
  done: { label: 'Done', color: 'success' },
  cancelled: { label: 'Cancelled', color: 'default' },
  failed: { label: 'Failed', color: 'error' },
};

export const ROLLOUT_STATUS_VIEW: Record<RolloutAgentStatus, { label: string; color: Color }> = {
  waiting: { label: 'Waiting', color: 'default' },
  draining: { label: 'Finishing its turn', color: 'info' },
  restarting: { label: 'Restarting', color: 'info' },
  switched: { label: 'Switched', color: 'success' },
  updated: { label: 'Profile updated (applies at next start)', color: 'success' },
  pending: { label: 'Waiting for its next turn', color: 'info' },
  failed: { label: 'Failed', color: 'error' },
  skipped: { label: 'Skipped', color: 'default' },
  cancelled: { label: 'Cancelled', color: 'default' },
};

export const ROLLOUT_ACTION_VIEW: Record<RolloutAction, { label: string; color: Color }> = {
  switch: { label: 'Switch and restart', color: 'info' },
  update: { label: 'Update profile only', color: 'notice' },
  skip: { label: 'Skip', color: 'default' },
};

/** The rollout still runs, or waits for someone to resume or cancel it. */
export const isActive = (state: RolloutState): boolean =>
  state === 'running' || state === 'paused' || state === 'cancelling';

/** Guards against bodies that are not a rollout, such as an empty list. */
export const isRollout = (v: unknown): v is Rollout =>
  !!v && typeof v === 'object' && !Array.isArray(v) && typeof (v as Rollout).id === 'string';

/** Status labels for humans; unknown statuses show as sent. */
export const statusLabel = (status: string): string =>
  ROLLOUT_STATUS_VIEW[status as RolloutAgentStatus]?.label ?? status;

export interface RolloutForm {
  /** Agent IDs. */
  agents: string[];
  account: string;
  /** Empty keeps each agent's model where the account offers it. */
  model: string;
  /** Empty auto-matches. */
  preset: string;
  /** Agent IDs kept on their account. */
  exclude: string[];
}

/** The request for a preview, or to start the rollout. */
export function rolloutRequest(f: RolloutForm, opts: { dryRun: boolean; confirmAllAgents?: boolean }): RolloutRequest {
  const model = f.model.trim();
  const exclude = [...new Set(f.exclude)];
  return {
    agents: [...f.agents],
    account: f.account,
    ...(model && { model }),
    ...(f.preset && { preset: f.preset }),
    ...(exclude.length > 0 && { exclude }),
    ...(opts.dryRun ? { dry_run: true } : opts.confirmAllAgents ? { confirm_all_agents: true } : {}),
  };
}

/** How long a pending agent has waited, as "5m" or "2h 10m"; '' when unknown. */
export function pendingFor(since: string | undefined, now: number = Date.now()): string {
  if (!since) return '';
  const start = Date.parse(since);
  if (Number.isNaN(start)) return '';
  const mins = Math.max(0, Math.floor((now - start) / 60000));
  if (mins < 1) return 'less than a minute';
  const d = Math.floor(mins / 1440);
  const h = Math.floor((mins % 1440) / 60);
  const m = mins % 60;
  if (d > 0) return h > 0 ? `${d}d ${h}h` : `${d}d`;
  if (h > 0) return m > 0 ? `${h}h ${m}m` : `${h}h`;
  return `${m}m`;
}

const plural = (n: number, noun: string) => `${n} ${noun}${n === 1 ? '' : 's'}`;

/** One line on how many agents the rollout reached and how. */
export function rolloutSummary(r: Rollout): string {
  const count = (s: RolloutAgentStatus) => (r.agents ?? []).filter((a) => a.status === s).length;
  const parts = [`${r.switched} of ${plural(r.total, 'agent')} switched`];
  for (const [status, noun] of [
    ['pending', 'pending their next turn'],
    ['failed', 'failed'],
    ['skipped', 'skipped'],
    ['cancelled', 'left unchanged'],
  ] as const) {
    const n = count(status);
    if (n > 0) parts.push(`${n} ${noun}`);
  }
  return parts.join(', ');
}
