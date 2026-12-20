// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import { mount, unmount } from '../index';
import { button, choose, click, domain, fakeHive, menu, modals, type } from '../testing';
import { purgeRule } from './PurgeDialog';
import type { Revision } from '../api';

const rev = (n: number, action: Revision['Action'], title: string, extra: Partial<Revision> = {}): Revision => ({
  DocumentID: 'd1', Number: n, Kind: 'org_memory', Title: title, Load: 'always', Action: action, Actor: 'kaz', CreatedAt: `2026-01-0${n}T10:00:00Z`, ...extra,
});

const full: Record<number, Revision> = {
  1: { ...rev(1, 'create', 'Note'), Content: 'one\ntwo' },
  2: { ...rev(2, 'update', 'Note'), Content: 'one\nthree' },
  3: { ...rev(3, 'update', '', { Purged: true, PurgedBy: 'ann', PurgedAt: '2026-02-01T00:00:00Z' }), Content: '' },
  4: { ...rev(4, 'update', 'Note'), Content: 'one\nfour' },
};

describe('purgeRule', () => {
  it('needs a rule', () => {
    expect(purgeRule('before', '', '', []).problem).toBeTruthy();
    expect(purgeRule('before', '2026-06-30', '', []).rule?.before).toBe('2026-06-30T00:00:00.000Z');
    expect(purgeRule('keep', '', '0', []).problem).toBeTruthy();
    expect(purgeRule('keep', '', '5', []).rule).toEqual({ keep_last: 5 });
    expect(purgeRule('chosen', '', '', []).problem).toBeTruthy();
    expect(purgeRule('chosen', '', '', [3, 1]).rule).toEqual({ revisions: [1, 3] });
  });
});

