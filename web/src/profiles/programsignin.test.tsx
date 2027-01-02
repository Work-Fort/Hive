// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { mount, unmount } from '../index';
import type { AccountSignIn, ProviderAccount, SignInRequest } from '../api';
import { type Call, button, choose, click, closeModal, fakeHive, menu, modals, type as typeIn } from '../testing';
import { SIGN_IN_POLL_MS } from './SignIn';
import { SIGN_IN_CHECK_SLOW_MS, SIGN_IN_SLOW_MS, SIGN_IN_START_EXPIRES_MS, safeLink } from './ProgramSignIn';

const account = (name: string, kind = 'claude-acp', over: Partial<ProviderAccount> = {}): ProviderAccount => ({
  name, kind, credential_ref: name, keeper: 'login-keeper',
  runtime: 'adjutant-acp', harness: kind === 'agy-acp' ? 'agy' : 'claude-agent-acp', provider: kind === 'agy-acp' ? 'google' : 'anthropic',
  created_at: '', updated_at: '', ...over,
});

const idle = (over: Partial<AccountSignIn> = {}): AccountSignIn => ({
  state: 'sign_in_required', connected: false, reason: '', updated_at: null, start_requested_at: null, request: null, ...over,
});

const request = (over: Partial<SignInRequest> = {}): SignInRequest => ({
  version: 1, request_id: 'r1', account_id: 'claude', public_key: 'age1qpub', host_id: 'urn:uuid:host-1',
  url: 'https://login.example.com/start?x=1', needs_input: true,
  expires_at: '2099-01-01T00:00:00Z', created_at: '2026-12-20T00:00:00Z', ...over,
});

const ANSWER = 'ab12-secret-code';

describe.each([
  { kind: 'claude-acp', name: 'claude', provider: 'Claude' },
  { kind: 'agy-acp', name: 'antigravity', provider: 'Antigravity' },
  { kind: 'grok-acp', name: 'grok', provider: 'Grok' },
])('signing in to $provider from the page', ({ kind, name, provider }) => {
  const h = harness();

  it('creates the account, starts, shows the link, sends the sealed answer and connects', async () => {
    await h.open({ loginKeeper: 'login-keeper' });
    click(button('Add account', h.el));
    choose(h.drawer(), 'Kind', kind);
    await vi.waitFor(() => expect(h.fieldValue('Name')).toBe(name));
    expect(h.labels()).toContain(`How do you want to sign in to ${provider}?`);
    expect(h.labels()).not.toContain('Credential');
    click(button(`Sign in to ${provider}`, h.drawer()));

    await vi.waitFor(() => expect(h.starts(name)).toHaveLength(1));
    const created = h.posts('/v1/catalog/accounts')[0].body as Record<string, unknown>;
    expect(created).toMatchObject({ name, kind, keeper: 'login-keeper', credential_ref: '' });
    expect(h.text()).toContain('Preparing the sign-in');
    expect(h.text()).toContain("Teams never sees your sign-in");

    h.signIns[name] = idle({ start_requested_at: new Date().toISOString(), request: request({ account_id: name, user_code: 'ABCD-1234' }) });
    await h.advance(SIGN_IN_POLL_MS);
    expect(h.text()).toContain('Waiting for you to sign in');
    expect(h.text()).not.toContain('Preparing the sign-in');
    const link = h.link()!;
    expect(link.getAttribute('href')).toBe('https://login.example.com/start?x=1');
    expect(link.getAttribute('target')).toBe('_blank');
    expect(link.getAttribute('rel')).toBe('noopener noreferrer');
    expect(h.drawer().querySelector('[data-signin-user-code]')?.textContent).toBe('ABCD-1234');

    click(button('Copy link', h.drawer()));
    await vi.waitFor(() => expect(h.copied).toEqual(['https://login.example.com/start?x=1']));
    click(button('Copy code', h.drawer()));
    await vi.waitFor(() => expect(h.copied).toContain('ABCD-1234'));

    typeIn(h.drawer(), `Code from the ${provider} page`, `  ${ANSWER}  `);
    click(button('Send', h.drawer()));
    await vi.waitFor(() => expect(h.posts(`/v1/catalog/accounts/${name}/sign-in/sealed`)).toHaveLength(1));
    expect(h.seal).toHaveBeenCalledOnce();
    const sealed = h.posts(`/v1/catalog/accounts/${name}/sign-in/sealed`)[0].body as { request_id: string; sealed: string };
    expect(sealed.request_id).toBe('r1');
    expect(h.seal.mock.calls[0][0].publicKey).toBe('age1qpub');
    expect(JSON.parse(h.unseal(sealed.sealed))).toEqual({
      version: 1, kind: 'login-answer', request_id: 'r1', account_id: name, host_id: 'urn:uuid:host-1', answer: ANSWER,
    });
    // The plain answer is in no request.
    expect(JSON.stringify(h.hive.calls)).not.toContain(ANSWER);
    expect(h.inputValue(`Code from the ${provider} page`)).toBeUndefined();
    expect(h.text()).toContain('Waiting for confirmation');

    h.signIns[name] = idle({ state: 'connected', connected: true });
    await h.advance(SIGN_IN_POLL_MS);
    await vi.waitFor(() => expect(h.text()).toContain('You are signed in'));
    expect(button('Choose a model', h.drawer())).toBeTruthy();
    expect(h.drawer().textContent).not.toContain(ANSWER);
  });
});

