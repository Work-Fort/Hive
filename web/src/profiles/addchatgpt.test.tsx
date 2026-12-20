// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { mount, unmount } from '../index';
import type { AccountSignIn, ProviderAccount } from '../api';
import { type Call, button, choose, click, closeModal, fakeHive, fieldAttr, menu, modals, type as typeIn } from '../testing';
import { SIGN_IN_OPEN_MS, SIGN_IN_POLL_MS, type ProviderSignInResult } from './SignIn';

const account = (name: string, over: Partial<ProviderAccount> = {}) => ({
  name, kind: 'openai-chatgpt', credential_ref: name, keeper: 'keeper-1',
  runtime: 'adjutant-native', harness: 'responses-loop', provider: 'openai-chatgpt', created_at: '', updated_at: '', ...over,
});

const state = (over: Partial<AccountSignIn> = {}): AccountSignIn => ({
  state: 'sign_in_required', connected: false, reason: '', updated_at: null, request: null, ...over,
});

/** The keeper opened a sign-in for the account. */
const opened = (name: string, over: Partial<AccountSignIn> = {}) =>
  state({
    request: {
      version: 1, request_id: 'r1', account_id: name, public_key: 'age1q', host_id: 'h',
      expires_at: '2030-01-01T00:00:00Z', created_at: '2026-12-20T00:00:00Z',
    },
    ...over,
  });

