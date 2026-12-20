import { describe, expect, it } from 'vitest';
import type { ModelIssue } from '../api';
import { issueSummary, modelIssueFromRoute } from './issues';

const issue = (extra: Partial<ModelIssue> = {}): ModelIssue => ({
  id: 'mi_1', account: 'one', model: 'm', reason: 'unavailable', since: '2026-12-20T09:00:00Z', teams: [], agents: [], ...extra,
});

describe('model issue summary', () => {
  it('counts own agents and the agents that inherit a team default', () => {
    const is = issue({ teams: [{ id: 't', name: 'T', inheriting_agents: 2 }], agents: [{ id: 'a', name: 'a', team_id: 't2' }] });
    expect(issueSummary([is])).toBe("3 agents and 1 team use a model that's no longer offered");
  });
  it('uses the singular', () => {
    expect(issueSummary([issue({ agents: [{ id: 'a', name: 'a', team_id: 't' }] })])).toBe("1 agent uses a model that's no longer offered");
    expect(issueSummary([issue({ teams: [{ id: 't', name: 'T', inheriting_agents: 0 }] })])).toBe("1 team uses a model that's no longer offered");
  });
});

describe('model issue routes', () => {
  it('reads the list and an issue, also under a fort', () => {
    expect(modelIssueFromRoute('/hive/model-issues')).toEqual({ id: undefined });
    expect(modelIssueFromRoute('/forts/main/hive/model-issues/mi_ab12')).toEqual({ id: 'mi_ab12' });
    expect(modelIssueFromRoute('/hive/agents')).toBeUndefined();
  });
});
