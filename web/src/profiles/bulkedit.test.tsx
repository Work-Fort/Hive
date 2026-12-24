// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import type { ProfileInput } from '../api';
import { mount, unmount } from '../index';

type Combobox = HTMLElement & { value: string };
type Segmented = HTMLElement & { value: string };

const acct = (name: string, kind: string, provider: string) => ({ name, kind, provider, runtime: 'adjutant-acp', harness: 'h' });
const ACCOUNTS = [
  acct('claude-work', 'claude-acp', 'anthropic'),
  acct('claude-max-1', 'claude-acp', 'anthropic'),
  acct('claude-max-2', 'claude-acp', 'anthropic'),
  acct('gemini', 'google-api', 'google'),
];
const CATALOG: Record<string, unknown[]> = {
  'claude-work': [{ id: 'claude-opus-5-5' }, { id: 'claude-opus-5-6' }, { id: 'work-only' }],
  'claude-max-1': [{ id: 'claude-opus-5-5' }, { id: 'claude-opus-5-6' }],
  'claude-max-2': [{ id: 'claude-opus-5-6' }],
  gemini: [{ id: 'gemini-3' }],
};
const effective = (account: string, model: string) => ({ account, model, settings: {}, profile_revision: 1, restart_requested_revision: 0 });
const PROFILES: Record<string, unknown> = {
  // Its own account and model.
  a1: { agent_id: 'a1', team_id: 't1', profile: { account: 'claude-work', model: 'claude-opus-5-5', strategy: 'pinned', settings: {} }, effective: effective('claude-work', 'claude-opus-5-5') },
  // Everything from the team default.
  a2: { agent_id: 'a2', team_id: 't1', team_default: { account: 'claude-max-1', model: 'claude-opus-5-5', settings: {} }, effective: effective('claude-max-1', 'claude-opus-5-5') },
  a3: { agent_id: 'a3', team_id: 't1', profile: { account: 'gemini', model: 'gemini-3', settings: {} }, effective: effective('gemini', 'gemini-3') },
};

