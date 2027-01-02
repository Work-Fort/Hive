// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import { mount, unmount } from '../index';
import { rolesViewFromRoute, sectionFromRoute } from '../App';
import { busy, button, choose, click, closeModal, domain, fakeHive, fieldAttr, fieldHelper, menu, modals, type, type Call } from '../testing';
import { filterPrompts, loadPrompts, matchers, preview, sortPrompts } from './BasePromptsPanel';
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

  it('routes /base-prompts and /prompts to Roles & Prompts, showing the prompts', () => {
    expect(sectionFromRoute('/hive/base-prompts')).toBe('roles');
    expect(sectionFromRoute('/prompts')).toBe('roles');
    expect(rolesViewFromRoute('/hive/base-prompts')).toBe('prompts');
    expect(rolesViewFromRoute('/hive/prompts')).toBe('prompts');
    expect(rolesViewFromRoute('/hive/roles')).toBe('roles');
    expect(sectionFromRoute('/hive/memory')).toBe('memory');
    expect(sectionFromRoute('/hive/agents')).toBe('agents');
  });
});

describe('preview', () => {
  it('shows the prompt as plain text on one line', () => {
    expect(preview('# Title\n\nUse **bold** and `code`.\n\n- one\n> quote\n[link](https://x)')).toBe('Title Use bold and code. one quote link');
    expect(preview('x'.repeat(200), 10)).toBe('xxxxxxxxx…');
  });
});

