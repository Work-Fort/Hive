// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import { mount, unmount } from '../index';

const acct = (name: string, runtime: string) => ({ name, kind: 'openai-compatible', runtime, harness: 'h', provider: 'p' });

describe('runtimes an agent cannot switch to', () => {
  let el: HTMLElement;

  async function open(profile: Record<string, unknown>) {
    const own = { agent_id: 'a1', team_id: 't1', profile: { account: 'acp', model: 'm', settings: {} }, ...profile };
    const responses: Record<string, unknown> = {
      '/v1/agent-profiles': [own],
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': [{ ID: 't1', Name: 'Team' }],
      '/v1/agents': [{ ID: 'a1', Name: 'One', TeamID: 't1' }],
      '/v1/agents/a1/profile': own,
      '/v1/teams/t1/profile': { team_id: 't1' },
      '/v1/catalog/accounts': [acct('acp', 'adjutant-acp'), acct('native', 'adjutant-native')],
      '/v1/catalog/presets': [],
    };
    vi.stubGlobal('fetch', async (url: string) => {
      const account = /accounts\/(\w+)\/models/.exec(url)?.[1];
      if (account) return new Response(JSON.stringify({ account, added: 0, models: [{ id: 'm' }] }));
      return new Response(JSON.stringify(responses[url] ?? []));
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/profiles' });
    const edit = () =>
      [...el.querySelectorAll('void-button')].find((b) => b.getAttribute('aria-label') === 'Edit One' || b.textContent?.trim() === 'Edit One');
    await vi.waitFor(() => expect(edit()).toBeTruthy());
    edit()!.dispatchEvent(new CustomEvent('void-click', { bubbles: true }));
    flush();
    await vi.waitFor(() => expect(option('acp')).toBeTruthy());
  }

  const option = (value: string) =>
    [...el.querySelectorAll<HTMLOptionElement>(`void-field[label="Account"] option[value="${value}"], void-field[label="Provider account"] option[value="${value}"]`)][0];

  afterEach(() => {
    unmount(el);
    el.remove();
  });

  it('greys out accounts on runtimes the image does not serve and says why in text', async () => {
    await open({ runtime_switchable: false, served_runtimes: ['adjutant-acp'] });
    expect(option('acp')!.disabled).toBe(false);
    expect(option('native')!.disabled).toBe(true);
    expect(option('native')!.textContent).toContain('not available on this agent');
    const note = el.querySelector('.runtime-limit');
    expect(note?.textContent).toContain('runs only adjutant-acp');
    expect(note?.textContent).toContain('native (adjutant-native)');
  });

  it('treats runtime aliases as the runtime they name, as Hive does', async () => {
    await open({ runtime_switchable: false, served_runtimes: ['Adjutant-OpenAI'] });
    expect(option('native')!.disabled).toBe(false);
    expect(option('acp')!.disabled).toBe(true);
  });

  it('offers every account when the agent can switch', async () => {
    await open({ runtime_switchable: true });
    expect(option('native')!.disabled).toBe(false);
    expect(el.querySelector('.runtime-limit')).toBeNull();
  });

  it('offers every account when the served runtimes are unknown', async () => {
    await open({ runtime_switchable: false });
    expect(option('native')!.disabled).toBe(false);
    expect(el.querySelector('.runtime-limit')).toBeNull();
  });
});
