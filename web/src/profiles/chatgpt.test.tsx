// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import { mount, unmount } from '../index';

const stored = { temperature: 0.5, max_output_tokens: 5, reasoning_effort: 'low' };
const responses: Record<string, unknown> = {
  '/v1/health': { status: 'healthy', checks: [] },
  '/v1/teams': [{ ID: 't1', Name: 'Team' }],
  '/v1/agents': [{ ID: 'a1', Name: 'One', TeamID: 't1' }],
  '/v1/agents/a1/profile': { agent_id: 'a1', team_id: 't1', profile: { account: 'api', model: 'm', settings: stored } },
  '/v1/teams/t1/profile': { team_id: 't1' },
  '/v1/catalog/accounts': [
    { name: 'api', kind: 'openai-compatible', base_url: 'http://h/v1', credential_ref: 'key', runtime: 'adjutant-openai', harness: 'custom', provider: 'openai-compatible' },
    { name: 'gpt', kind: 'openai-chatgpt', credential_ref: 'login', runtime: 'adjutant-native', harness: 'responses-loop', provider: 'openai-chatgpt' },
  ],
  '/v1/catalog/credentials': { credentials: [{ source: 'secret', ref: 'key' }, { source: 'auth_share', ref: 'login' }] },
};

describe('ChatGPT accounts', () => {
  let el: HTMLElement;
  let saved: Record<string, unknown>[];

  async function open(route: string, edit: string) {
    saved = [];
    vi.stubGlobal('fetch', async (url: string, init: RequestInit) => {
      if (init.method === 'PUT' || init.method === 'PATCH') saved.push(JSON.parse(init.body as string));
      const models = url.endsWith('/models') && { account: '', added: 0, models: [{ id: 'm' }] };
      return new Response(JSON.stringify(models || (responses[url] ?? [])));
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route });
    await vi.waitFor(() => expect(button(edit)).toBeTruthy());
    click(edit);
    await vi.waitFor(() => expect(el.querySelector('void-drawer void-select')).toBeTruthy());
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
  const fields = () => [...el.querySelectorAll<HTMLElement & { label: string }>('void-drawer void-field')].filter((f) => f.label);
  const labels = () => fields().map((f) => f.label);
  const control = (label: string, tag: string) => fields().find((f) => f.label === label)!.querySelector(tag)!;
  const emit = (target: Element, event: string, detail: object) => {
    target.dispatchEvent(new CustomEvent(event, { detail }));
    flush();
  };
  const save = async () => {
    // An agent's profile is saved from its inspector's footer.
    click(button('Save changes') ? 'Save changes' : 'Save');
    await vi.waitFor(() => expect(saved).toHaveLength(1));
    return saved[0];
  };

  it('hides the endpoint and override fields and sends them empty after a switch', async () => {
    await open('/hive/accounts', 'Edit api');
    const groups = () => [...control('Credential', 'select').querySelectorAll('optgroup')].map((g) => g.label);
    await vi.waitFor(() => expect(groups()).toEqual(['Secrets', 'Shared logins', 'Other']));
    expect(labels()).toEqual(expect.arrayContaining(['Base URL', 'Runtime', 'Harness', 'Provider']));

    emit(control('Kind', 'void-select'), 'void-change', { value: 'openai-chatgpt' });
    expect(labels()).toEqual(['Kind', 'Description', 'Credential', 'Keeper']);
    // Not needed, so out of the way; the API key's credential does not carry over.
    expect(control('Credential', 'select').closest('void-collapsible')?.hasAttribute('open')).toBe(false);
    expect(control('Credential', 'void-select').getAttribute('value') ?? '').toBe('');
    await vi.waitFor(() => expect(groups()).toEqual(['Shared logins', 'Secrets', 'Other']));
    emit(control('Credential', 'void-select'), 'void-change', { value: 'login' });
    emit(control('Keeper', 'void-input'), 'void-input', { value: ' adjutant-keeper ' });
    expect(await save()).toEqual({
      kind: 'openai-chatgpt', credential_ref: 'login', base_url: '', runtime: '', harness: '', provider: '', description: '',
      keeper: 'adjutant-keeper',
    });
  });

  it('shows the supported settings only and drops the others on save', async () => {
    await open('/hive/profiles', 'Edit One');
    expect(labels()).toContain('Temperature');
    expect(labels()).not.toContain('Reasoning effort');

    emit(control('Provider account', 'void-select'), 'void-change', { value: 'gpt' });
    expect(labels()).toEqual([
      'Model preset', 'Provider account', 'Model', 'Context window', 'Compact threshold', 'Reasoning effort', 'Compaction reasoning effort',
      'Switch accounts automatically', 'Add account',
    ]);
    expect(el.querySelector('void-drawer')!.textContent).not.toContain('Other settings');
    emit(control('Reasoning effort', 'void-input'), 'void-input', { value: '' });
    emit(control('Compaction reasoning effort', 'void-input'), 'void-input', { value: 'minimal' });
    expect(await save()).toMatchObject({ account: 'gpt', settings: { compact_reasoning_effort: 'minimal' } });
    expect(Object.keys(saved[0].settings as object)).toEqual(['compact_reasoning_effort']);
  });
});
