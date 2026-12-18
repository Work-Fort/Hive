// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import { mount, unmount } from '../index';
import { sectionFromRoute } from '../App';
import { busy, button, choose, click, closeModal, fakeHive, fieldAttr, modals, type } from '../testing';
import { filterPrompts, loadPrompts, sortPrompts } from './BasePromptsPanel';
import { APIError, type BasePrompt, type HiveClient, type Team } from '../api';

const prompt = (id: string, name: string, priority: number, extra: Partial<BasePrompt> = {}): BasePrompt => ({
  id, name, priority, enabled: true, content: `${name} content`,
  provider_pattern: '', runtime_pattern: '', model_pattern: '',
  created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z', ...extra,
});

const PROMPTS = [
  prompt('bp_b', 'beta', 10, { team_id: 't1', model_pattern: '*opus*' }),
  prompt('bp_shutdown_handoff', 'shutdown-handoff', 5),
  prompt('bp_a', 'alpha', 10, { provider_pattern: 'google', content: 'Use gemini tools' }),
];

describe('base prompt helpers', () => {
  it('orders by priority, then name', () => {
    expect(sortPrompts(PROMPTS).map((p) => p.name)).toEqual(['shutdown-handoff', 'alpha', 'beta']);
  });

  it('filters by scope and searches names, patterns and content', () => {
    expect(filterPrompts(PROMPTS, 'global', '').map((p) => p.id)).toEqual(['bp_shutdown_handoff', 'bp_a']);
    expect(filterPrompts(PROMPTS, 't1', '').map((p) => p.id)).toEqual(['bp_b']);
    expect(filterPrompts(PROMPTS, 'all', 'OPUS').map((p) => p.id)).toEqual(['bp_b']);
    expect(filterPrompts(PROMPTS, 'all', 'gemini').map((p) => p.id)).toEqual(['bp_a']);
    expect(filterPrompts(PROMPTS, 'global', 'opus')).toEqual([]);
  });

  it('routes /base-prompts and /prompts to the tab', () => {
    expect(sectionFromRoute('/hive/base-prompts')).toBe('prompts');
    expect(sectionFromRoute('/prompts')).toBe('prompts');
    expect(sectionFromRoute('/hive/memory')).toBe('memory');
    expect(sectionFromRoute('/hive/agents')).toBe('agents');
  });
});

