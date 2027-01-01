// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { mount, unmount } from '../index';
import { busy, button, choose, click, closeModal, domain, fakeHive, menu, modals, segment, type } from '../testing';
import { sortDocuments } from './MemoryList';
import type { Document } from '../api';

const doc = (id: string, title: string, updated: string, extra: Partial<Document> = {}): Document => ({
  ID: id, Kind: 'org_memory', Title: title, Content: `# ${title}\n\nbody of ${title}`, RoleID: '', AgentID: '',
  CreatedAt: '2026-01-01T00:00:00Z', UpdatedAt: updated, ...extra,
});

describe('sortDocuments', () => {
  it('puts the most recently updated first', () => {
    const docs = [doc('d1', 'old', '2026-01-01T00:00:00Z'), doc('d2', 'new', '2026-03-01T00:00:00Z')];
    expect(sortDocuments(docs).map((d) => d.ID)).toEqual(['d2', 'd1']);
  });
});

describe('memory panel', () => {
  let el: HTMLElement;
  let hive: ReturnType<typeof fakeHive>;
  let routes: Record<string, unknown>;

  beforeEach(async () => {
    routes = {
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': [{ ID: 't1', Name: 'Team One' }, { ID: 't2', Name: 'Team Two' }],
      '/v1/agents': [{ ID: 'a1', Name: 'Agent One', TeamID: 't1', Project: 'hive' }],
      '/v1/projects': [{ ID: 'pr1', Name: 'hive', TeamID: 't2' }],
      '/v1/org/memory': [
        doc('d1', 'Old note', '2026-01-02T00:00:00Z', { AuthorID: 'kaz', UpdatedBy: 'kaz' }),
        doc('d2', 'Fresh note', '2026-02-02T00:00:00Z', { AuthorID: 'hive-lead', UpdatedBy: 'flow-bot' }),
      ],
      '/v1/teams/t1/memory': [doc('td1', 'Team one doc', '2026-01-01T00:00:00Z')],
      '/v1/teams/t2/memory': [doc('td2', 'Team two doc', '2026-01-01T00:00:00Z')],
      '/v1/projects/pr1/memory': [doc('pd1', 'Project doc', '2026-01-01T00:00:00Z')],
      '/v1/agents/a1/memory': [doc('ad1', 'Agent doc', '2026-01-01T00:00:00Z')],
    };
    hive = fakeHive(routes);
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/memory' });
    await vi.waitFor(() => expect(titles()).toEqual(['Fresh note', 'Old note']));
  });

  afterEach(() => {
    unmount(el);
    el.remove();
  });

  const panel = () => domain(el, 'memory');
  const table = () => panel().querySelector('void-table[aria-label="Memory documents"]');
  const titles = () => [...(table()?.querySelectorAll('tbody strong') ?? [])].map((n) => n.textContent);
  const level = (value: string) => segment(panel(), 'Memory level', value);
  const notice = () => panel().querySelector('void-alert[aria-label="Permission denied"]');
  /** A row action: View is a button, the others are in the row's menu. */
  const act = (name: string) => {
    const m = /^(Edit|Delete) (.*)$/.exec(name);
    if (m) menu(panel(), `More actions for ${m[2]}`, m[1].toLowerCase());
    else click(button(name, panel()));
  };

  it('shows attribution and the full content', () => {
    const first = table()!.querySelector('tbody tr')!.textContent;
    expect(first).toContain('d2');
    expect(first).toContain('hive-lead');
    expect(first).toContain('flow-bot');
    click(button('View Fresh note', panel()));
    const view = panel().querySelector('void-drawer[aria-label="Document content"]')!;
    // Rendered Markdown, never raw: the heading is an element.
    expect(view.querySelector('void-prose h1')?.textContent).toBe('Fresh note');
    expect(view.querySelector('void-prose')?.textContent).toContain('body of Fresh note');
  });

  it.each(['Add document', 'Edit Fresh note', 'Delete Fresh note'])('is busy while "%s" is open', (name) => {
    expect(busy(el)).toBeNull();
    act(name);
    expect(modals(el)).toHaveLength(1);
    expect(busy(el)).toBe('true');
    closeModal(modals(el)[0]);
    expect(busy(el)).toBeNull();
  });

  /** Adds, edits and deletes a document of the level shown. */
  async function crud(title: string) {
    click(button('Add document', panel()));
    type(modals(el)[0], 'Title', 'New doc');
    type(modals(el)[0], 'Content', '# New');
    click(button('Add document', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));

    act(`Edit ${title}`);
    type(modals(el)[0], 'Content', 'changed');
    click(button('Save', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));

    act(`Delete ${title}`);
    click(button('Delete document', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    expect(busy(el)).toBeNull();
    return hive.writes().map((w) => [w.method, w.url, w.body]);
  }

  it('writes organization memory', async () => {
    expect(await crud('Old note')).toEqual([
      ['POST', '/v1/org/memory', { title: 'New doc', content: '# New' }],
      ['PUT', '/v1/org/memory/d1', { title: 'Old note', content: 'changed' }],
      ['DELETE', '/v1/org/memory/d1', undefined],
    ]);
  });

  it('writes the memory of the chosen team', async () => {
    level('team');
    await vi.waitFor(() => expect(titles()).toEqual(['Team one doc']));
    choose(panel(), 'Team', 't2');
    await vi.waitFor(() => expect(titles()).toEqual(['Team two doc']));
    expect(await crud('Team two doc')).toEqual([
      ['POST', '/v1/teams/t2/memory', { title: 'New doc', content: '# New' }],
      ['PUT', '/v1/teams/t2/memory/td2', { title: 'Team two doc', content: 'changed' }],
      ['DELETE', '/v1/teams/t2/memory/td2', undefined],
    ]);
  });

  it('writes project memory and shows the project team', async () => {
    level('project');
    await vi.waitFor(() => expect(titles()).toEqual(['Project doc']));
    expect(panel().querySelector('void-section[aria-label^="Project memory"]')?.getAttribute('aria-label')).toBe('Project memory: hive (Team Two)');
    expect(await crud('Project doc')).toEqual([
      ['POST', '/v1/projects/pr1/memory', { title: 'New doc', content: '# New' }],
      ['PUT', '/v1/projects/pr1/memory/pd1', { title: 'Project doc', content: 'changed' }],
      ['DELETE', '/v1/projects/pr1/memory/pd1', undefined],
    ]);
  });

  it('writes agent memory', async () => {
    level('agent');
    await vi.waitFor(() => expect(titles()).toEqual(['Agent doc']));
    expect(await crud('Agent doc')).toEqual([
      ['POST', '/v1/agents/a1/memory', { title: 'New doc', content: '# New' }],
      ['PUT', '/v1/documents/ad1', { title: 'Agent doc', content: 'changed' }],
      ['DELETE', '/v1/documents/ad1', undefined],
    ]);
  });

  it('badges and filters reference documents, and sets the load', async () => {
    routes['/v1/org/memory'] = [
      doc('d1', 'Old note', '2026-01-02T00:00:00Z', { Load: 'always' }),
      doc('d2', 'Series bible', '2026-02-02T00:00:00Z', { Load: 'reference' }),
    ];
    click(button('Refresh', el));
    await vi.waitFor(() => expect(titles()).toEqual(['Series bible', 'Old note']));
    const rows = [...table()!.querySelectorAll('tbody tr')];
    expect(rows[0].querySelector('void-badge')?.textContent).toBe('Reference');
    expect(rows[1].querySelector('void-badge')).toBeNull();

    segment(panel(), 'Load filter', 'reference');
    expect(titles()).toEqual(['Series bible']);
    segment(panel(), 'Load filter', 'always');
    expect(titles()).toEqual(['Old note']);
    segment(panel(), 'Load filter', 'all');
    expect(titles()).toEqual(['Series bible', 'Old note']);

    // New reference document; an edit that keeps the load does not send it.
    click(button('Add document', panel()));
    type(modals(el)[0], 'Title', 'Research');
    choose(modals(el)[0], 'Load', 'reference');
    click(button('Add document', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    act('Edit Series bible');
    type(modals(el)[0], 'Content', 'v2');
    click(button('Save', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    act('Edit Old note');
    choose(modals(el)[0], 'Load', 'reference');
    click(button('Save', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    expect(hive.writes().map((w) => [w.method, w.url, w.body])).toEqual([
      ['POST', '/v1/org/memory', { title: 'Research', content: '', load: 'reference' }],
      ['PUT', '/v1/org/memory/d2', { title: 'Series bible', content: 'v2' }],
      ['PUT', '/v1/org/memory/d1', { title: 'Old note', content: '# Old note\n\nbody of Old note', load: 'reference' }],
    ]);
  });

  it('keeps a failed level to itself and keeps the editor open on refusal', async () => {
    routes['/v1/teams/t1/memory'] = { $status: 403, detail: 'lacks team:read' };
    routes['POST /v1/org/memory'] = { $status: 422, detail: 'invalid markdown' };
    level('team');
    await vi.waitFor(() => expect(notice()?.textContent).toContain('Teams said: lacks team:read'));
    expect(panel().textContent).not.toContain('No documents');
    level('org');
    await vi.waitFor(() => expect(titles()).toEqual(['Fresh note', 'Old note']));
    click(button('Add document', panel()));
    type(modals(el)[0], 'Title', 'x');
    click(button('Add document', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)[0].textContent).toContain('invalid markdown'));
    expect(busy(el)).toBe('true');
  });

  it.each([
    ['org', '/v1/org/memory', 'memory:read', 'this organization memory: it needs memory:read across all teams, or being a registered agent.'],
    ['team', '/v1/teams/t1/memory', 'team:read', 'this team memory: it needs team:read on the team, or being a member of it.'],
    [
      'project',
      '/v1/projects/pr1/memory',
      'team:read',
      "this project memory: it needs team:read on the project's team, being a member of that team, or being one of the project's agents.",
    ],
    ['agent', '/v1/agents/a1/memory', 'memory:read', "this agent memory: it needs memory:read on the agent's team."],
  ])('names what grants reading %s memory when it is refused', async (name, url, capability, text) => {
    routes[url] = { $status: 403, detail: 'denied' };
    click(button('Refresh', el));
    level(name);
    await vi.waitFor(() => expect(notice()?.textContent?.replace(/\s+/g, ' ')).toContain(`You may not read ${text}`));
    expect(notice()?.getAttribute('data-capability')).toBe(capability);
  });

  it('says the team list was refused and offers the teams of the agents shown', async () => {
    routes['/v1/teams'] = { $status: 403, detail: 'team:read required' };
    click(button('Refresh', el));
    level('team');
    await vi.waitFor(() => expect(notice()?.getAttribute('data-capability')).toBe('team:read'));
    expect(notice()?.textContent).toContain('Teams said: team:read required');
    expect(panel().textContent).not.toContain('No teams found');
    // A Team Lead still reads the memory of its own team.
    await vi.waitFor(() => expect(titles()).toEqual(['Team one doc']));
  });
});

describe('teams page when the team list is refused', () => {
  let el: HTMLElement;
  afterEach(() => {
    unmount(el);
    el.remove();
  });

  it('names team:read and keeps the teams of the agents shown', async () => {
    fakeHive({
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': { $status: 403, detail: 'team:read required' },
      '/v1/agents': [{ ID: 'a1', Name: 'Agent One', TeamID: 't1', Project: 'hive' }],
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/teams' });
    const page = () => domain(el, 'teams');
    await vi.waitFor(() =>
      expect(page().querySelector('void-alert[aria-label="Permission denied"]')?.getAttribute('data-capability')).toBe('team:read'),
    );
    await vi.waitFor(() => expect(page().querySelector('void-table[aria-label="Team defaults"]')?.textContent).toContain('t1'));
  });
});
