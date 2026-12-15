// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { mount, unmount } from '../index';

const effective = (account: string, provider: string) => ({
  account, account_kind: 'k', runtime: 'r', harness: 'h', provider, model: 'm', settings: {},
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
    await vi.waitFor(() => expect(status()).toBe('Showing 2 of 2 agents'));
  }

  afterEach(() => {
    unmount(el);
    el.remove();
  });

  const table = () => el.querySelector('void-table[aria-label="Agent profiles"]');
  const status = () => el.querySelector('p[role="status"]')?.textContent?.trim();
  const names = () => [...(table()?.querySelectorAll('tbody strong') ?? [])].map((n) => n.textContent);
  /** Found by first option: the upgraded element does not keep its aria-label attribute. */
  const select = (first: string) =>
    [...el.querySelectorAll('void-select')].find((s) => s.querySelector('option')?.textContent === first);
  const choose = (label: string, value: string) =>
    select(label)!.dispatchEvent(new CustomEvent('void-change', { detail: { value } }));
  const clear = () => [...el.querySelectorAll('void-button')].find((b) => b.textContent?.trim() === 'Clear filters');

  it('filters by provider and credential, and clears in one click', async () => {
    await open(true);
    expect(table()!.textContent).toContain('Credential name');
    expect(table()!.textContent).toContain('key-a');
    expect(clear()).toBeUndefined();

    choose('All credentials', 'key-a');
    expect(names()).toEqual(['One']);
    expect(status()).toBe('Showing 1 of 2 agents');

    choose('All providers', 'google');
    expect(names()).toEqual([]);
    expect(status()).toBe('Showing 0 of 2 agents');

    clear()!.dispatchEvent(new CustomEvent('void-click'));
    expect(names()).toEqual(['One', 'Two']);
    expect(clear()).toBeUndefined();
  });

  it('omits the credential filter and column when credentials are redacted', async () => {
    await open(false);
    expect(select('All credentials')).toBeUndefined();
    expect(table()!.textContent).not.toContain('Credential name');
    choose('All providers', 'google');
    expect(names()).toEqual(['Two']);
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
      [...document.querySelectorAll('void-button')].filter((b) => b.textContent?.trim() === label);
    const click = (label: string) => buttons(label)[0].dispatchEvent(new CustomEvent('void-click'));
    const reads = () => calls.filter((c) => c === 'GET /v1/agents/a1/replacements?limit=1').length;
    // Only the agent with a VM can be replaced.
    await vi.waitFor(() => expect(buttons('Replace')).toHaveLength(1));
    expect(calls.some((c) => c.includes('/a2/replacements'))).toBe(false);

    vi.advanceTimersByTime(60_000);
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
