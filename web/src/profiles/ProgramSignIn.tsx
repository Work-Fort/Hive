import { Show, createSignal, onSettled } from 'solid-js';
import { on } from '../events';
import { APIError, type AccountSignIn, type ProviderAccount } from '../api';
import { useBusy } from '../busy';
import { createReload } from '../reactive';
import { ErrorAlert } from './shared';
import { signInProgram } from './model';
import { SIGN_IN_POLL_MS, signInStateView } from './SignIn';
import { ProfilesStore, errorText } from './store';

/** How long a start may go without a link or a report before the drawer says the service is not answering. */
export const SIGN_IN_SLOW_MS = 60_000;
/** A start expires after this long. */
export const SIGN_IN_START_EXPIRES_MS = 5 * 60_000;
/** A wrong code can take 2 minutes to be refused; after this long the drawer offers another try. */
export const SIGN_IN_CHECK_SLOW_MS = 3 * 60_000;

/** Encrypts to the public key of an open request. Set by the WorkFort app (v0.63.0 and later). */
export interface SealHelper {
  seal(options: { publicKey: string; content: string }): Promise<string> | string;
}

declare global {
  interface Window {
    __WORKFORT_SEAL__?: SealHelper;
  }
}

/** Whether this page can encrypt an answer. Checked every time: the app may set it late. */
export const canSeal = (): boolean => typeof window !== 'undefined' && typeof window.__WORKFORT_SEAL__?.seal === 'function';

/** The reason as the keeper sends it, with a capital first letter. Never compared or mapped: only shown. */
export function reasonText(reason: string | undefined): string {
  const r = (reason ?? '').trim();
  return r ? r.charAt(0).toUpperCase() + r.slice(1) : '';
}

/** A link that is safe to show: https only. Null for anything else. */
export function safeLink(url: string | undefined): string | null {
  if (!url) return null;
  try {
    const parsed = new URL(url);
    return parsed.protocol === 'https:' ? parsed.href : null;
  } catch {
    return null;
  }
}

const UPDATE_APP = 'Signing in from here needs an up-to-date WorkFort app. Open this page in the latest WorkFort app.';

