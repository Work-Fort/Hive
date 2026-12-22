// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import { mount, unmount } from '../index';
import { driftView, needsReplacement, profileDrift } from './model';
import type { AgentRow } from './model';

const eff = (extra: Record<string, unknown> = {}) => ({
  account: 'one', account_kind: 'openai-compatible', runtime: 'adjutant-native', harness: 'openai-loop', provider: 'p',
  model: 'm2', settings: {}, profile_revision: 2, restart_requested_revision: 0, ...extra,
});
const acct = (name: string, runtime: string, harness: string) => ({ name, kind: 'k', runtime, harness, provider: 'p' });

describe('profileDrift', () => {
  const row = (effective: Record<string, unknown> | undefined, state?: string): AgentRow =>
    ({
      agent: { ID: 'a1', Name: 'One' },
      teamName: 't',
      category: 'other',
      editable: true,
      profile: { agent_id: 'a1', team_id: 't1', effective },
      replacements: state ? { available: true, replacements: [{ state }] } : undefined,
    }) as unknown as AgentRow;

  it('hides when in sync, unknown or replacing', () => {
    expect(profileDrift(row(eff()))).toBeUndefined();
    expect(profileDrift(row(eff({ applied_profile_revision: 2 })))).toBeUndefined();
    expect(profileDrift(row(eff({ applied_profile_revision: 3 })))).toBeUndefined();
    expect(profileDrift(row(undefined))).toBeUndefined();
    expect(profileDrift(row(eff({ applied_profile_revision: 1 }), 'draining'))).toBeUndefined();
  });

  it('tells a turn-boundary reload from a needed replacement', () => {
    expect(profileDrift(row(eff({ applied_profile_revision: 1 })))).toEqual({ kind: 'pending', applied: 1, target: 2 });
    expect(profileDrift(row(eff({ applied_profile_revision: 1, applied_runtime: 'adjutant-openai' }), 'applied'))?.kind).toBe('pending');
    expect(profileDrift(row(eff({ applied_profile_revision: 1, applied_runtime: 'adjutant-acp', applied_harness: 'agy' })))?.kind).toBe('replace');
  });

  it('shows a failed replacement of the saved profile as pending with its reason', () => {
    const r = (state: string, target_revision: number, error?: string): AgentRow =>
      ({
        ...row(eff({ applied_profile_revision: 1, applied_runtime: 'adjutant-acp', applied_harness: 'agy' })),
        replacements: { available: true, replacements: [{ state, target_revision, error }] },
      }) as unknown as AgentRow;
    const failed = profileDrift(r('failed', 2, 'image x is not on node "n1"'))!;
    expect(failed).toEqual({ kind: 'failed', applied: 1, target: 2, reason: 'image x is not on node "n1"' });
    expect(driftView(failed).badge).toBe('Pending rev 2');
    expect(driftView(failed).caption).toContain('image x is not on node');
    expect(driftView(failed).caption).toContain('retry');
    // An older replacement failed: this revision still needs one.
    expect(profileDrift(r('failed', 1))?.kind).toBe('replace');
    // Switched while asleep: applied, but not verified until it wakes.
    const asleep = profileDrift(r('applied', 2))!;
    expect(asleep.kind).toBe('asleep');
    expect(driftView(asleep).caption).toContain('next wake');
  });

  it('compares the ACP harness only when reported', () => {
    const acp = { runtime: 'adjutant-acp', harness: 'copilot' };
    expect(needsReplacement({ ...acp, applied_runtime: 'adjutant-acp', applied_harness: 'agy' })).toBe(true);
    expect(needsReplacement({ ...acp, applied_runtime: 'adjutant-acp' })).toBe(false);
    expect(needsReplacement({ ...acp })).toBe(false);
  });
});

