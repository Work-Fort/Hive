import type { ModelIssue } from '../api';
import { plural } from '../ui';

/** Agents and teams that use a model that is no longer offered. */
export function issueCounts(issues: ModelIssue[]): { agents: number; teams: number } {
  const teams = new Set<string>();
  let agents = 0;
  for (const is of issues) {
    agents += is.agents.length;
    for (const t of is.teams) {
      teams.add(t.id);
      agents += t.inheriting_agents;
    }
  }
  return { agents, teams: teams.size };
}

/**
 * "3 agents and 1 team use a model that's no longer offered". An agent counts
 * once however it got there; a team default counts the agents inheriting it.
 */
export function issueSummary(issues: ModelIssue[]): string {
  const { agents, teams } = issueCounts(issues);
  const who = [agents ? plural(agents, 'agent') : '', teams ? plural(teams, 'team') : ''].filter(Boolean).join(' and ');
  const uses = agents + teams === 1 || (agents === 1 && !teams) || (teams === 1 && !agents) ? 'uses' : 'use';
  return `${who} ${uses} a model that's no longer offered`;
}

/** Why a model is no longer offered, in words. */
export const reasonText = (reason: ModelIssue['reason']) =>
  reason === 'hidden' ? 'hidden by an admin' : "gone from the provider's list";

/** The issue a route points at: `/hive/model-issues[/<id>]`, optionally under a fort. */
export function modelIssueFromRoute(route?: string): { id?: string } | undefined {
  if (!route) return undefined;
  const path = route.split(/[?#]/)[0].replace(/^\/?forts\/[^/]+/, '');
  const m = /^\/?(?:hive\/)?model-issues(?:\/([^/]+))?\/?$/i.exec(path);
  if (!m) return undefined;
  try {
    return { id: m[1] ? decodeURIComponent(m[1]) : undefined };
  } catch {
    return {};
  }
}
