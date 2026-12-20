// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { mount, unmount } from '../index';

const eff = (extra: Record<string, unknown> = {}) => ({
  account: 'one', account_kind: 'claude-acp', runtime: 'adjutant-acp', harness: 'claude', provider: 'anthropic',
  model: 'claude-opus-4-6', settings: {}, profile_revision: 1, restart_requested_revision: 0, ...extra,
});

describe('an agent on a model that is no longer offered', () => {
  let el: HTMLElement;

  async function open() {
    const responses: Record<string, unknown> = {
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': [{ ID: 't1', Name: 'Team' }],
      '/v1/teams/t1/profile': { team_id: 't1', profile: { account: 'one', model: 'claude-opus-4-6', settings: {} }, model_unavailable: true },
      '/v1/agents': [
        { ID: 'a1', Name: 'A1', TeamID: 't1', NexusVMID: 'vm-a1' },
        { ID: 'a2', Name: 'A2', TeamID: 't1', NexusVMID: 'vm-a2' },
      ],
      '/v1/agent-profiles': [
        { agent_id: 'a1', team_id: 't1', profile: { account: 'one', model: 'claude-opus-4-6', settings: {} }, effective: eff({ model_unavailable: true }) },
        { agent_id: 'a2', team_id: 't1', profile: { account: 'one', model: 'claude-opus-5-5', settings: {} }, effective: eff({ model: 'claude-opus-5-5' }) },
      ],
      '/v1/catalog/accounts': [
        { name: 'one', kind: 'claude-acp', runtime: 'adjutant-acp', harness: 'claude', provider: 'anthropic' },
      ],
      '/v1/catalog/accounts/one/models': {
        account: 'one', added: 0,
        models: [
          { id: 'claude-opus-4-6', settings: {}, discovered_at: '', last_seen_at: '2026-12-20T10:00:00Z', unavailable_since: '2026-12-20T09:00:00Z' },
          { id: 'claude-opus-5-5', settings: {}, discovered_at: '', last_seen_at: '2026-12-20T10:00:00Z' },
        ],
      },
    };
    vi.stubGlobal('fetch', async (url: string) => {
      if (url.includes('/replacements')) return new Response(JSON.stringify({ available: true, replacements: [] }));
      return new Response(JSON.stringify(responses[url] ?? []));
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/profiles' });
    await vi.waitFor(() => expect(el.querySelector('tr[data-value]')).not.toBeNull());
  }

  afterEach(() => {
    unmount(el);
    el.remove();
    vi.unstubAllGlobals();
  });

  it('is flagged in the fleet list, and only that agent', async () => {
    await open();
    await vi.waitFor(() => expect(el.querySelector('tr[data-value="a1"] [data-model-retired]')).not.toBeNull());
    expect(el.querySelector('tr[data-value="a2"] [data-model-retired]')).toBeNull();
  });

  it('flags a team whose default model is no longer offered', async () => {
    await open();
    await vi.waitFor(() => expect(el.querySelector('void-alert[data-team-model-retired]')?.textContent).toContain('Team uses claude-opus-4-6 on one'));
  });

  it('is told in the editor, which does not offer that model', async () => {
    await open();
    el.querySelector<HTMLElement>('tr[data-value="a1"] td:nth-child(2)')!.click();
    const drawer = () => el.querySelector('void-drawer');
    await vi.waitFor(() => expect(drawer()?.querySelector('void-alert[data-model-retired]')?.textContent).toContain('claude-opus-4-6'));
    await vi.waitFor(() => expect(drawer()!.querySelector('void-field[helper*="refreshed"]')).not.toBeNull());
    const options = [...drawer()!.querySelectorAll('void-combobox void-option')].map((o) => o.getAttribute('value'));
    expect(options).toContain('claude-opus-5-5');
    expect(options).not.toContain('claude-opus-4-6');
  });
});
