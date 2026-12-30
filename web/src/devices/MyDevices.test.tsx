// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import { mount, unmount } from '../index';
import { type Call, button, click, closeModal, domain, fakeHive, menu, modals, type } from '../testing';
import { MAX_MATCHES, type Grantee, granteesOf, mergeGrants, searchGrantees } from './model';

const devices = [
  {
    owner: 'sub-1',
    kind: 'android',
    serial: 'R/1',
    grants: [
      { kind: 'agent', id: 'dev' },
      { kind: 'team', id: 'tm_1' },
    ],
  },
  { owner: 'sub-1', kind: 'usb', serial: 'A1', grants: [{ kind: 'agent', id: 'gone' }] },
];
const principals = [
  { kind: 'agent', principal: 'dev', display_name: 'Dev Agent' },
  { kind: 'agent', principal: 'qa', display_name: 'QA Agent' },
  ...Array.from({ length: 1500 }, (_, i) => ({ kind: 'agent', principal: `bot-${i}`, display_name: `Bot ${i}` })),
];
const teams = [
  { id: 'tm_1', slug: 'mobile', display_name: 'Mobile' },
  { id: 'tm_2', slug: 'qa', display_name: 'Quality' },
];
const DEVICE = '/v1/me/devices/android/R%2F1/grants';

describe('My devices', () => {
  let el: HTMLElement;

  function open(routes: Record<string, unknown> = {}) {
    const hive = fakeHive({
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/model-issues': { issues: [] },
      '/v1/me/devices/grants': { devices },
      '/v1/directory/principals?kind=agent': { etag: 'e', principals },
      '/v1/directory/teams': { etag: 'e', team_count: 2, teams },
      ...routes,
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/devices' });
    return hive;
  }

  afterEach(() => {
    unmount(el);
    el.remove();
    document.querySelectorAll('void-toast').forEach((t) => t.remove());
    vi.unstubAllGlobals();
  });

  const page = () => domain(el, 'devices');
  const rows = () => [...page().querySelectorAll('tbody tr')].map((r) => [...r.children].slice(0, 3).map((c) => c.textContent));
  const loaded = () => vi.waitFor(() => expect(rows()[0]?.[2]).toBe('Dev Agent, Mobile'));
  const drawer = () => modals(el)[0];
  const group = (label: string) =>
    [...(drawer().querySelector(`void-rows[aria-label="${label}"]`)?.querySelectorAll('void-row-text') ?? [])].map(
      (r) => r.firstElementChild?.textContent,
    );
  const chosen = () => group('Allowed agents and teams');
  const found = () => group('Search agents or teams');
  const search = (text: string) => type(drawer(), 'Allowed agents and teams', text);
  const saveDisabled = () => (button('Save', drawer()) as HTMLElement & { disabled: boolean }).disabled;

  it('lists the saved devices with the names of those allowed', async () => {
    open();
    await loaded();
    expect(rows()).toEqual([
      ['android', 'R/1', 'Dev Agent, Mobile'],
      // No longer in the directory: the ID stands in.
      ['usb', 'A1', 'gone'],
    ]);
    expect([...page().querySelectorAll('th')].map((h) => h.textContent)).toEqual(['Kind', 'Serial', 'Allowed', 'Actions']);
    expect(page().querySelector('void-section-head h2')?.textContent).toBe('My devices');
    expect(page().querySelector('void-section-head p')?.textContent).toBe('Devices you have allowed agents or teams to use.');
    const link = [...el.querySelectorAll('void-nav-links a')].find((a) => a.textContent === 'My devices');
    expect(link?.getAttribute('aria-current')).toBe('page');
    expect(link?.getAttribute('href')).toBe('/hive/devices');
  });

  it('says so when nothing is saved', async () => {
    open({ '/v1/me/devices/grants': {} });
    await vi.waitFor(() => expect(page().querySelector('void-empty h3')?.textContent).toBe('No saved device access'));
    expect(page().querySelector('void-empty p')?.textContent).toBe(
      'Add a device kind and serial to let specific agents or teams use it.',
    );
  });

  it('asks callers without a personal sign-in to sign in', async () => {
    open({ '/v1/me/devices/grants': { $status: 403, detail: 'permission denied' } });
    await vi.waitFor(() => expect(page().textContent).toContain('Sign in with your account to manage your devices.'));
    expect(page().querySelector('void-empty')).toBeNull();
    expect(() => button('Add device', page())).toThrow();
  });

  it('shows an error, not an empty list, when the devices cannot be read', async () => {
    open({ '/v1/me/devices/grants': { $status: 500, detail: 'boom' } });
    await vi.waitFor(() => expect(page().textContent).toContain('boom'));
    expect(page().querySelector('void-empty')).toBeNull();
  });

  it('edits who may use a device and saves the complete list', async () => {
    const hive = open();
    await loaded();
    click(button('Edit android R/1', page()));
    expect(drawer().querySelector('void-drawer-title')?.textContent).toBe('Edit device access');
    expect(chosen()).toEqual(['Dev Agent', 'Mobile']);
    expect(found()).toEqual([]);
    // An agent's ID and a team's slug.
    search('qa');
    expect(found()).toEqual(['QA Agent', 'Quality']);
    click(button('Add QA Agent', drawer()));
    expect(chosen()).toEqual(['Dev Agent', 'Mobile', 'QA Agent']);
    expect(found()).toEqual(['Quality']);
    search('quality');
    click(button('Add Quality', drawer()));
    click(button('Remove Dev Agent', drawer()));
    click(button('Save', drawer()));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    expect(hive.writes()).toEqual([
      {
        method: 'PUT',
        url: DEVICE,
        body: {
          grants: [
            { kind: 'team', id: 'tm_1' },
            { kind: 'agent', id: 'qa' },
            { kind: 'team', id: 'tm_2' },
          ],
        },
      },
    ]);
    await vi.waitFor(() => expect(document.body.textContent).toContain('Device access saved.'));
    expect(hive.calls.filter((c) => c.url === '/v1/me/devices/grants')).toHaveLength(2);
  });

  it('adds a device without dropping what it already has', async () => {
    const hive = open({ [`GET ${DEVICE}`]: devices[0] });
    await loaded();
    click(button('Add device', page()));
    expect(drawer().querySelector('void-drawer-title')?.textContent).toBe('Add device access');
    expect(saveDisabled()).toBe(true);
    type(drawer(), 'Device kind', ' android ');
    type(drawer(), 'Device serial', 'R/1');
    expect(saveDisabled()).toBe(true);
    search('qa agent');
    click(button('Add QA Agent', drawer()));
    expect(saveDisabled()).toBe(false);
    click(button('Save', drawer()));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    expect((hive.writes()[0] as Call).body).toEqual({
      grants: [
        { kind: 'agent', id: 'dev' },
        { kind: 'team', id: 'tm_1' },
        { kind: 'agent', id: 'qa' },
      ],
    });
  });

  it('keeps the drawer and its choices when saving fails', async () => {
    open({ [`PUT ${DEVICE}`]: { $status: 422, detail: 'too many grants' } });
    await loaded();
    click(button('Edit android R/1', page()));
    click(button('Save', drawer()));
    await vi.waitFor(() => expect(drawer().textContent).toContain('too many grants'));
    expect(chosen()).toEqual(['Dev Agent', 'Mobile']);
  });

  it('does not save on Enter in the search', async () => {
    const hive = open();
    await loaded();
    click(button('Edit android R/1', page()));
    const input = drawer().querySelector('void-input[type="search"]')!;
    const enter = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true });
    input.dispatchEvent(enter);
    flush();
    expect(enter.defaultPrevented).toBe(true);
    expect(hive.writes()).toEqual([]);
    closeModal(drawer());
    expect(modals(el)).toHaveLength(0);
  });

  it('still offers agents when the team list is refused', async () => {
    open({ '/v1/directory/teams': { $status: 403, detail: 'team:read required' } });
    await vi.waitFor(() => expect(rows()[0]?.[2]).toBe('Dev Agent, tm_1'));
    click(button('Edit android R/1', page()));
    expect(drawer().querySelector('void-alert[data-capability="team:read"]')).not.toBeNull();
    search('qa');
    expect(found()).toEqual(['QA Agent']);
  });

  it('removes all access after a confirmation', async () => {
    let removed = false;
    const hive = open({
      '/v1/me/devices/grants': () => ({ devices: removed ? [devices[1]] : devices }),
      [`DELETE ${DEVICE}`]: () => {
        removed = true;
        return undefined;
      },
    });
    await loaded();
    menu(page(), 'More actions for android R/1', 'remove-all');
    const dialog = modals(el)[0];
    expect(dialog.querySelector('void-dialog-title')?.textContent).toBe('Remove all access for android R/1?');
    expect(dialog.querySelector('void-dialog-description')?.textContent).toBe(
      'No agents or teams will be allowed to use this device until you grant access again.',
    );
    expect(hive.writes()).toEqual([]);
    click(button('Remove all', dialog));
    await vi.waitFor(() => expect(rows()).toEqual([['usb', 'A1', 'gone']]));
    expect(modals(el)).toHaveLength(0);
    expect(document.body.textContent).toContain('All access removed for android R/1.');
  });
});