describe('bulk edit modes', () => {
  let el: HTMLElement;
  let saved: { url: string; body: ProfileInput }[];
  let failing: Set<string>;

  async function open(ids: string[]) {
    saved = [];
    failing = new Set();
    vi.stubGlobal('fetch', async (url: string, init: RequestInit) => {
      const agent = /agents\/(\w+)\/profile/.exec(url)?.[1];
      if (init.method === 'PUT') {
        if (agent && failing.has(agent)) return new Response('{"error":"busy"}', { status: 409 });
        saved.push({ url, body: JSON.parse(init.body as string) });
        return new Response(JSON.stringify(PROFILES[agent!]));
      }
      const models = /accounts\/([\w-]+)\/models/.exec(url)?.[1];
      if (models) return new Response(JSON.stringify({ account: models, added: 0, models: CATALOG[models] }));
      const responses: Record<string, unknown> = {
        '/v1/health': { status: 'healthy', checks: [] },
        '/v1/teams': [{ ID: 't1', Name: 'Team' }],
        '/v1/agents': [
          { ID: 'a1', Name: 'One', TeamID: 't1' },
          { ID: 'a2', Name: 'Two', TeamID: 't1' },
          { ID: 'a3', Name: 'Three', TeamID: 't1' },
        ],
        '/v1/catalog/accounts': ACCOUNTS,
        '/v1/catalog/presets': [],
      };
      if (agent) return new Response(JSON.stringify(PROFILES[agent]));
      return new Response(JSON.stringify(responses[url] ?? []));
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/profiles' });
    await vi.waitFor(() => expect(button('Edit One')).toBeTruthy());
    el.querySelector('void-table[aria-label="Agent profiles"]')!.dispatchEvent(
      new CustomEvent('void-change', { detail: { value: ids } }),
    );
    flush();
    await vi.waitFor(() => expect(button('Edit selected')).toBeTruthy());
    click('Edit selected');
    await vi.waitFor(() => expect(segmented()).toBeTruthy());
  }

  afterEach(() => {
    unmount(el);
    el.remove();
  });

  const button = (name: string) =>
    [...el.querySelectorAll('void-button')].find((b) => b.getAttribute('aria-label') === name || b.textContent?.trim() === name);
  const click = (name: string) => {
    button(name)!.dispatchEvent(new CustomEvent('void-click', { bubbles: true }));
    flush();
  };
  const segmented = () => el.querySelector<Segmented>('void-drawer void-segmented-control[aria-label="What to change"]');
  const item = (value: string) => segmented()!.querySelector(`void-segmented-control-item[value="${value}"]`)!;
  const setMode = (value: string) => {
    segmented()!.dispatchEvent(new CustomEvent('void-change', { detail: { value } }));
    flush();
  };
  const fieldOf = (label: string) => [...el.querySelectorAll('void-drawer void-field')].find((f) => f.getAttribute('label') === label);
  const combobox = () => el.querySelector<Combobox>('void-drawer void-combobox');
  const modelOptions = () => [...(combobox()?.querySelectorAll('void-option') ?? [])].map((o) => o.textContent);
  const accountOptions = () => [...fieldOf('Account')!.querySelectorAll('option')].map((o) => o.getAttribute('value')).filter(Boolean);
  const caption = () => el.querySelector('void-drawer [data-bulk-keeps]')?.textContent;
  const note = () => el.querySelector('void-drawer [role="note"][data-bulk-mode-limit]')?.textContent;
  const typeModel = (text: string) => {
    const input = combobox()!.querySelector('input')!;
    input.focus();
    input.value = text;
    input.dispatchEvent(new Event('input', { bubbles: true }));
    flush();
  };
  const switchTo = (account: string) => {
    fieldOf('Account')!.querySelector('void-select')!.dispatchEvent(new CustomEvent('void-change', { detail: { value: account } }));
    flush();
  };

  it('opens in Model mode on one provider and keeps each agent\'s account', async () => {
    await open(['a1', 'a2']);
    expect(segmented()!.value).toBe('model');
    expect(note()).toBeUndefined();
    expect(fieldOf('Account')).toBeUndefined();
    expect(caption()).toBe("Keeping each agent's account: claude-work, claude-max-1");
    // Only the models both accounts offer.
    await vi.waitFor(() => expect(modelOptions()).toContain('claude-opus-5-6'));
    expect(modelOptions()).not.toContain('work-only');
    typeModel('claude-opus-5-6');
    click('Switch 2 agents');
    await vi.waitFor(() => expect(saved).toHaveLength(2));
    const body = (id: string) => saved.find((s) => s.url.includes(`/${id}/`))!.body;
    expect(body('a1')).toMatchObject({ account: 'claude-work', model: 'claude-opus-5-6', strategy: 'pinned' });
    // An inherited account stays inherited.
    expect(body('a2').model).toBe('claude-opus-5-6');
    expect('account' in body('a2')).toBe(false);
  });

  it('changes the account alone among accounts of the same provider and kind', async () => {
    await open(['a1', 'a2']);
    setMode('account');
    expect(segmented()!.value).toBe('account');
    expect(combobox()).toBeNull();
    expect(accountOptions()).toEqual(['claude-work', 'claude-max-1', 'claude-max-2']);
    expect(caption()).toBe("Keeping each agent's model: claude-opus-5-5");
    switchTo('claude-max-2');
    click('Switch 2 agents');
    await vi.waitFor(() => expect(saved).toHaveLength(2));
    const body = (id: string) => saved.find((s) => s.url.includes(`/${id}/`))!.body;
    expect(body('a1')).toMatchObject({ account: 'claude-max-2', model: 'claude-opus-5-5', strategy: 'pinned' });
    expect(body('a2').account).toBe('claude-max-2');
    expect('model' in body('a2')).toBe(false);
  });

  it('allows only Account & model across providers and says why', async () => {
    await open(['a1', 'a3']);
    expect(segmented()!.value).toBe('both');
    expect(item('model').hasAttribute('disabled')).toBe(true);
    expect(item('account').hasAttribute('disabled')).toBe(true);
    expect(item('both').hasAttribute('disabled')).toBe(false);
    expect(note()).toMatch(/multiple providers \(anthropic, google\)/);
    expect(fieldOf('Account')).toBeTruthy();
    expect(combobox()).toBeTruthy();
  });

  it('keeps only the failed agents for another try', async () => {
    await open(['a1', 'a2']);
    failing.add('a2');
    typeModel('claude-opus-5-6');
    click('Switch 2 agents');
    await vi.waitFor(() => expect(button('Switch 1 agent')).toBeTruthy());
    expect(saved.map((s) => s.url)).toEqual(['/v1/agents/a1/profile']);
    expect(el.querySelector('void-drawer')!.textContent).toMatch(/Two: /);
    failing.clear();
    expect(segmented()!.value).toBe('model');
    click('Switch 1 agent');
    await vi.waitFor(() => expect(saved).toHaveLength(2));
    expect(saved[1].url).toBe('/v1/agents/a2/profile');
    expect(saved[1].body.model).toBe('claude-opus-5-6');
  });
});
