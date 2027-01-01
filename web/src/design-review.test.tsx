// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { mount, unmount } from './index';
import { domain, fakeHive } from './testing';

const AGENTS = Array.from({ length: 60 }, (_, i) => ({ ID: `a${i}`, Name: `agent-${i}`, TeamID: i % 2 ? 't1' : 't2' }));

describe('TestDesignReviewCopyCleanups', () => {
  let el: HTMLElement;

  beforeEach(async () => {
    fakeHive({
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': [{ ID: 't1', Name: 'Alpha' }, { ID: 't2', Name: 'Beta' }],
      '/v1/agents': AGENTS,
      '/v1/roles': [],
      '/v1/model-issues': { issues: [] },
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/forts/kaz/hive/agents', fort: 'kaz' });
    await vi.waitFor(() => expect(range()).toContain('60 agents'));
  });

  afterEach(() => {
    unmount(el);
    el.remove();
    vi.unstubAllGlobals();
  });

  const range = () => domain(el, 'agents').querySelector('p[role="status"]')?.textContent?.trim();

  it('writes the range of agents shown with "to", not a dash', () => {
    expect(range()).toBe('Showing 1 to 50 of 60 agents');
  });

  it('labels the first figure Fleet, and not the page title too', () => {
    const page = domain(el, 'agents');
    expect(page.querySelector('void-page-head h1')?.textContent).toBe('Agents');
    expect(page.querySelector('void-page-head [data-void-type="label"]')).toBeNull();
    const fleet = [...page.querySelectorAll('[data-void-type="label"]')].filter((l) => l.textContent?.trim() === 'Fleet');
    expect(fleet).toHaveLength(1);
    expect(fleet[0].closest('void-figure')).not.toBeNull();
  });

  it('shows only the health and Refresh at the bottom of the sidebar', async () => {
    const footer = el.querySelector('void-sidebar [aria-label="Teams status"]')!;
    await vi.waitFor(() => expect([...footer.children].map((c) => c.textContent?.trim())).toEqual(['Teams healthy', 'Refresh']));
  });
});
