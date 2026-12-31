// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { mount, unmount } from '../index';
import type { KeeperSettings, RuntimeEnv } from '../api';
import { type Call, button, click, fakeHive, fieldAttr, modals, type as typeIn } from '../testing';

let el: HTMLElement;
let hive: ReturnType<typeof fakeHive>;

beforeEach(() => {
  el = document.createElement('div');
  document.body.append(el);
});

afterEach(() => {
  unmount(el);
  el.remove();
  vi.unstubAllGlobals();
});

function open(route: string, routes: Record<string, unknown>) {
  hive = fakeHive({ '/v1/health': { status: 'healthy', checks: [] }, ...routes });
  mount(el, { apiBase: '', route });
}

/** Every view offered. */
const tabs = () =>
  [...el.querySelectorAll('void-tabs-list[aria-label="Accounts & Models"] void-tabs-trigger')].map((t) => t.getAttribute('value'));

describe('runtime environment', () => {
  let entries: RuntimeEnv[];
  const table = () => el.querySelector('void-table[aria-label="Runtime environment"]');
  const drawer = () => modals(el)[0];

  async function openEnv(routes: Record<string, unknown> = {}) {
    open('/hive/runtime-env', { '/v1/runtime-env': () => (entries.length > 0 ? { runtimes: entries } : {}), ...routes });
    await vi.waitFor(() => button('Add runtime', el));
  }
  const put = (runtime: string) => ({
    [`PUT /v1/runtime-env/${runtime}`]: ({ body }: Call) => {
      const saved = { runtime, ...(body as { env: Record<string, string> }) };
      entries = [...entries.filter((e) => e.runtime !== runtime), saved];
      return saved;
    },
  });

  beforeEach(() => {
    entries = [{ runtime: 'adjutant-acp', env: { MODE: 'fast', LOG_LEVEL: 'info' } }];
  });

  it('lists the variables of each runtime by name', async () => {
    entries.push({ runtime: 'adjutant-native' });
    await openEnv();
    await vi.waitFor(() => expect(table()?.textContent).toContain('LOG_LEVEL=info'));
    expect([...table()!.querySelectorAll('[data-void-type="code"]')].map((c) => c.textContent)).toEqual(['LOG_LEVEL=info', 'MODE=fast']);
    expect(table()?.textContent).toContain('adjutant-native');
    expect(el.textContent).toContain('Non-secret environment variables passed to agent VMs for each runtime.');
  });

  it('adds a runtime from the empty state', async () => {
    entries = [];
    await openEnv(put('adjutant-acp'));
    await vi.waitFor(() => expect(el.textContent).toContain('No runtime environment variables'));
    click(button('Add runtime', el));
    click(button('Save', drawer()));
    expect(fieldAttr(drawer(), 'Runtime', 'error')).toBe('Required.');
    typeIn(drawer(), 'Runtime', 'adjutant-acp');
    typeIn(drawer(), 'Value', 'info');
    click(button('Save', drawer()));
    expect(fieldAttr(drawer(), 'Key', 'error')).toBe('Required.');
    typeIn(drawer(), 'Key', 'LOG_LEVEL');
    click(button('Save', drawer()));
    await vi.waitFor(() => expect(table()?.textContent).toContain('LOG_LEVEL=info'));
    expect(hive.writes()).toEqual([{ method: 'PUT', url: '/v1/runtime-env/adjutant-acp', body: { env: { LOG_LEVEL: 'info' } } }]);
  });

  it('keeps the variables of a runtime that is already listed when adding', async () => {
    await openEnv({ 'PUT /v1/runtime-env/Adjutant-ACP': {} });
    await vi.waitFor(() => expect(table()).toBeTruthy());
    click(button('Add runtime', el));
    typeIn(drawer(), 'Runtime', 'Adjutant-ACP');
    typeIn(drawer(), 'Key', 'MODE');
    typeIn(drawer(), 'Value', 'slow');
    click(button('Save', drawer()));
    await vi.waitFor(() => expect(hive.writes()).toHaveLength(1));
    expect(hive.writes()[0].body).toEqual({ env: { LOG_LEVEL: 'info', MODE: 'slow' } });
  });

  it('replaces the variables when editing', async () => {
    await openEnv(put('adjutant-acp'));
    await vi.waitFor(() => expect(table()).toBeTruthy());
    click(button('Edit adjutant-acp', el));
    click(button('Remove', drawer())); // LOG_LEVEL, the first
    click(button('Add variable', drawer()));
    const added = [...drawer().querySelectorAll('[data-variable]')].at(-1)!;
    typeIn(added, 'Key', 'REGION');
    typeIn(added, 'Value', 'a=b');
    click(button('Save', drawer()));
    await vi.waitFor(() => expect(table()?.textContent).toContain('REGION=a=b'));
    expect(hive.writes()[0].body).toEqual({ env: { MODE: 'fast', REGION: 'a=b' } });
  });

  it('shows why a variable was refused', async () => {
    await openEnv({ 'PUT /v1/runtime-env/adjutant-acp': { $status: 422, detail: 'API_KEY looks like the name of a secret' } });
    await vi.waitFor(() => expect(table()).toBeTruthy());
    click(button('Edit adjutant-acp', el));
    click(button('Save', drawer()));
    await vi.waitFor(() => expect(drawer().textContent).toContain('looks like the name of a secret'));
  });

  it('removes a runtime after a confirmation', async () => {
    await openEnv({
      'DELETE /v1/runtime-env/adjutant-acp': () => {
        entries = [];
      },
    });
    await vi.waitFor(() => expect(table()).toBeTruthy());
    click(button('Remove adjutant-acp', el));
    expect(modals(el)[0].textContent).toContain('Remove environment for adjutant-acp?');
    expect(modals(el)[0].textContent).toContain('VMs for adjutant-acp will no longer receive these variables.');
    expect(hive.writes()).toEqual([]);
    click(button('Remove', modals(el)[0]));
    await vi.waitFor(() => expect(el.textContent).toContain('No runtime environment variables'));
  });
});

