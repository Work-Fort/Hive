// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { mount, unmount } from '../index';
import { whyReadOnly } from './access';

const teams = [
  { ID: 't1', Name: 'Alpha', roles_locked: true },
  { ID: 't2', Name: 'Beta' },
];
const roles = [
  { ID: 'r1', Name: 'dev', ParentID: '', owner_team_id: 't1', lock: 'inherit', locked: true, locked_reason: "team Alpha's roles are locked" },
  { ID: 'r2', Name: 'ops', ParentID: '', owner_team_id: 't2', lock: 'inherit', locked: false, locked_reason: '' },
  { ID: 'r3', Name: 'free', ParentID: '' },
  { ID: 'r4', Name: 'qa', ParentID: '', owner_team_id: 't1', lock: 'locked', locked: true, locked_reason: 'the role is locked' },
];

describe('role team and lock', () => {
  let el: HTMLElement;
  let allowed: string[];
  /** Answers a write with a refusal, from this write on (counting from 1). */
  let refuseFrom = Infinity;
  const writes = () => calls.filter((c) => c.method !== 'GET' && c.url !== '/v1/authz/check');
  let calls: { method: string; url: string; body?: string }[];

  async function open(route: string) {
    calls = [];
    refuseFrom = Infinity;
    const responses: Record<string, unknown> = {
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': teams,
      '/v1/roles': roles,
      '/v1/agents': [],
      '/v1/agent-profiles': [],
      '/v1/catalog/accounts': [],
      '/v1/model-issues': { issues: [] },
    };
    vi.stubGlobal('fetch', async (url: string, init?: RequestInit) => {
      const method = init?.method ?? 'GET';
      calls.push({ method, url, body: init?.body as string | undefined });
      if (url === '/v1/authz/check') {
        const b = JSON.parse(init!.body as string);
        return new Response(JSON.stringify({ allowed: allowed.includes(b.capability), reason: '' }));
      }
      if (method !== 'GET' && writes().length >= refuseFrom) return new Response(JSON.stringify({ status: 403, detail: 'role:lock is needed' }), { status: 403 });
      if (method !== 'GET') return new Response(JSON.stringify(roles[0]));
      return new Response(JSON.stringify(responses[url] ?? []));
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route });
  }

  afterEach(() => {
    unmount(el);
    el.remove();
    vi.unstubAllGlobals();
  });

  it('lists team and lock of each role and filters by team', async () => {
    allowed = [];
    await open('/hive/roles');
    await vi.waitFor(() => expect(el.querySelectorAll('void-table[aria-label="Roles"] tbody tr').length).toBe(4));
    const rows = [...el.querySelectorAll('void-table[aria-label="Roles"] tbody tr')].map((r) => r.textContent);
    expect(rows[0]).toContain('Alpha');
    expect(rows[0]).toContain('Locked');
    expect(rows[2]).toContain('Beta');
    const filter = el.querySelector('void-field[label="Team"] void-select')!;
    const shown = (value: string) => {
      filter.dispatchEvent(new CustomEvent('void-change', { detail: { value }, bubbles: true }));
      return vi.waitFor(() => {
        const names = [...el.querySelectorAll('void-table[aria-label="Roles"] tbody tr strong')].map((n) => n.textContent);
        expect(names).toEqual({ t1: ['dev', 'qa'], none: ['free'], '': ['dev', 'free', 'ops', 'qa'] }[value]);
      });
    };
    await shown('t1');
    await shown('none');
    await shown('');
  });

  it('shows why a locked role is read-only without role:lock', async () => {
    allowed = ['role:write'];
    await open('/hive/roles');
    await vi.waitFor(() => expect(el.querySelectorAll('void-table[aria-label="Roles"] tbody tr').length).toBe(4));
    el.querySelector<HTMLElement>('void-table[aria-label="Roles"] tbody tr')!.click();
    await vi.waitFor(() => expect(el.querySelector('[data-role-access] void-alert')?.textContent).toContain("you don't have permission to edit locked roles for Alpha"));
    expect(el.querySelector('[data-role-access] select')!.hasAttribute('disabled')).toBe(true);
    expect(calls.some((c) => c.url === '/v1/authz/check' && c.body!.includes('"team":"t1"'))).toBe(true);
  });

  it('lets a user with both capabilities change the lock', async () => {
    allowed = ['role:write', 'role:lock'];
    await open('/hive/roles');
    await vi.waitFor(() => expect(el.querySelectorAll('void-table[aria-label="Roles"] tbody tr').length).toBe(4));
    el.querySelector<HTMLElement>('void-table[aria-label="Roles"] tbody tr')!.click();
    await vi.waitFor(() => expect(el.querySelector('[data-role-access] select[disabled]')).toBeNull());
    expect(el.querySelector('[data-role-access] void-alert')).toBeNull();
    expect(el.querySelector('[data-role-access] void-field[label="Lock"] void-field-helper')!.textContent).toContain('only people or agents with the permission to lock roles can edit it');
  });

  it('goes back to the real lock and says why when Hive refuses a change', async () => {
    allowed = ['role:write', 'role:lock'];
    await open('/hive/roles');
    await vi.waitFor(() => expect(el.querySelectorAll('void-table[aria-label="Roles"] tbody tr').length).toBe(4));
    el.querySelector<HTMLElement>('void-table[aria-label="Roles"] tbody tr')!.click();
    await vi.waitFor(() => expect(el.querySelector('[data-role-access] select[disabled]')).toBeNull());
    refuseFrom = 1;
    const lock = () => el.querySelector('[data-role-access] void-field[label="Lock"] void-select') as HTMLElement & { value: string };
    lock().dispatchEvent(new CustomEvent('void-change', { detail: { value: 'unlocked' }, bubbles: true }));
    await vi.waitFor(() => expect(el.querySelector('[data-role-access] void-alert[color="error"]')?.textContent).toContain('role:lock is needed'));
    expect(lock().value ?? lock().getAttribute('value')).toBe('inherit');
  });

  it('asks before it changes all roles of a team, and says how far it got', async () => {
    allowed = ['role:write', 'role:lock', 'team:manage'];
    await open('/hive/teams');
    const button = () => el.querySelector('void-button[aria-label="Set all Alpha roles to Unlocked"]')!;
    await vi.waitFor(() => expect(button().hasAttribute('disabled')).toBe(false));
    button().dispatchEvent(new CustomEvent('void-click', { bubbles: true }));
    await vi.waitFor(() => expect(el.querySelector('void-dialog')?.textContent).toContain('Set 2 roles of Alpha to "Unlocked"?'));
    expect(writes()).toHaveLength(0);
    refuseFrom = 2;
    [...el.querySelectorAll('void-dialog void-button')].find((b) => b.textContent?.includes('Change the roles'))!.dispatchEvent(new CustomEvent('void-click', { bubbles: true }));
    await vi.waitFor(() => expect(el.querySelector('void-dialog')?.textContent).toContain('1 of 2 roles changed before this failed'));
    expect(writes()).toHaveLength(2);
  });

  it('offers the team lock only to those who may also manage the team', async () => {
    allowed = ['role:lock', 'role:write'];
    await open('/hive/teams');
    await vi.waitFor(() => expect(el.querySelector('void-button[aria-label="Set all Alpha roles to Unlocked"]')!.hasAttribute('disabled')).toBe(false));
    expect(el.querySelector('[data-team-lock="t1"] void-switch')!.hasAttribute('disabled')).toBe(true);
  });

  it('shows the team lock page', async () => {
    allowed = ['role:lock', 'team:manage'];
    await open('/hive/teams');
    await vi.waitFor(() => expect(el.querySelector('[data-team-lock="t1"]')).not.toBeNull());
    await vi.waitFor(() => expect(el.querySelector('[data-team-lock="t1"] void-switch')!.hasAttribute('disabled')).toBe(false));
  });

  it('explains a built-in role', () => {
    expect(whyReadOnly({ ID: 'x', Name: 'x', ParentID: '', builtin: true } as never, { write: true, lock: true }, [])).toContain('ships inside Teams');
  });
});
