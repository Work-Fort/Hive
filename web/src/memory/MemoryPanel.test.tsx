// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import { mount, unmount } from '../index';
import { busy, button, choose, click, closeModal, fakeHive, modals, type } from '../testing';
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

  const panel = () => el.querySelector('void-tabs-content[value="memory"]')!;
  const table = () => panel().querySelector('void-table[aria-label="Memory documents"]');
  const titles = () => [...(table()?.querySelectorAll('tbody strong') ?? [])].map((n) => n.textContent);
  const level = (value: string) => {
    panel().querySelector('void-tabs')!.dispatchEvent(new CustomEvent('void-change', { detail: { value } }));
    flush();
  };

  it('shows attribution and the full content', () => {
    const first = table()!.querySelector('tbody tr')!.textContent;
    expect(first).toContain('d2');
    expect(first).toContain('hive-lead');
    expect(first).toContain('flow-bot');
    click(button('View Fresh note', panel()));
    expect(panel().querySelector('void-card[aria-label="Document content"]')?.textContent).toContain('body of Fresh note');
  });

  it.each(['Add document', 'Edit Fresh note', 'Delete Fresh note'])('is busy while "%s" is open', (name) => {
    expect(busy(el)).toBeNull();
    click(button(name, panel()));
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

    click(button(`Edit ${title}`, panel()));
    type(modals(el)[0], 'Content', 'changed');
    click(button('Save', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));

    click(button(`Delete ${title}`, panel()));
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
    expect(panel().querySelector('void-section')?.getAttribute('aria-label')).toBe('Project memory: hive (Team Two)');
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

  it('keeps a failed level to itself and keeps the editor open on refusal', async () => {
    routes['/v1/teams/t1/memory'] = { $status: 403, detail: 'no memory:read' };
    routes['POST /v1/org/memory'] = { $status: 422, detail: 'invalid markdown' };
    level('team');
    await vi.waitFor(() => expect(panel().textContent).toContain('Permission denied: no memory:read'));
    level('org');
    await vi.waitFor(() => expect(titles()).toEqual(['Fresh note', 'Old note']));
    click(button('Add document', panel()));
    type(modals(el)[0], 'Title', 'x');
    click(button('Add document', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)[0].textContent).toContain('invalid markdown'));
    expect(busy(el)).toBe('true');
  });
});
