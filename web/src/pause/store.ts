import { createEffect, createSignal, onCleanup, untrack } from 'solid-js';
import { toast } from '@voidable/ui';
import { APIError, type Agent, type FleetPause, type HiveClient, type PauseMode, type PauseTargets, type Team } from '../api';
import { errorText } from '../profiles/store';
import { createRights } from '../rights';
import { NO_PAUSE } from './model';

/** How often the pauses are read again, so that a stop made elsewhere shows soon. */
export const PAUSE_POLL_MS = 5000;

export type PauseStore = ReturnType<typeof createPauseStore>;

/** The pauses of the Fort, its teams and its agents, and who may change them. */
export function createPauseStore(deps: () => { client: HiveClient; teams: Team[]; agents: Agent[]; refresh: number }) {
  const [snapshot, setSnapshot] = createSignal<FleetPause>(NO_PAUSE);
  const [busy, setBusy] = createSignal(false);
  const client = () => untrack(deps).client;
  let source: HiveClient | undefined;

  /** Takes an answer, unless a newer one was taken before it. */
  const take = (from: HiveClient, next: FleetPause) => {
    if (from !== source) return;
    // An unchanged answer keeps the old object, so that a poll never redraws an open menu.
    setSnapshot((now) => (BigInt(next.revision) < BigInt(now.revision) || JSON.stringify(next) === JSON.stringify(now) ? now : next));
  };
  /** Reads the pauses; a failed read leaves the last answer. */
  const reload = async () => {
    const c = client();
    try {
      take(c, await c.getFleetPause());
    } catch {
      // The next poll tries again.
    }
  };
  createEffect(
    () => [deps().client, deps().refresh] as const,
    ([c]) => {
      if (c !== source) {
        source = c;
        setSnapshot(NO_PAUSE);
      }
      void reload();
    },
  );
  const poll = setInterval(() => void reload(), PAUSE_POLL_MS);
  onCleanup(() => {
    clearInterval(poll);
    source = undefined;
  });

  const teamIDs = () => [...new Set([...deps().teams.map((t) => t.ID), ...deps().agents.map((a) => a.TeamID)])].filter(Boolean).sort();
  const can = createRights(() => ({ client: deps().client, teams: teamIDs(), refresh: deps().refresh }), ['agent:manage', 'policy:manage', 'policy:admin']);
  const mayAll = () => can('agent:manage') || can('policy:manage') || can('policy:admin');
  const mayTeam = (teamID: string) => can('agent:manage', teamID);
  /** Whether the user may clear every active pause. */
  const mayResumeAll = () => {
    const p = snapshot();
    const teamOf = new Map(deps().agents.map((a) => [a.ID, a.TeamID]));
    return (
      (!p.fort.paused || mayAll()) &&
      p.teams.every((s) => mayTeam(s.target_id)) &&
      p.agents.every((s) => mayTeam(teamOf.get(s.target_id) ?? ''))
    );
  };

  /** Pauses or stops the targets; throws when Hive refuses. */
  const change = async (targets: PauseTargets, mode: PauseMode) => {
    const c = client();
    take(c, await c.pauseFleet(targets, mode));
  };

  /** Runs one write at a time and reports a refusal. Resolves true when it was made. */
  const run = async (write: () => Promise<void>): Promise<boolean> => {
    if (untrack(busy)) return false;
    setBusy(true);
    try {
      await write();
      return true;
    } catch (err) {
      const stale = err instanceof APIError && err.status === 409;
      if (stale) await reload();
      toast(
        stale
          ? { color: 'warning', title: 'The pause or stop changed', description: 'Check what is on now, then resume again.' }
          : { color: 'error', title: 'Nothing was changed', description: errorText(err) },
      );
      return false;
    } finally {
      setBusy(false);
    }
  };

  const pause = (targets: PauseTargets) => run(() => change(targets, 'AGENT_PAUSE_MODE_AFTER_TURN'));

  /**
   * Clears the pauses of the targets, as far as nobody changed any pause since
   * it was shown. Hive takes the Fort and named targets in separate requests:
   * the Fort goes last, so that nothing starts if one is refused.
   */
  const resume = (steps: PauseTargets[]) => {
    const c = client();
    let revision = untrack(snapshot).revision;
    return run(async () => {
      for (const targets of steps) {
        const next = await c.resumeFleet(targets, revision);
        take(c, next);
        revision = next.revision;
      }
    });
  };
  const resumeAll = () => {
    const p = untrack(snapshot);
    const team_ids = p.teams.map((s) => s.target_id);
    const agent_ids = p.agents.map((s) => s.target_id);
    return resume([
      ...(team_ids.length + agent_ids.length > 0 ? [{ team_ids, agent_ids }] : []),
      ...(p.fort.paused ? [{ all: true as const }] : []),
    ]);
  };

  return { snapshot, busy, mayAll, mayTeam, mayResumeAll, stop: (targets: PauseTargets) => change(targets, 'AGENT_PAUSE_MODE_IMMEDIATE'), pause, resume, resumeAll };
}
