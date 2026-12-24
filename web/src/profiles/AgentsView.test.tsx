// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import { mount, unmount } from '../index';

const effective = (account: string, provider: string, model = 'm') => ({
  account, account_kind: 'k', runtime: 'r', harness: 'h', provider, model, settings: {},
  profile_revision: 1, restart_requested_revision: 0,
});
const acct = (name: string, provider: string, credential_ref?: string) => ({
  name, kind: 'k', runtime: 'r', harness: 'h', provider, credential_ref,
});

describe('agent filters', () => {
  let el: HTMLElement;

  async function open(admin: boolean) {
    const responses: Record<string, unknown> = {
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/agents': [{ ID: 'a1', Name: 'One', TeamID: 't1' }, { ID: 'a2', Name: 'Two', TeamID: 't1' }],
      '/v1/agents/a1/profile': { agent_id: 'a1', team_id: 't1', effective: effective('work', 'anthropic') },
      '/v1/agents/a2/profile': { agent_id: 'a2', team_id: 't1', effective: effective('gem', 'google') },
      '/v1/catalog/accounts': [
        acct('work', 'anthropic', admin ? 'key-a' : undefined),
        acct('gem', 'google', admin ? 'key-b' : undefined),
      ],
    };
    vi.stubGlobal('fetch', async (url: string) => new Response(JSON.stringify(responses[url] ?? [])));
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/profiles' });
    await vi.waitFor(() => expect(status()).toBe('Showing 1–2 of 2 agents'));
  }

  afterEach(() => {
    unmount(el);
    el.remove();
  });

  const table = () => el.querySelector('void-table[aria-label="Agent profiles"]');
  const status = () => el.querySelector('void-page[data-domain="agents"] p[role="status"]')?.textContent?.trim();
  const names = () => [...(table()?.querySelectorAll('tbody strong') ?? [])].map((n) => n.textContent);
  /** Found by first option: the upgraded element does not keep its aria-label attribute. */
  const select = (first: string) =>
    [...el.querySelectorAll('void-select')].find((s) => s.querySelector('option')?.textContent === first);
  const choose = (label: string, value: string) => {
    select(label)!.dispatchEvent(new CustomEvent('void-change', { detail: { value } }));
    flush();
  };
  const clear = () => [...el.querySelectorAll('void-button')].find((b) => b.textContent?.trim() === 'Clear all');
  const advanced = () => {
    [...el.querySelectorAll('void-button')].find((b) => b.textContent?.trim() === 'Advanced columns')!.dispatchEvent(new CustomEvent('void-click'));
    flush();
  };

  it('filters by provider and credential, and clears in one click', async () => {
    await open(true);
    expect(table()!.textContent).not.toContain('key-a');
    advanced();
    expect(table()!.textContent).toContain('Credential');
    expect(table()!.textContent).toContain('key-a');
    expect(clear()).toBeUndefined();

    choose('All credentials', 'key-a');
    expect(names()).toEqual(['One']);
    expect(status()).toBe('Showing 1–1 of 1 agent (filtered from 2)');

    choose('All providers', 'google');
    expect(names()).toEqual([]);
    expect(status()).toBe('No agents match (filtered from 2)');

    clear()!.dispatchEvent(new CustomEvent('void-click'));
    flush();
    expect(names()).toEqual(['One', 'Two']);
    expect(clear()).toBeUndefined();
  });

  it('omits the credential filter when credentials are redacted', async () => {
    await open(false);
    expect(select('All credentials')).toBeUndefined();
    advanced();
    expect(table()!.textContent).not.toContain('key-a');
    choose('All providers', 'google');
    expect(names()).toEqual(['Two']);
  });
});

