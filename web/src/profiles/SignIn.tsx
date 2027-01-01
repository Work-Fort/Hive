import { Show, createSignal, onSettled, untrack } from 'solid-js';
import { on } from '../events';
import type { AccountSignIn, ProviderAccount, SignInState } from '../api';
import { useBusy } from '../busy';
import { createReload } from '../reactive';
import { ErrorAlert } from './shared';
import { ProfilesStore, errorText } from './store';

/** The kind of account that the WorkFort app signs in to. */
export const SIGN_IN_PROVIDER = 'openai-chatgpt';

/** How often the drawer reads the sign-in state. */
export const SIGN_IN_POLL_MS = 3_000;

/** How long a new account's sign-in may take to open before the drawer stops waiting to start it. */
export const SIGN_IN_OPEN_MS = 60_000;

/** Result of the WorkFort desktop app's sign-in. */
export interface ProviderSignInResult {
  status: 'delivered' | 'cancelled' | 'failed';
  reason?: string;
}

/** Set by the WorkFort desktop app; missing everywhere else. */
export interface ProviderSignInBridge {
  providers: string[];
  start(options: { provider: string; account: string }): Promise<ProviderSignInResult>;
  /** Cancels the sign-in in progress. */
  cancel?(): unknown;
}

declare global {
  interface Window {
    __WORKFORT_PROVIDER_SIGNIN__?: ProviderSignInBridge;
  }
}

/** The desktop app's bridge, when it can sign in to provider. */
export function signInBridge(provider: string): ProviderSignInBridge | undefined {
  const bridge = typeof window === 'undefined' ? undefined : window.__WORKFORT_PROVIDER_SIGNIN__;
  return Array.isArray(bridge?.providers) && bridge.providers.includes(provider) ? bridge : undefined;
}

type Color = 'success' | 'info' | 'warning' | 'error';

const STATES: Record<SignInState, { label: string; color: Color }> = {
  sign_in_required: { label: 'Sign-in required', color: 'warning' },
  connected: { label: 'Connected', color: 'success' },
  failed: { label: 'Sign-in failed', color: 'error' },
  waiting_for_receiver: { label: 'Waiting for confirmation', color: 'info' },
};

export const signInStateView = (state: SignInState) => STATES[state] ?? { label: state, color: 'info' as Color };

/** What the user did last in this drawer. */
type Attempt = { step: 'idle' | 'starting' | 'delivered' | 'cancelled' } | { step: 'failed'; reason: string };

