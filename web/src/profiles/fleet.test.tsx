// @vitest-environment happy-dom
// The Agents view at fleet scale: 500 agents, mostly on-demand workers.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import { mount, unmount } from '../index';
import { button, choose as pick, click, domain, fakeHive, menu } from '../testing';
import type { Agent, AgentProfile } from '../api';

const TEAMS = Array.from({ length: 5 }, (_, i) => ({ ID: `t${i}`, Name: `Team ${i}` }));
const ACCOUNTS = ['acct-a', 'acct-b', 'acct-c'].map((name, i) => ({
  name, kind: 'claude-acp', runtime: 'adjutant-acp', harness: 'claude-agent-acp', provider: i === 2 ? 'google' : 'anthropic',
  credential_ref: `${name}-key`,
}));

/** 10 leads and 10 project defaults with VMs, then 480 on-demand workers; every eighth worker holds a lease. */
function fleet(): Agent[] {
  const agents: Agent[] = [];
  const at = '2026-01-01T00:00:00Z';
  for (let i = 0; i < 10; i++) agents.push({ ID: `lead-${i}`, Name: `lead-${i}`, TeamID: `t${i % 5}`, NexusVMID: `vm-l${i}`, CreatedAt: at, UpdatedAt: at });
  for (let i = 0; i < 10; i++) agents.push({ ID: `proj${i}-dev`, Name: `proj${i}-dev`, TeamID: `t${i % 5}`, NexusVMID: `vm-p${i}`, Project: `proj${i}`, CreatedAt: at, UpdatedAt: at });
  for (let i = 0; i < 480; i++) {
    agents.push({
      ID: `worker-${i}`, Name: `worker-${i}`, TeamID: `t${i % 5}`, LeadID: `lead-${i % 10}`, CreatedAt: at, UpdatedAt: at,
      ...(i % 8 === 0 ? { CurrentWorkflowID: `wf_${i}`, AssignedRole: 'developer' } : {}),
    });
  }
  return agents;
}

const AGENTS = fleet();
const accountOf = (i: number) => ACCOUNTS[i % 3];
const PROFILES: AgentProfile[] = AGENTS.map((a, i) => {
  const acct = accountOf(i);
  const own = a.ID.startsWith('lead-');
  return {
    agent_id: a.ID,
    team_id: a.TeamID,
    team_default: { account: acct.name, model: `model-${acct.name}`, settings: {} },
    ...(own ? { profile: { account: acct.name, model: 'opus-own', settings: {}, ...(i === 0 ? { auto_switch: { enabled: true, accounts: [{ account: acct.name }] } } : {}) } } : {}),
    effective: {
      account: acct.name, account_kind: acct.kind, runtime: acct.runtime, harness: acct.harness, provider: acct.provider,
      model: own ? 'opus-own' : `model-${acct.name}`, credential_ref: acct.credential_ref, settings: {},
      profile_revision: 3, restart_requested_revision: 0,
    },
  };
});
const doc = (id: string) => ({ ID: id, Kind: 'role', Title: id, Content: `# ${id}`, RoleID: '', AgentID: '', CreatedAt: '', UpdatedAt: '' });