describe('searchGrantees', () => {
  const all = granteesOf(principals as Parameters<typeof granteesOf>[0], teams);

  it('shows nothing before a search, and a bounded list after', () => {
    expect(searchGrantees(all, '  ', [])).toEqual([]);
    expect(searchGrantees(all, 'bot', [])).toHaveLength(MAX_MATCHES);
  });

  it('puts exact matches first, so every one can be reached', () => {
    expect(searchGrantees(all, 'bot 1', [])[0].id).toBe('bot-1');
    expect(searchGrantees(all, 'BOT-1499', []).map((g) => g.id)).toEqual(['bot-1499']);
  });

  it('leaves out the chosen ones, by kind and ID', () => {
    // The agent of the same ID stays.
    const team: Grantee = { kind: 'team', id: 'qa', name: 'qa' };
    expect(searchGrantees([...all, team], 'qa', [team]).map((g) => g.id)).toEqual(['qa', 'tm_2']);
  });

  it('merges without duplicates', () => {
    const add: Grantee[] = [
      { kind: 'agent', id: 'dev', name: 'Dev' },
      { kind: 'team', id: 'dev', name: 'Dev' },
    ];
    expect(mergeGrants([{ kind: 'agent', id: 'dev' }], add)).toEqual([
      { kind: 'agent', id: 'dev' },
      { kind: 'team', id: 'dev' },
    ]);
  });
});
