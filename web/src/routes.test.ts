import { describe, expect, it } from 'vitest';
import { accountsTabFromRoute, agentIDFromRoute, rolesViewFromRoute, sectionFromRoute } from './App';

describe('routes of the five domains', () => {
  it.each([
    ['/hive', 'agents'],
    ['/hive/agents', 'agents'],
    ['/hive/pool', 'agents'],
    ['/hive/profiles', 'agents'],
    // Tasks left the navigation; its route shows the agents.
    ['/hive/tasks', 'agents'],
    ['/hive/teams', 'teams'],
    ['/hive/team-defaults', 'teams'],
    ['/forts/kaz/hive/teams', 'teams'],
    ['/hive/roles', 'roles'],
    ['/hive/docs', 'roles'],
    ['/hive/base-prompts', 'roles'],
    ['/hive/prompts', 'roles'],
    ['/hive/memory', 'memory'],
    ['/hive/accounts', 'accounts'],
    ['/hive/presets', 'accounts'],
  ])('%s -> %s', (route, section) => {
    expect(sectionFromRoute(route)).toBe(section);
  });

  it('opens the right view inside a domain', () => {
    expect(rolesViewFromRoute('/hive/docs')).toBe('roles');
    expect(rolesViewFromRoute('/hive/prompts')).toBe('prompts');
    expect(rolesViewFromRoute('/hive/agents')).toBeUndefined();
    expect(accountsTabFromRoute('/hive/presets')).toBe('presets');
    expect(accountsTabFromRoute('/hive/accounts')).toBe('accounts');
    expect(accountsTabFromRoute('/hive/teams')).toBeUndefined();
  });
});

describe('agentIDFromRoute', () => {
  it.each([
    ['/hive/agents/agent-alpha-claude', 'agent-alpha-claude'],
    ['hive/agents/agent-alpha-claude/', 'agent-alpha-claude'],
    ['/forts/kaz/hive/agents/agent-alpha-claude', 'agent-alpha-claude'],
    ['/hive/agents/a1?tab=profile#x', 'a1'],
    ['/hive/agents/agent%20one', 'agent one'],
    ['/hive/agents/teams', 'teams'],
    ['/hive/agents/%E0%A4%A', undefined],
    ['/hive/agents', undefined],
    ['/hive/agents/', undefined],
    ['/hive/agents/a1/profile', undefined],
    ['/hive/teams/t1', undefined],
    ['', undefined],
    [undefined, undefined],
  ])('%s -> %s', (route, want) => {
    expect(agentIDFromRoute(route)).toBe(want);
  });
});