describe('adding a ChatGPT account', () => {
  let el: HTMLElement;
  let accounts: ReturnType<typeof account>[];
  let signIns: Record<string, AccountSignIn>;
  let hive: ReturnType<typeof fakeHive>;

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'setTimeout', 'clearTimeout'] });
    accounts = [];
    signIns = {};
  });

  afterEach(() => {
    unmount(el);
    el.remove();
    vi.unstubAllGlobals();
    vi.useRealTimers();
    delete window.__WORKFORT_PROVIDER_SIGNIN__;
  });

  const desktopApp = (start: (o: { account: string }) => Promise<ProviderSignInResult>, cancel?: () => void) => {
    const fn = vi.fn(start);
    window.__WORKFORT_PROVIDER_SIGNIN__ = { providers: ['openai-chatgpt'], start: fn, cancel };
    return fn;
  };

  async function open(opts: { keeper?: string; routes?: Record<string, unknown> } = {}) {
    const signInRoute = (name: string) => `/v1/catalog/accounts/${name}/sign-in`;
    hive = fakeHive({
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/catalog/credentials': { credentials: [] },
      '/v1/catalog/sign-in-settings': { default_keeper: opts.keeper ?? 'keeper-1' },
      '/v1/catalog/accounts': () => accounts,
      // Like the server: an empty credential is named after the account.
      'POST /v1/catalog/accounts': ({ body }: Call) => {
        const b = body as ProviderAccount;
        const created = account(b.name, { credential_ref: b.credential_ref || b.name, keeper: b.keeper || 'keeper-1' });
        accounts = [...accounts, created];
        signIns[b.name] ??= state();
        return created;
      },
      ...Object.fromEntries(
        ['chatgpt', 'chatgpt-2', 'openai-chatgpt'].map((name) => [signInRoute(name), () => signIns[name]]),
      ),
      '/v1/catalog/accounts/chatgpt/models': { account: 'chatgpt', added: 0, models: [{ id: 'gpt-x' }] },
      ...opts.routes,
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/accounts' });
    await vi.waitFor(() => expect(hive.calls.some((c) => c.url === '/v1/catalog/accounts')).toBe(true));
    await vi.waitFor(() => button('Add account', el));
  }

  const drawer = () => modals(el)[0];
  const creates = () => hive.writes().filter((c) => c.method === 'POST');
  const blocked = () => drawer().querySelector('[data-signin-blocked]')?.textContent ?? '';
  const notice = () => drawer().querySelector('[data-signin-notice]')?.textContent ?? '';
  const shown = () => drawer().querySelector('[data-signin-state]')?.getAttribute('data-signin-state');
  const listed = (name: string) => el.querySelector(`[data-signin-account="${name}"]`)?.textContent ?? '';
  const has = (name: string, root: ParentNode = el) => {
    try {
      return !!button(name, root);
    } catch {
      return false;
    }
  };
  const isDisabled = (name: string) => !!(button(name, drawer()) as HTMLElement & { disabled: boolean }).disabled;
  const nameValue = () =>
    ([...drawer().querySelectorAll('void-field')].find((f) => f.getAttribute('label') === 'Name')!.querySelector('void-input') as
      HTMLElement & { value: string }).value;
  const labels = (root: ParentNode) => [...root.querySelectorAll('void-field')].map((f) => f.getAttribute('label'));

  async function chooseChatGPT() {
    click(button('Add account', el));
    choose(drawer(), 'Kind', 'openai-chatgpt');
    await vi.waitFor(() => expect(blocked() !== '' || !isDisabled('Continue with ChatGPT')).toBe(true));
  }
  async function poll() {
    vi.advanceTimersByTime(SIGN_IN_POLL_MS);
    await Promise.resolve();
  }

  it('creates the first account and signs in without asking for a credential or keeper', async () => {
    const start = desktopApp(async () => {
      signIns.chatgpt = state({ state: 'waiting_for_receiver' });
      return { status: 'delivered' };
    });
    await open();
    await chooseChatGPT();
    expect(nameValue()).toBe('chatgpt');
    const advanced = drawer().querySelector('void-collapsible')!;
    expect(advanced.hasAttribute('open')).toBe(false);
    expect(labels(advanced)).toEqual(expect.arrayContaining(['Keeper']));
    expect(labels(drawer()).filter((l) => !labels(advanced).includes(l))).toEqual(['Kind', 'Name', 'Description']);

    click(button('Continue with ChatGPT', drawer()));
    await vi.waitFor(() => expect(shown()).toBe('sign_in_required'));
    expect(creates()).toHaveLength(1);
    expect(creates()[0].body).toMatchObject({ name: 'chatgpt', kind: 'openai-chatgpt', credential_ref: '', keeper: '' });
    expect(notice()).toContain('Preparing the sign-in');
    expect(start).not.toHaveBeenCalled();

    // The keeper picks the account up; the sign-in starts without another click.
    signIns.chatgpt = opened('chatgpt');
    await poll();
    await vi.waitFor(() => expect(shown()).toBe('waiting_for_receiver'));
    expect(start).toHaveBeenCalledExactlyOnceWith({ provider: 'openai-chatgpt', account: 'chatgpt' });

    signIns.chatgpt = state({ state: 'connected', connected: true });
    await poll();
    await vi.waitFor(() => expect(shown()).toBe('connected'));
    click(button('Choose a model', drawer()));
    await vi.waitFor(() => expect(drawer().textContent).toContain('gpt-x'));
    expect(modals(el)).toHaveLength(1);
    await vi.waitFor(() => expect(listed('chatgpt')).toContain('Connected'));
    expect(has('Sign in to chatgpt')).toBe(false);
  });

  it('suggests a free name for a second account and leaves the first alone', async () => {
    accounts = [account('chatgpt')];
    signIns = { chatgpt: state({ state: 'connected', connected: true }), 'chatgpt-2': opened('chatgpt-2') };
    const start = desktopApp(async () => ({ status: 'cancelled' }));
    await open();
    await vi.waitFor(() => expect(listed('chatgpt')).toContain('Connected'));
    await chooseChatGPT();
    expect(nameValue()).toBe('chatgpt-2');
    click(button('Continue with ChatGPT', drawer()));
    await vi.waitFor(() => expect(start).toHaveBeenCalledWith({ provider: 'openai-chatgpt', account: 'chatgpt-2' }));
    expect(hive.writes()).toHaveLength(1);
  });

  it('keeps a typed name when the kind changes', async () => {
    desktopApp(async () => ({ status: 'cancelled' }));
    await open();
    await chooseChatGPT();
    choose(drawer(), 'Kind', 'claude-acp');
    expect(nameValue()).toBe('');
    typeIn(drawer(), 'Name', 'mine');
    choose(drawer(), 'Kind', 'openai-chatgpt');
    expect(nameValue()).toBe('mine');
  });

  it('says that sign-in is not available without a default keeper, and creates nothing', async () => {
    desktopApp(async () => ({ status: 'cancelled' }));
    await open({ keeper: '' });
    await chooseChatGPT();
    expect(blocked()).toContain("isn't available on this installation");
    expect(isDisabled('Continue with ChatGPT')).toBe(true);
    click(button('Continue with ChatGPT', drawer()));
    drawer().querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
    expect(hive.writes()).toEqual([]);

    // A keeper named by hand works as before.
    typeIn(drawer(), 'Keeper', 'own-keeper');
    expect(blocked()).toBe('');
    click(button('Continue with ChatGPT', drawer()));
    await vi.waitFor(() => expect(creates()[0]?.body).toMatchObject({ keeper: 'own-keeper' }));
  });

  it('says that the desktop app is needed before creating anything', async () => {
    await open();
    await chooseChatGPT();
    expect(blocked()).toContain('WorkFort desktop app');
    expect(isDisabled('Continue with ChatGPT')).toBe(true);
    click(button('Continue with ChatGPT', drawer()));
    expect(hive.writes()).toEqual([]);

    // An account for an existing credential can still be saved.
    typeIn(drawer(), 'Credential name', 'existing');
    click(button('Add account', drawer()));
    await vi.waitFor(() => expect(creates()[0]?.body).toMatchObject({ credential_ref: 'existing' }));
    // Adding goes on to the model and the teams.
    await vi.waitFor(() => expect(button('Finish later', drawer())).toBeTruthy());
  });

  it('shows why the settings could not be read', async () => {
    desktopApp(async () => ({ status: 'cancelled' }));
    await open({ routes: { '/v1/catalog/sign-in-settings': { $status: 500, detail: 'database is down' } } });
    await chooseChatGPT();
    expect(blocked()).toContain('could not be checked');
    expect(isDisabled('Continue with ChatGPT')).toBe(true);
  });

  it('does not suggest the name of another login in the share', async () => {
    desktopApp(async () => ({ status: 'cancelled' }));
    await open({ routes: { '/v1/catalog/credentials': { credentials: [{ source: 'auth_share', ref: 'chatgpt' }] } } });
    await chooseChatGPT();
    expect(nameValue()).toBe('chatgpt-2');
  });

  it('shows a name that is in use on the Name field and asks for another', async () => {
    const start = desktopApp(async () => ({ status: 'cancelled' }));
    await open({ routes: { 'POST /v1/catalog/accounts': { $status: 409, detail: 'already exists' } } });
    await chooseChatGPT();
    typeIn(drawer(), 'Name', 'claude-work');
    click(button('Continue with ChatGPT', drawer()));
    await vi.waitFor(() => expect(fieldAttr(drawer(), 'Name', 'error')).toContain('already in use'));
    expect(drawer().textContent).not.toContain('Not saved');
    expect(nameValue()).toBe('claude-work');
    typeIn(drawer(), 'Name', 'mine');
    expect(fieldAttr(drawer(), 'Name', 'error') ?? '').toBe('');
    expect(start).not.toHaveBeenCalled();
  });

  it('keeps the form when the account cannot be created', async () => {
    const start = desktopApp(async () => ({ status: 'cancelled' }));
    await open({ routes: { 'POST /v1/catalog/accounts': { $status: 500, detail: 'database is down' } } });
    await chooseChatGPT();
    click(button('Continue with ChatGPT', drawer()));
    await vi.waitFor(() => expect(drawer().textContent).toContain('Not saved'));
    expect(nameValue()).toBe('chatgpt');
    expect(fieldAttr(drawer(), 'Kind', 'label')).toBe('Kind');
    expect(start).not.toHaveBeenCalled();
  });

  it('does not start again by itself after a cancel or a failure, but allows a retry', async () => {
    let result: ProviderSignInResult = { status: 'cancelled' };
    signIns.chatgpt = opened('chatgpt');
    const start = desktopApp(async () => result);
    await open();
    await chooseChatGPT();
    click(button('Continue with ChatGPT', drawer()));
    await vi.waitFor(() => expect(notice()).toContain('cancelled'));
    await poll();
    expect(start).toHaveBeenCalledTimes(1);

    result = { status: 'failed', reason: 'browser closed' };
    click(button('Continue with ChatGPT', drawer()));
    await vi.waitFor(() => expect(drawer().textContent).toContain('browser closed'));
    expect(start).toHaveBeenCalledTimes(2);

    // The account stays, and its row offers the sign-in.
    closeModal(drawer());
    await vi.waitFor(() => expect(listed('chatgpt')).toContain('Sign-in required'));
    click(button('Sign in to chatgpt', el));
    await vi.waitFor(() => expect(shown()).toBe('sign_in_required'));
    expect(start).toHaveBeenCalledTimes(2);
    expect(isDisabled('Continue with ChatGPT')).toBe(false);
    expect(creates()).toHaveLength(1);
  });

  it('shows only the reason when the keeper refuses, and lets a later request be started by hand', async () => {
    const start = desktopApp(async () => ({ status: 'cancelled' }));
    await open();
    await chooseChatGPT();
    click(button('Continue with ChatGPT', drawer()));
    await vi.waitFor(() => expect(notice()).toContain('Preparing'));

    signIns.chatgpt = state({ state: 'failed', reason: 'the folder belongs to another login' });
    await poll();
    await vi.waitFor(() => expect(shown()).toBe('failed'));
    expect(drawer().textContent).toContain('the folder belongs to another login');
    expect(notice()).toBe('');
    expect(isDisabled('Continue with ChatGPT')).toBe(true);

    signIns.chatgpt = opened('chatgpt', { state: 'failed', reason: 'the folder belongs to another login' });
    await poll();
    await vi.waitFor(() => expect(isDisabled('Continue with ChatGPT')).toBe(false));
    expect(start).not.toHaveBeenCalled();
    click(button('Continue with ChatGPT', drawer()));
    await vi.waitFor(() => expect(start).toHaveBeenCalledTimes(1));
  });

  it('cancels the sign-in in the app when the drawer closes', async () => {
    const cancel = vi.fn();
    signIns.chatgpt = opened('chatgpt');
    const start = desktopApp(() => new Promise(() => {}), cancel);
    await open();
    await chooseChatGPT();
    click(button('Continue with ChatGPT', drawer()));
    await vi.waitFor(() => expect(notice()).toContain('browser window'));
    closeModal(drawer());
    expect(start).toHaveBeenCalledTimes(1);
    expect(cancel).toHaveBeenCalledTimes(1);
  });

  it('stops waiting for a keeper that does not answer', async () => {
    const start = desktopApp(async () => ({ status: 'cancelled' }));
    await open();
    await chooseChatGPT();
    click(button('Continue with ChatGPT', drawer()));
    await vi.waitFor(() => expect(notice()).toContain('Preparing'));
    vi.advanceTimersByTime(SIGN_IN_OPEN_MS);
    await vi.waitFor(() => expect(notice()).toContain('the sign-in service is not running'));
    // A late answer waits for the user.
    signIns.chatgpt = opened('chatgpt');
    await poll();
    await vi.waitFor(() => expect(isDisabled('Continue with ChatGPT')).toBe(false));
    expect(start).not.toHaveBeenCalled();
  });

  it('lists the state and reason of each account with a Sign in button', async () => {
    accounts = [account('chatgpt'), account('openai-chatgpt'), account('claude', { kind: 'claude-acp', keeper: undefined })];
    signIns = {
      chatgpt: state({ state: 'failed', reason: 'not a Plus plan' }),
      'openai-chatgpt': state({ state: 'waiting_for_receiver' }),
    };
    await open();
    await vi.waitFor(() => expect(listed('chatgpt')).toContain('Sign-in failed'));
    expect(listed('chatgpt')).toContain('not a Plus plan');
    expect(listed('claude')).toBe('-');
    expect(has('Sign in to chatgpt')).toBe(true);
    expect(has('Sign in to claude')).toBe(false);
    expect(has('Sign in to openai-chatgpt')).toBe(false);

    // A waiting sign-in is followed until it is confirmed.
    signIns['openai-chatgpt'] = state({ state: 'connected', connected: true });
    await poll();
    await vi.waitFor(() => expect(listed('openai-chatgpt')).toContain('Connected'));
    menu(el, 'More actions for openai-chatgpt', 'signin');
    await vi.waitFor(() => expect(shown()).toBe('connected'));
  });

  it('keeps the credential and keeper of an existing account on edit', async () => {
    accounts = [account('openai-chatgpt', { credential_ref: 'old-login', keeper: 'chatgpt-keeper' })];
    signIns['openai-chatgpt'] = state({ state: 'connected', connected: true });
    await open({ keeper: 'new-default' });
    await vi.waitFor(() => button('Edit openai-chatgpt', el));
    click(button('Edit openai-chatgpt', el));
    typeIn(drawer(), 'Description', 'Team plan');
    click(button('Save', drawer()));
    await vi.waitFor(() => expect(hive.writes()).toHaveLength(1));
    expect(hive.writes()[0]).toMatchObject({
      method: 'PATCH', body: { credential_ref: 'old-login', keeper: 'chatgpt-keeper', description: 'Team plan' },
    });
  });
});
