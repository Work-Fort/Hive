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

  /** Opens a domain as the host's deep link would. */
  const go = (path: string) => {
    window.dispatchEvent(new CustomEvent('workfort:deep-link', { detail: { path } }));
    flush();
  };
  /** Chooses an item of the row menu with this trigger label. */
  const menu = (label: string, value: string) => {
    const trigger = button(label);
    trigger
      .closest('void-dropdown-menu')!
      .querySelector(`void-dropdown-menu-item[value="${value}"]`)!
      .dispatchEvent(new CustomEvent('void-select', { bubbles: true, detail: { value } }));
    flush();
  };

  const CASES: [string, string, () => void][] = [
    ['Reset Agent One', '/hive/agents', () => menu('More actions for Agent One', 'reset')],
    ['Edit Team One default', '/hive/teams', () => click(button('Edit Team One default'))],
    ['Remove Team One default', '/hive/teams', () => menu('More actions for Team One', 'remove')],
    ['Add account', '/hive/accounts', () => click(button('Add account'))],
    ['Edit acct', '/hive/accounts', () => click(button('Edit acct'))],
    ['Models on acct', '/hive/accounts', () => menu('More actions for acct', 'models')],
    ['Delete acct', '/hive/accounts', () => menu('More actions for acct', 'delete')],
    ['Add preset', '/hive/presets', () => click(button('Add preset'))],
    ['Edit kimi', '/hive/presets', () => click(button('Edit kimi'))],
    ['Delete kimi', '/hive/presets', () => menu('More actions for kimi', 'delete')],
  ];

  it.each(CASES)('is busy while "%s" is open', async (_name, path, open) => {
    go(path);
    await vi.waitFor(open);
    expect(modals()).toHaveLength(1);
    expect(busy(el)).toBe('true');
    modals()[0].dispatchEvent(new CustomEvent('void-close', { cancelable: true }));
    flush();
    expect(modals()).toHaveLength(0);
    expect(busy(el)).toBeNull();
  });

  it('is busy while the inspector has unsaved changes only', async () => {
    click(button('Edit Agent One'));
    const inspector = modals()[0];
    expect(busy(el)).toBeNull();
    await vi.waitFor(() => expect(inspector.querySelector('form[aria-label="Profile of Agent One"]')).not.toBeNull());
    const preset = [...inspector.querySelectorAll('void-field')].find((f) => f.getAttribute('label') === 'Model preset')!;
    preset.querySelector('void-select')!.dispatchEvent(new CustomEvent('void-change', { detail: { value: 'kimi' } }));
    flush();
    expect(busy(el)).toBe('true');
    inspector.dispatchEvent(new CustomEvent('void-close', { cancelable: true }));
    flush();
    expect(modals()).toHaveLength(0);
    expect(busy(el)).toBeNull();
  });

  it('is busy while the bulk switch is open', () => {
    el.querySelector('void-table[aria-label="Agent profiles"]')!.dispatchEvent(
      new CustomEvent('void-change', { detail: { value: ['a1'] } }),
    );
    flush();
    click(button('Edit selected'));
    expect(busy(el)).toBe('true');
    click(button('Cancel', modals()[0]));
    expect(busy(el)).toBeNull();
  });

  it('stays busy until the last of several modals closes', async () => {
    go('/hive/accounts');
    await vi.waitFor(() => click(button('Edit acct')));
    menu('More actions for acct', 'delete');
    expect(modals()).toHaveLength(2);
    click(button('Cancel', modals()[0]));
    expect(busy(el)).toBe('true');
    click(button('Cancel', modals()[0]));
    expect(busy(el)).toBeNull();
  });

  it('stays busy after a failed save and clears after a successful one', async () => {
    failWrites = true;
    go('/hive/presets');
    await vi.waitFor(() => click(button('Edit kimi')));
    click(button('Save', modals()[0]));
    await vi.waitFor(() => expect(modals()[0].textContent).toContain('HTTP 500'));
    expect(busy(el)).toBe('true');
    failWrites = false;
    click(button('Save', modals()[0]));
    await vi.waitFor(() => expect(modals()).toHaveLength(0));
    expect(busy(el)).toBeNull();
  });

  it('is cleared by unmount and by a new mount', async () => {
    go('/hive/accounts');
    await vi.waitFor(() => click(button('Edit acct')));
    mount(el, { apiBase: '' });
    expect(busy(el)).toBeNull();
    el.setAttribute('data-wf-busy', 'true');
    unmount(el);
    expect(busy(el)).toBeNull();
  });

  it('is cleared by unmount while an editor is open', async () => {
    go('/hive/accounts');
    await vi.waitFor(() => click(button('Edit acct')));
    expect(busy(el)).toBe('true');
    unmount(el);
    expect(busy(el)).toBeNull();
  });
});