describe('matchers', () => {
  it('lists the patterns in force, leaving out wildcards', () => {
    expect(matchers({ provider_pattern: 'google', runtime_pattern: '*', model_pattern: '' })).toBe('provider=google');
    expect(matchers({ provider_pattern: '', runtime_pattern: 'claude*', model_pattern: '*opus*' })).toBe('runtime=claude*  model=*opus*');
    expect(matchers({ provider_pattern: '', runtime_pattern: '', model_pattern: '' })).toBe('');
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
  const status = () => domain(el, 'roles').querySelector('p[role="status"]')?.textContent?.trim();
  /** A row action: Edit and Delete are in the row's menu. */
  const act = (name: string) => {
    const m = /^(Edit|Delete) (.*)$/.exec(name);
    if (m) menu(el, `More actions for ${m[2]}`, m[1].toLowerCase());
    else click(button(name, el));
  };

  it('lists prompts in order with scope, patterns and priority', () => {
    expect(names()).toEqual(['shutdown-handoff', 'alpha', 'beta']);
    const rows = [...table()!.querySelectorAll('tbody tr')].map((r) => r.textContent);
    expect(rows[1]).toContain('Global');
    expect(rows[1]).toContain('provider=google');
    expect(rows[2]).toContain('Team One');
    expect(rows[2]).toContain('model=*opus*');
    expect(rows[0]).toContain('Every agent');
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
    const drawer = el.querySelector('void-drawer[aria-label="Base prompt content"]')!;
    expect(drawer.querySelector('void-prose')?.textContent).toContain('Use gemini tools');
    expect(drawer.textContent).toContain('provider=google');
  });

  it('toggles enabled with a partial update', async () => {
    const sw = el.querySelector('void-switch[aria-label="Enable alpha"]')!;
    sw.dispatchEvent(new CustomEvent('void-change', { detail: { checked: false, value: '' } }));
    flush();
    await vi.waitFor(() => expect(hive.writes()).toEqual([{ method: 'PATCH', url: '/v1/base-prompts/bp_a', body: { enabled: false } }]));
  });

  it.each(['Add base prompt', 'Edit alpha', 'Delete alpha'])('is busy while "%s" is open', (name) => {
    expect(busy(el)).toBeNull();
    act(name);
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
    act('Edit shutdown-handoff');
    const drawer = modals(el)[0];
    expect(fieldHelper(drawer, 'Scope')).toContain('stays global');
    choose(drawer, 'Scope', 't1');
    click(button('Save', drawer));
    await vi.waitFor(() => expect(drawer.textContent).toContain('cannot belong to a team'));
    expect((hive.writes()[0].body as BasePrompt).team_id).toBe('');
    expect(busy(el)).toBe('true');
  });

  it('deletes after confirmation and reports permission errors', async () => {
    routes['DELETE /v1/base-prompts/bp_b'] = { $status: 403, detail: 'forbidden' };
    act('Delete beta');
    click(button('Delete base prompt', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)[0].textContent).toContain('Permission denied: forbidden'));
    closeModal(modals(el)[0]);
    act('Delete alpha');
    click(button('Delete base prompt', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    expect(hive.writes().map((w) => `${w.method} ${w.url}`)).toEqual([
      'DELETE /v1/base-prompts/bp_b',
      'DELETE /v1/base-prompts/bp_a',
    ]);
  });
});

describe('saving a base prompt that changed in the meantime', () => {
  const DRAFT = '# Rules\n\nmy rule\n\n# End\n\nbye';
  const START = DRAFT.replace('my rule', 'rule');
  const missing = { $status: 404, detail: 'not found' };
  let el: HTMLElement;
  let hive: ReturnType<typeof fakeHive>;
  let current: BasePrompt | undefined;
  /** What a missing prompt answers. */
  let gone: unknown;

  const opened = async (id = 'bp_a', given: { revision?: number } = { revision: 3 }) => {
    gone = missing;
    current = prompt(id, 'alpha', 10, { content: START, updated_by: 'kaz', ...given });
    hive = fakeHive({
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': [{ ID: 't1', Name: 'Team One' }],
      '/v1/base-prompts': () => (current ? [current] : []),
      [`/v1/base-prompts/${id}`]: () => current ?? gone,
      [`PATCH /v1/base-prompts/${id}`]: (c: Call) => {
        if (!current) return gone;
        if (c.ifMatch !== undefined && c.ifMatch !== `"${current.revision}"`)
          return { $status: 409, detail: 'changed', current_revision: current.revision, updated_by: current.updated_by, updated_at: current.updated_at };
        return (current = { ...current, ...(c.body as Partial<BasePrompt>), revision: (current.revision ?? 0) + 1, updated_by: 'kaz' });
      },
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/base-prompts' });
    await vi.waitFor(() => expect(el.querySelector('void-table[aria-label="Base prompts"] tbody strong')).not.toBeNull());
    menu(el, 'More actions for alpha', 'edit');
    type(modals(el)[0], 'Content', DRAFT);
  };
  /** Another worker writes the prompt. */
  const edit = (change: Partial<BasePrompt>) => {
    current = { ...current!, ...change, revision: current!.revision! + 1, updated_by: 'hive-dev', updated_at: new Date().toISOString() };
  };
  const dialog = (kind: string) => {
    const d = el.querySelector(`void-dialog[data-conflict="${kind}"]`);
    if (!d) throw new Error(`no ${kind} window`);
    return d;
  };
  const save = async (kind: string) => {
    click(button('Save', el.querySelector('void-drawer')!));
    await vi.waitFor(() => dialog(kind));
  };
  const press = (kind: string, name: string) => click(button(name, dialog(kind)));
  const buttons = (kind: string) => [...dialog(kind).querySelectorAll('void-dialog-actions void-button')].map((b) => b.textContent?.trim());
  const closed = () => vi.waitFor(() => expect(modals(el)).toHaveLength(0));
  const patches = () => hive.calls.filter((c) => c.method === 'PATCH');

  afterEach(() => {
    unmount(el);
    el.remove();
  });

  it('sends the revision it was opened at', async () => {
    await opened();
    click(button('Save', el.querySelector('void-drawer')!));
    await closed();
    expect(patches().map((c) => c.ifMatch)).toEqual(['"3"']);
    expect(current!.content).toBe(DRAFT);
  });

  it('sends no condition to a server without revisions', async () => {
    await opened('bp_a', {});
    click(button('Save', el.querySelector('void-drawer')!));
    await closed();
    expect(patches().map((c) => c.ifMatch)).toEqual([undefined]);
  });

  it('combines both changes, also of the other fields', async () => {
    await opened();
    type(modals(el)[0], 'Model pattern', '*opus*');
    edit({ content: START.replace('bye', 'see you'), priority: 20, team_id: 't1' });
    await save('changed');
    const text = dialog('changed').textContent!;
    expect(text).toContain('This document changed while you were writing');
    expect(text).toContain('Nothing is lost. Your text is still here.');
    expect(text).not.toContain('History');
    expect(text).toContain('hive-dev changed it');
    expect(text).toContain('The other version is not kept.');
    expect(buttons('changed')).toEqual(['Back to writing', 'Save only mine', 'Save combined']);
    click(button('Show them', dialog('changed')));
    expect(dialog('changed').textContent).toContain('Scope: Team One');
    expect(dialog('changed').textContent).toContain('Priority: 20');
    press('changed', 'Save combined');
    await closed();
    expect(patches()[1].ifMatch).toBe('"4"');
    expect(patches()[1].body).toEqual({
      name: 'alpha', provider_pattern: '', runtime_pattern: '', model_pattern: '*opus*',
      priority: 20, enabled: true, content: DRAFT.replace('bye', 'see you'), team_id: 't1',
    });
  });

  it('asks about a field that both changed', async () => {
    await opened();
    type(modals(el)[0], 'Model pattern', '*opus*');
    edit({ model_pattern: '*sonnet*' });
    await save('changed');
    const group = dialog('changed').querySelector('void-radio-group')!;
    expect(group.getAttribute('label')).toBe('You both changed "Model pattern". Which one do you want?');
    group.dispatchEvent(new CustomEvent('void-change', { detail: { value: 'theirs' } }));
    flush();
    press('changed', 'Save combined');
    await closed();
    expect(current).toMatchObject({ model_pattern: '*sonnet*', content: DRAFT });
  });

  it('asks once about a name that both changed', async () => {
    await opened();
    type(modals(el)[0], 'Name', 'mine');
    edit({ name: 'theirs' });
    await save('changed');
    expect(dialog('changed').textContent).toContain('1 change');
    expect([...dialog('changed').querySelectorAll('void-radio-group')].map((g) => g.getAttribute('label'))).toEqual([
      'You both changed "Name". Which one do you want?',
    ]);
    press('changed', 'Save combined');
    await closed();
    expect(current).toMatchObject({ name: 'mine', content: DRAFT });
  });

  it('saves only mine over the version shown, and no later one', async () => {
    await opened();
    edit({ content: 'theirs', priority: 20 });
    await save('changed');
    edit({ content: 'theirs again' });
    press('changed', 'Save only mine');
    await vi.waitFor(() => expect(patches()).toHaveLength(2));
    await vi.waitFor(() => expect(dialog('changed').textContent).toContain('theirs again'));
    expect(current!.content).toBe('theirs again');
    press('changed', 'Save only mine');
    await closed();
    expect(patches().map((c) => c.ifMatch)).toEqual(['"3"', '"4"', '"5"']);
    expect(current).toMatchObject({ content: DRAFT, priority: 10 });
  });

  // A caller who only manages a team gets 403 for a missing prompt.
  it.each([404, 403])('keeps the text of a prompt that is gone (%i) and saves it as a new one', async (status) => {
    await opened();
    gone = { $status: status, detail: 'no' };
    current = undefined;
    await save('unavailable');
    const text = dialog('unavailable').textContent!;
    expect(text).toContain('This document is no longer available');
    expect(text).toContain('It was deleted, or you can no longer open it. Your text is still here.');
    expect(text).not.toContain('not kept');
    expect(buttons('unavailable')).toEqual(['Back to writing', 'Save as new document']);
    press('unavailable', 'Back to writing');
    expect(modals(el)).toHaveLength(1);
    await save('unavailable');
    press('unavailable', 'Save as new document');
    await closed();
    expect(hive.writes().at(-1)).toMatchObject({ method: 'POST', url: '/v1/base-prompts', body: { name: 'alpha', content: DRAFT } });
  });

  it('does not offer to save the shutdown prompt as a new one', async () => {
    await opened('bp_shutdown_handoff');
    current = undefined;
    await save('unavailable');
    expect(buttons('unavailable')).toEqual(['Back to writing']);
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