describe('program sign-in, page behaviour', () => {
  const h = harness();

  /** Opens the sign-in drawer of an existing account and starts. */
  async function started(over: Partial<AccountSignIn> = {}, kind = 'claude-acp') {
    h.accounts = [account('claude', kind)];
    h.signIns.claude = idle(over);
    await h.open({ loginKeeper: 'login-keeper' });
    menu(h.el, 'More actions for claude', 'signin');
    await vi.waitFor(() => expect(h.drawer().querySelector('[data-signin-state]')).toBeTruthy());
  }
  const startNow = async () => {
    const b = [...h.drawer().querySelectorAll('void-button')].find((x) => /^(Sign in|Try again)/.test(x.textContent?.trim() ?? ''))!;
    click(b);
    await vi.waitFor(() => expect(h.starts('claude').length).toBeGreaterThan(0));
  };
  const answerField = () => h.drawer().querySelector('void-field[label="Code from the Claude page"]');

  it('needs_input false with a user code: no field, and the helper is not used', async () => {
    await started();
    await startNow();
    h.signIns.claude = idle({ start_requested_at: new Date().toISOString(), request: request({ needs_input: false, user_code: 'WXYZ' }) });
    await h.advance(SIGN_IN_POLL_MS);
    expect(h.link()).toBeTruthy();
    expect(h.drawer().querySelector('[data-signin-user-code]')?.textContent).toBe('WXYZ');
    expect(answerField()).toBeNull();
    expect(h.seal).not.toHaveBeenCalled();
  });

  it('nothing starts by itself on an existing account, and reopening shows the open request without a start', async () => {
    await started({ request: request() });
    expect(h.starts('claude')).toHaveLength(0);
    expect(h.link()).toBeTruthy();
    closeModal(h.drawer());
    menu(h.el, 'More actions for claude', 'signin');
    await vi.waitFor(() => expect(h.link()).toBeTruthy());
    expect(h.starts('claude')).toHaveLength(0);
  });

  it('overlapping clicks start once', async () => {
    await started();
    const b = button('Sign in to Claude', h.drawer());
    click(b);
    click(b);
    await vi.waitFor(() => expect(h.starts('claude')).toHaveLength(1));
    await h.advance(100);
    expect(h.starts('claude')).toHaveLength(1);
  });

  it('helper missing: nothing starts, with a message to use an up-to-date app', async () => {
    h.noHelper();
    await started();
    expect(h.text()).toContain('up-to-date WorkFort app');
    expect((button('Sign in to Claude', h.drawer()) as HTMLElement & { disabled: boolean }).disabled).toBe(true);
    click(button('Sign in to Claude', h.drawer()));
    await h.advance(100);
    expect(h.starts('claude')).toHaveLength(0);
  });

  it('helper gone after the link: no field and the answer is never sent unencrypted', async () => {
    await started({ start_requested_at: new Date().toISOString(), request: request() });
    h.noHelper();
    await h.advance(SIGN_IN_POLL_MS);
    expect(answerField()).toBeNull();
    expect(h.text()).toContain('up-to-date WorkFort app');
    expect(h.posts('/v1/catalog/accounts/claude/sign-in/sealed')).toHaveLength(0);
  });

  it('a failing seal() is reported in the form and nothing is posted', async () => {
    await started({ request: request() });
    h.seal.mockRejectedValue(new Error(`boom ${ANSWER}`));
    typeIn(h.drawer(), 'Code from the Claude page', ANSWER);
    click(button('Send', h.drawer()));
    await vi.waitFor(() => expect(h.text()).toContain('could not be protected on this device'));
    expect(h.text()).not.toContain(ANSWER);
    expect(h.posts('/v1/catalog/accounts/claude/sign-in/sealed')).toHaveLength(0);
  });

  it('no sign-in service answering: says so after a minute, keeps polling, shows a late link, stops after 5 minutes', async () => {
    await started();
    await startNow();
    expect(h.text()).toContain('Preparing the sign-in');
    expect(h.drawer().querySelector('[data-signin-slow]')).toBeNull();
    await h.advance(SIGN_IN_SLOW_MS + SIGN_IN_POLL_MS);
    expect(h.drawer().querySelector('[data-signin-slow]')).toBeTruthy();
    expect(button('Try again', h.drawer())).toBeTruthy();
    // A late link is still shown.
    h.signIns.claude.request = request();
    await h.advance(SIGN_IN_POLL_MS);
    expect(h.link()).toBeTruthy();
    expect(h.drawer().querySelector('[data-signin-slow]')).toBeNull();
  });

  it('a start that expired offers a new start', async () => {
    await started();
    await startNow();
    await h.advance(SIGN_IN_START_EXPIRES_MS + SIGN_IN_POLL_MS);
    expect(h.drawer().querySelector('[data-signin-preparing]')).toBeNull();
    expect(h.drawer().querySelector('[data-signin-no-answer]')).toBeTruthy();
    expect(button('Try again', h.drawer())).toBeTruthy();
  });

  // Hive leaves an expired start or request out of its answer, with nothing else changed.
  it.each([false, true])('keeps saying that nobody answered once Hive drops the expired start (connected: %s)', async (connected) => {
    const before: Partial<AccountSignIn> = { state: connected ? 'connected' : 'sign_in_required', connected };
    await started(before);
    await startNow();
    await h.advance(SIGN_IN_POLL_MS);
    h.signIns.claude = idle(before);
    await h.advance(3 * SIGN_IN_POLL_MS);
    expect(h.text()).toContain('The sign-in service did not answer.');
    expect(h.text()).not.toContain('You are signed in');
    click(button('Try again', h.drawer()));
    await vi.waitFor(() => expect(h.starts('claude')).toHaveLength(2));
    await vi.waitFor(() => expect(h.text()).not.toContain('did not answer'));
  });

  it('keeps saying that the link ran out once Hive drops the expired request, and forgets it on a report', async () => {
    await started({ request: request() });
    h.signIns.claude = idle();
    await h.advance(3 * SIGN_IN_POLL_MS);
    expect(h.drawer().querySelector('[data-signin-expired]')).toBeTruthy();
    expect(button('Try again', h.drawer())).toBeTruthy();
    h.signIns.claude = idle({ state: 'connected', connected: true });
    await h.advance(SIGN_IN_POLL_MS);
    expect(h.drawer().querySelector('[data-signin-expired]')).toBeNull();
    expect(h.text()).toContain('You are signed in');
  });

  it('a program that fails before the link shows its reason, not that nobody answered', async () => {
    await started();
    await startNow();
    await h.advance(SIGN_IN_POLL_MS);
    h.signIns.claude = idle({ state: 'failed', reason: 'the login program showed no link' });
    await h.advance(SIGN_IN_POLL_MS);
    expect(h.text()).toContain('The login program showed no link');
    expect(h.drawer().querySelector('[data-signin-no-answer]')).toBeNull();
  });

  it('a code that nobody confirms: hides the link, and offers another try after 3 minutes', async () => {
    await started({ request: request() });
    typeIn(h.drawer(), 'Code from the Claude page', ANSWER);
    click(button('Send', h.drawer()));
    await vi.waitFor(() => expect(h.text()).toContain('Checking the code.'));
    expect(h.link()).toBeNull();
    expect(() => button('Try again', h.drawer())).toThrow();
    await h.advance(SIGN_IN_CHECK_SLOW_MS + SIGN_IN_POLL_MS);
    expect(h.text()).toContain('taking longer than usual');
    click(button('Try again', h.drawer()));
    await vi.waitFor(() => expect(h.starts('claude')).toHaveLength(1));
  });

  it('reopened while the answer waits for the service: no second answer', async () => {
    await started({ state: 'waiting_for_receiver', request: request() });
    expect(h.text()).toContain('Checking the code.');
    expect(h.link()).toBeNull();
    expect(answerField()).toBeNull();
  });

  it('when copying fails, shows the link itself to select', async () => {
    vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText: async () => Promise.reject(new Error('no')) } });
    await started({ request: request() });
    click(button('Copy link', h.drawer()));
    await vi.waitFor(() => expect(h.drawer().querySelector('[data-signin-copy-failed]')?.textContent).toContain('https://login.example.com/start?x=1'));
    expect(h.drawer().querySelector('void-alert')).toBeNull();
  });

  it('an error about the code goes away when the sign-in changes', async () => {
    await started({ request: request() });
    h.sealedStatus = 409;
    typeIn(h.drawer(), 'Code from the Claude page', ANSWER);
    click(button('Send', h.drawer()));
    await vi.waitFor(() => expect(h.text()).toContain('The code was not sent'));
    h.signIns.claude = idle({ state: 'connected', connected: true });
    await h.advance(SIGN_IN_POLL_MS);
    expect(h.text()).not.toContain('The code was not sent');
    expect(h.text()).toContain('You are signed in');
  });

  it('a request past expires_at hides the link and the field and offers a new start', async () => {
    await started({ request: request({ expires_at: new Date(Date.now() + 10_000).toISOString() }) });
    expect(h.link()).toBeTruthy();
    expect(answerField()).toBeTruthy();
    await h.advance(11_000);
    expect(h.link()).toBeNull();
    expect(answerField()).toBeNull();
    expect(h.drawer().querySelector('[data-signin-expired]')).toBeTruthy();
    expect(button('Try again', h.drawer())).toBeTruthy();
  });

  it('a new request while typing drops the old link and the typed answer', async () => {
    await started({ request: request() });
    typeIn(h.drawer(), 'Code from the Claude page', ANSWER);
    expect(h.inputValue('Code from the Claude page')).toBe(ANSWER);
    h.signIns.claude = idle({ request: request({ request_id: 'r2', url: 'https://login.example.com/second' }) });
    await h.advance(SIGN_IN_POLL_MS);
    expect(h.link()!.getAttribute('href')).toBe('https://login.example.com/second');
    expect(h.inputValue('Code from the Claude page') ?? '').toBe('');
    expect(h.drawer().querySelector('[data-signin-note]')).toBeTruthy();
  });

  it('409 on start reads the state again; 403 names the missing permission', async () => {
    await started();
    h.startStatus = 409;
    h.signIns.claude = idle({ request: request({ request_id: 'r9' }) });
    click(button('Sign in to Claude', h.drawer()));
    await vi.waitFor(() => expect(h.text()).toContain('has changed in the meantime'));
    expect(h.link()).toBeTruthy();

    h.signIns.claude = idle();
    await h.advance(SIGN_IN_POLL_MS);
    h.startStatus = 403;
    click(button('Try again', h.drawer()));
    await vi.waitFor(() => expect(h.text()).toContain("don't have the permission"));
  });

  it('409 on sealed reads the state again and keeps the answer out of the message', async () => {
    await started({ request: request() });
    h.sealedStatus = 409;
    typeIn(h.drawer(), 'Code from the Claude page', ANSWER);
    click(button('Send', h.drawer()));
    await vi.waitFor(() => expect(h.text()).toContain('has changed in the meantime'));
    expect(h.text()).not.toContain(ANSWER);
  });

  it('failed while the old sign-in still works: shows both, and trying again gives a new link and an empty field', async () => {
    await started({ state: 'failed', connected: true, reason: 'The page said no.' });
    expect(h.text()).toContain('The page said no.');
    expect(h.text()).toContain('Your current sign-in still works.');
    await startNow();
    h.signIns.claude = idle({ state: 'failed', connected: true, request: request({ request_id: 'r5', url: 'https://login.example.com/new' }) });
    await h.advance(SIGN_IN_POLL_MS);
    expect(h.link()!.getAttribute('href')).toBe('https://login.example.com/new');
    expect(h.inputValue('Code from the Claude page') ?? '').toBe('');
  });

  it('after the code is sent: says it is checking, offers no second answer, and shows a failure after 2 minutes as sent', async () => {
    await started({ request: request() });
    typeIn(h.drawer(), 'Code from the Claude page', ANSWER);
    click(button('Send', h.drawer()));
    await vi.waitFor(() => expect(h.text()).toContain('Checking the code. This can take up to 2 minutes.'));
    expect(answerField()).toBeNull();
    await h.advance(120_000);
    expect(h.text()).toContain('Checking the code.');
    expect(h.drawer().querySelector('[data-signin-slow]')).toBeNull();
    h.signIns.claude = idle({ state: 'failed', reason: 'the login did not accept the answer; the code may be wrong or expired' });
    await h.advance(SIGN_IN_POLL_MS);
    expect(h.drawer().querySelector('[data-signin-reason]')!.textContent).toBe('The login did not accept the answer; the code may be wrong or expired');
    expect(h.text()).not.toContain('Checking the code');
    expect(button('Try again', h.drawer())).toBeTruthy();
  });

  it('shows an unknown reason as it is, and its own text for an empty one', async () => {
    await started({ state: 'failed', reason: 'zzz something new' });
    expect(h.drawer().querySelector('[data-signin-reason]')!.textContent).toBe('Zzz something new');
    h.signIns.claude = idle({ state: 'failed', reason: '' });
    await h.advance(SIGN_IN_POLL_MS);
    expect(h.drawer().querySelector('[data-signin-reason]')!.textContent).toBe('The sign-in did not work. You can try again.');
  });

  it('refuses an answer with line breaks before sealing, without repeating it', async () => {
    await started({ request: request() });
    typeIn(h.drawer(), 'Code from the Claude page', `${ANSWER}\nsecond line`);
    click(button('Send', h.drawer()));
    await vi.waitFor(() => expect(h.text()).toContain('must be one line'));
    expect(h.text()).not.toContain(ANSWER);
    expect(h.seal).not.toHaveBeenCalled();
    expect(h.posts('/v1/catalog/accounts/claude/sign-in/sealed')).toHaveLength(0);
  });

  it('a renewal that failed without a start shows in the list with "Sign in again"', async () => {
    h.accounts = [account('claude')];
    h.signIns.claude = idle({ state: 'failed', connected: false, reason: 'the sign-in could not be renewed; please sign in again' });
    await h.open({ loginKeeper: 'login-keeper' });
    await vi.waitFor(() => expect(button('Sign in again to claude', h.el)).toBeTruthy());
    expect(h.el.querySelector('[data-signin-account="claude"]')!.textContent).toContain('The sign-in could not be renewed; please sign in again');
  });

  it.each(['http://login.example.com/x', 'javascript:alert(1)', 'not a url', 'data:text/html,hi'])('does not show %s as a link', async (url) => {
    await started({ request: request({ url }) });
    expect(h.link()).toBeNull();
    expect(h.drawer().querySelector(`a[href="${url}"]`)).toBeNull();
    expect(h.drawer().querySelector('[data-signin-unsafe]')).toBeTruthy();
    expect(safeLink(url)).toBeNull();
  });
});

