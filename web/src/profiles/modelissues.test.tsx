// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { mount, unmount } from '../index';

const issue = {
  id: 'mi_abc', account: 'one', model: 'claude-opus-4-6', display_name: 'Claude Opus 4.6', reason: 'unavailable',
  since: '2026-12-20T09:00:00Z',
  teams: [{ id: 't1', name: 'Team', inheriting_agents: 2 }],
  agents: [{ id: 'a1', name: 'A1', team_id: 't1' }],
};

describe('the model issues warning', () => {
  let el: HTMLElement;
  let issues: unknown[];

  async function open(route: string) {
    const responses: Record<string, unknown> = {
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': [{ ID: 't1', Name: 'Team' }],
      '/v1/teams/t1/profile': { team_id: 't1' },
      '/v1/agents': [{ ID: 'a1', Name: 'A1', TeamID: 't1' }],
      '/v1/agent-profiles': [],
      '/v1/catalog/accounts': [],
    };
    vi.stubGlobal('fetch', async (url: string) => {
      if (url.includes('/replacements')) return new Response(JSON.stringify({ available: true, replacements: [] }));
      if (url === '/v1/model-issues') return new Response(JSON.stringify({ issues }));
      return new Response(JSON.stringify(responses[url] ?? []));
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route });
  }

  afterEach(() => {
    unmount(el);
    el.remove();
    vi.unstubAllGlobals();
  });

  const banner = () => el.querySelector('void-alert[data-model-issues-banner]');

  it('is shown on every page with the counts, and links to the list', async () => {
    issues = [issue];
    await open('/hive/agents');
    await vi.waitFor(() => expect(banner()?.textContent).toContain("3 agents and 1 team use a model that's no longer offered"));
    banner()!.querySelector<HTMLAnchorElement>('a')!.click();
    await vi.waitFor(() => expect(el.querySelector('[data-model-issue="mi_abc"]')).not.toBeNull());
    const card = el.querySelector('[data-model-issue="mi_abc"]')!;
    expect(card.textContent).toContain("gone from the provider's list");
    expect(card.querySelector('[data-model-issue-team="t1"]')?.textContent).toContain('for 2 agents');
    expect(card.querySelector('[data-model-issue-agent="a1"]')).not.toBeNull();
  });

  it('is told "hidden by an admin" for a hidden model', async () => {
    issues = [{ ...issue, reason: 'hidden' }];
    await open('/hive/model-issues');
    await vi.waitFor(() => expect(el.querySelector('[data-model-issue]')?.textContent).toContain('hidden by an admin'));
  });

  it('opens a deep link on its issue', async () => {
    issues = [{ ...issue, id: 'mi_first' }, issue];
    await open('/hive/model-issues/mi_abc');
    await vi.waitFor(() => expect(el.querySelector('[data-model-issue="mi_abc"][data-focused]')).not.toBeNull());
    expect(el.querySelector('[data-model-issue-missing]')).toBeNull();
    expect(el.querySelector('[data-model-issue]')!.getAttribute('data-model-issue')).toBe('mi_abc');
    expect(el.querySelector('[data-focused]')!.textContent).toContain('opened from your link');
    // The list doesn't repeat the warning that leads to it.
    expect(banner()).toBeNull();
  });

  it('shows the normal list with a note for an issue that no longer exists', async () => {
    issues = [issue];
    await open('/hive/model-issues/mi_gone');
    await vi.waitFor(() => expect(el.querySelector('[data-model-issue-missing]')).not.toBeNull());
    expect(el.querySelector('[data-model-issue="mi_abc"]')).not.toBeNull();
    expect(el.querySelector('[data-model-issue][data-focused]')).toBeNull();
  });

  it('goes away by itself when nothing is affected', async () => {
    issues = [issue];
    await open('/hive/agents');
    await vi.waitFor(() => expect(banner()).not.toBeNull());
    issues = [];
    [...el.querySelectorAll('void-button')].find((b) => b.textContent?.includes('Refresh'))!.dispatchEvent(new CustomEvent('void-click', { bubbles: true }));
    await vi.waitFor(() => expect(banner()).toBeNull());
  });

  it('is not shown when there is no issue', async () => {
    issues = [];
    await open('/hive/agents');
    await new Promise((r) => setTimeout(r, 50));
    expect(banner()).toBeNull();
  });
});