describe('drift in the fleet, the inspector and the editor', () => {
  let el: HTMLElement;
  let profileReads: number;

  async function open(profiles: Record<string, unknown>, single: Record<string, unknown> = {}, vm = true) {
    profileReads = 0;
    const agents = Object.keys(profiles).map((id) => ({ ID: id, Name: id.toUpperCase(), TeamID: 't1', NexusVMID: vm ? `vm-${id}` : '' }));
    const responses: Record<string, unknown> = {
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': [{ ID: 't1', Name: 'Team' }],
      '/v1/agents': agents,
      '/v1/agent-profiles': Object.entries(profiles).map(([id, effective]) => ({
        agent_id: id, team_id: 't1', profile: { account: 'one', model: 'm2', settings: {} }, effective,
      })),
      '/v1/catalog/accounts': [acct('one', 'adjutant-native', 'openai-loop'), acct('acp', 'adjutant-acp', 'agy')],
    };
    vi.stubGlobal('fetch', async (url: string) => {
      if (url.includes('/replacements')) return new Response(JSON.stringify({ available: true, replacements: [] }));
      const id = /^\/v1\/agents\/(\w+)\/profile\?observe_applied=true$/.exec(url)?.[1];
      if (id) {
        profileReads++;
        return new Response(
          JSON.stringify({ agent_id: id, team_id: 't1', profile: { account: 'one', model: 'm2', settings: {} }, effective: single[id] ?? profiles[id] }),
        );
      }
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
  });

  const badge = (id: string) => el.querySelector(`tr[data-value="${id}"] void-badge[data-drift]`);
  const inspect = (id: string) => {
    el.querySelector<HTMLElement>(`tr[data-value="${id}"] td:nth-child(2)`)!.click();
    flush();
  };
  const drawer = () => el.querySelector('void-drawer');
  const driftRow = () => drawer()?.querySelector('void-row[data-drift]');

  it('badges drifting agents in the fleet list without asking their VMs', async () => {
    await open({
      a1: eff({ applied_profile_revision: 1, applied_runtime: 'adjutant-native', applied_harness: 'openai-loop' }),
      a2: eff({ applied_profile_revision: 1, applied_runtime: 'adjutant-acp', applied_harness: 'agy' }),
      a3: eff({ applied_profile_revision: 2 }),
      a4: eff(),
    });
    await vi.waitFor(() => expect(badge('a1')).not.toBeNull());
    expect(badge('a1')!.getAttribute('data-drift')).toBe('pending');
    expect(badge('a1')!.textContent?.trim()).toBe('Pending rev 2');
    expect(badge('a2')!.getAttribute('data-drift')).toBe('replace');
    expect(badge('a2')!.textContent?.trim()).toBe('Replace needed');
    expect(badge('a3')).toBeNull();
    expect(badge('a4')).toBeNull();
    expect(profileReads).toBe(0);
  });

  it('shows running and target revision in the inspector', async () => {
    await open({ a2: eff({ applied_profile_revision: 1, applied_runtime: 'adjutant-acp', applied_harness: 'agy' }) });
    inspect('a2');
    await vi.waitFor(() => expect(driftRow()).toBeTruthy());
    expect(driftRow()!.getAttribute('data-drift')).toBe('replace');
    expect(driftRow()!.textContent).toContain('rev 1 → rev 2');
    expect(driftRow()!.textContent).toContain('until it is replaced');
  });

  it('asks Hive once for an agent whose report is missing, and hides when in sync', async () => {
    await open({ a1: eff() }, { a1: eff({ applied_profile_revision: 1 }) });
    expect(badge('a1')).toBeNull();
    inspect('a1');
    await vi.waitFor(() => expect(driftRow()).toBeTruthy());
    expect(driftRow()!.getAttribute('data-drift')).toBe('pending');
    expect(driftRow()!.textContent).toContain('next turn');
    expect(profileReads).toBe(1);
  });

  it('hides in the inspector when in sync', async () => {
    await open({ a1: eff({ applied_profile_revision: 2 }) });
    inspect('a1');
    await vi.waitFor(() => expect(drawer()?.textContent).toContain('Project assignment'));
    expect(driftRow()).toBeFalsy();
    expect(profileReads).toBe(0);
  });

  it('says before saving that a runtime change restarts the agent on the new image', async () => {
    await open({ a1: eff({ applied_profile_revision: 2, applied_runtime: 'adjutant-native', applied_harness: 'openai-loop' }) });
    inspect('a1');
    const warning = () => drawer()?.querySelector('void-alert[data-staging-warning]');
    const accountField = () =>
      [...drawer()!.querySelectorAll('void-field')].find((x) => ['Account', 'Provider account'].includes(x.getAttribute('label') ?? ''));
    await vi.waitFor(() => expect(accountField()).toBeTruthy());
    expect(warning()).toBeFalsy();
    accountField()!.querySelector('void-select')!.dispatchEvent(new CustomEvent('void-change', { detail: { value: 'acp' } }));
    flush();
    await vi.waitFor(() => expect(warning()).toBeTruthy());
    expect(warning()!.textContent).toContain('adjutant-acp with agy');
    expect(warning()!.textContent).toContain('This changes the runtime');
    expect(warning()!.textContent).toContain('restarts on the new image after its current turn');
    const apply = [...drawer()!.querySelectorAll('void-checkbox')].find((c) => c.textContent?.includes('Apply immediately'))!;
    apply.dispatchEvent(new CustomEvent('void-change', { detail: { checked: true } }));
    flush();
    expect(warning()).toBeFalsy();
  });

  it('says a change without a VM of its own applies at the next start', async () => {
    await open({ a1: eff({ applied_profile_revision: 2, applied_runtime: 'adjutant-native', applied_harness: 'openai-loop' }) }, {}, false);
    inspect('a1');
    const warning = () => drawer()?.querySelector('void-alert[data-staging-warning]');
    const accountField = () =>
      [...drawer()!.querySelectorAll('void-field')].find((x) => ['Account', 'Provider account'].includes(x.getAttribute('label') ?? ''));
    await vi.waitFor(() => expect(accountField()).toBeTruthy());
    accountField()!.querySelector('void-select')!.dispatchEvent(new CustomEvent('void-change', { detail: { value: 'acp' } }));
    flush();
    await vi.waitFor(() => expect(warning()).toBeTruthy());
    expect(warning()!.textContent).toContain('next worker starts on the new image');
  });
});
