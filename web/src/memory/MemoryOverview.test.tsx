// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import { mount, unmount } from '../index';
import { memoryScopeFromRoute, sectionFromRoute } from '../App';
import { button, choose, click, domain, fakeHive, menu, modals, segment } from '../testing';
import type { Document, MemoryCounts, MemoryLevelCount } from '../api';
import { countText, defaultLevel, ownerLabel } from './counts';

const doc = (id: string, title: string): Document => ({
  ID: id, Kind: '', Title: title, Content: title, RoleID: '', AgentID: '',
  CreatedAt: '2026-01-01T00:00:00Z', UpdatedAt: '2026-01-01T00:00:00Z',
});

const lvl = (
  level: MemoryLevelCount['level'],
  access: MemoryLevelCount['access'],
  owners: [string, number, number][] = [],
  org: [number, number] = [0, 0],
): MemoryLevelCount => ({
  level,
  access,
  always: owners.reduce((n, o) => n + o[1], org[0]),
  reference: owners.reduce((n, o) => n + o[2], org[1]),
  owners: owners.map(([id, always, reference]) => ({ id, always, reference })),
});

/** An empty organization and project level; the first team and agent have nothing. */
const populated: MemoryCounts = {
  levels: [
    lvl('org', 'all'),
    lvl('team', 'all', [['t1', 0, 0], ['t2', 2, 1], ['t3', 4, 0]]),
    lvl('project', 'all', [['pr1', 0, 0]]),
    lvl('agent', 'all', [['a1', 0, 0], ['a2', 1, 0]]),
  ],
};

describe('memory counts', () => {
  it('opens the broadest level with documents, else the broadest readable one', () => {
    expect(defaultLevel(populated)).toBe('team');
    expect(defaultLevel({ levels: [lvl('org', 'all', [], [0, 1]), lvl('team', 'all', [['t', 1, 0]])] })).toBe('org');
    expect(defaultLevel({ levels: [lvl('org', 'none'), lvl('team', 'none'), lvl('project', 'all'), lvl('agent', 'all')] })).toBe('project');
    expect(defaultLevel({ levels: [] })).toBe('org');
    expect(defaultLevel(undefined)).toBe('org');
  });

  it('labels owners with their counts', () => {
    expect(countText({ always: 1, reference: 0 })).toBe('1 doc (1 always, 0 reference)');
    expect(ownerLabel('Two', populated.levels[1], 't2')).toBe('Two · 3 docs (2 always, 1 reference)');
    expect(ownerLabel('One', populated.levels[1], 't1')).toBe('One · no documents');
    expect(ownerLabel('Other', populated.levels[1], 't9')).toBe('Other · not permitted');
    expect(ownerLabel('Two', undefined, 't2')).toBe('Two');
  });
});

describe('memoryScopeFromRoute', () => {
  it.each([
    ['/hive/memory/org', { level: 'org', ownerID: '' }],
    ['/hive/memory/team', { level: 'team', ownerID: '' }],
    ['/forts/kaz/hive/memory/agent/a%20b?x=1', { level: 'agent', ownerID: 'a b' }],
    ['/hive/memory', undefined],
    ['/hive/memory/doc_00000000000000a1', undefined],
    ['/hive/memory/role/r1', undefined],
    ['/hive/memory/team/%E0%A4%A', undefined],
    [undefined, undefined],
  ])('%s', (route, want) => {
    expect(memoryScopeFromRoute(route)).toEqual(want);
  });

  it('stays in memory when the owner is named like a domain', () => {
    expect(sectionFromRoute('/hive/memory/agent/roles')).toBe('memory');
  });
});

