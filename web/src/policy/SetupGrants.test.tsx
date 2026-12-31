// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import type { SetupGrant, SetupGrantRule } from '../api';
import { mount, unmount } from '../index';
import { type Call, button, choose, click, domain, fakeHive, type } from '../testing';

const BASE = '/v1/policy/setup-grants';
const PREVIEW = 'provisioning:delegate_preview';
const CREATE = 'provisioning:delegate_project_create';
const CLEANUP = 'provisioning:delegate_agent_cleanup';
const AT = '2026-01-01T00:00:00Z';

const rule = (operation: string, state: string, more: Partial<SetupGrantRule> = {}): SetupGrantRule => ({
  service_principal: 'service-flow', operation, state: `SETUP_GRANT_RULE_STATE_${state}`, cutoff: { opt_in_after_seq: '41' }, ...more,
});
const grant = (team_id: string, more: Partial<SetupGrant> = {}): SetupGrant => ({
  service_principal: 'service-flow', operation: PREVIEW, team_id, state: 'SETUP_GRANT_STATE_ACTIVE', issued_at: AT, ...more,
});

describe('TestPolicySetupGrantsMFE', () => {
  let el: HTMLElement;
  let revision: string;

  const open = (routes: Record<string, unknown> = {}, route = '/hive/policy') => {
    window.history.replaceState(null, '', route);
    const hive = fakeHive({
      '/v1/teams': [{ ID: 't1', Name: 'Platform' }, { ID: 't2', Name: 'Studio' }],
      'POST /v1/authz/check': ({ body }: Call) => ({ allowed: (body as { capability: string }).capability === 'policy:manage' }),
      [`${BASE}/rules`]: () => ({
        rules: [rule(PREVIEW, 'ENABLED', { active_grant_count: 2 }), rule(CREATE, 'DISABLED'), rule(CLEANUP, 'SUSPENDED')],
        operations: [PREVIEW, CREATE, CLEANUP],
        revision,
      }),
      [`${BASE}/grants`]: { grants: [grant('t1'), grant('gone')] },
      ...routes,
    });
    mount(el, { apiBase: '', route });
    return hive;
  };
  const page = () => domain(el, 'policy');
  const section = (label: string) => page().querySelector(`void-section[aria-label="${label}"]`)!;
  const rows = (label: string) => [...section(label).querySelectorAll('tbody tr')].map((r) => [...r.children].map((c) => c.textContent?.trim()));
  const loaded = () => vi.waitFor(() => expect(rows('Issued grants').length).toBeGreaterThan(0));
  const dialog = () => el.querySelector('void-dialog')!;
  const drawer = () => el.querySelector('void-drawer')!;
  const check = (root: ParentNode, box: string, checked = true) => {
    const found = [...root.querySelectorAll('void-checkbox')].find((c) => c.textContent?.trim() === box);
    if (!found) throw new Error(`no checkbox ${box}`);
    found.dispatchEvent(new CustomEvent('void-change', { detail: { checked } }));
    flush();
  };
  const pickTeam = (root: ParentNode, id: string) => {
    root.querySelector('void-field[label="Team"] void-combobox')!.dispatchEvent(new CustomEvent('void-change', { detail: { value: id } }));
    flush();
  };
  const policyLink = () => [...el.querySelectorAll('void-nav-links a')].find((a) => a.textContent === 'Policy');

  beforeEach(() => {
    revision = '7';
    el = document.createElement('div');
    document.body.append(el);
  });
  afterEach(() => {
    unmount(el);
    el.remove();
  });

  it('lists the rules and the issued grants', async () => {
    open();
    await loaded();
    expect(page().querySelector('h1')?.textContent).toBe('Setup grants');
    expect(policyLink()?.getAttribute('aria-current')).toBe('page');
    expect(rows('Auto-grant rules')).toEqual([
      ['service-flow', PREVIEW, 'Active', '41', '2', 'Disable auto-grants'],
      ['service-flow', CREATE, 'Disabled', '41', '0', 'Enable auto-grants'],
      ['service-flow', CLEANUP, 'Suspended', '41', '0', 'Enable auto-grants'],
    ]);
    // A team that can't be read, or is gone, shows by ID.
    expect(rows('Issued grants').map((r) => r.slice(0, 4))).toEqual([
      ['Platformt1', 'service-flow', PREVIEW, 'Active'],
      ['gonegone', 'service-flow', PREVIEW, 'Active'],
    ]);
  });

  it.each([
    ['SUSPENDED', 'EPOCH_CHANGED', 'Paused after directory epoch change'],
    ['SUSPENDED', 'HISTORY_REGRESSED', 'Paused after history check failed'],
    ['SUSPENDED', 'HISTORY_MISMATCH', 'Paused after history check failed'],
    ['SUSPENDED', 'UNSPECIFIED', undefined],
    ['DISABLED', 'EPOCH_CHANGED', undefined],
  ])('says under the status why a rule is suspended: %s %s', async (state, reason, text) => {
    const paused = rule(PREVIEW, state, { suspension_reason: `SETUP_GRANT_SUSPENSION_REASON_${reason}` });
    open({ [`${BASE}/rules`]: { rules: [paused], operations: [PREVIEW], revision } });
    await loaded();
    const status = section('Auto-grant rules').querySelector('tbody tr')!.children[2];
    expect(status.querySelector('[data-void-type="caption"]')?.textContent).toBe(text);
  });

  it('filters the grants, shows revoked ones, and reads further pages', async () => {
    const q = `${BASE}/grants?service_principal=service-flow&team_id=t1&include_revoked=true`;
    open({
      [`${BASE}/grants?service_principal=service-flow`]: { grants: [grant('t1')] },
      [`${BASE}/grants?service_principal=service-flow&team_id=t1`]: { grants: [grant('t1')] },
      [q]: { grants: [grant('t1', { state: 'SETUP_GRANT_STATE_REVOKED', revoked_at: AT })], next_page_token: 'p2' },
      [`${q}&page_token=p2`]: { grants: [grant('t1', { operation: CREATE })] },
    });
    await loaded();
    const bar = section('Issued grants').querySelector('void-toolbar')!;
    choose(bar, 'Service', 'service-flow');
    pickTeam(bar, 't1');
    choose(bar, 'Status', 'all');
    await vi.waitFor(() => expect(rows('Issued grants').map((r) => r[3])).toEqual(['Revoked']));
    expect(rows('Issued grants')[0][5]).not.toBe('');
    expect(rows('Issued grants')[0][6]).toBe('');
    click(button('Show more', page()));
    await vi.waitFor(() => expect(rows('Issued grants').map((r) => r[2])).toEqual([PREVIEW, CREATE]));
    expect(() => button('Show more', page())).toThrow();
  });

  it('enables rules on the revision it loaded', async () => {
    const hive = open();
    await loaded();
    click(button('Enable auto-grants', section('Auto-grant rules')));
    const submit = () => button('Enable auto-grants', drawer().querySelector('void-drawer-actions')!);
    expect(submit().hasAttribute('disabled')).toBe(true);
    type(drawer(), 'Service', ' service-new ');
    check(drawer(), PREVIEW);
    check(drawer(), CREATE);
    check(drawer(), CLEANUP);
    check(drawer(), CLEANUP, false);
    type(drawer(), 'Note', 'why');
    click(submit());
    await vi.waitFor(() => expect(drawer()).toBeNull());
    expect(hive.writes()).toEqual([
      {
        method: 'POST', url: `${BASE}/rules/enable`,
        body: { idempotency_key: expect.stringMatching(/^[0-9a-f]{32}$/), service_principal: 'service-new', operations: [PREVIEW, CREATE], base_revision: '7', note: 'why' },
      },
    ]);
  });

  it('disables a rule, and enables one again after someone else changed the rules', async () => {
    let refusals = 1;
    const hive = open({
      [`POST ${BASE}/rules/enable`]: () => {
        if (refusals-- <= 0) return {};
        revision = '9';
        return { $status: 409, code: 'PROVISIONING_ERROR_CODE_POLICY_REVISION_STALE', message: 'The rules changed. Load them again.' };
      },
    });
    await loaded();
    click(button(`Disable auto-grants service-flow ${PREVIEW}`, page()));
    expect(hive.writes()).toEqual([]);
    click(button('Disable auto-grants', dialog()));
    await vi.waitFor(() => expect(dialog()).toBeNull());
    expect(hive.writes().at(-1)).toMatchObject({ url: `${BASE}/rules/disable`, body: { operations: [PREVIEW], base_revision: '7' } });

    click(button(`Enable auto-grants service-flow ${CLEANUP}`, page()));
    click(button('Enable auto-grants', dialog()));
    await vi.waitFor(() => expect(dialog().textContent).toContain('The rules changed.'));
    click(button('Enable auto-grants', dialog()));
    await vi.waitFor(() => expect(dialog()).toBeNull());
    const bodies = hive.writes().slice(1).map((c) => c.body as { base_revision: string; idempotency_key: string });
    expect(bodies.map((b) => b.base_revision)).toEqual(['7', '9']);
    expect(bodies[0].idempotency_key).not.toBe(bodies[1].idempotency_key);
  });

  it('revokes a grant once it was confirmed', async () => {
    const hive = open();
    await loaded();
    click(button(`Revoke grant service-flow ${PREVIEW} Platform`, page()));
    expect(dialog().querySelector('void-dialog-description')?.textContent).toBe(`service-flow · ${PREVIEW} · Platform`);
    expect(dialog().textContent).toContain('Revoking is permanent and cannot be undone.');
    expect(hive.writes()).toEqual([]);
    const reads = () => hive.calls.filter((c) => c.url === `${BASE}/grants`).length;
    const before = reads();
    click(button('Revoke grant', dialog()));
    await vi.waitFor(() => expect(dialog()).toBeNull());
    expect(hive.writes()).toEqual([{ method: 'POST', url: `${BASE}/grants/revoke`, body: { service_principal: 'service-flow', operation: PREVIEW, team_id: 't1' } }]);
    await vi.waitFor(() => expect(reads()).toBe(before + 1));
  });

  it('bulk revokes on chosen teams, or on all, once it was confirmed', async () => {
    const hive = open({ [`POST ${BASE}/grants/bulk-revoke`]: { revoked_count: 2 } });
    await loaded();
    const submit = () => button('Bulk revoke', drawer().querySelector('void-drawer-actions')!);

    click(button('Bulk revoke', section('Issued grants')));
    check(drawer(), PREVIEW);
    // No team and not all teams: nothing to send.
    expect(submit().hasAttribute('disabled')).toBe(true);
    pickTeam(drawer(), 't1');
    pickTeam(drawer(), 't2');
    click(button('Remove Studio', drawer()));
    await vi.waitFor(() => expect(drawer().querySelector('void-combobox')?.getAttribute('value') ?? '').toBe(''));
    click(submit());
    expect(dialog().textContent).toContain(`service-flow · ${PREVIEW} · Platform`);
    expect(dialog().textContent).toContain('Revoking is permanent and cannot be undone.');
    expect(hive.writes()).toEqual([]);
    click(button('Bulk revoke', dialog()));
    await vi.waitFor(() => expect(drawer()).toBeNull());

    click(button('Bulk revoke', section('Issued grants')));
    check(drawer(), CREATE);
    check(drawer(), 'Revoke for all teams');
    click(submit());
    click(button('Bulk revoke', dialog()));
    await vi.waitFor(() => expect(drawer()).toBeNull());
    expect(hive.writes().map((c) => c.body)).toEqual([
      { service_principal: 'service-flow', operations: [PREVIEW], team_ids: ['t1'] },
      { service_principal: 'service-flow', operations: [CREATE], all_teams: true },
    ]);
  });

  it.each([
    ['lack policy:manage and policy:admin', { 'POST /v1/authz/check': { allowed: false } }],
    ['are refused by the route', { [`${BASE}/rules`]: { $status: 403, detail: 'requires policy:manage' } }],
  ])('is hidden from callers who %s', async (_why, routes) => {
    const hive = open(routes);
    await vi.waitFor(() => expect(window.location.pathname).toBe('/hive/agents'));
    expect(domain(el, 'agents').hasAttribute('hidden')).toBe(false);
    expect(policyLink()).toBeUndefined();
    expect(page().querySelector('h1')).toBeNull();
    expect(hive.calls.some((c) => c.url.startsWith(`${BASE}/grants`))).toBe(false);
  });

  it.each(['policy:manage', 'policy:admin'])('is offered to holders of %s alone', async (held) => {
    open({ 'POST /v1/authz/check': ({ body }: Call) => ({ allowed: (body as { capability: string }).capability === held }) });
    await loaded();
    expect(policyLink()).toBeDefined();
  });

  it('keeps every line to four controls, without ghost buttons', async () => {
    open();
    await loaded();
    const CONTROLS = 'void-button, void-select, void-combobox, void-input, void-checkbox';
    const verify = () => {
      const lines = [...el.querySelectorAll('[data-domain="policy"] :is(void-toolbar, void-actions, td), void-drawer-actions, void-dialog-actions')];
      expect(lines.length).toBeGreaterThan(0);
      for (const line of lines) expect(line.querySelectorAll(CONTROLS).length).toBeLessThanOrEqual(4);
      expect(el.querySelectorAll('[data-domain="policy"] [variant="ghost"], void-drawer [variant="ghost"], void-dialog [variant="ghost"]')).toHaveLength(0);
    };
    verify();
    click(button('Bulk revoke', section('Issued grants')));
    pickTeam(drawer(), 't1');
    verify();
    click(button('Cancel', drawer()));
    click(button(`Disable auto-grants service-flow ${PREVIEW}`, page()));
    verify();
  });
});
