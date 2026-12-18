import { Show, createSignal, onSettled } from 'solid-js';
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

/** Result of the WorkFort desktop app's sign-in. */
export interface ProviderSignInResult {
  status: 'delivered' | 'cancelled' | 'failed';
  reason?: string;
}

/** Set by the WorkFort desktop app; missing everywhere else. */
export interface ProviderSignInBridge {
  providers: string[];
  start(options: { provider: string; account: string }): Promise<ProviderSignInResult>;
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
  waiting_for_receiver: { label: 'Waiting for the keeper', color: 'info' },
};

export const signInStateView = (state: SignInState) => STATES[state] ?? { label: state, color: 'info' as Color };

/** What the user did last in this drawer. */
type Attempt = { step: 'idle' | 'starting' | 'delivered' | 'cancelled' } | { step: 'failed'; reason: string };

export function SignInDrawer(props: { store: ProfilesStore; account: ProviderAccount; onClose: () => void }) {
  const { store, account } = props;
  useBusy();
  const signIn = createReload<AccountSignIn | undefined>(
    () => account.name,
    () => store.client().getSignIn(account.name),
    undefined,
  );
  const [attempt, setAttempt] = createSignal<Attempt>({ step: 'idle' });

  const read = async () => {
    await signIn.reload();
    // delivered is not connected: wait until the keeper reports.
    const s = signIn.value();
    if (attempt().step === 'delivered' && s && s.state !== 'waiting_for_receiver') setAttempt({ step: 'idle' });
  };
  onSettled(() => {
    const poll = setInterval(() => void read(), SIGN_IN_POLL_MS);
    return () => clearInterval(poll);
  });

  const bridge = () => signInBridge(SIGN_IN_PROVIDER);
  const state = () => signIn.value();
  const open = () => !!state()?.request;
  const waiting = () => attempt().step === 'starting' || attempt().step === 'delivered' || state()?.state === 'waiting_for_receiver';
  const canStart = () => !!bridge() && open() && !waiting();

  const start = async () => {
    const b = bridge();
    if (!b || !canStart()) return;
    setAttempt({ step: 'starting' });
    try {
      const result = await b.start({ provider: SIGN_IN_PROVIDER, account: account.name });
      if (result?.status === 'delivered') setAttempt({ step: 'delivered' });
      else if (result?.status === 'cancelled') setAttempt({ step: 'cancelled' });
      else setAttempt({ step: 'failed', reason: result?.reason || 'The app could not sign in.' });
    } catch (err) {
      setAttempt({ step: 'failed', reason: errorText(err) });
    }
    await read();
  };

  const notice = (): string => {
    if (!state()) return '';
    if (!bridge()) return 'Signing in needs the WorkFort desktop app. Open this page there.';
    if (attempt().step === 'starting') return 'Sign in in the window the app opened.';
    if (attempt().step === 'delivered' || state()!.state === 'waiting_for_receiver')
      return 'The sign-in was sent. Waiting for the keeper to confirm it.';
    if (!open()) return 'No sign-in request is open: the keeper is not running.';
    if (attempt().step === 'cancelled') return 'The sign-in was cancelled. You can try again.';
    return '';
  };

  return (
    <void-drawer open size="lg" ref={on('void-drawer', { 'void-close': () => props.onClose() })}>
      <void-drawer-title>{`Sign in: ${account.name}`}</void-drawer-title>
      <void-drawer-description>
        The WorkFort desktop app signs you in to ChatGPT and sends the result encrypted to the account's keeper. Hive never sees the sign-in.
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
        <void-button ref={on('void-button', { 'void-click': () => props.onClose() })}>Close</void-button>
        <void-button variant="filled" disabled={!canStart()} ref={on('void-button', { 'void-click': () => void start() })}>
          Continue with ChatGPT
        </void-button>
      </void-drawer-actions>
    </void-drawer>
  );
}