describe('agent model filter', () => {
  let el: HTMLElement;

  async function open() {
    const responses: Record<string, unknown> = {
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/agents': [
        { ID: 'a1', Name: 'One', TeamID: 't1' },
        { ID: 'a2', Name: 'Two', TeamID: 't1' },
        { ID: 'a3', Name: 'Three', TeamID: 't1' },
      ],
      '/v1/agents/a1/profile': { agent_id: 'a1', team_id: 't1', effective: effective('work', 'anthropic', 'opus-5-5') },
      '/v1/agents/a2/profile': { agent_id: 'a2', team_id: 't1', effective: effective('work', 'anthropic', 'opus-5-6') },
      '/v1/agents/a3/profile': { agent_id: 'a3', team_id: 't1', effective: effective('api', 'anthropic', 'opus-5-5') },
      '/v1/catalog/accounts': [acct('work', 'anthropic'), acct('api', 'anthropic'), acct('idle', 'google')],
    };
    vi.stubGlobal('fetch', async (url: string) => new Response(JSON.stringify(responses[url] ?? [])));
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/profiles' });
    await vi.waitFor(() => expect(status()).toBe('Showing 1–3 of 3 agents'));
  }

  afterEach(() => {
    unmount(el);
    el.remove();
  });

  const table = () => el.querySelector('void-table[aria-label="Agent profiles"]');
  const status = () => el.querySelector('void-page[data-domain="agents"] p[role="status"]')?.textContent?.trim();
  const names = () => [...(table()?.querySelectorAll('tbody strong') ?? [])].map((n) => n.textContent);
  const select = (first: string) =>
    [...el.querySelectorAll('void-select')].find((s) => s.querySelector('option')?.textContent === first);
  const options = (first: string) => [...select(first)!.querySelectorAll('option')].slice(1).map((o) => o.textContent);
  const choose = (label: string, value: string) => {
    select(label)!.dispatchEvent(new CustomEvent('void-change', { detail: { value } }));
    flush();
  };
  const chip = (text: string) => [...el.querySelectorAll('void-tag')].find((c) => c.textContent?.includes(text));
  const button = (text: string) => [...el.querySelectorAll('void-button')].find((b) => b.textContent?.trim() === text);

  it('filters by model and narrows the accounts to those serving it', async () => {
    await open();
    expect(options('All models')).toEqual(['opus-5-5', 'opus-5-6']);
    expect(options('All accounts')).toEqual(['work', 'api', 'idle']);

    choose('All models', 'opus-5-5');
    expect(names()).toEqual(['One', 'Three']);
    expect(options('All accounts')).toEqual(['api', 'work']);
    expect(chip('Model: opus-5-5')).toBeDefined();

    choose('All accounts', 'api');
    expect(names()).toEqual(['Three']);

    // The api account serves no agent on opus-5-6, so it is dropped.
    choose('All models', 'opus-5-6');
    expect(names()).toEqual(['Two']);
    expect(chip('Account:')).toBeUndefined();

    button('Clear all')!.dispatchEvent(new CustomEvent('void-click'));
    flush();
    expect(names()).toEqual(['One', 'Three', 'Two']);
    expect(chip('Model:')).toBeUndefined();
  });

  it('narrows the models to the chosen account and drops one it does not run', async () => {
    await open();
    choose('All models', 'opus-5-6');
    choose('All accounts', 'api');
    expect(chip('Model:')).toBeUndefined();
    expect(options('All models')).toEqual(['opus-5-5']);
    expect(names()).toEqual(['Three']);
  });

  it('removes the model chip and selects every matching agent', async () => {
    await open();
    choose('All models', 'opus-5-5');
    const remove = chip('Model: opus-5-5')!;
    expect(remove).toBeDefined();
    table()!.dispatchEvent(new CustomEvent('void-change', { detail: { value: ['a1'] } }));
    flush();
    button('Select all 2 matching')!.dispatchEvent(new CustomEvent('void-click'));
    flush();
    const bar = el.querySelector('void-toolbar[aria-label="Selected agents"]')!;
    await vi.waitFor(() => expect(bar.querySelector('strong')?.textContent).toBe('2'));

    remove.dispatchEvent(new CustomEvent('void-remove'));
    flush();
    expect(names()).toEqual(['One', 'Three', 'Two']);
  });
});