/** Signs in to an account with its provider's own program. The link exists only while it runs, so the click starts it. */
export function ProgramSignInDrawer(props: {
  store: ProfilesStore;
  account: ProviderAccount;
  /** Start as soon as the first read shows nothing under way: the user just asked for it. */
  autoStart?: boolean;
  onChooseModel: () => void;
  onClose: () => void;
}) {
  const { store, account } = props;
  useBusy();
  const provider = signInProgram(account.kind)?.provider ?? 'the provider';
  const signIn = createReload<AccountSignIn | undefined>(
    () => account.name,
    () => store.client().getSignIn(account.name),
    undefined,
  );
  const [now, setNow] = createSignal(Date.now());
  const [answer, setAnswer] = createSignal('');
  /** The request that the answer was sent for. */
  const [sentFor, setSentFor] = createSignal('');
  const [starting, setStarting] = createSignal(false);
  const [sending, setSending] = createSignal(false);
  const [failure, setFailure] = createSignal<{ title: string; message: string }>();
  const notStarted = (message: string) => setFailure({ title: 'The sign-in was not started', message });
  const notSent = (message: string) => setFailure({ title: 'The code was not sent', message });
  const [note, setNote] = createSignal('');
  const [copied, setCopied] = createSignal('');
  /** Copying failed: show the text itself, so that the user can select it. */
  const [copyFailed, setCopyFailed] = createSignal('');
  /** When this page first saw that a code is being checked. */
  const [checkingSince, setCheckingSince] = createSignal<number>();
  /** What ran out without a report. Hive stops returning it then, so this page has to remember it. */
  const [ranOut, setRanOut] = createSignal<'' | 'start' | 'link'>('');

  // When this page first saw the pending start: the browser's own clock, so a server clock that differs does not matter.
  let seenStart: string | null | undefined;
  const [startSeenAt, setStartSeenAt] = createSignal<number>();
  let seenRequest = '';
  let seenReport = '';
  let autoStarted = false;
  let locked = false;
  let closed = false;

  const read = async () => {
    await signIn.reload();
    if (closed) return;
    const s = signIn.value();
    if (!s) return;
    const started = s.start_requested_at ?? null;
    const key = s.request ? `${s.request.request_id}|${s.request.url ?? ''}` : '';
    const report = JSON.stringify([s.state, s.connected, s.reason, s.updated_at]);
    // Gone without any change reported: it expired.
    if (started || key || report !== seenReport) setRanOut('');
    else if (seenRequest) setRanOut('link');
    else if (seenStart) setRanOut('start');
    if (report !== seenReport) setFailure(undefined);
    seenReport = report;
    if (started !== seenStart) {
      seenStart = started;
      setStartSeenAt(started ? Date.now() : undefined);
    }
    // A request that is not the one the user was looking at: drop the old link and the typed answer.
    if (key !== seenRequest) {
      setNote(seenRequest && key ? 'A new sign-in was started. The link below is the new one.' : '');
      seenRequest = key;
      setAnswer('');
      setSentFor('');
      setCopied('');
      setCopyFailed('');
      setCheckingSince(undefined);
    }
    if (s.state === 'waiting_for_receiver') setCheckingSince((t) => t ?? Date.now());
    if (props.autoStart && !autoStarted) {
      autoStarted = true;
      if (!s.request?.url && !started && canSeal()) void start();
    }
  };

  onSettled(() => {
    void read();
    const poll = setInterval(() => void read(), SIGN_IN_POLL_MS);
    const tick = setInterval(() => setNow(Date.now()), 1000);
    return () => {
      clearInterval(poll);
      clearInterval(tick);
    };
  });

  const state = () => signIn.value();
  const request = () => state()?.request ?? null;
  const expired = () => {
    const r = request();
    if (!r) return false;
    const at = Date.parse(r.expires_at);
    return Number.isFinite(at) && at <= now();
  };
  /** The request that the user can act on. */
  const live = () => (expired() ? null : request());
  const link = () => safeLink(live()?.url);
  const unsafeLink = () => !!live()?.url && !link();
  const pendingFor = () => {
    const seen = startSeenAt();
    return seen === undefined ? 0 : now() - seen;
  };
  /** A start waits for the program's link. */
  const preparing = () => !live()?.url && (starting() || (!!state()?.start_requested_at && pendingFor() < SIGN_IN_START_EXPIRES_MS));
  /** A start that nobody answered before it expired. */
  const lapsed = () => !live()?.url && !starting() && !!state()?.start_requested_at && pendingFor() >= SIGN_IN_START_EXPIRES_MS;
  const slow = () => preparing() && !starting() && pendingFor() >= SIGN_IN_SLOW_MS;
  const sent = () => !!live() && sentFor() === live()!.request_id;
  const waiting = () => sent() || state()?.state === 'waiting_for_receiver';
  const checkingSlow = () => waiting() && now() - (checkingSince() ?? now()) >= SIGN_IN_CHECK_SLOW_MS;
  const progress = () => !!link() || preparing() || waiting();
  const connected = () => state()?.state === 'connected' && !progress();
  const failed = () => state()?.state === 'failed' && !progress();

  const explain = async (err: unknown, sending: boolean) => {
    const say = sending ? notSent : notStarted;
    if (err instanceof APIError && err.status === 409) {
      // Read first: a changed state clears older messages.
      await read();
      say('The sign-in has changed in the meantime. Someone may have started it again, or it ran out. This page shows where it stands now.');
    } else if (err instanceof APIError && err.status === 403) {
      say("You don't have the permission to sign in this account. Ask the person who runs this WorkFort installation.");
    } else {
      // The answer is a secret: say nothing of what was sent.
      say(sending ? 'Something went wrong on the way. Try again.' : errorText(err));
    }
  };

  const start = async () => {
    if (locked || closed) return;
    if (!canSeal()) {
      notStarted(UPDATE_APP);
      return;
    }
    locked = true;
    setStarting(true);
    setFailure(undefined);
    setNote('');
    setAnswer('');
    setSentFor('');
    setRanOut('');
    try {
      await store.client().startSignIn(account.name);
      // The page waits for the answer of the reads that follow; the start itself answers nothing.
      seenStart = undefined;
      await read();
    } catch (err) {
      await explain(err, false);
    } finally {
      locked = false;
      setStarting(false);
    }
  };

  const send = async () => {
    const r = live();
    const value = answer().trim();
    if (!r || !value || locked || closed) return;
    // The answer is one line of text; the message does not repeat it.
    if (/[\r\n]/.test(value)) {
      notSent('The code must be one line. Remove the line breaks and send it again.');
      return;
    }
    const helper = window.__WORKFORT_SEAL__;
    if (typeof helper?.seal !== 'function') {
      notSent(UPDATE_APP);
      return;
    }
    locked = true;
    setSending(true);
    setFailure(undefined);
    try {
      let sealed: string;
      try {
        sealed = await helper.seal({
          publicKey: r.public_key,
          content: JSON.stringify({
            version: 1,
            kind: 'login-answer',
            request_id: r.request_id,
            account_id: r.account_id,
            host_id: r.host_id,
            answer: value,
          }),
        });
      } catch {
        notSent('The code could not be protected on this device, so it was not sent. Open this page in an up-to-date WorkFort app and try again.');
        return;
      }
      try {
        await store.client().sendSealed(account.name, r.request_id, sealed);
        setCheckingSince(Date.now());
        setSentFor(r.request_id);
      } catch (err) {
        await explain(err, true);
        return;
      }
      setAnswer('');
      await read();
    } finally {
      locked = false;
      setSending(false);
    }
  };

  const close = () => {
    closed = true;
    setAnswer('');
    props.onClose();
  };

  const copy = async (what: 'link' | 'code', text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(what);
      setCopyFailed('');
    } catch {
      setCopied('');
      setCopyFailed(text);
    }
  };

  const startLabel = () => (connected() || failed() ? (failed() ? 'Try again' : 'Sign in again') : `Sign in to ${provider}`);
  const showStart = () => !preparing() && !link() && !waiting();
  const needsAnswer = () => !!live()?.needs_input && !!link() && !waiting();
  // Reads the clock too: the app may set or lose its helper while the page is open.
  const helperMissing = () => now() >= 0 && !canSeal();

  return (
    <void-drawer open size="lg" ref={on('void-drawer', { 'void-close': close })}>
      <void-drawer-title>{`Sign in: ${account.name}`}</void-drawer-title>
      <void-drawer-description>
        You sign in on {provider}'s own page, in your browser. Hive never sees your sign-in.
      </void-drawer-description>
      <void-drawer-body>
        <void-stack gap="stack">
          <ErrorAlert title="The sign-in state could not be loaded" message={signIn.error() ? errorText(signIn.error()) : ''} />
          <ErrorAlert title={failure()?.title ?? ''} message={failure()?.message ?? ''} />
          <Show when={state()} fallback={<p>{signIn.error() ? '' : 'Loading the sign-in state...'}</p>}>
            {(s) => (
              <div role="status" data-signin-state={s().state} data-signin-progress={progress() ? 'true' : 'false'}>
                <Show
                  when={!progress()}
                  fallback={
                    <void-state color="info">
                      {waiting() ? signInStateView('waiting_for_receiver').label : link() ? 'Waiting for you to sign in' : 'Preparing the sign-in'}
                    </void-state>
                  }
                >
                  <void-state color={signInStateView(s().state).color}>{signInStateView(s().state).label}</void-state>
                  <div data-void-type="caption">
                    <Show when={s().state === 'failed'}>
                      <div data-signin-reason>{reasonText(s().reason) || 'The sign-in did not work. You can try again.'}</div>
                    </Show>
                    <Show when={s().state !== 'connected' && s().connected}>
                      <div data-signin-still-works>Your current sign-in still works.</div>
                    </Show>
                    <Show when={s().updated_at}>
                      <div>Updated {new Date(s().updated_at!).toLocaleString()}</div>
                    </Show>
                  </div>
                </Show>
              </div>
            )}
          </Show>
          <Show when={waiting()}>
            <p role="status" data-signin-checking>
              {checkingSlow()
                ? 'Checking the code is taking longer than usual. You can keep waiting, or try again with a new link.'
                : 'Checking the code. This can take up to 2 minutes.'}
            </p>
          </Show>
          <Show when={note()}>
            <p role="status" data-signin-note>{note()}</p>
          </Show>
          <Show when={preparing() && !slow()}>
            <p role="status" data-signin-preparing>
              Preparing the sign-in. This can take a moment.
            </p>
          </Show>
          <Show when={slow()}>
            <p role="status" data-signin-slow>
              The sign-in service is not answering yet. You can try again. If the link arrives later, it will show up here.
            </p>
          </Show>
          <Show when={lapsed() || ranOut() === 'start'}>
            <p role="status" data-signin-no-answer>
              The sign-in service did not answer. Try again. If this happens again, ask the person who runs this WorkFort installation.
            </p>
          </Show>
          <Show when={(request() && expired()) || ranOut() === 'link'}>
            <p role="status" data-signin-expired>
              This sign-in has run out. Start again to get a new link.
            </p>
          </Show>
          <Show when={unsafeLink()}>
            <p role="status" data-signin-unsafe>
              The sign-in page sent a link that is not safe to open, so it is not shown. Try again.
            </p>
          </Show>
          <Show when={!waiting() && link()}>
            {(href) => (
              <void-stack gap="inside" data-signin-link>
                <p>
                  Open the {provider} page and sign in there. Then come back to this window.
                </p>
                <p>
                  <a href={href()} target="_blank" rel="noopener noreferrer" data-signin-url>
                    Open the {provider} sign-in page
                  </a>
                </p>
                <void-actions>
                  <void-button size="sm" ref={on('void-button', { 'void-click': () => void copy('link', href()) })}>
                    Copy link
                  </void-button>
                </void-actions>
                <Show when={copied() === 'link'}>
                  <span role="status" data-void-type="caption">Link copied.</span>
                </Show>
              </void-stack>
            )}
          </Show>
          <Show when={!waiting() && link() && live()?.user_code}>
            <void-stack gap="inside" data-signin-code>
              <p>Enter this code on that page:</p>
              <p>
                <strong data-signin-user-code>{live()!.user_code}</strong>
              </p>
              <void-actions>
                <void-button size="sm" ref={on('void-button', { 'void-click': () => void copy('code', live()!.user_code!) })}>
                  Copy code
                </void-button>
              </void-actions>
              <Show when={copied() === 'code'}>
                <span role="status" data-void-type="caption">Code copied.</span>
              </Show>
            </void-stack>
          </Show>
          <Show when={!waiting() && copyFailed()}>
            <div role="status" data-signin-copy-failed>
              <p>It could not be copied. Select the text below and copy it yourself:</p>
              <p style={{ 'overflow-wrap': 'anywhere', 'user-select': 'all' }}>{copyFailed()}</p>
            </div>
          </Show>
          <Show when={needsAnswer()}>
            <Show
              when={!helperMissing()}
              fallback={
                <p role="status" data-signin-update-app>
                  {UPDATE_APP}
                </p>
              }
            >
              <form
                novalidate
                onSubmit={(ev) => {
                  ev.preventDefault();
                  void send();
                }}
              >
                <void-stack gap="inside">
                  <void-field
                    label={`Code from the ${provider} page`}
                    helper={
                      account.kind === 'agy-acp'
                        ? 'Paste the code. You can also paste the whole address of the page you end on.'
                        : 'Paste the code that the page shows you after you sign in.'
                    }
                  >
                    <void-input
                      value={answer()}
                      autocomplete="off"
                      disabled={sending()}
                      ref={on('void-input', { 'void-input': (ev) => setAnswer(ev.detail.value) })}
                    />
                  </void-field>
                  <button type="submit" hidden />
                  <void-actions>
                    <void-button
                      variant="filled"
                      disabled={sending() || !answer().trim()}
                      ref={on('void-button', { 'void-click': () => void send() })}
                    >
                      Send
                    </void-button>
                  </void-actions>
                </void-stack>
              </form>
            </Show>
          </Show>
          <Show when={connected() && !ranOut()}>
            <p data-signin-notice>You are signed in. Next, choose a model for this account.</p>
          </Show>
          <Show when={helperMissing() && showStart()}>
            <p role="status" data-signin-update-app>
              {UPDATE_APP}
            </p>
          </Show>
        </void-stack>
      </void-drawer-body>
      <void-drawer-actions>
        <void-button ref={on('void-button', { 'void-click': close })}>Close</void-button>
        <Show when={showStart() || slow() || expired() || checkingSlow()}>
          <void-button
            variant={connected() ? 'outline' : 'filled'}
            disabled={starting() || helperMissing()}
            ref={on('void-button', { 'void-click': () => void start() })}
          >
            {slow() || lapsed() || expired() || ranOut() || checkingSlow() || unsafeLink() ? 'Try again' : startLabel()}
          </void-button>
        </Show>
        <Show when={connected()}>
          <void-button variant="filled" ref={on('void-button', { 'void-click': () => props.onChooseModel() })}>
            Choose a model
          </void-button>
        </Show>
      </void-drawer-actions>
    </void-drawer>
  );
}