describe('default keepers', () => {
  let keepers: KeeperSettings;
  const routes = () => ({
    '/v1/settings/keepers': () => keepers,
    'PUT /v1/settings/keepers': ({ body }: Call) => (keepers = { ...keepers, ...(body as KeeperSettings) }),
  });

  beforeEach(() => {
    keepers = { default_keeper: 'keeper-1' };
  });

  it('saves only the changed keeper', async () => {
    open('/hive/keepers', routes());
    await vi.waitFor(() => button('Save', el));
    expect(button('Save', el).hasAttribute('disabled')).toBe(true);
    typeIn(el, 'Suggested login keeper', ' login-1 ');
    click(button('Save', el));
    await vi.waitFor(() => expect(hive.writes()).toEqual([{ method: 'PUT', url: '/v1/settings/keepers', body: { default_login_keeper: 'login-1' } }]));
  });

  it('clears a keeper', async () => {
    open('/hive/keepers', routes());
    await vi.waitFor(() => button('Save', el));
    typeIn(el, 'Default ChatGPT keeper', '');
    click(button('Save', el));
    await vi.waitFor(() => expect(hive.writes()[0]?.body).toEqual({ default_keeper: '' }));
  });

  it('shows why a keeper was refused', async () => {
    open('/hive/keepers', { ...routes(), 'PUT /v1/settings/keepers': { $status: 422, detail: 'default_keeper must be printable' } });
    await vi.waitFor(() => button('Save', el));
    typeIn(el, 'Default ChatGPT keeper', 'two words');
    click(button('Save', el));
    await vi.waitFor(() => expect(el.textContent).toContain('default_keeper must be printable'));
  });

  it('is offered to holders of policy:manage only', async () => {
    open('/hive/accounts', routes());
    await vi.waitFor(() => expect(tabs()).toContain('keepers'));
    unmount(el);
    open('/hive/accounts', { '/v1/settings/keepers': { $status: 403, detail: 'policy:manage required' } });
    await vi.waitFor(() => expect(hive.calls.some((c) => c.url === '/v1/settings/keepers')).toBe(true));
    await new Promise((r) => setTimeout(r));
    expect(tabs()).toEqual(['accounts', 'presets', 'images', 'tool-sets', 'runtime-env']);
  });
});
