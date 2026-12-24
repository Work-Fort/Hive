// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import { mount, unmount } from '../index';
import { button, click, closeModal, fakeHive, modals, type } from '../testing';
import { teamChanges } from './TeamDetailsDialog';

const alpha = { ID: 't1', Name: 'Alpha', Slug: 'alpha', DisplayName: 'Alpha Squad', SharkfinHandle: 'alpha', CreatedAt: '', UpdatedAt: '' };
const beta = { ID: 't2', Name: 'Beta', Slug: 'beta', DisplayName: '', CreatedAt: '', UpdatedAt: '' };

describe('team details', () => {
  let el: HTMLElement;

  function open(opts: { manage: string[]; patch?: unknown }) {
    let teams = [alpha, beta];
    const hive = fakeHive({
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': () => teams,
      '/v1/model-issues': { issues: [] },
      'POST /v1/authz/check': (c: { body: { capability: string; resource?: { team?: string } } }) => ({
        allowed: c.body.capability === 'team:manage' && opts.manage.includes(c.body.resource?.team ?? ''),
      }),
      'PATCH /v1/teams/t1': (c: { body: Record<string, string> }) => {
        if (opts.patch) return opts.patch;
        const next = { ...alpha };
        if (c.body.name !== undefined) next.Name = c.body.name;
        if (c.body.display_name !== undefined) next.DisplayName = c.body.display_name;
        if (c.body.sharkfin_handle !== undefined) next.SharkfinHandle = c.body.sharkfin_handle;
        teams = [next, beta];
        return next;
      },
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/teams' });
    return hive;
  }

  afterEach(() => {
    unmount(el);
    el.remove();
    vi.unstubAllGlobals();
  });

  const row = (name: string) =>
    [...el.querySelectorAll('void-table[aria-label="Team defaults"] tbody tr')].find((r) => r.querySelector('strong')?.textContent === name);
  const menuHas = (team: string, value: string) =>
    !!button(`More actions for ${team}`, el).closest('void-dropdown-menu')!.querySelector(`void-dropdown-menu-item[value="${value}"]`);
  const choose = (team: string, value: string) => {
    button(`More actions for ${team}`, el)
      .closest('void-dropdown-menu')!
      .querySelector(`void-dropdown-menu-item[value="${value}"]`)!
      .dispatchEvent(new CustomEvent('void-select', { bubbles: true, detail: { value } }));
    flush();
  };
  const dialog = () => modals(el).find((m) => m.getAttribute('aria-label') === 'Edit Alpha')!;
  const save = () => click(button('Save', dialog()));

  it('shows display name, name, slug and handle', async () => {
    open({ manage: [] });
    await vi.waitFor(() => expect(row('Alpha Squad')).toBeTruthy());
    const caption = row('Alpha Squad')!.querySelector('[data-team-details]')!.textContent;
    expect(caption).toContain('Alpha');
    expect(caption).toContain('alpha');
    expect(caption).toContain('@alpha');
    // Without a display name the name is shown, and no handle.
    const b = row('Beta')!.querySelector('[data-team-details]')!.textContent!;
    expect(b).toContain('beta');
    expect(b).not.toContain('@');
  });

  it('offers editing only on teams the user may manage', async () => {
    const hive = open({ manage: ['t1'] });
    await vi.waitFor(() => expect(menuHas('Alpha', 'details')).toBe(true));
    expect(menuHas('Beta', 'details')).toBe(false);
    expect(hive.calls.some((c) => c.url === '/v1/authz/check' && JSON.stringify(c.body).includes('"team":"t2"'))).toBe(true);
  });

  it('sends only the changed fields and reloads the teams', async () => {
    const hive = open({ manage: ['t1'] });
    await vi.waitFor(() => expect(menuHas('Alpha', 'details')).toBe(true));
    choose('Alpha', 'details');
    expect(dialog().querySelector('[data-team-slug]')!.textContent).toContain('alpha');
    expect(button('Save', dialog()).hasAttribute('disabled')).toBe(true);
    type(dialog(), 'Name', 'Alpha Team');
    save();
    await vi.waitFor(() => expect(hive.writes()).toHaveLength(1));
    expect(hive.writes()[0]).toMatchObject({ method: 'PATCH', url: '/v1/teams/t1', body: { name: 'Alpha Team' } });
    await vi.waitFor(() => expect(dialog()).toBeUndefined());
    await vi.waitFor(() => expect(row('Alpha Squad')!.querySelector('[data-team-details]')!.textContent).toContain('Alpha Team'));
  });

  it('clears the Sharkfin handle with an empty value', async () => {
    const hive = open({ manage: ['t1'] });
    await vi.waitFor(() => expect(menuHas('Alpha', 'details')).toBe(true));
    choose('Alpha', 'details');
    type(dialog(), 'Sharkfin handle', '');
    save();
    await vi.waitFor(() => expect(hive.writes()).toHaveLength(1));
    expect(hive.writes()[0].body).toEqual({ sharkfin_handle: '' });
  });

  it('requires a name', async () => {
    const hive = open({ manage: ['t1'] });
    await vi.waitFor(() => expect(menuHas('Alpha', 'details')).toBe(true));
    choose('Alpha', 'details');
    type(dialog(), 'Name', '  ');
    expect(dialog().querySelector('void-field[label="Name"]')!.getAttribute('error')).toBe('Enter a name.');
    expect(button('Save', dialog()).hasAttribute('disabled')).toBe(true);
    save();
    expect(hive.writes()).toHaveLength(0);
  });

  it('shows a refusal inline and keeps the dialog open', async () => {
    open({ manage: ['t1'], patch: { $status: 409, status: 409, detail: 'sharkfin handle "beta" is taken' } });
    await vi.waitFor(() => expect(menuHas('Alpha', 'details')).toBe(true));
    choose('Alpha', 'details');
    type(dialog(), 'Sharkfin handle', 'beta');
    save();
    await vi.waitFor(() => expect(dialog().querySelector('void-alert')?.textContent).toContain('is taken'));
    expect(dialog()).toBeTruthy();
    closeModal(dialog());
    expect(dialog()).toBeUndefined();
  });
});

describe('teamChanges', () => {
  it('trims, drops a leading @ and leaves unchanged fields out', () => {
    expect(teamChanges(alpha, { name: ' Alpha ', display: 'Alpha Squad', handle: '@alpha' })).toEqual({});
    expect(teamChanges(beta, { name: 'Beta', display: 'B', handle: '@bee' })).toEqual({ display_name: 'B', sharkfin_handle: 'bee' });
  });
});