describe('memory overview', () => {
  let el: HTMLElement;
  let routes: Record<string, unknown>;
  let hive: ReturnType<typeof fakeHive>;

  const setup = (counts: unknown, extra: Record<string, unknown> = {}, route = '/hive/memory') => {
    window.history.replaceState(null, '', route);
    routes = {
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': [{ ID: 't1', Name: 'Team One' }, { ID: 't2', Name: 'Team Two' }, { ID: 't3', Name: 'Team Three' }],
      '/v1/agents': [{ ID: 'a1', Name: 'Agent One', TeamID: 't1' }, { ID: 'a2', Name: 'Agent Two', TeamID: 't2' }],
      '/v1/projects': [{ ID: 'pr1', Name: 'hive', TeamID: 't2' }],
      '/v1/memory/counts': counts,
      '/v1/org/memory': [],
      '/v1/teams/t2/memory': [doc('td2', 'Team two doc')],
      '/v1/teams/t3/memory': [doc('td3', 'Team three doc')],
      '/v1/agents/a2/memory': [doc('ad2', 'Agent two doc')],
      ...extra,
    };
    hive = fakeHive(routes);
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route });
  };

  afterEach(() => {
    unmount(el);
    el.remove();
    vi.unstubAllGlobals();
    window.history.replaceState(null, '', '/');
  });

  const panel = () => domain(el, 'memory');
  const titles = () =>
    [...panel().querySelectorAll('void-table[aria-label="Memory documents"] tbody strong')].map((n) => n.textContent);
  const level = () => {
    const c = panel().querySelector('void-segmented-control[aria-label="Memory level"]') as (HTMLElement & { value?: string }) | null;
    return c?.value ?? c?.getAttribute('value');
  };
  const figure = (name: string) => panel().querySelector(`void-figure[data-level="${name}"]`)?.textContent?.replace(/\s+/g, ' ') ?? '';
  const owners = () =>
    [...panel().querySelectorAll('void-table[aria-label="Documents per owner"] tbody tr')].map((r) =>
      [...r.querySelectorAll('td')].slice(0, 5).map((c) => c.textContent).join('|'),
    );
  const options = (label: string) =>
    [...panel().querySelectorAll('void-field')]
      .find((f) => f.getAttribute('label') === label)
      ?.querySelectorAll('option') ?? [];
  const optionTexts = (label: string) => [...options(label)].map((o) => o.textContent);
  const list = () => [...panel().querySelectorAll('void-section')].map((s) => s.getAttribute('aria-label')).filter((l) => l !== 'Memory overview');

  it('opens populated teams instead of an empty organization, on an owner with documents', async () => {
    setup(populated);
    await vi.waitFor(() => expect(titles()).toEqual(['Team two doc']));
    expect(level()).toBe('team');
    expect(list()).toEqual(['Team memory: Team Two']);
    expect(figure('org')).toContain('0 docs');
    expect(figure('team')).toContain('7 docs');
    expect(figure('team')).toContain('6 always · 1 reference · in 2 teams');
    expect(figure('agent')).toContain('1 always · 0 reference · in 1 agent');
    expect(owners()).toEqual(['Team Three|Team|4|0|4', 'Team Two|Team|2|1|3', 'Agent Two|Agent|1|0|1']);
    expect(optionTexts('Team')).toEqual([
      'Team One · no documents',
      'Team Two · 3 docs (2 always, 1 reference)',
      'Team Three · 4 docs (4 always, 0 reference)',
    ]);
    // The default is not a choice: the location stays as it was.
    expect(window.location.pathname).toBe('/hive/memory');
    // Counting reads no documents beyond the list shown.
    expect(hive.calls.filter((c) => c.url.endsWith('/memory')).map((c) => c.url)).toEqual(['/v1/teams/t2/memory']);

    segment(panel(), 'Memory level', 'agent');
    await vi.waitFor(() => expect(titles()).toEqual(['Agent two doc']));
    expect(optionTexts('Agent')).toEqual(['Agent One · no documents', 'Agent Two · 1 doc (1 always, 0 reference)']);
    segment(panel(), 'Memory level', 'project');
    await vi.waitFor(() => expect(optionTexts('Project')).toEqual(['hive (Team Two) · no documents']));
  });

  it('opens an owner from the overview and keeps the scope in the location', async () => {
    setup(populated);
    await vi.waitFor(() => expect(titles()).toEqual(['Team two doc']));
    click(button('Open memory of Agent Two', panel()));
    await vi.waitFor(() => expect(titles()).toEqual(['Agent two doc']));
    expect(window.location.pathname).toBe('/hive/memory/agent/a2');
    segment(panel(), 'Memory level', 'team');
    choose(panel(), 'Team', 't3');
    await vi.waitFor(() => expect(titles()).toEqual(['Team three doc']));
    expect(window.location.pathname).toBe('/hive/memory/team/t3');
    segment(panel(), 'Memory level', 'org');
    expect(window.location.pathname).toBe('/hive/memory/org');
    segment(panel(), 'Memory level', 'team');
    expect(window.location.pathname).toBe('/hive/memory/team/t3');
  });

  it('counts again after a write without leaving the owner shown', async () => {
    setup(populated);
    await vi.waitFor(() => expect(titles()).toEqual(['Team two doc']));
    routes['/v1/teams/t2/memory'] = [];
    routes['/v1/memory/counts'] = { levels: [lvl('org', 'all', [], [1, 0]), lvl('team', 'all', [['t1', 0, 0], ['t2', 0, 0], ['t3', 4, 0]])] };
    menu(panel(), 'More actions for Team two doc', 'delete');
    click(button('Delete document', modals(el)[0]));
    await vi.waitFor(() => expect(optionTexts('Team')[1]).toBe('Team Two · no documents'));
    expect(list()).toEqual(['Team memory: Team Two']);
  });

  it('names the missing permission and shows no count for levels the caller may not read', async () => {
    setup(
      {
        levels: [lvl('org', 'none'), lvl('team', 'some', [['t2', 2, 1]]), lvl('project', 'none'), lvl('agent', 'none')],
      },
      { '/v1/teams': { $status: 403, detail: 'team:read required' }, '/v1/agents': { $status: 403, detail: 'agent:read required' } },
    );
    // The readable team is offered by ID although neither teams nor agents are listed.
    await vi.waitFor(() => expect(titles()).toEqual(['Team two doc']));
    expect(level()).toBe('team');
    expect(optionTexts('Team')).toEqual(['t2 · 3 docs (2 always, 1 reference)']);
    expect(figure('team')).toContain('Only what you may read: all needs team:read');
    for (const [name, capability] of [['org', 'memory:read'], ['project', 'team:read'], ['agent', 'memory:read']]) {
      expect(figure(name)).toContain(`Not permitted: needs ${capability}`);
      expect(figure(name)).not.toMatch(/\d/);
    }
    expect(owners()).toEqual(['t2|Team|2|1|3']);
  });

  it('marks listed owners whose memory may not be read', async () => {
    setup({ levels: [lvl('org', 'all'), lvl('team', 'some', [['t2', 2, 1]]), lvl('project', 'none'), lvl('agent', 'none')] });
    await vi.waitFor(() => expect(titles()).toEqual(['Team two doc']));
    expect(optionTexts('Team')).toEqual([
      'Team One · not permitted',
      'Team Two · 3 docs (2 always, 1 reference)',
      'Team Three · not permitted',
    ]);
  });

  it('opens the organization when there are no documents at all', async () => {
    setup({ levels: [lvl('org', 'all'), lvl('team', 'all', [['t1', 0, 0]]), lvl('project', 'all'), lvl('agent', 'all', [['a1', 0, 0]])] });
    await vi.waitFor(() => expect(list()).toEqual(['Organization memory']));
    await vi.waitFor(() => expect(panel().textContent).toContain('No documents'));
    expect(level()).toBe('org');
    expect(figure('team')).toContain('0 docs');
    expect(owners()).toEqual([]);
  });

  it.each([
    ['/hive/memory/org', 'org', 'Organization memory', []],
    ['/hive/memory/team/t3', 'team', 'Team memory: Team Three', ['Team three doc']],
    ['/forts/kaz/hive/memory/agent', 'agent', 'Agent memory: Agent Two', ['Agent two doc']],
  ])('lets the scope of %s win over the default', async (route, want, name, docs) => {
    setup(populated, {}, route);
    await vi.waitFor(() => expect(list()).toEqual([name]));
    await vi.waitFor(() => expect(figure('team')).toContain('7 docs'));
    await vi.waitFor(() => expect(titles()).toEqual(docs));
    expect(level()).toBe(want);
    expect(window.location.pathname).toBe(route);
  });

  it('follows a scope link while open', async () => {
    setup(populated);
    await vi.waitFor(() => expect(titles()).toEqual(['Team two doc']));
    window.dispatchEvent(new CustomEvent('workfort:deep-link', { detail: { path: '/hive/memory/agent/a2' } }));
    flush();
    await vi.waitFor(() => expect(titles()).toEqual(['Agent two doc']));
  });

  it('still shows memory when the counts fail', async () => {
    setup({ $status: 500, detail: 'boom' }, { '/v1/org/memory': [doc('d1', 'Org doc')] });
    await vi.waitFor(() => expect(titles()).toEqual(['Org doc']));
    expect(panel().textContent).toContain('Counts could not be loaded');
    segment(panel(), 'Memory level', 'team');
    await vi.waitFor(() => expect(optionTexts('Team')).toEqual(['Team One', 'Team Two', 'Team Three']));
  });

  it('links to the role documents', async () => {
    setup(populated);
    await vi.waitFor(() => expect(titles()).toEqual(['Team two doc']));
    const link = panel().querySelector<HTMLAnchorElement>('void-section-head a')!;
    expect(link.getAttribute('href')).toBe('/hive/roles');
    link.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
    flush();
    expect(window.location.pathname).toBe('/hive/roles');
    expect(domain(el, 'roles').hidden).toBe(false);
  });
});