describe('program sign-in, accounts and form', () => {
  const h = harness();

  it('without a default login keeper: the usual form with a hint, and an existing sign-in still works', async () => {
    await h.open({ loginKeeper: '' });
    click(button('Add account', h.el));
    choose(h.drawer(), 'Kind', 'claude-acp');
    await vi.waitFor(() => expect(h.drawer().querySelector('[data-signin-hint]')).toBeTruthy());
    expect(h.drawer().querySelector('[data-signin-hint]')!.textContent).toContain('not set up on this installation');
    expect(h.labels().some((l) => l?.startsWith('How do you want'))).toBe(false);
    typeIn(h.drawer(), 'Name', 'work');
    typeIn(h.drawer(), 'Credential name', 'work-login');
    click(button('Add account', h.drawer()));
    await vi.waitFor(() => expect(h.posts('/v1/catalog/accounts')).toHaveLength(1));
    const body = h.posts('/v1/catalog/accounts')[0].body as Record<string, unknown>;
    expect(body).toMatchObject({ name: 'work', credential_ref: 'work-login' });
    expect(body).not.toHaveProperty('keeper');
  });

  it('a server without default_login_keeper behaves the same', async () => {
    await h.open({ loginKeeper: undefined });
    click(button('Add account', h.el));
    choose(h.drawer(), 'Kind', 'agy-acp');
    await vi.waitFor(() => expect(h.drawer().querySelector('[data-signin-hint]')).toBeTruthy());
  });

  it('"Use an existing sign-in" is today\'s form without a keeper', async () => {
    await h.open({ loginKeeper: 'login-keeper' });
    click(button('Add account', h.el));
    choose(h.drawer(), 'Kind', 'claude-acp');
    await vi.waitFor(() => expect(h.labels().some((l) => l?.startsWith('How do you want'))).toBe(true));
    choose(h.drawer(), 'How do you want to sign in to Claude?', 'existing');
    expect(h.labels()).toContain('Credential');
    choose(h.drawer(), 'Credential', ' custom');
    typeIn(h.drawer(), 'Name', 'old');
    typeIn(h.drawer(), 'Custom credential name', 'old-login');
    click(button('Add account', h.drawer()));
    await vi.waitFor(() => expect(h.posts('/v1/catalog/accounts')).toHaveLength(1));
    const body = h.posts('/v1/catalog/accounts')[0].body as Record<string, unknown>;
    expect(body).toMatchObject({ name: 'old', credential_ref: 'old-login' });
    expect(body).not.toHaveProperty('keeper');
    expect(h.starts('old')).toHaveLength(0);
  });

  it('"Sign in here" without the helper is blocked, and the other way stays possible', async () => {
    h.noHelper();
    await h.open({ loginKeeper: 'login-keeper' });
    click(button('Add account', h.el));
    choose(h.drawer(), 'Kind', 'claude-acp');
    await vi.waitFor(() => expect(h.drawer().querySelector('[data-signin-blocked]')).toBeTruthy());
    expect(h.drawer().querySelector('[data-signin-blocked]')!.textContent).toContain('up-to-date WorkFort app');
    expect((button('Sign in to Claude', h.drawer()) as HTMLElement & { disabled: boolean }).disabled).toBe(true);
    choose(h.drawer(), 'How do you want to sign in to Claude?', 'existing');
    expect(h.drawer().querySelector('[data-signin-blocked]')).toBeNull();
  });

  it('an existing account without a keeper has no sign-in button, and saving another field sends no keeper', async () => {
    h.accounts = [account('plain', 'claude-acp', { keeper: undefined })];
    await h.open({ loginKeeper: 'login-keeper' });
    await vi.waitFor(() => button('Edit plain', h.el));
    expect(() => button('Sign in to plain', h.el)).toThrow();
    expect(() => menu(h.el, 'More actions for plain', 'signin')).toThrow();
    click(button('Edit plain', h.el));
    typeIn(h.drawer(), 'Description', 'changed');
    click(button('Save', h.drawer()));
    await vi.waitFor(() => expect(h.writes('PATCH')).toHaveLength(1));
    expect(h.writes('PATCH')[0].body).not.toHaveProperty('keeper');
  });

  it('an existing account with a keeper is signed in to, and saving another field leaves the keeper alone', async () => {
    h.accounts = [account('claude')];
    h.signIns.claude = idle({ state: 'connected', connected: true });
    await h.open({ loginKeeper: 'other-keeper' });
    // Connected: only in the menu, as for ChatGPT.
    await vi.waitFor(() => expect(h.el.querySelector('[data-signin-account="claude"]')?.textContent).toContain('Connected'));
    expect(() => button('Sign in again to claude', h.el)).toThrow();
    menu(h.el, 'More actions for claude', 'signin');
    await vi.waitFor(() => expect(button('Sign in again', h.drawer())).toBeTruthy());
    closeModal(h.drawer());
    click(button('Edit claude', h.el));
    typeIn(h.drawer(), 'Description', 'changed');
    click(button('Save', h.drawer()));
    await vi.waitFor(() => expect(h.writes('PATCH')).toHaveLength(1));
    expect(h.writes('PATCH')[0].body).not.toHaveProperty('keeper');
  });

  it('Copilot is not offered: no choice of sign-in, no sign-in button', async () => {
    h.accounts = [account('copilot', 'github-copilot')];
    await h.open({ loginKeeper: 'login-keeper' });
    await vi.waitFor(() => button('Edit copilot', h.el));
    expect(() => button('Sign in to copilot', h.el)).toThrow();
    expect(() => menu(h.el, 'More actions for copilot', 'signin')).toThrow();
    click(button('Add account', h.el));
    choose(h.drawer(), 'Kind', 'github-copilot');
    await h.advance(100);
    expect(h.labels().some((l) => l?.startsWith('How do you want'))).toBe(false);
    expect(h.drawer().querySelector('[data-signin-hint]')).toBeNull();
    expect(h.signInGets('copilot')).toBe(0);
  });

  it('API key accounts are unchanged', async () => {
    h.accounts = [account('api', 'anthropic-api', { keeper: undefined, runtime: 'adjutant-native', harness: 'anthropic-loop' })];
    await h.open({ loginKeeper: 'login-keeper' });
    await vi.waitFor(() => button('Edit api', h.el));
    expect(() => button('Sign in to api', h.el)).toThrow();
    expect(h.signInGets('api')).toBe(0);
  });
});

