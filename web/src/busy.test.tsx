// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import { createBusyTracker } from './busy';
import { mount, unmount } from './index';

const busy = (el: HTMLElement) => el.getAttribute('data-wf-busy');

describe('createBusyTracker', () => {
  it('stays busy until every source is released', () => {
    const el = document.createElement('div');
    const acquire = createBusyTracker(el);
    expect(busy(el)).toBeNull();
    const first = acquire();
    const second = acquire();
    expect(busy(el)).toBe('true');
    first();
    first(); // A repeated release must not count for the other source.
    expect(busy(el)).toBe('true');
    second();
    expect(busy(el)).toBeNull();
    acquire();
    expect(busy(el)).toBe('true');
  });
});

describe('mounted app', () => {
  const spec = { account: 'acct', model: 'm', settings: {} };
  const responses: Record<string, unknown> = {
    '/v1/health': { status: 'healthy', checks: [] },
    '/v1/teams': [{ ID: 't1', Name: 'Team One' }],
    '/v1/agents': [{ ID: 'a1', Name: 'Agent One', TeamID: 't1' }],
    '/v1/agents/a1/profile': { agent_id: 'a1', team_id: 't1', profile: spec },
    '/v1/teams/t1/profile': { team_id: 't1', profile: spec },
    '/v1/catalog/accounts': [{ name: 'acct', kind: 'anthropic', runtime: 'claude', harness: 'h', provider: 'anthropic' }],
    '/v1/catalog/accounts/acct/models': { account: 'acct', added: 0, models: [] },
    '/v1/catalog/credentials': { credentials: [] },
    '/v1/catalog/presets': [{ name: 'kimi', provider_pattern: '', model_pattern: '*kimi*', priority: 1, settings: {} }],
  };
  let el: HTMLElement;
  let failWrites: boolean;

  beforeEach(async () => {
    failWrites = false;
    vi.stubGlobal('fetch', async (url: string, init: RequestInit) => {
      if (init.method !== 'GET') return new Response('{}', { status: failWrites ? 500 : 200 });
      return new Response(JSON.stringify(responses[url] ?? []));
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/profiles' });
    await vi.waitFor(() => button('Edit Agent One'));
  });

  afterEach(() => {
    unmount(el);
    el.remove();
    // fetch stays stubbed: loads may still be in flight.
  });

  /** Finds a button by its aria-label attribute (happy-dom does not reflect ariaLabel) or text. */
  const button = (name: string, root: ParentNode = el): Element => {
    const found = [...root.querySelectorAll('void-button')].find(
      (b) => b.getAttribute('aria-label') === name || b.textContent?.trim() === name,
    );
    if (!found) throw new Error(`no button ${name}`);
    return found;
  };
  const click = (target: Element) => {
    target.dispatchEvent(new CustomEvent('void-click', { bubbles: true }));
    flush();
  };
  const modals = () => [...el.querySelectorAll('void-drawer, void-dialog')];

  it.each([
    'Edit Agent One',
    'Reset Agent One',
    'Edit Team One default',
    'Remove Team One default',
    'Add account',
    'Edit acct',
    'Models on acct',
    'Delete acct',
    'Add preset',
    'Edit kimi',
    'Delete kimi',
  ])('is busy while "%s" is open', (name) => {
    expect(busy(el)).toBeNull();
    click(button(name));
    expect(modals()).toHaveLength(1);
    expect(busy(el)).toBe('true');
    modals()[0].dispatchEvent(new CustomEvent('void-close', { cancelable: true }));
    flush();
    expect(modals()).toHaveLength(0);
    expect(busy(el)).toBeNull();
  });

  it('is busy while the bulk switch is open', () => {
    el.querySelector('void-table[aria-label="Agent profiles"]')!.dispatchEvent(
      new CustomEvent('void-change', { detail: { value: ['a1'] } }),
    );
    flush();
    click(button('Switch account or model'));
    expect(busy(el)).toBe('true');
    click(button('Cancel', modals()[0]));
    expect(busy(el)).toBeNull();
  });

  it('stays busy until the last of several modals closes', () => {
    click(button('Edit acct'));
    click(button('Delete kimi'));
    expect(modals()).toHaveLength(2);
    click(button('Cancel', modals()[0]));
    expect(busy(el)).toBe('true');
    click(button('Cancel', modals()[0]));
    expect(busy(el)).toBeNull();
  });

  it('stays busy after a failed save and clears after a successful one', async () => {
    failWrites = true;
    click(button('Edit kimi'));
    click(button('Save', modals()[0]));
    await vi.waitFor(() => expect(modals()[0].textContent).toContain('HTTP 500'));
    expect(busy(el)).toBe('true');
    failWrites = false;
    click(button('Save', modals()[0]));
    await vi.waitFor(() => expect(modals()).toHaveLength(0));
    expect(busy(el)).toBeNull();
  });

  it('is cleared by unmount and by a new mount', () => {
    click(button('Edit acct'));
    mount(el, { apiBase: '' });
    expect(busy(el)).toBeNull();
    el.setAttribute('data-wf-busy', 'true');
    unmount(el);
    expect(busy(el)).toBeNull();
  });

  it('is cleared by unmount while an editor is open', () => {
    click(button('Edit acct'));
    expect(busy(el)).toBe('true');
    unmount(el);
    expect(busy(el)).toBeNull();
  });
});
