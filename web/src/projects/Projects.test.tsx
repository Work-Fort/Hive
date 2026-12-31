// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import { mount, unmount } from '../index';
import { busy, button, choose, click, closeModal, domain, fakeHive, fieldAttr, menu, modals } from '../testing';
import { type } from '../testing';
import { validateProjectName } from './ProjectsCard';

describe('validateProjectName', () => {
  it('accepts lowercase names with inner hyphens only', () => {
    expect(validateProjectName('hive-ui2')).toBe('');
    expect(validateProjectName('')).toBe('Required.');
    expect(validateProjectName('Hive')).not.toBe('');
    expect(validateProjectName('-hive')).not.toBe('');
    expect(validateProjectName('a'.repeat(65))).not.toBe('');
  });
});

describe('projects and agent projects', () => {
  let el: HTMLElement;
  let hive: ReturnType<typeof fakeHive>;
  let routes: Record<string, unknown>;

  const agent = { ID: 'a1', Name: 'Agent One', TeamID: 't1', Model: 'opus', Runtime: 'claude' };

  async function open(route: string, ready: () => void) {
    hive = fakeHive(routes);
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route });
    await vi.waitFor(ready);
  }

  beforeEach(() => {
    routes = {
      '/v1/health': { status: 'healthy', checks: [] },
      'POST /v1/authz/check': { allowed: true },
      '/v1/teams': [{ ID: 't1', Name: 'Team One' }, { ID: 't2', Name: 'Team Two' }],
      '/v1/agents': [agent, { ID: 'a2', Name: 'Agent Two', TeamID: 't1', Project: 'flow' }],
      '/v1/projects': [
        { ID: 'pr2', Name: 'sharkfin', TeamID: 't2', CreatedAt: '2026-01-01T00:00:00Z' },
        { ID: 'pr1', Name: 'flow', TeamID: 't1', CreatedAt: '2026-01-01T00:00:00Z' },
      ],
      'PUT /v1/agents/a1': (c: { body: { project: string } }) => ({ ...agent, Project: c.body.project || undefined }),
      'PUT /v1/agents/a2': (c: { body: { project: string } }) => ({ ID: 'a2', Name: 'Agent Two', TeamID: 't1', Project: c.body.project || undefined }),
    };
  });

  afterEach(() => {
    unmount(el);
    el.remove();
  });

  const projectsTable = () => el.querySelector('void-table[aria-label="Projects"]');
  const projectNames = () => [...(projectsTable()?.querySelectorAll('tbody strong') ?? [])].map((n) => n.textContent);

  it('lists projects with their team under Teams', async () => {
    await open('/hive/teams', () => expect(projectNames()).toEqual(['flow', 'sharkfin']));
    const rows = [...projectsTable()!.querySelectorAll('tbody tr')].map((r) => r.textContent);
    expect(rows[1]).toContain('Team Two');
  });

  it('creates a project after validating its name', async () => {
    await open('/hive/teams', () => expect(projectNames()).toHaveLength(2));
    click(button('Add project', el));
    expect(busy(el)).toBe('true');
    const drawer = modals(el)[0];
    type(drawer, 'Name', 'Bad Name');
    click(button('Add project', drawer));
    expect(fieldAttr(drawer, 'Name', 'error')).toContain('Lowercase');
    type(drawer, 'Name', 'scope');
    choose(drawer, 'Team', 't2');
    click(button('Add project', drawer));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    expect(hive.writes()).toEqual([{ method: 'POST', url: '/v1/projects', body: { name: 'scope', team_id: 't2' } }]);
    expect(busy(el)).toBeNull();
  });

  it('deletes a project after confirmation and shows a conflict', async () => {
    routes['DELETE /v1/projects/pr1'] = { $status: 409, detail: '1 agent(s) belong to project' };
    await open('/hive/teams', () => expect(projectNames()).toHaveLength(2));
    menu(el, 'More actions for flow', 'delete');
    expect(busy(el)).toBe('true');
    click(button('Delete project', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)[0].textContent).toContain('belong to project'));
    closeModal(modals(el)[0]);
    expect(busy(el)).toBeNull();
    menu(el, 'More actions for sharkfin', 'delete');
    click(button('Delete project', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    expect(hive.writes().map((w) => `${w.method} ${w.url}`)).toEqual(['DELETE /v1/projects/pr1', 'DELETE /v1/projects/pr2']);
  });

  const agentsPanel = () => domain(el, 'agents');
  const row = (id: string) => agentsPanel().querySelector(`tr[data-value="${id}"]`)?.textContent ?? '';

  it('shows, sets and clears an agent project', async () => {
    await open('/hive/agents', () => expect(row('a2')).toContain('/ flow'));
    menu(el, 'More actions for Agent One', 'project');
    expect(busy(el)).toBe('true');
    await vi.waitFor(() => expect(modals(el)[0].querySelectorAll('option')).toHaveLength(3));
    choose(modals(el)[0], 'Project', 'sharkfin');
    click(button('Save', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    expect(busy(el)).toBeNull();
    expect(row('a1')).toContain('/ sharkfin');

    menu(el, 'More actions for Agent Two', 'project');
    choose(modals(el)[0], 'Project', '');
    click(button('Save', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    expect(row('a2')).not.toContain('/ flow');

    expect(hive.writes()).toEqual([
      { method: 'PUT', url: '/v1/agents/a1', body: { name: 'Agent One', team_id: 't1', model: 'opus', runtime: 'claude', project: 'sharkfin' } },
      { method: 'PUT', url: '/v1/agents/a2', body: { name: 'Agent Two', team_id: 't1', model: '', runtime: '', project: '' } },
    ]);
  });

  it('manages agent memory from the agent inspector', async () => {
    routes['/v1/agents/a1/memory'] = [{ ID: 'ad1', Title: 'Agent doc', Content: 'x', UpdatedAt: '2026-01-01T00:00:00Z' }];
    await open('/hive/agents', () => expect(row('a1')).toContain('Agent One'));
    click(button('Edit Agent One', el));
    const inspector = modals(el)[0];
    inspector.querySelector('void-tabs')!.dispatchEvent(new CustomEvent('void-change', { detail: { value: 'memory' } }));
    flush();
    await vi.waitFor(() => expect(inspector.textContent).toContain('Agent doc'));
    menu(inspector, 'More actions for Agent doc', 'edit');
    expect(busy(el)).toBe('true');
    click(button('Save', modals(el)[1]));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(1));
    expect(hive.writes()).toEqual([{ method: 'PUT', url: '/v1/documents/ad1', body: { title: 'Agent doc', content: 'x' } }]);
  });
});
