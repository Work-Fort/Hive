// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createSignal, flush } from 'solid-js';
import { render } from '@solidjs/web';
import { HiveClient, type DocumentAttachment } from '../api';
import { BusyContext, createBusyTracker } from '../busy';
import { mount, unmount } from '../index';
import { busy, button, click, closeModal, domain, fakeHive, menu, modals } from '../testing';
import { DocumentAttachments } from './DocumentAttachments';
import { MAX_ATTACHMENT_BYTES } from './model';

const att = (id: string, filename: string, content_type: string, extra: Partial<DocumentAttachment> = {}): DocumentAttachment => ({
  id, document_id: 'd1', filename, content_type, size_bytes: '1536', sha256: 'x', created_by: 'hive-lead', created_at: '2026-12-01T10:00:00Z', ...extra,
});
const url = (doc: string, id = '') => `/v1/documents/${doc}/attachments${id && `/${id}`}`;

/** Chooses a file in the picker, as the browser does. */
function pick(root: ParentNode, file: File) {
  const input = root.querySelector<HTMLInputElement>('input[type="file"]')!;
  Object.defineProperty(input, 'files', { value: [file], configurable: true });
  input.dispatchEvent(new Event('change', { bubbles: true }));
  flush();
}
const names = (root: ParentNode) => [...root.querySelectorAll('[data-attachment-id] strong')].map((n) => n.textContent);
const alertText = (root: ParentNode) => root.querySelector('void-alert[color="error"]')?.textContent ?? '';

