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
];

describe('role team and lock', () => {
  let el: HTMLElement;
  let allowed: string[];
  let calls: { method: string; url: string; body?: string }[];

  async function open(route: string) {
    calls = [];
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
    await vi.waitFor(() => expect(el.querySelectorAll('void-table[aria-label="Roles"] tbody tr').length).toBe(3));
    const rows = [...el.querySelectorAll('void-table[aria-label="Roles"] tbody tr')].map((r) => r.textContent);
    expect(rows[0]).toContain('Alpha');
    expect(rows[0]).toContain('Locked');
    expect(rows[2]).toContain('Beta');
  });

  it('shows why a locked role is read-only without role:lock', async () => {
    allowed = ['role:write'];
    await open('/hive/roles');
    await vi.waitFor(() => expect(el.querySelectorAll('void-table[aria-label="Roles"] tbody tr').length).toBe(3));
    el.querySelector<HTMLElement>('void-table[aria-label="Roles"] tbody tr')!.click();
    await vi.waitFor(() => expect(el.querySelector('[data-role-access] void-alert')?.textContent).toContain('you lack role:lock'));
    expect(el.querySelector('[data-role-access] select')!.hasAttribute('disabled')).toBe(true);
    expect(calls.some((c) => c.url === '/v1/authz/check' && c.body!.includes('"team":"t1"'))).toBe(true);
  });

  it('lets a user with both capabilities change the lock', async () => {
    allowed = ['role:write', 'role:lock'];
    await open('/hive/roles');
    await vi.waitFor(() => expect(el.querySelectorAll('void-table[aria-label="Roles"] tbody tr').length).toBe(3));
    el.querySelector<HTMLElement>('void-table[aria-label="Roles"] tbody tr')!.click();
    await vi.waitFor(() => expect(el.querySelector('[data-role-access] select[disabled]')).toBeNull());
    expect(el.querySelector('[data-role-access] void-alert')).toBeNull();
    expect(el.querySelector('[data-role-access] void-field[label="Lock"]')!.getAttribute('helper')).toContain('only people or agents with the permission to lock roles can edit it');
  });

  it('shows the team lock page', async () => {
    allowed = ['role:lock'];
    await open('/hive/teams');
    await vi.waitFor(() => expect(el.querySelector('[data-team-lock="t1"]')).not.toBeNull());
    await vi.waitFor(() => expect(el.querySelector('[data-team-lock="t1"] void-switch')!.hasAttribute('disabled')).toBe(false));
  });

  it('explains a built-in role', () => {
    expect(whyReadOnly({ ID: 'x', Name: 'x', ParentID: '', builtin: true } as never, { write: true, lock: true }, [])).toContain('ships inside Hive');
  });
});
