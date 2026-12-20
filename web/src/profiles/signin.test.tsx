// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import { mount, unmount } from '../index';
import type { AccountSignIn } from '../api';
import { SIGN_IN_POLL_MS, signInStateView } from './SignIn';

const request = {
  version: 1, request_id: 'r1', account_id: 'gpt', public_key: 'age1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq',
  host_id: 'urn:uuid:1', expires_at: '2030-01-01T00:00:00Z', created_at: '2026-12-18T00:00:00Z',
};

const base: Record<string, unknown> = {
  '/v1/health': { status: 'healthy', checks: [] },
  '/v1/teams': [],
  '/v1/agents': [],
  '/v1/catalog/accounts': [
    { name: 'gpt', kind: 'openai-chatgpt', credential_ref: 'login', keeper: 'keeper-1', runtime: 'adjutant-native', harness: 'responses-loop', provider: 'openai-chatgpt' },
    { name: 'api', kind: 'openai-compatible', base_url: 'http://h/v1', runtime: 'adjutant-native', harness: 'openai-loop', provider: 'openai-compatible' },
  ],
  '/v1/catalog/credentials': { credentials: [] },
};

describe('ChatGPT sign-in', () => {
  let el: HTMLElement | undefined;
  let signIn: AccountSignIn;
  let reads: number;

  async function open(initial: AccountSignIn) {
    signIn = initial;
    reads = 0;
    vi.stubGlobal('fetch', async (url: string) => {
      if (url === '/v1/catalog/accounts/gpt/sign-in') {
        reads++;
        return new Response(JSON.stringify(signIn));
      }
      return new Response(JSON.stringify(base[url] ?? []));
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el!, { apiBase: '', route: '/hive/accounts' });
    // Sign in is a row action of the accounts it applies to only.
    const item = (account: string) =>
      button(`More actions for ${account}`)?.closest('void-dropdown-menu')?.querySelector('void-dropdown-menu-item[value="signin"]');
    await vi.waitFor(() => expect(item('gpt')).toBeTruthy());
    expect(button('More actions for api')).toBeTruthy();
    expect(item('api')).toBeFalsy();
    item('gpt')!.dispatchEvent(new CustomEvent('void-select', { bubbles: true, detail: { value: 'signin' } }));
    flush();
    await vi.waitFor(() => expect(el!.querySelector('[data-signin-state]')).toBeTruthy());
  }

  afterEach(() => {
    if (el) {
      unmount(el);
      el.remove();
    }
    vi.unstubAllGlobals();
    vi.useRealTimers();
    delete window.__WORKFORT_PROVIDER_SIGNIN__;
  });

  const button = (name: string) =>
    [...el!.querySelectorAll('void-button')].find((b) => b.getAttribute('aria-label') === name || b.textContent?.trim() === name) as
      | (HTMLElement & { disabled: boolean })
      | undefined;
  const click = (name: string) => {
    button(name)!.dispatchEvent(new CustomEvent('void-click', { bubbles: true }));
    flush();
  };
  const continueButton = () => button('Continue with ChatGPT')!;
  const shownState = () => el!.querySelector('[data-signin-state]')!.getAttribute('data-signin-state');
  const notice = () => el!.querySelector('[data-signin-notice]')?.textContent ?? '';
  const drawerText = () => el!.querySelector('void-drawer')!.textContent ?? '';
  const state = (over: Partial<AccountSignIn>): AccountSignIn => ({
    state: 'sign_in_required', connected: false, reason: '', updated_at: null, request, ...over,
  });
  const desktopApp = (start: () => Promise<{ status: 'delivered' | 'cancelled' | 'failed'; reason?: string }>) => {
    const fn = vi.fn(start);
    window.__WORKFORT_PROVIDER_SIGNIN__ = { providers: ['openai-chatgpt'], start: fn };
    return fn;
  };

  it('labels each state', () => {
    expect(signInStateView('sign_in_required').label).toBe('Sign-in required');
    expect(signInStateView('connected').label).toBe('Connected');
    expect(signInStateView('failed').label).toBe('Sign-in failed');
    expect(signInStateView('waiting_for_receiver').label).toBe('Waiting for confirmation');
  });

  it('says the desktop app is needed without it', async () => {
    await open(state({ state: 'failed', reason: 'not a Plus plan', connected: true, updated_at: '2026-12-18T00:00:00Z' }));
    expect(shownState()).toBe('failed');
    expect(drawerText()).toContain('not a Plus plan');
    expect(drawerText()).toContain('The current sign-in still works.');
    expect(notice()).toContain('WorkFort desktop app');
    expect(continueButton().disabled).toBe(true);
  });

  it('needs the bridge to offer openai-chatgpt', async () => {
    window.__WORKFORT_PROVIDER_SIGNIN__ = { providers: ['other'], start: vi.fn() };
    await open(state({}));
    expect(notice()).toContain('WorkFort desktop app');
    expect(continueButton().disabled).toBe(true);
  });

  it('disables the button while no request is open', async () => {
    desktopApp(async () => ({ status: 'delivered' }));
    await open(state({ request: null }));
    expect(shownState()).toBe('sign_in_required');
    expect(notice()).toContain('the sign-in service is not running');
    expect(continueButton().disabled).toBe(true);
  });

  it('waits for the keeper after a delivery until it reports connected', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    const start = desktopApp(async () => {
      signIn = state({ state: 'waiting_for_receiver' });
      return { status: 'delivered' };
    });
    await open(state({}));
    expect(continueButton().disabled).toBe(false);

    click('Continue with ChatGPT');
    expect(start).toHaveBeenCalledWith({ provider: 'openai-chatgpt', account: 'gpt' });
    await vi.waitFor(() => expect(shownState()).toBe('waiting_for_receiver'));
    expect(notice()).toContain('Waiting for confirmation');
    expect(continueButton().disabled).toBe(true);

    // Still waiting: delivered is not connected.
    const before = reads;
    vi.advanceTimersByTime(SIGN_IN_POLL_MS);
    await vi.waitFor(() => expect(reads).toBeGreaterThan(before));
    expect(shownState()).toBe('waiting_for_receiver');

    signIn = state({ state: 'connected', connected: true, request: null });
    vi.advanceTimersByTime(SIGN_IN_POLL_MS);
    await vi.waitFor(() => expect(shownState()).toBe('connected'));
    expect(notice()).toContain('You are signed in.');
    expect(button('Continue with ChatGPT')).toBeUndefined();
    expect(button('Choose a model')).toBeTruthy();
  });

  it('allows another try after a cancel or a failure', async () => {
    let result: { status: 'cancelled' | 'failed'; reason?: string } = { status: 'cancelled' };
    const start = desktopApp(async () => result);
    await open(state({}));

    click('Continue with ChatGPT');
    await vi.waitFor(() => expect(notice()).toContain('cancelled'));
    expect(continueButton().disabled).toBe(false);

    result = { status: 'failed', reason: 'browser closed' };
    click('Continue with ChatGPT');
    await vi.waitFor(() => expect(drawerText()).toContain('browser closed'));
    expect(continueButton().disabled).toBe(false);
    expect(start).toHaveBeenCalledTimes(2);
  });
});