describe('agent replacement', () => {
  let el: HTMLElement;
  afterEach(() => {
    unmount(el);
    el.remove();
    vi.useRealTimers();
  });

  it('replaces an agent and follows it until it fails', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    const entry = (state: string, error?: string) => ({
      id: 'rp_1', agent_id: 'a1', target_revision: 1, state, error, source: 'manual',
      created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
    });
    let replacements: unknown[] = [];
    const calls: string[] = [];
    vi.stubGlobal('fetch', async (url: string, init?: RequestInit) => {
      calls.push(`${init?.method} ${url}`);
      if (url === '/v1/agents/a1/replace') replacements = [entry('pending')];
      const responses: Record<string, unknown> = {
        '/v1/health': { status: 'healthy', checks: [] },
        '/v1/agents': [{ ID: 'a1', Name: 'One', TeamID: 't1', NexusVMID: 'vm1' }, { ID: 'a2', Name: 'Two', TeamID: 't1' }],
        '/v1/agents/a1/profile': { agent_id: 'a1', team_id: 't1', effective: effective('work', 'anthropic') },
        '/v1/agents/a2/profile': { agent_id: 'a2', team_id: 't1' },
        '/v1/agents/a1/replacements?limit=1': { available: true, replacements },
        '/v1/agents/a1/replace': replacements[0],
      };
      return new Response(JSON.stringify(responses[url] ?? []));
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/profiles' });

    const buttons = (label: string) =>
      [...document.querySelectorAll('void-button')].filter((b) => b.textContent?.trim() === label || b.getAttribute('aria-label') === label);
    const click = (label: string) => {
      buttons(label)[0].dispatchEvent(new CustomEvent('void-click'));
      flush();
    };
    const reads = () => calls.filter((c) => c === 'GET /v1/agents/a1/replacements?limit=1').length;
    // Only the agent with a VM can be replaced: its menu offers it, after its status was read.
    const items = (id: string) => [...el.querySelectorAll(`tr[data-value="${id}"] void-dropdown-menu-item`)].map((i) => i.getAttribute('value'));
    await vi.waitFor(() => expect(items('a1')).toContain('replace'));
    expect(items('a2')).not.toContain('replace');
    expect(calls.some((c) => c.includes('/a2/replacements'))).toBe(false);

    vi.advanceTimersByTime(60_000);
    expect(reads()).toBe(1);

    // The inspector offers it too, without reading the status again.
    click('Edit One');
    expect(reads()).toBe(1);
    click('Replace');
    await vi.waitFor(() => expect(buttons('Replace agent')).toHaveLength(1));
    expect(calls).not.toContain('POST /v1/agents/a1/replace');
    click('Replace agent');
    await vi.waitFor(() => expect(el.textContent).toContain('Replacement queued'));

    replacements = [entry('failed', 'The agent did not become idle within 35m0s.')];
    vi.advanceTimersByTime(10_000);
    await vi.waitFor(() => expect(el.textContent).toContain('Replacement failed'));
    expect(el.textContent).toContain('did not become idle');

    const before = reads();
    vi.advanceTimersByTime(60_000);
    expect(reads()).toBe(before);
  });
});

describe('agent switch', () => {
  let el: HTMLElement;
  afterEach(() => {
    unmount(el);
    el.remove();
    vi.useRealTimers();
  });

  type Sw = { enabled: boolean; step: string; now?: boolean; error?: string; changed_by?: string; changed_at?: string };
  const on: Sw = { enabled: true, step: 'on' };
  const at = (n: number) => `2026-01-01T00:00:0${n}Z`;

  /** a1 can be switched; a2 has no VM and a3's VM is out of reach. */
  async function open(initial: Sw = on) {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    const server = { sw: initial, calls: [] as string[], fail: '' };
    const agent = (id: string, Name: string, vm?: string) => ({ ID: id, Name, TeamID: 't1', NexusVMID: vm, Switch: id === 'a1' ? server.sw : on });
    vi.stubGlobal('fetch', async (url: string, init?: RequestInit) => {
      if (init?.method === 'PUT') {
        server.calls.push(`${url} ${init.body}`);
        if (server.fail) return new Response(JSON.stringify({ detail: server.fail }), { status: 422 });
        const body = JSON.parse(init.body as string);
        server.sw = { ...body, step: body.enabled ? 'resuming' : 'queued', changed_by: 'kim', changed_at: at(server.calls.length) };
      }
      const responses: Record<string, unknown> = {
        '/v1/health': { status: 'healthy', checks: [] },
        '/v1/agents': [agent('a1', 'One', 'vm1'), agent('a2', 'Two'), agent('a3', 'Three', 'vm3')],
        '/v1/agents/a1': agent('a1', 'One', 'vm1'),
        '/v1/agents/a1/switch': agent('a1', 'One', 'vm1'),
        '/v1/agents/a1/replacements?limit=1': { available: true, replacements: [] },
        '/v1/agents/a3/replacements?limit=1': { available: false, replacements: [] },
      };
      for (const id of ['a1', 'a2', 'a3']) responses[`/v1/agents/${id}/profile`] = { agent_id: id, team_id: 't1' };
      return new Response(JSON.stringify(responses[url] ?? []));
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/profiles' });
    await vi.waitFor(() => expect(el.querySelector('tr[data-value="a3"]')).not.toBeNull());
    // The switch is in the agent's inspector.
    inspect('a1');
    await vi.waitFor(() => expect(toggle('a1')).not.toBeNull());
    return server;
  }

  const NAMES: Record<string, string> = { a1: 'One', a2: 'Two', a3: 'Three' };
  const inspect = (id: string) => {
    el.querySelector<HTMLElement>(`tr[data-value="${id}"] td:nth-child(2)`)!.click();
    flush();
  };
  /** The open inspector. */
  const row = (_id: string) => el.querySelector('void-drawer')!;
  const toggle = (id: string) =>
    el.querySelector(`void-drawer void-switch[aria-label="${NAMES[id]} enabled"]`)! as HTMLElement & { checked: boolean; disabled: boolean };
  const button = (label: string) =>
    [...document.querySelectorAll('void-button')].find((b) => b.textContent?.trim() === label && !b.closest('[hidden]')) as
      | (HTMLElement & { disabled: boolean })
      | undefined;
  const click = (label: string) => {
    button(label)!.dispatchEvent(new CustomEvent('void-click'));
    flush();
  };
  const shows = (text: string) => vi.waitFor(() => expect(row('a1').textContent).toContain(text));
  const poll = () => vi.advanceTimersByTime(10_000);

  it('says why an agent cannot be switched', async () => {
    await open();
    expect(toggle('a1').disabled).toBe(false);
    for (const [id, reason] of [['a2', 'No registered VM'], ['a3', 'No Nexus access']]) {
      el.querySelector('void-drawer')!.dispatchEvent(new CustomEvent('void-close', { cancelable: true }));
      flush();
      inspect(id);
      await vi.waitFor(() => expect(row(id).textContent).toContain(reason));
      expect(toggle(id).disabled).toBe(true);
    }
  });

  it('asks before it disables, and cancelling leaves the switch on', async () => {
    const server = await open();
    toggle('a1').click();
    await vi.waitFor(() => expect(button('Cancel')).toBeDefined());
    expect(toggle('a1').checked).toBe(true);
    click('Cancel');
    await vi.waitFor(() => expect(button('Cancel')).toBeUndefined());
    expect(server.calls).toEqual([]);
    expect(toggle('a1').checked).toBe(true);
  });

  it('waits for the turn, offers to stop now, and enables without asking', async () => {
    const server = await open();
    toggle('a1').click();
    await vi.waitFor(() => expect(button('Wait for the current turn')).toBeDefined());
    click('Wait for the current turn');
    await shows('Waiting to stop');
    expect(toggle('a1').checked).toBe(false);
    expect(button('Cancel')).toBeUndefined();
    expect(button('Replace')!.disabled).toBe(true);

    server.sw = { ...server.sw, step: 'draining' };
    poll();
    await shows('Finishing turn');
    click('Stop now');
    await vi.waitFor(() => expect(button('Stop now')).toBeUndefined());

    server.sw = { ...server.sw, step: 'off' };
    poll();
    await shows('Disabled');
    expect(row('a1').textContent).toContain('By kim');

    toggle('a1').click();
    await shows('Returning to work');
    expect(button('Cancel')).toBeUndefined();
    server.sw = { ...server.sw, step: 'failed', error: 'It did not start: credential folder is not mounted' };
    poll();
    await shows('credential folder is not mounted');
    click('Try again');
    await vi.waitFor(() => expect(server.calls).toHaveLength(4));
    expect(server.calls).toEqual(
      ['{"enabled":false}', '{"enabled":false,"now":true}', '{"enabled":true}', '{"enabled":true}'].map((b) => `/v1/agents/a1/switch ${b}`),
    );
  });

  it('stays open and shows why disabling was refused', async () => {
    const server = await open();
    server.fail = 'an operator must tag it do-not-reap first';
    toggle('a1').click();
    await vi.waitFor(() => expect(button('Stop immediately')).toBeDefined());
    click('Stop immediately');
    await vi.waitFor(() => expect(document.body.textContent).toContain('do-not-reap'));
    expect(server.calls).toEqual(['/v1/agents/a1/switch {"enabled":false,"now":true}']);
    expect(toggle('a1').checked).toBe(true);
    click('Cancel');
  });
});
