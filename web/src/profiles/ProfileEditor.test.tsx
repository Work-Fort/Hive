// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import type { ProfileSpec } from '../api';
import { mount, unmount } from '../index';

type Combobox = HTMLElement & { value: string; placeholder: string; updateComplete: Promise<unknown> };

const acct = (name: string) => ({ name, kind: 'openai-compatible', runtime: 'r', harness: 'h', provider: 'p' });
const CATALOG: Record<string, unknown[]> = {
  one: [{ id: 'shared' }, { id: 'vendor/big', display_name: 'Big Model' }],
  two: [{ id: 'shared' }, { id: 'only-two' }],
};

describe('model field', () => {
  let el: HTMLElement;
  let saved: { url: string; body: ProfileSpec }[];
  /** Holds back the model list of an account until it is called. */
  let release: Record<string, () => void>;
  let saveLabel = 'Save';

  async function open(
    edit: string,
    opts: { own?: Partial<ProfileSpec>; team?: Partial<ProfileSpec>; hold?: string[]; broken?: boolean } = {},
  ) {
    saved = [];
    release = {};
    const gates = Object.fromEntries((opts.hold ?? []).map((a) => [a, new Promise<void>((r) => (release[a] = r))]));
    const responses: Record<string, unknown> = {
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': [{ ID: 't1', Name: 'Team' }],
      '/v1/agents': [{ ID: 'a1', Name: 'One', TeamID: 't1' }, { ID: 'a2', Name: 'Two', TeamID: 't1' }],
      '/v1/agents/a1/profile': { agent_id: 'a1', team_id: 't1', profile: opts.own, team_default: opts.team },
      '/v1/agents/a2/profile': { agent_id: 'a2', team_id: 't1', effective: { account: 'one', model: 'in-use', settings: {} } },
      '/v1/teams/t1/profile': { team_id: 't1', profile: opts.team },
      '/v1/catalog/accounts': [acct('one'), acct('two')],
      '/v1/catalog/presets': [{ name: 'p', provider_pattern: '', model_pattern: 'curated', priority: 1, settings: {} }],
    };
    vi.stubGlobal('fetch', async (url: string, init: RequestInit) => {
      if (init.method === 'PUT') {
        saved.push({ url, body: JSON.parse(init.body as string) });
        return new Response(JSON.stringify(responses[url]));
      }
      const account = /accounts\/(\w+)\/models/.exec(url)?.[1];
      if (account) {
        await gates[account];
        if (opts.broken) return new Response('{"error":"offline"}', { status: 502 });
        return new Response(JSON.stringify({ account, added: 0, models: CATALOG[account] }));
      }
      return new Response(JSON.stringify(responses[url] ?? []));
    });
    el = document.createElement('div');
    document.body.append(el);
    // The agent's profile is edited in its inspector, saved from its footer.
    saveLabel = edit === 'Edit One' ? 'Save changes' : 'Save';
    mount(el, { apiBase: '', route: edit.startsWith('Edit Team') ? '/hive/teams' : '/hive/profiles' });
    if (edit === 'Edit selected') {
      await vi.waitFor(() => expect(button('Edit One')).toBeTruthy());
      el.querySelector('void-table[aria-label="Agent profiles"]')!.dispatchEvent(
        new CustomEvent('void-change', { detail: { value: ['a1', 'a2'] } }),
      );
      flush();
    }
    await vi.waitFor(() => expect(button(edit)).toBeTruthy());
    click(edit);
    await vi.waitFor(() => expect(input()).toBeTruthy());
  }

  afterEach(() => {
    unmount(el);
    el.remove();
  });

  const button = (name: string) =>
    [...el.querySelectorAll('void-button')].find((b) => b.getAttribute('aria-label') === name || b.textContent?.trim() === name);
  const click = (name: string) => {
    button(name === 'Save' ? saveLabel : name)!.dispatchEvent(new CustomEvent('void-click', { bubbles: true }));
    flush();
  };
  const combobox = () => el.querySelector<Combobox>('void-drawer void-combobox')!;
  const input = () => combobox()?.querySelector('input')!;
  const field = () => combobox().closest('void-field') as HTMLElement & { error: string };
  const helper = () => field().querySelector('void-field-helper')?.textContent;
  const options = () => [...combobox().querySelectorAll('void-option')].map((o) => o.textContent);
  const headings = () => [...combobox().querySelectorAll('void-option-group-label')].map((l) => l.textContent);
  /** Text of the elements that are neither hidden nor in a hidden group. */
  const visible = (tag: string) =>
    [...combobox().querySelectorAll(tag)].filter((e) => !e.closest('[hidden]')).map((e) => e.textContent);
  const loaded = () => vi.waitFor(() => expect(helper()).not.toBe('Loading models...'));
  const type = (text: string) => {
    input().focus();
    input().value = text;
    input().dispatchEvent(new Event('input', { bubbles: true }));
    flush();
  };
  const key = (k: string) => {
    input().dispatchEvent(new KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true }));
    flush();
  };
  const pick = (label: string) => {
    const option = [...combobox().querySelectorAll('void-option')].find((o) => o.textContent === label)!;
    option.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true }));
    flush();
  };
  const switchTo = (account: string) => {
    const f = [...el.querySelectorAll('void-drawer void-field')].find((x) => ['Account', 'Provider account'].includes(x.getAttribute('label') ?? ''));
    f!.querySelector('void-select')!.dispatchEvent(new CustomEvent('void-change', { detail: { value: account } }));
    flush();
  };
  const shown = async () => {
    await combobox().updateComplete;
    return input().value;
  };
  const save = async (label = 'Save') => {
    click(label);
    await vi.waitFor(() => expect(saved.length).toBeGreaterThan(0));
    return saved[0].body;
  };

  const own = { account: 'one', model: 'shared', settings: {} };
  const team = { account: 'one', model: 'team-model', settings: {} };

  it('lists known models in order and saves the ID of a picked option', async () => {
    await open('Edit One', { own });
    await loaded();
    expect(options()).toEqual(['curated', 'shared', 'Big Model (vendor/big)', 'in-use']);
    pick('Big Model (vendor/big)');
    expect(await shown()).toBe('Big Model (vendor/big)');
    expect((await save()).model).toBe('vendor/big');
  });

  it('commits a typed ID once, trimmed', async () => {
    await open('Edit One', { own });
    await loaded();
    const events: string[] = [];
    for (const name of ['void-input', 'void-change']) {
      combobox().addEventListener(name, (ev) => events.push(`${name}:${(ev as CustomEvent).detail.value}`));
    }
    type(' my/model ');
    key('Enter');
    input().blur();
    expect(events).toEqual(['void-input: my/model ', 'void-change: my/model ']);
    expect(await shown()).toBe('my/model');
    expect((await save()).model).toBe('my/model');
  });

  it('saves typed text that was never committed', async () => {
    await open('Edit One', { own });
    await loaded();
    type('my/model');
    expect((await save()).model).toBe('my/model');
  });

  const commits: [string, () => void][] = [
    ['Enter', () => key('Enter')],
    ['blur', () => input().blur()],
    ['Save alone', () => {}],
  ];

  it.each(commits)('keeps the typed case of an ID through %s', async (_, commit) => {
    await open('Edit One', { own });
    await loaded();
    type('CURATED');
    commit();
    expect(await shown()).toBe('CURATED');
    expect((await save()).model).toBe('CURATED');
  });

  it.each(commits)('turns a typed label into its ID through %s', async (_, commit) => {
    await open('Edit One', { own });
    await loaded();
    type('big model (vendor/big)');
    commit();
    expect((await save()).model).toBe('vendor/big');
  });

  it('groups the options under headings, also those that load later', async () => {
    await open('Edit One', { own, team, hold: ['one'] });
    expect(headings()).toEqual(['Curated', 'Used by other agents']);
    type('big');
    release.one();
    await loaded();
    await combobox().updateComplete;
    expect(headings()).toEqual(['Curated', 'Discovered on this account', 'Used by other agents']);
    // The team default comes first, outside the groups.
    expect(options()[0]).toBe('Team default (team-model)');
    expect(combobox().querySelector('void-combobox-content')!.firstElementChild!.localName).toBe('void-option');
    // The text typed before the models loaded filters them, with their groups.
    expect(visible('void-option')).toEqual(['Big Model (vendor/big)']);
    expect(visible('void-option-group-label')).toEqual(['Discovered on this account']);
    key('ArrowDown');
    key('Enter');
    expect((await save()).model).toBe('vendor/big');
  });

  it('shows every group again after Escape', async () => {
    await open('Edit One', { own });
    await loaded();
    type('big');
    await combobox().updateComplete;
    expect(visible('void-option-group-label')).toEqual(['Discovered on this account']);
    key('Escape');
    expect(await shown()).toBe('shared');
    key('ArrowDown');
    await combobox().updateComplete;
    expect(visible('void-option-group-label')).toEqual(headings());
  });

  it('drops typed text on Escape and keeps the editor open', async () => {
    await open('Edit One', { own });
    await loaded();
    type('my/model');
    await combobox().updateComplete;
    expect(el.getAttribute('data-wf-busy')).toBe('true');
    key('Escape');
    expect(await shown()).toBe('shared');
    // The inspector stays open; with nothing left unsaved the host may reload.
    expect(el.querySelector('void-drawer')).not.toBeNull();
    expect(el.getAttribute('data-wf-busy')).toBeNull();
  });

  it.each([
    ['the team default option', () => pick('Team default (team-model)')],
    ['an emptied field', () => (type(''), key('Enter'))],
  ])('returns to the team default through %s', async (_, back) => {
    await open('Edit One', { own, team });
    await loaded();
    back();
    expect(await shown()).toBe('');
    expect(combobox().placeholder).toBe('Team default (team-model)');
    // Again, now that the form already inherits.
    pick('Team default (team-model)');
    expect(await shown()).toBe('');
    expect(await save()).not.toHaveProperty('model');
  });

  it('keeps a model the new account knows', async () => {
    await open('Edit One', { own });
    await loaded();
    switchTo('two');
    await loaded();
    expect(await save()).toMatchObject({ account: 'two', model: 'shared' });
  });

  it('asks again for a typed model the new account does not know', async () => {
    await open('Edit One', { own, team });
    await loaded();
    type('my/model');
    key('Enter');
    switchTo('two');
    await vi.waitFor(() => expect(combobox().placeholder).toBe('Choose a model for this account'));
    expect(await shown()).toBe('');
    click('Save');
    await vi.waitFor(() => expect(field().error).toBe('Choose a model.'));
    expect(saved).toEqual([]);
    pick('only-two');
    expect(await save()).toMatchObject({ account: 'two', model: 'only-two' });
  });

  it('keeps text typed while the models of a new account load', async () => {
    await open('Edit One', { own: { ...own, model: 'old-model' }, hold: ['two'] });
    await loaded();
    switchTo('two');
    type('my/mod');
    release.two();
    await vi.waitFor(() => expect(options()).toContain('only-two'));
    expect(await shown()).toBe('my/mod');
    type('my/model');
    key('Enter');
    expect(await save()).toMatchObject({ account: 'two', model: 'my/model' });
  });

  it('keeps a model committed while the models of a new account load', async () => {
    await open('Edit One', { own, hold: ['two'] });
    await loaded();
    switchTo('two');
    type('my/model');
    key('Enter');
    release.two();
    await vi.waitFor(() => expect(options()).toContain('only-two'));
    expect(await shown()).toBe('my/model');
  });

  it('keeps a saved model that is in no list when the editor opens', async () => {
    await open('Edit Team default', { team });
    await loaded();
    expect(await shown()).toBe('team-model');
    expect((await save()).model).toBe('team-model');
  });

  it('shows validation errors on the field and saves nothing', async () => {
    await open('Edit One', { own });
    await loaded();
    type('two words');
    click('Save');
    await vi.waitFor(() => expect(field().error).toBe('Model IDs cannot contain spaces.'));
    expect(saved).toEqual([]);
    type('one-word');
    await vi.waitFor(() => expect(field().error).toBe(''));
  });

  it('takes a typed model when discovery fails', async () => {
    await open('Edit One', { own, hold: ['one'], broken: true });
    expect(helper()).toBe('Loading models...');
    release.one();
    await vi.waitFor(() => expect(helper()).toMatch(/^Discovered models are unavailable: /));
    type('my/model');
    expect((await save()).model).toBe('my/model');
  });

  it('switches many agents to a typed model', async () => {
    await open('Edit selected');
    switchTo('two');
    await loaded();
    type('my/model');
    click('Switch 2 agents');
    await vi.waitFor(() => expect(saved).toHaveLength(2));
    expect(saved.map((s) => s.body.model)).toEqual(['my/model', 'my/model']);
  });
});
