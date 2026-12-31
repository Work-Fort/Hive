import type { FleetPause, PauseState, PauseTargets } from '../api';

export const isStop = (state: PauseState | undefined) => !!state?.paused && state.mode === 'AGENT_PAUSE_MODE_IMMEDIATE';

export const NO_PAUSE: FleetPause = { revision: '0', fort: { paused: false }, teams: [], agents: [] };

/** The active pause of a team or agent itself, without what it inherits. */
export const ownPause = (list: FleetPause['teams'], id: string): PauseState | undefined =>
  list.find((s) => s.target_id === id && s.state.paused)?.state;

/**
 * What to say under an agent's state: the strictest pause of the agent or its
 * team. A pause of the whole Fort is left to the bar at the top of the page.
 */
export function pauseCaption(p: FleetPause, agent: { ID: string; TeamID: string }, teamName: string): { text: string; stop: boolean } | undefined {
  const own = ownPause(p.agents, agent.ID);
  const team = ownPause(p.teams, agent.TeamID);
  if (isStop(own)) return { text: 'Emergency stop', stop: true };
  if (isStop(team)) return { text: `Stopped with team ${teamName}`, stop: true };
  if (own) return { text: 'Paused', stop: false };
  if (team) return { text: `Paused with team ${teamName}`, stop: false };
  return undefined;
}

/** "a", "a and b", "a, b and c", "a, b and 7 others". */
export function nameList(names: string[]): string {
  const parts = names.length > 3 ? [...names.slice(0, 2), `${(names.length - 2).toLocaleString('en-US')} others`] : names;
  return parts.length < 2 ? parts.join('') : `${parts.slice(0, -1).join(', ')} and ${parts[parts.length - 1]}`;
}

const count = (n: number, noun: string) => `${n.toLocaleString('en-US')} ${n === 1 ? noun : `${noun}s`}`;

/** "at 5:12 AM", with the date unless it is today. */
function when(at: string | undefined, now: Date): string {
  const d = new Date(at ?? '');
  if (Number.isNaN(d.getTime())) return '';
  const time = d.toLocaleTimeString('en-US', { hour: 'numeric', minute: '2-digit' });
  if (d.toDateString() === now.toDateString()) return ` at ${time}`;
  return ` on ${d.toLocaleDateString('en-US', { month: 'short', day: 'numeric' })} at ${time}`;
}

export interface PauseSummary {
  /** Whether an emergency stop is among the pauses. */
  stop: boolean;
  title: string;
  text: string;
  /** Label of the button that clears every pause. */
  resume: string;
}

interface Names {
  team: (id: string) => string;
  agent: (id: string) => string;
}

/** Every active pause in one bar, or undefined when nothing is paused. */
export function summarize(p: FleetPause, names: Names, mayResume: boolean, now = new Date()): PauseSummary | undefined {
  const scopes = [
    ...(p.fort.paused ? [{ kind: 'fort' as const, id: '', state: p.fort }] : []),
    ...p.teams.filter((s) => s.state.paused).map((s) => ({ kind: 'team' as const, id: s.target_id, state: s.state })),
    ...p.agents.filter((s) => s.state.paused).map((s) => ({ kind: 'agent' as const, id: s.target_id, state: s.state })),
  ];
  if (scopes.length === 0) return undefined;
  const first = scopes[0];
  const stop = scopes.some((s) => isStop(s.state));
  const others = p.fort.paused ? '' : ' All other agents keep working.';

  // Scopes changed by one request share its revision, so one person and time describe them all.
  const single = scopes.every((s) => s.kind === first.kind && s.state.mode === first.state.mode && s.state.revision === first.state.revision);
  if (single) {
    const ids = scopes.map((s) => s.id);
    const target =
      first.kind === 'fort' ? '' : first.kind === 'agent' ? count(ids.length, 'agent') : ids.length === 1 ? `team ${names.team(ids[0])}` : count(ids.length, 'team');
    const what =
      first.kind === 'fort' ? 'all agents' : first.kind === 'agent' ? nameList(ids.map(names.agent)) : `${ids.length === 1 ? 'team' : 'teams'} ${nameList(ids.map(names.team))}`;
    const one = first.kind === 'agent' && ids.length === 1;
    const [they, finish, wait, stay] = one ? ['It', 'finishes its', 'waits', 'stays'] : ['They', 'finish their', 'wait', 'stay'];
    const who = `${first.state.updated_by || 'An admin'} ${stop ? 'stopped' : 'paused'} ${what}${when(first.state.paused_at, now)}.`;
    const next = !stop
      ? ` ${they} ${finish} current turn, then ${wait} until ${mayResume ? 'you resume' : 'an admin resumes'}.`
      : !mayResume
        ? ` ${they} ${stay} stopped until an admin resumes.`
        : first.kind === 'fort'
          ? " After you resume, cancelled work doesn't start again by itself."
          : '';
    return {
      stop,
      title: `${stop ? 'Emergency stop' : 'Pause'} is on${target ? ` for ${target}` : ''}`,
      text: `${who}${next}${others}`,
      resume: target ? `Resume ${target}` : 'Resume',
    };
  }

  const totals = (list: typeof scopes) => {
    const n = (kind: string) => list.filter((s) => s.kind === kind).length;
    return nameList([...(n('fort') ? ['all agents'] : []), ...(n('team') ? [count(n('team'), 'team')] : []), ...(n('agent') ? [count(n('agent'), 'agent')] : [])]);
  };
  const stopped = scopes.filter((s) => isStop(s.state));
  const paused = scopes.filter((s) => !isStop(s.state));
  return {
    stop,
    title: stopped.length && paused.length ? 'Emergency stop and Pause are on' : `${stop ? 'Emergency stop' : 'Pause'} is on`,
    text: `${[
      ...(stopped.length ? [`Stopped: ${totals(stopped)}.`] : []),
      ...(paused.length ? [`Paused: ${totals(paused)}.`] : []),
      ...(mayResume ? [] : ['This stays on until an admin resumes.']),
    ].join(' ')}${others}`,
    resume: 'Resume all',
  };
}

/** What an emergency stop is about to hit, for its confirmation. */
export interface StopRequest {
  targets: PauseTargets;
  /** "all agents", "3 agents" or "team Platform". */
  name: string;
  /** The start of the sentence that ends in "stop right away". */
  who: string;
  one?: boolean;
}

export const stopAll = (agents: number): StopRequest => ({
  targets: { all: true },
  name: 'all agents',
  who: agents > 1 ? `All ${agents.toLocaleString('en-US')} agents` : 'All agents',
});

export const stopAgents = (agents: { ID: string; Name: string }[]): StopRequest => ({
  targets: { agent_ids: agents.map((a) => a.ID) },
  name: count(agents.length, 'agent'),
  who: nameList(agents.map((a) => a.Name)),
  one: agents.length === 1,
});

export const stopTeam = (team: { ID: string; Name: string }): StopRequest => ({
  targets: { team_ids: [team.ID] },
  name: `team ${team.Name}`,
  who: `The agents of team ${team.Name}`,
});