/** A stand-in for the API and the WorkFort app's encryption helper. */
function harness() {
  const h = {
    el: undefined as unknown as HTMLElement,
    hive: undefined as unknown as ReturnType<typeof fakeHive>,
    accounts: [] as ProviderAccount[],
    signIns: {} as Record<string, AccountSignIn>,
    copied: [] as string[],
    startStatus: 0,
    sealedStatus: 0,
    seal: vi.fn<(o: { publicKey: string; content: string }) => Promise<string>>(),
    unseal: (s: string) => atob(s.replace(/^sealed:/, '')),
    noHelper: () => {
      delete window.__WORKFORT_SEAL__;
    },
    drawer: () => modals(h.el)[0],
    text: () => h.drawer()?.textContent ?? '',
    link: () => h.drawer().querySelector<HTMLAnchorElement>('a[data-signin-url]'),
    labels: () => [...h.drawer().querySelectorAll('void-field')].map((f) => f.getAttribute('label')),
    fieldValue: (label: string) =>
      ([...h.drawer().querySelectorAll('void-field')].find((f) => f.getAttribute('label') === label)?.querySelector('void-input') as
        | (HTMLElement & { value: string })
        | null)?.value,
    inputValue: (label: string) => h.fieldValue(label) || undefined,
    posts: (url: string) => h.hive.writes().filter((c) => c.method === 'POST' && c.url === url),
    writes: (method: string) => h.hive.writes().filter((c) => c.method === method),
    starts: (name: string) => h.posts(`/v1/catalog/accounts/${name}/sign-in/start`),
    signInGets: (name: string) => h.hive.calls.filter((c) => c.method === 'GET' && c.url === `/v1/catalog/accounts/${name}/sign-in`).length,
    /** Moves the clock and lets the reads that it triggers finish. */
    async advance(ms: number) {
      for (let left = ms; left > 0; left -= 1000) {
        vi.advanceTimersByTime(Math.min(1000, left));
        await new Promise((r) => setTimeout(r, 0));
      }
      await new Promise((r) => setTimeout(r, 0));
    },
    async open(opts: { loginKeeper?: string }) {
      const names = ['claude', 'antigravity', 'grok', 'old', 'work', 'plain', 'copilot', 'api'];
      h.hive = fakeHive({
        '/v1/health': { status: 'healthy', checks: [] },
        '/v1/catalog/credentials': { credentials: [] },
        '/v1/catalog/sign-in-settings': { default_keeper: '', ...(opts.loginKeeper === undefined ? {} : { default_login_keeper: opts.loginKeeper }) },
        '/v1/catalog/accounts': () => h.accounts,
        'POST /v1/catalog/accounts': ({ body }: Call) => {
          const b = body as ProviderAccount;
          const created = account(b.name, b.kind, { keeper: b.keeper, credential_ref: b.credential_ref || b.name });
          h.accounts = [...h.accounts, created];
          h.signIns[b.name] ??= idle();
          return created;
        },
        ...Object.fromEntries(
          names.flatMap((n) => [
            [`/v1/catalog/accounts/${n}/sign-in`, () => h.signIns[n] ?? idle()],
            [
              `POST /v1/catalog/accounts/${n}/sign-in/start`,
              () => {
                if (h.startStatus) return { $status: h.startStatus, detail: 'no' };
                h.signIns[n] = { ...(h.signIns[n] ?? idle()), start_requested_at: new Date().toISOString(), request: null };
                return {};
              },
            ],
            [`POST /v1/catalog/accounts/${n}/sign-in/sealed`, () => (h.sealedStatus ? { $status: h.sealedStatus, detail: 'no' } : {})],
            [`PATCH /v1/catalog/accounts/${n}`, ({ body }: Call) => ({ ...account(n), ...(body as object) })],
            [`/v1/catalog/accounts/${n}/models`, { account: n, added: 0, models: [] }],
          ]),
        ),
        '/v1/teams': [],
        '/v1/agents': [],
      });
      h.el = document.createElement('div');
      document.body.append(h.el);
      mount(h.el, { apiBase: '', route: '/hive/accounts' });
      await vi.waitFor(() => expect(h.hive.calls.some((c) => c.url === '/v1/catalog/accounts')).toBe(true));
      await vi.waitFor(() => button('Add account', h.el));
    },
  };
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] });
    h.accounts = [];
    h.signIns = {};
    h.copied = [];
    h.startStatus = 0;
    h.sealedStatus = 0;
    h.seal.mockReset();
    h.seal.mockImplementation(async ({ content }) => `sealed:${btoa(content)}`);
    window.__WORKFORT_SEAL__ = { seal: (o) => h.seal(o) };
    vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText: async (t: string) => void h.copied.push(t) } });
  });
  afterEach(() => {
    if (h.el) {
      unmount(h.el);
      h.el.remove();
    }
    vi.unstubAllGlobals();
    vi.useRealTimers();
    delete window.__WORKFORT_SEAL__;
  });
  return h;
}