describe('DocumentAttachments', () => {
  let el: HTMLElement;
  let dispose: () => void;
  let routes: Record<string, unknown>;
  let hive: ReturnType<typeof fakeHive>;
  let setDoc: (id: string) => void;

  function show(opts: { readOnly?: boolean; apiBase?: string } = {}) {
    hive = fakeHive(routes);
    const client = new HiveClient(opts.apiBase ?? '');
    const [doc, set] = createSignal('d1');
    const [version, setVersion] = createSignal(0);
    setDoc = (id) => {
      set(id);
      flush();
    };
    dispose = render(
      () => (
        <BusyContext value={createBusyTracker(el)}>
          <DocumentAttachments client={client} docID={doc()} readOnly={opts.readOnly} version={version()} onChanged={() => setVersion((v) => v + 1)} />
        </BusyContext>
      ),
      el,
    );
    flush();
  }
  const loaded = (...want: string[]) => vi.waitFor(() => expect(names(el)).toEqual(want));
  const row = (id: string) => el.querySelector(`[data-attachment-id="${id}"]`)!;

  beforeEach(() => {
    routes = {
      [url('d1')]: { attachments: [att('p', 'shot.png', 'image/png'), att('s', 'logo.svg', 'image/svg+xml'), att('h', 'page.html', 'text/html; charset=utf-8', { created_by: undefined })] },
      [url('d2')]: { attachments: [att('o', 'other.txt', 'text/plain', { document_id: 'd2' })] },
    };
    el = document.createElement('div');
    document.body.append(el);
  });
  afterEach(() => {
    dispose();
    el.remove();
  });

  it('lists each file with its type, size, uploader, time and download', async () => {
    show({ apiBase: '/api/hive' });
    await vi.waitFor(() => expect(hive.calls.length).toBeGreaterThan(0));
    expect(hive.calls[0].url).toBe(`/api/hive${url('d1')}`);
    dispose();
    show();
    await loaded('shot.png', 'logo.svg', 'page.html');
    const text = row('p').textContent!;
    for (const want of ['image/png', '1.5 KiB', 'hive-lead', new Date('2026-12-01T10:00:00Z').toLocaleString()]) expect(text).toContain(want);
    expect([...el.querySelectorAll('a')].map((a) => a.getAttribute('href'))).toEqual(['p', 's', 'h'].map((id) => url('d1', id)));
  });

  it('previews raster images only', async () => {
    show();
    await loaded('shot.png', 'logo.svg', 'page.html');
    expect([...el.querySelectorAll('img')].map((i) => i.getAttribute('src'))).toEqual([`${url('d1', 'p')}?inline=1`]);
    expect(row('p').querySelector('img')?.getAttribute('alt')).toBe('shot.png');
  });

  it('uploads a file, busy until it is stored, and lists it', async () => {
    let finish!: () => void;
    routes[`POST ${url('d1')}`] = () => new Promise((resolve) => { finish = () => resolve(att('n', 'new.txt', 'text/plain')); });
    show();
    await loaded('shot.png', 'logo.svg', 'page.html');
    const file = new File(['hello'], 'new.txt', { type: 'text/plain' });
    pick(el, file);
    await vi.waitFor(() => expect(finish).toBeTypeOf('function'));
    expect(busy(el)).toBe('true');
    expect(button('Uploading...', el).hasAttribute('disabled')).toBe(true);
    const form = hive.writes()[0].body as FormData;
    expect(form.get('filename')).toBe('new.txt');
    expect(await (form.get('file') as File).text()).toBe('hello');

    const preview = el.querySelector('img');
    routes[url('d1')] = { attachments: [att('p', 'shot.png', 'image/png'), att('n', 'new.txt', 'text/plain')] };
    finish();
    await loaded('shot.png', 'new.txt');
    // Files already listed keep their row, so that previews do not load again.
    expect(el.querySelector('img')).toBe(preview);
    await vi.waitFor(() => expect(busy(el)).toBeNull());
    expect(button('Attach file', el).hasAttribute('disabled')).toBe(false);
  });

  it('refuses a file over 10 MiB without sending it', async () => {
    show();
    await loaded('shot.png', 'logo.svg', 'page.html');
    const file = new File(['x'], 'big.bin');
    Object.defineProperty(file, 'size', { value: MAX_ATTACHMENT_BYTES + 1 });
    pick(el, file);
    expect(alertText(el)).toContain('at most 10 MiB');
    expect(hive.writes()).toEqual([]);
    expect(busy(el)).toBeNull();
  });

  it.each([
    ['413', { $status: 413, detail: 'attachment too large' }, 'a.txt: attachment too large'],
    ['403', { $status: 403, detail: 'memory:write is needed' }, 'Permission denied: memory:write is needed'],
    ['a network failure', () => Promise.reject(new TypeError('Failed to fetch')), 'could not be reached'],
  ])('shows %s and can try again', async (_name, answer, want) => {
    routes[`POST ${url('d1')}`] = answer;
    show();
    await loaded('shot.png', 'logo.svg', 'page.html');
    pick(el, new File(['x'], 'a.txt'));
    await vi.waitFor(() => expect(alertText(el)).toContain(want));
    expect(busy(el)).toBeNull();
    expect(names(el)).toHaveLength(3);
    routes[`POST ${url('d1')}`] = att('n', 'a.txt', 'text/plain');
    pick(el, new File(['x'], 'a.txt'));
    await vi.waitFor(() => expect(hive.writes()).toHaveLength(2));
    await vi.waitFor(() => expect(alertText(el)).toBe(''));
  });

  it('removes a file only after confirming, and shows why it failed', async () => {
    show();
    await loaded('shot.png', 'logo.svg', 'page.html');
    click(button('Remove shot.png', el));
    expect(busy(el)).toBe('true');
    closeModal(modals(el)[0]);
    expect(hive.writes()).toEqual([]);

    routes[`DELETE ${url('d1', 'p')}`] = { $status: 403, detail: 'no' };
    click(button('Remove shot.png', el));
    click(button('Remove file', modals(el)[0]));
    await vi.waitFor(() => expect(alertText(modals(el)[0])).toContain('Permission denied: no'));

    delete routes[`DELETE ${url('d1', 'p')}`];
    routes[url('d1')] = {};
    click(button('Remove file', modals(el)[0]));
    await loaded();
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    expect(hive.writes().map((c) => [c.method, c.url])).toEqual([['DELETE', url('d1', 'p')], ['DELETE', url('d1', 'p')]]);
    expect(el.textContent).toContain('No files attached.');
  });

  it('read-only: lists and downloads, but changes nothing', async () => {
    show({ readOnly: true });
    await loaded('shot.png', 'logo.svg', 'page.html');
    expect(el.querySelectorAll('a')).toHaveLength(3);
    expect(el.querySelector('input')).toBeNull();
    expect(el.textContent).not.toMatch(/Attach file|Remove/);
  });

  it('read-only: shows nothing without files, but shows a failed read', async () => {
    routes[url('d1')] = {};
    show({ readOnly: true });
    await vi.waitFor(() => expect(hive.calls).toHaveLength(1));
    await Promise.resolve();
    expect(el.querySelector('void-section')).toBeNull();
    dispose();
    routes[url('d1')] = { $status: 500, detail: 'broken' };
    show({ readOnly: true });
    await vi.waitFor(() => expect(alertText(el)).toContain('broken'));
  });

  it('forgets files, errors and dialogs of the document shown before', async () => {
    let answer!: (v: unknown) => void;
    routes[url('d2')] = () => new Promise((resolve) => { answer = resolve; });
    show();
    await loaded('shot.png', 'logo.svg', 'page.html');
    routes[`POST ${url('d1')}`] = { $status: 403, detail: 'no' };
    pick(el, new File(['x'], 'a.txt'));
    await vi.waitFor(() => expect(alertText(el)).toContain('no'));
    click(button('Remove shot.png', el));
    setDoc('d2');
    expect(names(el)).toEqual([]);
    expect(alertText(el)).toBe('');
    expect(modals(el)).toHaveLength(0);
    await vi.waitFor(() => expect(answer).toBeTypeOf('function'));
    answer({ attachments: [att('o', 'other.txt', 'text/plain')] });
    await loaded('other.txt');
    expect(el.querySelector('a')?.getAttribute('href')).toBe(url('d2', 'o'));
  });

  it('stays busy for an upload whose document was closed', async () => {
    let finish!: () => void;
    routes[`POST ${url('d1')}`] = () => new Promise((resolve) => { finish = () => resolve({}); });
    show();
    await loaded('shot.png', 'logo.svg', 'page.html');
    pick(el, new File(['x'], 'a.txt'));
    await vi.waitFor(() => expect(finish).toBeTypeOf('function'));
    setDoc('d2');
    await loaded('other.txt');
    expect(busy(el)).toBe('true');
    expect(button('Attach file', el)).toBeTruthy();
    finish();
    await vi.waitFor(() => expect(busy(el)).toBeNull());
  });
});

