import { describe, expect, it } from 'vitest';
import { accountsTabFromRoute, agentIDFromRoute, isHiveRoute, rolesViewFromRoute, routeForState, sectionFromRoute } from './App';

describe('routes of the domains', () => {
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
    ['/hive/devices', 'devices'],
    ['/forts/kaz/hive/devices', 'devices'],
    ['/hive/policy', 'policy'],
    ['/forts/kaz/hive/setup-grants', 'policy'],
    ['/hive/accounts', 'accounts'],
    ['/hive/presets', 'accounts'],
    ['/hive/images', 'accounts'],
    ['/hive/runtime-env', 'accounts'],
    ['/hive/keepers', 'accounts'],
  ])('%s -> %s', (route, section) => {
    expect(sectionFromRoute(route)).toBe(section);
  });

  it('opens the right view inside a domain', () => {
    expect(rolesViewFromRoute('/hive/docs')).toBe('roles');
    expect(rolesViewFromRoute('/hive/prompts')).toBe('prompts');
    expect(rolesViewFromRoute('/hive/agents')).toBeUndefined();
    expect(accountsTabFromRoute('/hive/presets')).toBe('presets');
    expect(accountsTabFromRoute('/hive/accounts')).toBe('accounts');
    expect(accountsTabFromRoute('/hive/images')).toBe('images');
    expect(accountsTabFromRoute('/hive/runtime-env')).toBe('runtime-env');
    expect(accountsTabFromRoute('/hive/keepers')).toBe('keepers');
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

describe('routeForState', () => {
  it.each([
    ['agents', 'roles', 'accounts', 'agents'],
    ['teams', 'prompts', 'presets', 'teams'],
    ['roles', 'roles', 'presets', 'roles'],
    ['roles', 'prompts', 'accounts', 'base-prompts'],
    ['memory', 'prompts', 'presets', 'memory'],
    ['devices', 'roles', 'accounts', 'devices'],
    ['accounts', 'prompts', 'accounts', 'accounts'],
    ['accounts', 'roles', 'presets', 'presets'],
    ['accounts', 'roles', 'images', 'images'],
  ] as const)('%s / %s / %s -> %s', (section, view, tab, want) => {
    expect(routeForState(section, view, tab)).toBe(want);
  });

  it('round-trips through the route parsers', () => {
    expect(sectionFromRoute(`/hive/${routeForState('roles', 'prompts', 'accounts')}`)).toBe('roles');
    expect(rolesViewFromRoute(`/hive/${routeForState('roles', 'prompts', 'accounts')}`)).toBe('prompts');
    expect(accountsTabFromRoute(`/hive/${routeForState('accounts', 'roles', 'presets')}`)).toBe('presets');
  });
});

describe('isHiveRoute', () => {
  it.each([
    ['/hive', true],
    ['/hive/', true],
    ['/hive/agents', true],
    ['/HIVE/teams', true],
    ['/forts/kaz/hive', true],
    ['/forts/kaz/hive/agents/a1', true],
    ['/', false],
    ['/hivemind', false],
    ['/forts/kaz/chat', false],
    ['/forts/kaz/hivemind', false],
    ['/forts/kaz/flow/hive', false],
    ['/forts/hive', false],
  ])('%s -> %s', (path, want) => {
    expect(isHiveRoute(path)).toBe(want);
  });
});