export function SignInDrawer(props: {
  store: ProfilesStore;
  account: ProviderAccount;
  /** Start as soon as the account's sign-in opens: the user already asked for it. */
  autoStart?: boolean;
  onChooseModel: () => void;
  onClose: () => void;
}) {
  const { store, account } = props;
  useBusy();
  const signIn = createReload<AccountSignIn | undefined>(
    () => account.name,
    () => store.client().getSignIn(account.name),
    undefined,
  );
  const [attempt, setAttempt] = createSignal<Attempt>({ step: 'idle' });
  /** Waiting to start by itself. */
  const [pending, setPending] = createSignal(untrack(() => !!props.autoStart));

  const read = async () => {
    await signIn.reload();
    // delivered is not connected: wait until the keeper reports.
    const s = signIn.value();
    if (attempt().step === 'delivered' && s && s.state !== 'waiting_for_receiver') setAttempt({ step: 'idle' });
    if (s && refused(s)) setPending(false);
    else if (pending() && canStart()) void start();
  };
  onSettled(() => {
    if (pending()) void read();
    const poll = setInterval(() => void read(), SIGN_IN_POLL_MS);
    const giveUp = setTimeout(() => setPending(false), SIGN_IN_OPEN_MS);
    return () => {
      clearInterval(poll);
      clearTimeout(giveUp);
    };
  });

  const bridge = () => signInBridge(SIGN_IN_PROVIDER);
  const state = () => signIn.value();
  const open = () => !!state()?.request;
  /** The keeper says why it opens no sign-in. */
  const refused = (s: AccountSignIn) => s.state === 'failed' && !!s.reason && !s.request;
  const waiting = () => attempt().step === 'starting' || attempt().step === 'delivered' || state()?.state === 'waiting_for_receiver';
  const connected = () => state()?.state === 'connected' && !waiting();
  const canStart = () => !!bridge() && open() && !waiting();

  /** Set while the app signs in, and once the drawer is closed: overlapping reads must not start twice. */
  let locked = false;
  const start = async () => {
    const b = bridge();
    if (!b || locked || !canStart()) return;
    locked = true;
    setPending(false);
    setAttempt({ step: 'starting' });
    try {
      const result = await b.start({ provider: SIGN_IN_PROVIDER, account: account.name });
      if (result?.status === 'delivered') setAttempt({ step: 'delivered' });
      else if (result?.status === 'cancelled') setAttempt({ step: 'cancelled' });
      else setAttempt({ step: 'failed', reason: result?.reason || 'The app could not sign in.' });
    } catch (err) {
      setAttempt({ step: 'failed', reason: errorText(err) });
    }
    if (closed) return;
    locked = false;
    await read();
  };

  let closed = false;
  const close = () => {
    closed = locked = true;
    // Otherwise the app keeps waiting for the browser and refuses the next try.
    if (attempt().step === 'starting') void bridge()?.cancel?.();
    props.onClose();
  };

  const notice = (): string => {
    const s = state();
    if (!s) return '';
    if (attempt().step === 'starting') return 'Sign in to ChatGPT in the browser window that the app opened.';
    if (waiting()) return 'The sign-in was sent. Waiting for confirmation.';
    if (connected()) return 'You are signed in. Next, choose a model for this account.';
    // The reason is shown above; the sign-in service is running.
    if (refused(s)) return '';
    if (!bridge()) return 'Signing in needs the WorkFort desktop app. Open this page there.';
    if (!open() && pending()) return 'Preparing the sign-in. This can take up to a minute.';
    if (!open()) return 'The sign-in is not ready yet. If this does not change, the sign-in service is not running.';
    if (attempt().step === 'cancelled') return 'The sign-in was cancelled. You can try again.';
    return '';
  };

  return (
    <void-drawer open size="lg" ref={on('void-drawer', { 'void-close': close })}>
      <void-drawer-title>{`Sign in: ${account.name}`}</void-drawer-title>
      <void-drawer-description>
        You sign in to ChatGPT in your browser. The WorkFort desktop app sends the result encrypted to the service that keeps you
        signed in; Teams never sees it.
      </void-drawer-description>
      <void-drawer-body>
        <void-stack gap="stack">
          <ErrorAlert title="The sign-in state could not be loaded" message={signIn.error() ? errorText(signIn.error()) : ''} />
          <Show when={state()} fallback={<p>{signIn.error() ? '' : 'Loading the sign-in state...'}</p>}>
            {(s) => (
              <div role="status" data-signin-state={s().state}>
                <void-state color={signInStateView(s().state).color}>{signInStateView(s().state).label}</void-state>
                <div data-void-type="caption">
                  <Show when={s().reason}>
                    <div data-signin-reason>{s().reason}</div>
                  </Show>
                  <Show when={s().state !== 'connected' && s().connected}>
                    <div>The current sign-in still works.</div>
                  </Show>
                  <Show when={s().updated_at}>
                    <div>Updated {new Date(s().updated_at!).toLocaleString()}</div>
                  </Show>
                </div>
              </div>
            )}
          </Show>
          <ErrorAlert title="Not signed in" message={(() => { const a = attempt(); return a.step === 'failed' ? a.reason : ''; })()} />
          <Show when={notice()}>
            <p data-signin-notice>{notice()}</p>
          </Show>
        </void-stack>
      </void-drawer-body>
      <void-drawer-actions>
        <void-button ref={on('void-button', { 'void-click': close })}>Close</void-button>
        <Show when={!connected() || canStart()}>
          <void-button
            variant={connected() ? 'outline' : 'filled'}
            disabled={!canStart()}
            ref={on('void-button', { 'void-click': () => void start() })}
          >
            {connected() ? 'Sign in again' : 'Continue with ChatGPT'}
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