describe('agents at fleet scale', () => {
  let el: HTMLElement;
  let hive: ReturnType<typeof fakeHive>;

  beforeEach(async () => {
    const routes: Record<string, unknown> = {
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': TEAMS,
      '/v1/agents': AGENTS,
      '/v1/agent-profiles': PROFILES,
      '/v1/catalog/accounts': ACCOUNTS,
      '/v1/agents/lead-0/provisioning': {
        agent: { id: 'lead-0', name: 'lead-0', team_id: 't0' },
        base_prompts: [
          { id: 'bp_1', name: 'bounded', priority: 1, content: 'Be **bounded**.' },
          { id: 'bp_2', name: 'neon', priority: 2, content: 'Be terse.' },
        ],
        roles: [{ priority: 0, chain: [{ role: 'team-lead', documents: [doc('d1'), doc('d2'), doc('d3')] }, { role: 'kazatronics-agent', documents: [doc('d4'), doc('d5'), doc('d6'), doc('d7'), doc('d8')] }] }],
        org_memory: [doc('m1')],
        team_memory: [doc('m2'), doc('m3')],
        memory: [doc('m4'), doc('m5'), doc('m6')],
      },
    };
    for (const a of AGENTS) {
      if (a.NexusVMID) routes[`/v1/agents/${a.ID}/replacements?limit=1`] = { available: true, replacements: [] };
    }
    PROFILES.forEach((p) => (routes[`PUT /v1/agents/${p.agent_id}/profile`] = p));
    hive = fakeHive(routes);
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/agents' });
    await vi.waitFor(() => expect(status()).toBe('Showing 1 to 50 of 500 agents'), { timeout: 5000 });
  });

  afterEach(() => {
    unmount(el);
    el.remove();
  });

  const page = () => domain(el, 'agents');
  const status = () => el.querySelector('void-page[data-domain="agents"] p[role="status"]')?.textContent?.trim();
  const rows = () => [...page().querySelectorAll('void-table[aria-label="Agent profiles"] tbody tr')];
  const select = (first: string) => [...page().querySelectorAll('void-select')].find((s) => s.querySelector('option')?.textContent === first)!;
  const choose = (first: string, value: string) => {
    select(first).dispatchEvent(new CustomEvent('void-change', { detail: { value } }));
    flush();
  };
  const segment = (label: string, value: string) => {
    page().querySelector(`void-segmented-control[aria-label="${label}"]`)!.dispatchEvent(new CustomEvent('void-change', { detail: { value } }));
    flush();
  };
  const search = (text: string) => {
    page().querySelector('void-toolbar[aria-label="Agent filters"] void-input')!.dispatchEvent(new CustomEvent('void-input', { detail: { value: text } }));
    flush();
  };
  const clearAll = () => click(button('Clear all', page()));
  const count = (pred: (a: Agent, i: number) => boolean) => AGENTS.filter(pred).length;
  const figure = (root: ParentNode, label: string) =>
    [...root.querySelectorAll('void-figure')].find((f) => f.querySelector('[data-void-type="label"]')?.textContent === label)!;
  const reads = (pattern: RegExp) => hive.calls.filter((c) => c.method === 'GET' && pattern.test(c.url));

  it('loads every profile in one request and renders one page', async () => {
    expect(reads(/^\/v1\/agent-profiles$/)).toHaveLength(1);
    expect(reads(/^\/v1\/agents\/[^/]+\/profile$/)).toHaveLength(0);
    expect(rows()).toHaveLength(50);
    // Only the persistent agents in view have their replacement status read, after the list rendered.
    await vi.waitFor(() => expect(reads(/\/replacements\?limit=1$/)).toHaveLength(20));
    expect(reads(/worker-\d+\/replacements/)).toHaveLength(0);

    const fleetFigure = figure(page(), 'Fleet');
    expect(fleetFigure.querySelector('[data-void-type="value"]')!.textContent).toBe('500 agents');
    expect(fleetFigure.textContent).toContain('10 leads · 480 on-demand · 20 persistent');
    expect(figure(page(), 'Worker capacity').textContent).toContain('60 leased · 440 available');
    expect(figure(page(), 'Profile overrides').querySelector('[data-void-type="value"]')!.textContent).toBe('10 agents');
  });

  it('pages with a page size and resets to the first page on a filter change', () => {
    choose('25', '100');
    expect(rows()).toHaveLength(100);
    expect(status()).toBe('Showing 1 to 100 of 500 agents');
    page().querySelector('void-pagination')!.dispatchEvent(new CustomEvent('void-change', { detail: { value: 3 } }));
    flush();
    expect(status()).toBe('Showing 201 to 300 of 500 agents');
    choose('All teams', 't1');
    const inTeam = count((a) => a.TeamID === 't1');
    expect(status()).toBe(`Showing 1 to ${inTeam} of ${inTeam} agents (filtered from 500)`);
  });

  it('filters by team, account, search and lifecycle, with removable chips', () => {
    choose('All teams', 't2');
    choose('All accounts', 'acct-b');
    const both = count((a, i) => a.TeamID === 't2' && accountOf(i).name === 'acct-b');
    expect(status()).toBe(`Showing 1 to ${both} of ${both} agents (filtered from 500)`);
    const chips = [...page().querySelectorAll('void-toolbar[aria-label="Active filters"] void-tag')].map((t) => t.textContent?.trim());
    expect(chips).toEqual(['Team: Team 2', 'Account: acct-b']);

    // Removing a chip drops its filter only.
    page().querySelector('void-toolbar[aria-label="Active filters"] void-tag')!.dispatchEvent(new CustomEvent('void-remove'));
    flush();
    const onB = count((_a, i) => accountOf(i).name === 'acct-b');
    expect(status()).toBe(`Showing 1 to 50 of ${onB} agents (filtered from 500)`);
    clearAll();
    expect(status()).toBe('Showing 1 to 50 of 500 agents');

    search('worker-42');
    expect(rows().map((r) => r.getAttribute('data-value')).sort()).toEqual(
      AGENTS.filter((a) => a.ID.includes('worker-42')).map((a) => a.ID).sort(),
    );
    search('acct-c-key');
    expect(status()).toContain(`of ${count((_a, i) => accountOf(i).name === 'acct-c')} agents`);
    clearAll();

    pick(page(), 'Lifecycle', 'ondemand');
    expect(status()).toBe('Showing 1 to 50 of 480 agents (filtered from 500)');
    pick(page(), 'Lifecycle', 'active');
    expect(status()).toBe('Showing 1 to 50 of 60 agents (filtered from 500)');
    expect(rows()[0].textContent).toContain('Leased');
    pick(page(), 'Lifecycle', 'lead');
    expect(status()).toBe('Showing 1 to 10 of 10 agents (filtered from 500)');
  });

  it('narrows further in the Filters popover and counts its filters', () => {
    const trigger = button('Filters', page());
    expect(trigger.querySelector('void-badge')).toBeNull();
    segment('Persistence', 'persistent');
    expect(status()).toBe('Showing 1 to 20 of 20 agents (filtered from 500)');
    expect(trigger.querySelector('void-badge')?.textContent?.trim()).toBe('1');
    choose('All providers', 'google');
    expect(trigger.querySelector('void-badge')?.textContent?.trim()).toBe('2');
    const google = AGENTS.filter((a, i) => a.NexusVMID && accountOf(i).provider === 'google').length;
    expect(status()).toBe(`Showing 1 to ${google} of ${google} agents (filtered from 500)`);
    clearAll();
    expect(trigger.querySelector('void-badge')).toBeNull();
  });

  it('jumps from an account to its agents', async () => {
    window.dispatchEvent(new CustomEvent('workfort:deep-link', { detail: { path: '/hive/accounts' } }));
    flush();
    await vi.waitFor(() => click(button('Show agents on acct-c', domain(el, 'accounts'))));
    expect(el.querySelector('void-page[data-domain]:not([hidden])')?.getAttribute('data-domain')).toBe('agents');
    const onC = count((_a, i) => accountOf(i).name === 'acct-c');
    expect(status()).toBe(`Showing 1 to 50 of ${onC} agents (filtered from 500)`);
  });

  it('inspects an agent in the wide drawer with its stat strip', async () => {
    rows()
      .find((r) => r.getAttribute('data-value') === 'lead-0')!
      .querySelector('td:nth-child(2)')!
      .dispatchEvent(new MouseEvent('click', { bubbles: true }));
    flush();
    const drawer = el.querySelector('void-drawer[size="lg"]')!;
    expect(drawer).not.toBeNull();
    expect(drawer.querySelector('void-drawer-title')!.textContent).toBe('lead-0');
    expect(rows().find((r) => r.getAttribute('aria-current') === 'true')?.getAttribute('data-value')).toBe('lead-0');

    const strip = drawer.querySelector('void-figures[columns="3"]')!;
    expect(figure(strip, 'Effective model').textContent).toContain('opus-own');
    expect(figure(strip, 'Effective model').textContent).toContain('agent override');
    await vi.waitFor(() => expect(figure(strip, 'Prompt layers').querySelector('[data-void-type="value"]')!.textContent).toBe('2 base + 8 role'));
    expect(figure(strip, 'Prompt layers').textContent).toContain('kazatronics-agent → team-lead');
    expect(figure(strip, 'Hydrated memory').querySelector('[data-void-type="value"]')!.textContent).toBe('6 docs');
    expect(figure(strip, 'Hydrated memory').textContent).toContain('1 org · 2 team · 0 proj · 3 agent');

    // The prompts render as Markdown, not as raw text.
    drawer.querySelector('void-tabs')!.dispatchEvent(new CustomEvent('void-change', { detail: { value: 'roles' } }));
    flush();
    expect(drawer.querySelector('void-prose strong')?.textContent).toBe('bounded');
    expect(drawer.querySelector('void-breadcrumbs')!.textContent).toContain('kazatronics-agent');
  });

  it('turns auto switch on for every agent of an account that has it off', async () => {
    const badge = (id: string) => rows().find((r) => r.getAttribute('data-value') === id)!.querySelector('[data-auto-switch-state]')!.getAttribute('data-auto-switch-state');
    expect(badge('lead-0')).toBe('on');
    expect(badge('lead-1')).toBe('off');
    choose('Auto switch: All', 'on');
    expect(status()).toBe('Showing 1 to 1 of 1 agent (filtered from 500)');
    choose('Auto switch: All', 'off');
    choose('All accounts', 'acct-a');
    const matching = AGENTS.filter((_a, i) => accountOf(i).name === 'acct-a' && i !== 0);
    expect(status()).toBe(`Showing 1 to 50 of ${matching.length} agents (filtered from 500)`);
    const chips = [...page().querySelectorAll('void-toolbar[aria-label="Active filters"] void-tag')].map((t) => t.textContent?.trim());
    expect(chips).toEqual(['Account: acct-a', 'Auto switch: Off']);

    page().querySelector('void-table[aria-label="Agent profiles"]')!.dispatchEvent(new CustomEvent('void-change', { detail: { value: [matching[0].ID] } }));
    flush();
    menu(page().querySelector('void-toolbar[aria-label="Selected agents"]')!, 'More actions', 'all');
    click(button('Edit selected', page()));
    const drawer = el.querySelector('void-drawer')!;
    expect(drawer.querySelector('void-drawer-description')!.textContent).toContain(`and ${matching.length - 20} more`);
    drawer.querySelector('void-segmented-control[aria-label="What to change"]')!.dispatchEvent(new CustomEvent('void-change', { detail: { value: 'auto_switch' } }));
    flush();
    pick(drawer, 'Add account', 'acct-b');
    click(button(`Save auto switch for ${matching.length} agents`, drawer));
    const puts = () => hive.writes().filter((c) => c.method === 'PUT');
    await vi.waitFor(() => expect(puts()).toHaveLength(matching.length), { timeout: 5000 });
    const auto_switch = { enabled: true, accounts: [{ account: 'acct-a' }, { account: 'acct-b' }] };
    expect(new Set(puts().map((c) => c.url))).toEqual(new Set(matching.map((a) => `/v1/agents/${a.ID}/profile`)));
    for (const c of puts()) {
      const own = c.url.includes('/lead-') ? { account: 'acct-a', model: 'opus-own' } : {};
      expect(c.body).toEqual({ ...own, settings: {}, auto_switch, apply_immediately: false });
    }
  });
});