describe('history', () => {
  let el: HTMLElement;
  let hive: ReturnType<typeof fakeHive>;
  let allowPurge: boolean;
  let restoreAnswer: unknown;

  beforeEach(async () => {
    allowPurge = true;
    restoreAnswer = { ID: 'd1' };
    hive = fakeHive({
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': [],
      '/v1/agents': [],
      '/v1/projects': [],
      '/v1/org/memory': [{ ID: 'd1', Kind: 'org_memory', Title: 'Note', Content: 'one\nfour', RoleID: '', AgentID: '', CreatedAt: '2026-01-01T00:00:00Z', UpdatedAt: '2026-01-04T00:00:00Z' }],
      '/v1/memory/counts': { levels: [{ level: 'org', access: 'all', always: 1, reference: 0, owners: [] }] },
      '/v1/documents/d1/revisions': { Revisions: [4, 3, 2, 1].map((n) => ({ ...full[n], Content: undefined })) },
      ...Object.fromEntries([1, 2, 3, 4].map((n) => [`/v1/documents/d1/revisions/${n}`, full[n]])),
      'POST /v1/authz/check': () => ({ allowed: allowPurge, reason: 'policy_allows' }),
      'POST /v1/documents/d1/revisions/2/restore': () => restoreAnswer,
      'POST /v1/document-revisions/purge': (c: { body: { dry_run?: boolean } }) => ({ Documents: 1, Revisions: 2, DryRun: !!c.body.dry_run }),
      '/v1/documents/deleted': {
        Documents: [{ DocumentID: 'gone', Kind: 'org_memory', OwnerExists: true, Title: 'Lost', Load: 'always', Number: 3, DeletedAt: '2026-03-01T00:00:00Z', DeletedBy: 'ann' }],
      },
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/memory' });
    await vi.waitFor(() => expect(el.textContent).toContain('Note'));
  });

  afterEach(() => {
    unmount(el);
    el.remove();
  });

  const panel = () => domain(el, 'memory');
  const open = async () => {
    menu(panel(), 'More actions for Note', 'history');
    await vi.waitFor(() => expect(el.querySelectorAll('void-drawer[aria-label="History"] tr[data-revision]')).toHaveLength(4));
  };
  const drawer = () => el.querySelector('void-drawer[aria-label="History"]')!;

  it('lists versions with who, when and what, and marks purged ones', async () => {
    await open();
    const rows = [...drawer().querySelectorAll('tr[data-revision]')].map((r) => r.textContent ?? '');
    expect(rows[0]).toContain('#4');
    expect(rows[0]).toContain('Current');
    expect(rows[0]).toContain('kaz');
    expect(rows[0]).toContain('Edited');
    expect(rows[1]).toContain('Purged');
    expect(rows[1]).toContain('by ann');
    expect(rows[3]).toContain('Created');
    expect(button('Restore version 3', drawer()).hasAttribute('disabled')).toBe(true);
    expect(button('View version 3', drawer()).hasAttribute('disabled')).toBe(true);
  });

  it('compares any two versions', async () => {
    await open();
    const check = (n: number) => {
      const c = drawer().querySelector(`void-checkbox[aria-label="Compare version ${n}"]`)!;
      c.dispatchEvent(new CustomEvent('void-change', { detail: { checked: true } }));
      flush();
    };
    check(1);
    check(4);
    await vi.waitFor(() => expect(drawer().querySelector('void-section[aria-label="Comparison"]')).toBeTruthy());
    await vi.waitFor(() => expect(drawer().querySelector('[data-diff="add"]')?.textContent).toContain('four'));
    expect(drawer().querySelector('[data-diff="del"]')?.textContent).toContain('two');
  });

  it('shows the difference before a restore, and writes a new version', async () => {
    await open();
    click(button('Restore version 2', drawer()));
    await vi.waitFor(() => expect(drawer().querySelector('void-dialog [data-diff="add"]')?.textContent).toContain('three'));
    expect(hive.writes().filter((w) => w.url.includes('restore'))).toHaveLength(0);
    click(button('Restore version 2', drawer().querySelector('void-dialog')!));
    await vi.waitFor(() => expect(hive.writes().map((w) => w.url)).toContain('/v1/documents/d1/revisions/2/restore'));
  });

  it("shows the server's reason when a restore is refused", async () => {
    restoreAnswer = { $status: 403, detail: 'role "dev" is locked, so role:lock is needed' };
    await open();
    click(button('Restore version 2', drawer()));
    await vi.waitFor(() => expect(drawer().querySelector('void-dialog [data-diff]')).toBeTruthy());
    click(button('Restore version 2', drawer().querySelector('void-dialog')!));
    await vi.waitFor(() => expect(drawer().querySelector('void-dialog void-alert')?.textContent).toContain('role:lock is needed'));
    expect(drawer().querySelector('void-dialog')).toBeTruthy();
  });

  it('offers purge only with history:purge, and previews before confirming', async () => {
    await open();
    await vi.waitFor(() => expect(button('Purge versions...', drawer())).toBeTruthy());
    click(button('Purge versions...', drawer()));
    const dialog = () => drawer().querySelector('void-dialog')!;
    const purge = () => button('Purge for good', dialog());
    expect(purge().hasAttribute('disabled')).toBe(true);
    choose(dialog(), 'Which versions', 'keep');
    type(dialog(), 'Keep the newest', '2');
    click(button('Preview', dialog()));
    await vi.waitFor(() => expect(dialog().querySelector('void-alert[aria-label="Preview"]')?.textContent).toContain('2 versions would be purged'));
    expect(hive.writes().at(-1)?.body).toMatchObject({ target: { document: 'd1' }, keep_last: 2, dry_run: true });
    // Changing the rule asks for a new preview.
    type(dialog(), 'Keep the newest', '3');
    expect(purge().hasAttribute('disabled')).toBe(true);
    click(button('Preview', dialog()));
    await vi.waitFor(() => expect(purge().hasAttribute('disabled')).toBe(false));
    click(purge());
    await vi.waitFor(() => expect(hive.writes().at(-1)?.body).toMatchObject({ keep_last: 3, dry_run: false }));
  });

  it('hides purge without history:purge', async () => {
    allowPurge = false;
    await open();
    await new Promise((r) => setTimeout(r, 20));
    expect(() => button('Purge versions...', drawer())).toThrow();
  });

  it('lists deleted documents and restores one', async () => {
    const section = () => panel().querySelector('void-section[aria-label="Deleted documents"]')!;
    await vi.waitFor(() => expect(section()).toBeTruthy());
    click(button('Restore Lost', section()));
    await vi.waitFor(() => expect(hive.writes().map((w) => w.url)).toContain('/v1/documents/gone/revisions/3/restore'));
    expect(modals(el)).toHaveLength(0);
    void type;
  });
});
