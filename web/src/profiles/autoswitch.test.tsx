// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import type { AgentProfile, ProfileInput, Rollout } from '../api';
import { mount, unmount } from '../index';
import { autoSwitchInput, moveEntry, routingOf } from './autoswitchform';

describe('auto switch helpers', () => {
  it('needs an account when on, and refuses duplicates', () => {
    expect(autoSwitchInput({ enabled: true, accounts: [] }).error).toMatch(/at least one/);
    expect(autoSwitchInput({ enabled: false, accounts: [] })).toEqual({ value: { enabled: false, accounts: [] } });
    expect(autoSwitchInput({ enabled: true, accounts: [{ account: 'a', model: '' }, { account: 'a', model: 'm' }] }).error).toMatch(/once/);
    expect(autoSwitchInput({ enabled: true, accounts: [{ account: 'a', model: '' }, { account: 'b', model: 'm' }] })).toEqual({
      value: { enabled: true, accounts: [{ account: 'a' }, { account: 'b', model: 'm' }] },
    });
  });

  it('moves entries and stays put at the ends', () => {
    expect(moveEntry(['a', 'b', 'c'], 2, -1)).toEqual(['a', 'c', 'b']);
    expect(moveEntry(['a', 'b', 'c'], 0, -1)).toEqual(['a', 'b', 'c']);
    expect(moveEntry(['a', 'b', 'c'], 2, 1)).toEqual(['a', 'b', 'c']);
  });

  it('keeps routing fields, never auto switch', () => {
    expect(routingOf({ settings: {}, canonical_model: 'c', allowed_accounts: ['x'], auto_switch: { enabled: true } })).toEqual({
      canonical_model: 'c',
      allowed_accounts: ['x'],
    });
  });
});

const acct = (name: string) => ({ name, kind: 'claude-code', runtime: 'adjutant-acp', harness: 'claude', provider: 'anthropic' });
const MODELS: Record<string, string[]> = { one: ['m1'], two: ['m2', 'm2-big'], three: ['m3'] };
const eff = { account: 'one', account_kind: 'claude-code', runtime: 'adjutant-acp', harness: 'claude', provider: 'anthropic', model: 'm1', settings: {}, profile_revision: 4, restart_requested_revision: 0, applied_profile_revision: 4 };

interface Opts {
  autoSwitch?: AgentProfile['profile'] extends infer P ? (P extends { auto_switch?: infer A } ? A : never) : never;
  manage?: boolean;
  lead?: boolean;
  rollout?: Rollout;
}