describe('base prompts panel', () => {
  let el: HTMLElement;
  let hive: ReturnType<typeof fakeHive>;
  let routes: Record<string, unknown>;

  beforeEach(async () => {
    routes = {
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': [{ ID: 't1', Name: 'Team One' }],
      '/v1/base-prompts': PROMPTS,
      '/v1/base-prompts?team_id=t1': [PROMPTS[0]],
      'PATCH /v1/base-prompts/bp_a': (c: { body: Partial<BasePrompt> }) => ({ ...PROMPTS[2], ...c.body }),
    };
    hive = fakeHive(routes);
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/base-prompts' });
    await vi.waitFor(() => expect(names()).toHaveLength(3));
  });

  afterEach(() => {
    unmount(el);
    el.remove();
  });

  const table = () => el.querySelector('void-table[aria-label="Base prompts"]');
  const names = () => [...(table()?.querySelectorAll('tbody strong') ?? [])].map((n) => n.textContent);
  const status = () => el.querySelector('p[role="status"]')?.textContent?.trim();

  it('lists prompts in order with scope, patterns and priority', () => {
    expect(names()).toEqual(['shutdown-handoff', 'alpha', 'beta']);
    const rows = [...table()!.querySelectorAll('tbody tr')].map((r) => r.textContent);
    expect(rows[1]).toContain('Global');
    expect(rows[1]).toContain('provider: google');
    expect(rows[2]).toContain('Team One');
    expect(rows[2]).toContain('model: *opus*');
    expect(status()).toBe('Showing 3 of 3 base prompts');
  });

  it('filters by scope and text', async () => {
    choose(el, 'Scope', 't1');
    expect(names()).toEqual(['beta']);
    await vi.waitFor(() => expect(hive.calls.map((c) => c.url)).toContain('/v1/base-prompts?team_id=t1'));
    expect(names()).toEqual(['beta']);
    choose(el, 'Scope', 'all');
    type(el, 'Search', 'gemini');
    expect(names()).toEqual(['alpha']);
    expect(status()).toBe('Showing 1 of 3 base prompts');
  });

  it('shows the full content', () => {
    click(button('View alpha', el));
    expect(el.querySelector('void-card[aria-label="Base prompt content"]')?.textContent).toContain('Use gemini tools');
  });

  it('toggles enabled with a partial update', async () => {
    const sw = el.querySelector('void-switch[aria-label="Enable alpha"]')!;
    sw.dispatchEvent(new CustomEvent('void-change', { detail: { checked: false, value: '' } }));
    flush();
    await vi.waitFor(() => expect(hive.writes()).toEqual([{ method: 'PATCH', url: '/v1/base-prompts/bp_a', body: { enabled: false } }]));
  });

  it.each(['Add base prompt', 'Edit alpha', 'Delete alpha'])('is busy while "%s" is open', (name) => {
    expect(busy(el)).toBeNull();
    click(button(name, el));
    expect(modals(el)).toHaveLength(1);
    expect(busy(el)).toBe('true');
    closeModal(modals(el)[0]);
    expect(modals(el)).toHaveLength(0);
    expect(busy(el)).toBeNull();
  });

  it('creates a team prompt', async () => {
    click(button('Add base prompt', el));
    const drawer = modals(el)[0];
    click(button('Add base prompt', drawer));
    expect(fieldAttr(drawer, 'Name', 'error')).toBe('Required.');
    expect(fieldAttr(drawer, 'Content', 'error')).toBe('Required.');
    expect(hive.writes()).toEqual([]);
    type(drawer, 'Name', 'gamma');
    choose(drawer, 'Scope', 't1');
    type(drawer, 'Model pattern', '*sonnet*');
    type(drawer, 'Content', '# Hello');
    click(button('Add base prompt', drawer));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    expect(hive.writes()[0]).toEqual({
      method: 'POST',
      url: '/v1/base-prompts',
      body: {
        name: 'gamma', provider_pattern: '', runtime_pattern: '', model_pattern: '*sonnet*',
        priority: 100, enabled: true, content: '# Hello', team_id: 't1',
      },
    });
    expect(busy(el)).toBeNull();
  });

  it('keeps the shutdown handoff prompt global and shows refusals', async () => {
    routes['PATCH /v1/base-prompts/bp_shutdown_handoff'] = { $status: 422, detail: 'the shutdown handoff prompt cannot belong to a team' };
    click(button('Edit shutdown-handoff', el));
    const drawer = modals(el)[0];
    expect(fieldAttr(drawer, 'Scope', 'helper')).toContain('stays global');
    choose(drawer, 'Scope', 't1');
    click(button('Save', drawer));
    await vi.waitFor(() => expect(drawer.textContent).toContain('cannot belong to a team'));
    expect((hive.writes()[0].body as BasePrompt).team_id).toBe('');
    expect(busy(el)).toBe('true');
  });

  it('deletes after confirmation and reports permission errors', async () => {
    routes['DELETE /v1/base-prompts/bp_b'] = { $status: 403, detail: 'forbidden' };
    click(button('Delete beta', el));
    click(button('Delete base prompt', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)[0].textContent).toContain('Permission denied: forbidden'));
    closeModal(modals(el)[0]);
    click(button('Delete alpha', el));
    click(button('Delete base prompt', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    expect(hive.writes().map((w) => `${w.method} ${w.url}`)).toEqual([
      'DELETE /v1/base-prompts/bp_b',
      'DELETE /v1/base-prompts/bp_a',
    ]);
  });
});

describe('base prompts panel for a team-scoped caller', () => {
  let el: HTMLElement;
  let hive: ReturnType<typeof fakeHive>;

  beforeEach(() => {
    hive = fakeHive({
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': [{ ID: 't1', Name: 'Team One' }, { ID: 't2', Name: 'Team Two' }],
      '/v1/base-prompts': { $status: 403, detail: 'forbidden' },
      '/v1/base-prompts?team_id=t1': [PROMPTS[0]],
      '/v1/base-prompts?team_id=t2': { $status: 403, detail: 'forbidden' },
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/base-prompts' });
  });

  afterEach(() => {
    unmount(el);
    el.remove();
  });

  const names = () =>
    [...(el.querySelector('void-table[aria-label="Base prompts"]')?.querySelectorAll('tbody strong') ?? [])].map((n) => n.textContent);

  it('falls back to per-team reads when the full list is refused', async () => {
    await vi.waitFor(() => expect(names()).toEqual(['beta']));
    const urls = hive.calls.map((c) => c.url);
    expect(urls).toContain('/v1/base-prompts?team_id=t1');
    expect(urls).toContain('/v1/base-prompts?team_id=t2');
    expect(el.textContent).not.toContain('Permission denied');
  });

  it('reads only the selected team', async () => {
    await vi.waitFor(() => expect(names()).toEqual(['beta']));
    hive.calls.length = 0;
    choose(el, 'Scope', 't1');
    await vi.waitFor(() => expect(hive.calls.map((c) => c.url)).toEqual(['/v1/base-prompts?team_id=t1']));
    expect(names()).toEqual(['beta']);
  });
});

describe('loadPrompts', () => {
  it('surfaces the refusal when every team read fails too', async () => {
    const refused = new APIError(403, 'forbidden');
    const client = { listBasePrompts: vi.fn(async () => { throw refused; }) } as unknown as HiveClient;
    await expect(loadPrompts(client, [{ ID: 't1', Name: 'One' } as Team], 'all')).rejects.toBe(refused);
    await expect(loadPrompts(client, [], 'all')).rejects.toBe(refused);
  });
});
