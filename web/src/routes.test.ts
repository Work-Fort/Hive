import { describe, expect, it } from 'vitest';
import { accountsTabFromRoute, rolesViewFromRoute, sectionFromRoute } from './App';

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
