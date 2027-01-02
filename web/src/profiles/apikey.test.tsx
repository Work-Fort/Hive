// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { mount, unmount } from '../index';
import type { AccountSignIn, ProviderAccount } from '../api';
import { type Call, button, choose, click, closeModal, fakeHive, menu, modals, type as typeIn } from '../testing';
import { KEY_CHECK_SLOW_MS } from './ApiKey';
import { SIGN_IN_OPEN_MS } from './SignIn';

const KEY = 'sk-test-0123456789abcdef';

const account = (name: string, kind = 'anthropic-api', over: Partial<ProviderAccount> = {}): ProviderAccount => ({
  name, kind, runtime: 'adjutant-native', harness: 'anthropic-loop', provider: 'anthropic', created_at: '', updated_at: '', ...over,
});

const idle = (over: Partial<AccountSignIn> = {}): AccountSignIn => ({
  state: 'sign_in_required', connected: false, reason: '', updated_at: null, request: null, ...over,
});

const request = (name: string, id = 'r1') => ({
  version: 1, request_id: id, account_id: name, public_key: 'age1example', host_id: 'urn:uuid:host',
  expires_at: '2030-01-01T00:00:00Z', created_at: '2026-12-20T00:00:00Z',
});

describe('entering an API key', () => {
  let el: HTMLElement;
  let hive: ReturnType<typeof fakeHive>;
  let accounts: ProviderAccount[];
  let signIns: Record<string, AccountSignIn>;
  let sealedStatus: number;
  let defaultKeeper: string;
  const seal = vi.fn<(o: { publicKey: string; content: string }) => Promise<string>>();
  const logs: unknown[][] = [];

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] });
    accounts = [];
    signIns = {};
    sealedStatus = 0;
    defaultKeeper = 'keeper-1';
    seal.mockReset();
    seal.mockImplementation(async ({ content }) => `sealed:${btoa(content)}`);
    window.__WORKFORT_SEAL__ = { seal: (o) => seal(o) };
    logs.length = 0;
    for (const level of ['log', 'info', 'warn', 'error', 'debug'] as const) {
      vi.spyOn(console, level).mockImplementation((...args: unknown[]) => void logs.push(args));
    }
  });

  afterEach(() => {
    if (el) {
      unmount(el);
      el.remove();
    }
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
    vi.useRealTimers();
    delete window.__WORKFORT_SEAL__;
  });

  async function open() {
    const names = ['work', 'old', 'plain'];
    hive = fakeHive({
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/catalog/credentials': { credentials: [{ source: 'secret', ref: 'anthropic-key' }] },
      '/v1/catalog/sign-in-settings': () => ({ default_keeper: defaultKeeper }),
      '/v1/catalog/accounts': () => accounts,
      'POST /v1/catalog/accounts': ({ body }: Call) => {
        const b = body as ProviderAccount;
        const created = account(b.name, b.kind, { keeper: b.keeper, credential_ref: b.credential_ref || (b.keeper ? b.name : '') });
        accounts = [...accounts, created];
        signIns[b.name] ??= idle();
        return created;
      },
      ...Object.fromEntries(
        names.flatMap((n) => [
          [`/v1/catalog/accounts/${n}/sign-in`, () => signIns[n] ?? idle()],
          [
            `POST /v1/catalog/accounts/${n}/sign-in/sealed`,
            () => {
              if (sealedStatus) return { $status: sealedStatus, detail: 'no' };
              signIns[n] = { ...signIns[n], state: 'waiting_for_receiver' };
              return {};
            },
          ],
          [`/v1/catalog/accounts/${n}/models`, { account: n, added: 0, models: [] }],
        ]),
      ),
      '/v1/teams': [],
      '/v1/agents': [],
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/accounts' });
    await vi.waitFor(() => expect(hive.calls.some((c) => c.url === '/v1/catalog/accounts')).toBe(true));
    await vi.waitFor(() => button('Add account', el));
  }

  const drawer = () => modals(el)[0];
  const text = () => drawer()?.textContent ?? '';
  const labels = () => [...drawer().querySelectorAll('void-field')].map((f) => f.getAttribute('label'));
  const has = (name: string, root: ParentNode = el) => {
    try {
      return !!button(name, root);
    } catch {
      return false;
    }
  };
  const keyInput = () => drawer().querySelector('[data-key-input]') as (HTMLElement & { value: string; type: string }) | null;
  const sealedPosts = (name: string) => hive.writes().filter((c) => c.method === 'POST' && c.url === `/v1/catalog/accounts/${name}/sign-in/sealed`);
  const unseal = (s: string) => JSON.parse(atob(s.replace(/^sealed:/, '')));
  const shown = (attr: string) => !!drawer()?.querySelector(`[${attr}]`);
  async function advance(ms: number) {
    for (let left = ms; left > 0; left -= 1000) {
      vi.advanceTimersByTime(Math.min(1000, left));
      await new Promise((r) => setTimeout(r, 0));
    }
    await new Promise((r) => setTimeout(r, 0));
  }
  async function addAccount(kind = 'anthropic-api') {
    click(button('Add account', el));
    choose(drawer(), 'Kind', kind);
    await vi.waitFor(() => expect(labels()).toContain('How does this account get its key?'));
  }
  async function enterKey(key = KEY) {
    await vi.waitFor(() => expect(keyInput()).toBeTruthy());
    typeIn(drawer(), 'API key', key);
  }
  /** Every request body and URL Hive saw, and everything logged. */
  const everythingSent = () => JSON.stringify([hive.calls, logs, location.href]);

  it.each(['anthropic-api', 'xai-api'])('adds an account (%s) that takes its key here: default keeper, credential named after it, key encrypted', async (kind) => {
    await open();
    await addAccount(kind);
    expect(labels()).not.toContain('Credential');
    typeIn(drawer(), 'Name', 'work');
    click(button('Continue to the key', drawer()));
    await vi.waitFor(() => expect(hive.writes().some((c) => c.url === '/v1/catalog/accounts')).toBe(true));
    const created = hive.writes().find((c) => c.url === '/v1/catalog/accounts')!.body as Record<string, unknown>;
    expect(created).toMatchObject({ name: 'work', kind, base_url: '', keeper: 'keeper-1', credential_ref: '' });

    await vi.waitFor(() => expect(text()).toContain('Enter key: work'));
    // No request yet: nothing to encrypt to.
    expect(keyInput()).toBeNull();
    expect(shown('data-key-preparing')).toBe(true);
    signIns.work = idle({ request: request('work') });
    await advance(3000);
    await enterKey();
    expect(keyInput()!.type).toBe('password');
    click(button('Store key', drawer()));
    await vi.waitFor(() => expect(sealedPosts('work')).toHaveLength(1));

    expect(seal).toHaveBeenCalledWith({ publicKey: 'age1example', content: expect.any(String) });
    expect(JSON.parse(seal.mock.calls[0][0].content)).toEqual({
      version: 1, kind: 'api-key', request_id: 'r1', account_id: 'work', host_id: 'urn:uuid:host', api_key: KEY,
    });
    const body = sealedPosts('work')[0].body as { request_id: string; sealed: string };
    expect(body.request_id).toBe('r1');
    expect(unseal(body.sealed).api_key).toBe(KEY);
    // Only the encrypted form leaves the page.
    expect(everythingSent()).not.toContain(KEY);

    await vi.waitFor(() => expect(shown('data-key-checking')).toBe(true));
    expect(keyInput()).toBeNull();
    // The keeper tried the key and stored it.
    signIns.work = idle({ state: 'connected', connected: true, request: request('work', 'r2') });
    await advance(3000);
    await vi.waitFor(() => expect(shown('data-key-stored')).toBe(true));
    expect(has('Choose a model', drawer())).toBe(true);
  });

  it('offers no base URL for xAI and drops one typed for another kind', async () => {
    await open();
    await addAccount('openai-compatible');
    choose(drawer(), 'How does this account get its key?', 'existing');
    typeIn(drawer(), 'Base URL', 'https://gateway.example.com/v1');
    choose(drawer(), 'Kind', 'xai-api');
    expect(labels()).not.toContain('Base URL');
    typeIn(drawer(), 'Name', 'plain');
    choose(drawer(), 'Credential', 'anthropic-key');
    click(button('Add account', drawer()));
    await vi.waitFor(() => expect(hive.writes().some((c) => c.url === '/v1/catalog/accounts')).toBe(true));
    expect(hive.writes().find((c) => c.url === '/v1/catalog/accounts')!.body).toMatchObject({ kind: 'xai-api', base_url: '', credential_ref: 'anthropic-key' });
  });

  it('shows the reason when the provider refuses the key, and clears the field', async () => {
    accounts = [account('work', 'anthropic-api', { keeper: 'keeper-1', credential_ref: 'work' })];
    signIns.work = idle({ request: request('work') });
    await open();
    await vi.waitFor(() => button('Enter a key for work', el));
    click(button('Enter a key for work', el));
    await enterKey();
    click(button('Store key', drawer()));
    await vi.waitFor(() => expect(sealedPosts('work')).toHaveLength(1));
    signIns.work = idle({ state: 'failed', reason: 'the provider refused the key (401)', request: request('work', 'r2') });
    await advance(3000);
    await vi.waitFor(() => expect(shown('data-key-refused')).toBe(true));
    expect(drawer().querySelector('[data-key-reason]')!.textContent).toBe('The provider refused the key (401)');
    // A new request is open: another key can be entered, the old one is gone.
    expect(keyInput()!.value).toBe('');
  });

  it('replaces the key of an account with a keeper; the old key stays in use until then', async () => {
    accounts = [account('work', 'anthropic-api', { keeper: 'keeper-1', credential_ref: 'work' })];
    signIns.work = idle({ state: 'connected', connected: true, request: request('work') });
    await open();
    await vi.waitFor(() => expect(el.querySelector('[data-signin-account="work"]')!.textContent).toContain('Connected'));
    expect(has('Enter a key for work')).toBe(false);
    menu(el, 'More actions for work', 'key');
    await vi.waitFor(() => expect(text()).toContain('Replace key: work'));
    expect(text()).toContain('The current key stays in use until the new one is checked and stored.');
    await enterKey('sk-new');
    click(button('Replace key', drawer()));
    await vi.waitFor(() => expect(sealedPosts('work')).toHaveLength(1));
    signIns.work = idle({ state: 'failed', connected: true, reason: 'invalid key', request: request('work', 'r2') });
    await advance(3000);
    await vi.waitFor(() => expect(shown('data-key-refused')).toBe(true));
    expect(text()).toContain('The current key is still in use.');
  });

  it('shows no key field and asks for an app update when the helper is missing', async () => {
    delete window.__WORKFORT_SEAL__;
    accounts = [account('work', 'anthropic-api', { keeper: 'keeper-1', credential_ref: 'work' })];
    signIns.work = idle({ request: request('work') });
    await open();
    await vi.waitFor(() => button('Enter a key for work', el));
    click(button('Enter a key for work', el));
    await vi.waitFor(() => expect(shown('data-key-update-app')).toBe(true));
    expect(keyInput()).toBeNull();
    expect(has('Store key', drawer())).toBe(false);
    expect(sealedPosts('work')).toHaveLength(0);
  });

  it('blocks entering a key in the add form without the helper, but allows an existing credential', async () => {
    delete window.__WORKFORT_SEAL__;
    await open();
    await addAccount();
    await vi.waitFor(() => expect(drawer().querySelector('[data-signin-blocked]')?.textContent).toContain('up-to-date WorkFort app'));
    expect((button('Continue to the key', drawer()) as HTMLElement & { disabled: boolean }).disabled).toBe(true);
    choose(drawer(), 'How does this account get its key?', 'existing');
    expect(labels()).toContain('Credential');
    expect(has('Add account', drawer())).toBe(true);
  });

  it('does not offer entering a key without a default keeper', async () => {
    defaultKeeper = '';
    await open();
    click(button('Add account', el));
    choose(drawer(), 'Kind', 'openai-compatible');
    await vi.waitFor(() => expect(labels()).toContain('Credential'));
    await advance(1000);
    expect(labels()).not.toContain('How does this account get its key?');
  });

  it('keeps the existing credential way: no keeper is set', async () => {
    await open();
    await addAccount('google-api');
    choose(drawer(), 'How does this account get its key?', 'existing');
    typeIn(drawer(), 'Name', 'plain');
    choose(drawer(), 'Credential', 'anthropic-key');
    click(button('Add account', drawer()));
    await vi.waitFor(() => expect(hive.writes().some((c) => c.url === '/v1/catalog/accounts')).toBe(true));
    const created = hive.writes().find((c) => c.url === '/v1/catalog/accounts')!.body as Record<string, unknown>;
    expect(created.credential_ref).toBe('anthropic-key');
    expect(created.keeper).toBeUndefined();
  });

  it('says so when no request opens within a minute', async () => {
    accounts = [account('work', 'anthropic-api', { keeper: 'keeper-1', credential_ref: 'work' })];
    await open();
    await vi.waitFor(() => button('Enter a key for work', el));
    click(button('Enter a key for work', el));
    await vi.waitFor(() => expect(shown('data-key-preparing')).toBe(true));
    await advance(SIGN_IN_OPEN_MS);
    await vi.waitFor(() => expect(shown('data-key-no-request')).toBe(true));
    expect(shown('data-key-preparing')).toBe(false);
    expect(has('Try again', drawer())).toBe(true);
  });

  it('says when checking takes longer than usual', async () => {
    accounts = [account('work', 'anthropic-api', { keeper: 'keeper-1', credential_ref: 'work' })];
    signIns.work = idle({ request: request('work') });
    await open();
    await vi.waitFor(() => button('Enter a key for work', el));
    click(button('Enter a key for work', el));
    await enterKey();
    click(button('Store key', drawer()));
    await vi.waitFor(() => expect(shown('data-key-checking')).toBe(true));
    await advance(KEY_CHECK_SLOW_MS + 2000);
    expect(drawer().querySelector('[data-key-checking]')!.textContent).toContain('longer than usual');
  });

  it('clears the key on cancel and never sends it', async () => {
    accounts = [account('work', 'anthropic-api', { keeper: 'keeper-1', credential_ref: 'work' })];
    signIns.work = idle({ request: request('work') });
    await open();
    await vi.waitFor(() => button('Enter a key for work', el));
    click(button('Enter a key for work', el));
    await enterKey();
    click(button('Cancel', drawer()));
    expect(modals(el)).toHaveLength(0);
    expect(sealedPosts('work')).toHaveLength(0);
    // Opening again starts with an empty field.
    click(button('Enter a key for work', el));
    await vi.waitFor(() => expect(keyInput()).toBeTruthy());
    expect(keyInput()!.value).toBe('');
    closeModal(drawer());
    expect(everythingSent()).not.toContain(KEY);
  });

  it('explains seal errors and sends nothing', async () => {
    accounts = [account('work', 'anthropic-api', { keeper: 'keeper-1', credential_ref: 'work' })];
    signIns.work = idle({ request: request('work') });
    seal.mockRejectedValue(new Error('Sealed content is too large'));
    await open();
    await vi.waitFor(() => button('Enter a key for work', el));
    click(button('Enter a key for work', el));
    await enterKey();
    click(button('Store key', drawer()));
    await vi.waitFor(() => expect(text()).toContain('The key is too long.'));
    expect(sealedPosts('work')).toHaveLength(0);
    expect(keyInput()!.value).toBe('');

    seal.mockRejectedValue(new Error('Invalid public key'));
    await enterKey();
    click(button('Store key', drawer()));
    await vi.waitFor(() => expect(text()).toContain("can't use"));

    seal.mockRejectedValue(new Error('Could not seal the content'));
    await enterKey();
    click(button('Store key', drawer()));
    await vi.waitFor(() => expect(text()).toContain('could not be encrypted on this device'));
    expect(sealedPosts('work')).toHaveLength(0);
    expect(everythingSent()).not.toContain(KEY);
  });

  it('reports a request that changed in the meantime', async () => {
    accounts = [account('work', 'anthropic-api', { keeper: 'keeper-1', credential_ref: 'work' })];
    signIns.work = idle({ request: request('work') });
    sealedStatus = 409;
    await open();
    await vi.waitFor(() => button('Enter a key for work', el));
    click(button('Enter a key for work', el));
    await enterKey();
    click(button('Store key', drawer()));
    await vi.waitFor(() => expect(text()).toContain('changed in the meantime'));
    expect(keyInput()!.value).toBe('');
  });
});
