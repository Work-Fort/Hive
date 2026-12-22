// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { mount, unmount } from './index';
import { domain, fakeHive } from './testing';

const roles = [
  { ID: 'r1', Name: 'dev', ParentID: '', owner_team_id: 't1' },
  { ID: 'r2', Name: 'ops', ParentID: '' },
];
const denied = (capability: string) => ({ $status: 403, detail: `${capability} required` });

/** One refused list must not hide the lists that could be read. */
describe('lists that load on their own', () => {
  let el: HTMLElement;

  function open(route: string, refuse: { teams?: boolean; agents?: boolean }) {
    fakeHive({
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': refuse.teams ? denied('team:read') : [{ ID: 't1', Name: 'Alpha' }],
      '/v1/agents': refuse.agents ? denied('agent:read') : [{ ID: 'a1', Name: 'Agent One', TeamID: 't1' }],
      '/v1/roles': roles,
      '/v1/model-issues': { issues: [] },
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route });
  }

  afterEach(() => {
    unmount(el);
    el.remove();
    vi.unstubAllGlobals();
  });

  const status = () => el.querySelector('[aria-label="Hive status"]')?.textContent ?? '';
  const roleRows = () => [...domain(el, 'roles').querySelectorAll('void-table[aria-label="Roles"] tbody tr')].map((r) => r.textContent ?? '');
  const warning = () => [...el.querySelectorAll('void-alert')].find((a) => a.textContent?.includes('Unable to load full workspace data'))?.textContent ?? '';
  const notices = (page: string) =>
    [...domain(el, page).querySelectorAll('void-alert[aria-label="Permission denied"]')].map((a) => a.getAttribute('data-capability'));

  it('shows roles, health and agents when only the team list is refused', async () => {
    open('/hive/roles', { teams: true });
    await vi.waitFor(() => expect(roleRows()).toHaveLength(2));
    // The owner team's name may not be read, so its ID shows.
    expect(roleRows()[0]).toContain('t1');
    expect(domain(el, 'roles').textContent).not.toContain('No roles defined');
    expect(notices('roles')).toEqual(['team:read']);
    expect(status()).toContain('Hive healthy');
    expect(status()).toContain('1 agent');
    expect(status()).toContain('teams not loaded');
    expect(status()).not.toContain('0 teams');
  });

  it('shows roles, health and teams when only the agent list is refused', async () => {
    open('/hive/roles', { agents: true });
    await vi.waitFor(() => expect(roleRows()).toHaveLength(2));
    expect(roleRows()[0]).toContain('Alpha');
    expect(domain(el, 'roles').textContent).not.toContain('No roles defined');
    expect(status()).toContain('Hive healthy');
    expect(status()).toContain('1 team');
    expect(status()).toContain('agents not loaded');
    expect(status()).not.toContain('0 agents');
    expect(warning()).toContain('Agents: Permission denied: agent:read required');
  });

  it('shows roles and health when both lists are refused', async () => {
    open('/hive/roles', { teams: true, agents: true });
    await vi.waitFor(() => expect(roleRows()).toHaveLength(2));
    expect(roleRows()[0]).toContain('t1');
    expect(status()).toContain('Hive healthy');
    expect(status()).toContain('agents not loaded');
    expect(status()).toContain('teams not loaded');
    expect(warning()).toContain('agent:read required');
  });

  it('says on the teams page which lists are refused instead of showing no teams', async () => {
    open('/hive/teams', { teams: true, agents: true });
    await vi.waitFor(() => expect(notices('teams')).toEqual(['team:read', 'agent:read']));
    expect(domain(el, 'teams').textContent).not.toContain('No teams');
    expect(domain(el, 'teams').textContent).toContain('The team list could not be read');
  });

  it('shows the team list and no agent counts on the teams page when agents are refused', async () => {
    open('/hive/teams', { agents: true });
    await vi.waitFor(() => expect(domain(el, 'teams').querySelector('void-table[aria-label="Team defaults"]')?.textContent).toContain('Alpha'));
    expect(notices('teams')).toEqual(['agent:read']);
  });

  it('says the role list could not be read instead of showing no roles', async () => {
    fakeHive({
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': [{ ID: 't1', Name: 'Alpha' }],
      '/v1/agents': [],
      '/v1/roles': denied('role:read'),
      '/v1/model-issues': { issues: [] },
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/roles' });
    await vi.waitFor(() => expect(notices('roles')).toEqual(['role:read']));
    expect(domain(el, 'roles').textContent).not.toContain('No roles defined');
    expect(status()).toContain('1 team');
  });
});