describe('attachments in the app', () => {
  let el: HTMLElement;
  let hive: ReturnType<typeof fakeHive>;
  let routes: Record<string, unknown>;
  let allowed: boolean;
  const doc = { ID: 'd1', Title: 'Note', Content: 'x', Kind: 'org_memory', RoleID: '', AgentID: '', CreatedAt: '2026-01-01T00:00:00Z', UpdatedAt: '2026-01-01T00:00:00Z' };
  const sections = () => [...el.querySelectorAll('void-section[aria-label="Attachments"]')];

  function open(route: string) {
    routes = {
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/org/memory': [doc],
      '/v1/roles': [{ ID: 'r1', Name: 'dev', ParentID: '' }],
      '/v1/roles/r1/documents': [doc],
      'POST /v1/authz/check': () => ({ allowed }),
      [url('d1')]: { attachments: [att('p', 'shot.png', 'image/png')] },
    };
    hive = fakeHive(routes);
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route });
  }
  afterEach(() => {
    unmount(el);
    el.remove();
  });

  it('Memory: a change in the editor also shows in the viewer', async () => {
    allowed = true;
    open('/hive/memory');
    await vi.waitFor(() => button('View Note', domain(el, 'memory')));
    click(button('View Note', el));
    await vi.waitFor(() => expect(names(el)).toEqual(['shot.png']));
    menu(el, 'More actions for Note', 'edit');
    await vi.waitFor(() => expect(names(el)).toEqual(['shot.png', 'shot.png']));
    const editor = sections().find((s) => s.closest('form'))!;
    expect(editor.textContent).toContain('without Save');
    routes[`POST ${url('d1')}`] = att('n', 'n.txt', 'text/plain');
    routes[url('d1')] = { attachments: [att('n', 'n.txt', 'text/plain')] };
    pick(editor, new File(['x'], 'n.txt'));
    await vi.waitFor(() => expect(names(el)).toEqual(['n.txt', 'n.txt']));
    expect(hive.writes().map((c) => c.method)).toEqual(['POST']);
  });

  it('Roles: follows the right to edit the role', async () => {
    for (allowed of [true, false]) {
      open('/hive/roles');
      await vi.waitFor(() => button('Open dev', domain(el, 'roles')));
      click(button('Open dev', el));
      await vi.waitFor(() => button('View Note', el));
      click(button('View Note', el));
      await vi.waitFor(() => expect(names(el)).toEqual(['shot.png']));
      await vi.waitFor(() => expect(!!sections()[0].querySelector('input[type="file"]')).toBe(allowed));
      if (allowed) {
        unmount(el);
        el.remove();
      }
    }
  });
});