describe('auto switch in the agent inspector', () => {
  let el: HTMLElement;
  let puts: { url: string; body: ProfileInput }[];

  async function open(opts: Opts = {}) {
    puts = [];
    let profile: AgentProfile = {
      agent_id: 'a1',
      team_id: 't1',
      profile: { account: 'one', model: 'm1', settings: {}, canonical_model: 'claude-x', ...(opts.autoSwitch ? { auto_switch: opts.autoSwitch } : {}) },
      effective: eff,
    };
    const autoRollout: Rollout = {
      id: 'ro9', state: 'done', account: 'two', scope: 'auto', switched: 0, total: 1, created_at: '2026-12-22T10:00:00Z', updated_at: '2026-12-22T10:05:00Z',
      agents: [{ agent_id: 'a1', agent_name: 'One', action: 'switch', status: 'failed', reason: 'It did not come back; its old profile was given back.', to_model: 'm2', updated_at: '2026-12-22T10:05:00Z' }],
    };
    vi.stubGlobal('fetch', async (url: string, init: RequestInit = {}) => {
      const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });
      if (init.method === 'PUT') {
        const body = JSON.parse(init.body as string) as ProfileInput;
        puts.push({ url, body });
        // Like Hive: an auto switch change alone keeps the revision.
        profile = { ...profile, profile: { ...profile.profile!, ...body } };
        return json(profile);
      }
      if (url === '/v1/api-keys' || url === '/v1/agents/a1/permissions') return opts.manage === false ? json({ detail: 'no' }, 403) : json([]);
      if (url === '/v1/agents/me') return json(opts.lead ? { ID: 'lead1', Name: 'Lead' } : { ID: 'x', Name: 'x' });
      if (url === '/v1/agent-profiles') return json({}, 404);
      if (url === '/v1/agents/a1/profile' || url.startsWith('/v1/agents/a1/profile?')) return json(profile);
      const account = /accounts\/(\w+)\/models/.exec(url)?.[1];
      if (account) return json({ account, added: 0, models: (MODELS[account] ?? []).map((id) => ({ id })) });
      if (url === '/v1/auto-switch/agents') {
        return json({
          agents: [{ id: 'a1', name: 'One', account: 'one', model: 'm1', switching: false, accounts: [
            { account: 'two', model: 'm2', usable: true },
            { account: 'three', model: '', usable: false, reason: 'credential_ref is not mounted on the agent' },
          ] }],
        });
      }
      if (url.startsWith('/v1/account-rollouts?')) return json([{ ...autoRollout, agents: undefined }, { ...autoRollout, id: 'ro8', scope: 'agents' }]);
      if (url === '/v1/account-rollouts/ro9') return json(autoRollout);
      if (url === '/v1/account-rollouts/active') return opts.rollout ? json(opts.rollout) : json({ detail: 'none' }, 404);
      const responses: Record<string, unknown> = {
        '/v1/health': { status: 'healthy', checks: [] },
        '/v1/teams': [{ ID: 't1', Name: 'Team' }],
        '/v1/agents': [{ ID: 'a1', Name: 'One', TeamID: 't1', ...(opts.lead ? { LeadID: 'lead1' } : {}) }],
        '/v1/catalog/accounts': [acct('one'), acct('two'), acct('three')],
      };
      return json(responses[url] ?? []);
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/profiles' });
    const row = 'void-table[aria-label="Agent profiles"] tr[data-value="a1"]';
    await vi.waitFor(() => expect(el.querySelector(row)).not.toBeNull());
    el.querySelector<HTMLElement>(`${row} td:nth-child(2)`)!.click();
    flush();
    await vi.waitFor(() => expect(section()).not.toBeNull());
  }

  afterEach(() => {
    unmount(el);
    el.remove();
    vi.unstubAllGlobals();
  });

  const section = () => el.querySelector('void-section[aria-label="Automatic account switching"]');
  const toggle = () => section()!.querySelector<HTMLElement & { checked: boolean; disabled: boolean }>('void-switch')!;
  const listed = () => [...section()!.querySelectorAll('void-row[data-value]')].map((r) => r.getAttribute('data-value'));
  const button = (name: string) =>
    [...el.querySelectorAll('void-button')].find((b) => b.getAttribute('aria-label') === name || b.textContent?.trim() === name) as
      | (HTMLElement & { disabled: boolean })
      | undefined;
  const click = (name: string) => {
    button(name)!.dispatchEvent(new CustomEvent('void-click', { bubbles: true }));
    flush();
  };
  const add = (account: string) => {
    const f = [...section()!.querySelectorAll('void-field')].find((x) => x.getAttribute('label') === 'Add account')!;
    f.querySelector('void-select')!.dispatchEvent(new CustomEvent('void-change', { detail: { value: account } }));
    flush();
  };
  const setOn = (on: boolean) => {
    toggle().dispatchEvent(new CustomEvent('void-change', { detail: { checked: on } }));
    flush();
  };
  const chooseModel = (account: string, model: string) => {
    section()!.querySelector(`select[aria-label="Model on ${account}"]`)!.closest('void-select')!.dispatchEvent(new CustomEvent('void-change', { detail: { value: model } }));
    flush();
  };

  it('adds, orders, removes and saves the list without a restart', async () => {
    await open();
    expect(toggle().checked).toBe(false);
    setOn(true);
    add('three');
    add('two');
    add('one');
    expect(listed()).toEqual(['three', 'two', 'one']);
    click('Move two up');
    expect(listed()).toEqual(['two', 'three', 'one']);
    click('Move three down');
    expect(listed()).toEqual(['two', 'one', 'three']);
    click('Remove one');
    expect(listed()).toEqual(['two', 'three']);
    await vi.waitFor(() => expect(section()!.querySelectorAll('select[aria-label="Model on two"] option').length).toBe(3));
    chooseModel('two', 'm2-big');

    click('Save changes');
    await vi.waitFor(() => expect(puts.length).toBe(1));
    expect(puts[0].body).toEqual({
      account: 'one',
      model: 'm1',
      settings: {},
      canonical_model: 'claude-x',
      auto_switch: { enabled: true, accounts: [{ account: 'two', model: 'm2-big' }, { account: 'three' }] },
      apply_immediately: false,
    });
    // The setting is not a profile change: the revision stays, so no pending or replace badge.
    await vi.waitFor(() => expect(toggle().checked).toBe(true));
    expect(el.querySelector('void-drawer [data-drift]')).toBeNull();
    expect(el.querySelector('void-drawer')!.textContent).not.toMatch(/Pending rev|Replace needed/);
    await vi.waitFor(() => expect(button('Save changes')?.disabled).toBe(true));
  });

  it('refuses to save it on without an account', async () => {
    await open();
    setOn(true);
    click('Save changes');
    await vi.waitFor(() => expect(section()!.querySelector('void-field')!.getAttribute('error')).toMatch(/at least one/));
    expect(puts).toEqual([]);
  });

  it('leaves the setting out of a save that does not change it', async () => {
    await open({ autoSwitch: { enabled: true, accounts: [{ account: 'two' }] } });
    const field = [...el.querySelectorAll('void-drawer void-field')].find((x) => x.getAttribute('label') === 'Provider account')!;
    field.querySelector('void-select')!.dispatchEvent(new CustomEvent('void-change', { detail: { value: 'two' } }));
    flush();
    click('Save changes');
    await vi.waitFor(() => expect(puts.length).toBe(1));
    expect(puts[0].body).not.toHaveProperty('auto_switch');
  });

  it('shows whether each account can be used now and the last automatic rollout', async () => {
    await open({ autoSwitch: { enabled: true, accounts: [{ account: 'two', model: 'm2' }, { account: 'three' }] } });
    await vi.waitFor(() => expect(section()!.querySelectorAll('void-badge[data-usable]').length).toBe(2));
    const row = (a: string) => section()!.querySelector(`void-row[data-value="${a}"]`)!;
    expect(row('two').querySelector('void-badge')!.textContent?.trim()).toBe('Can switch now');
    expect(row('three').querySelector('void-badge')!.getAttribute('data-usable')).toBe('no');
    expect(row('three').textContent).toContain('credential_ref is not mounted');
    await vi.waitFor(() => expect(section()!.querySelector('void-row[data-last-auto-rollout="ro9"]')).not.toBeNull());
    const last = section()!.querySelector('void-row[data-last-auto-rollout]')!;
    expect(last.textContent).toContain('To two (m2)');
    expect(last.textContent).toContain('Failed');
    expect(last.textContent).toContain('its old profile was given back');
  });

  it('warns when the agent is on an account outside the list, and turns it off', async () => {
    await open({ autoSwitch: { enabled: true, accounts: [{ account: 'two' }] } });
    const notice = () => section()!.querySelector('void-alert[data-auto-switch-off-list]');
    await vi.waitFor(() => expect(notice()).not.toBeNull());
    expect(notice()!.textContent).toContain('one is not in the list');
    click('Turn off');
    expect(toggle().checked).toBe(false);
    expect(notice()).toBeNull();
    click('Save changes');
    await vi.waitFor(() => expect(puts.length).toBe(1));
    expect(puts[0].body.auto_switch).toEqual({ enabled: false, accounts: [{ account: 'two' }] });
  });

  it('adds the current account to the list from the warning', async () => {
    await open({ autoSwitch: { enabled: true, accounts: [{ account: 'two' }] } });
    await vi.waitFor(() => expect(button('Add one')).toBeDefined());
    click('Add one');
    expect(listed()).toEqual(['two', 'one']);
    expect(section()!.querySelector('void-alert[data-auto-switch-off-list]')).toBeNull();
  });

  it('warns about the account chosen in the editor before saving', async () => {
    await open({ autoSwitch: { enabled: true, accounts: [{ account: 'one' }] } });
    expect(section()!.querySelector('void-alert[data-auto-switch-off-list]')).toBeNull();
    const field = [...el.querySelectorAll('void-drawer void-field')].find((x) => x.getAttribute('label') === 'Provider account')!;
    field.querySelector('void-select')!.dispatchEvent(new CustomEvent('void-change', { detail: { value: 'three' } }));
    flush();
    await vi.waitFor(() => expect(section()!.querySelector('void-alert[data-auto-switch-off-list]')?.textContent).toContain('three is not in the list'));
  });

  it('is read only without agent:manage', async () => {
    await open({ manage: false, autoSwitch: { enabled: true, accounts: [{ account: 'two', model: 'm2' }] } });
    expect(toggle().checked).toBe(true);
    expect(toggle().disabled).toBe(true);
    expect(listed()).toEqual(['two']);
    expect(section()!.textContent).toContain('m2');
    expect(section()!.querySelector('void-field[label="Add account"]')).toBeNull();
    expect(button('Remove two')).toBeUndefined();
    expect(button('Move two up')).toBeUndefined();
  });

  it('is read only for a lead without agent:manage, who still edits the rest', async () => {
    await open({ manage: false, lead: true, autoSwitch: { enabled: false, accounts: [{ account: 'two' }] } });
    expect(el.querySelector('void-drawer void-combobox')).not.toBeNull();
    expect(toggle().disabled).toBe(true);
    expect(button('Remove two')).toBeUndefined();
  });

  it('shows an auto rollout as automatic, without controls the server refuses', async () => {
    const rollout: Rollout = {
      id: 'ro10', state: 'running', account: 'two', scope: 'auto', switched: 0, total: 1, created_at: '2026-12-22T10:00:00Z', updated_at: '2026-12-22T10:00:00Z',
      agents: [{ agent_id: 'a1', agent_name: 'One', action: 'switch', status: 'failed', reason: 'boom', updated_at: '2026-12-22T10:00:00Z' }],
    };
    await open({ rollout });
    const progress = () => el.querySelector('void-section[aria-label="Account rollout"]');
    await vi.waitFor(() => expect(progress()).not.toBeNull());
    expect(progress()!.getAttribute('data-rollout-scope')).toBe('auto');
    expect(progress()!.querySelector('void-badge[data-rollout-auto]')?.textContent?.trim()).toBe('Automatic');
    expect(progress()!.querySelector('h3')!.textContent).toContain('automatically');
    const labels = [...progress()!.querySelectorAll('void-button')].map((b) => b.textContent?.trim());
    for (const l of ['Pause', 'Resume', 'Cancel rollout', 'Skip and continue']) expect(labels).not.toContain(l);
  });
});
