import { Show, createSignal, onSettled } from 'solid-js';
import { on } from '../events';
import { APIError, type AccountSignIn, type ProviderAccount, type SignInState } from '../api';
import { useBusy } from '../busy';
import { createReload } from '../reactive';
import { ErrorAlert } from './shared';
import { canSeal, reasonText } from './ProgramSignIn';
import { SIGN_IN_OPEN_MS, SIGN_IN_POLL_MS } from './SignIn';
import { ProfilesStore, errorText } from './store';

/** How long checking a key may take before the drawer says it takes longer than usual. */
export const KEY_CHECK_SLOW_MS = 60_000;

export const KEY_UPDATE_APP = 'Entering a key needs an up-to-date WorkFort app. Update WorkFort and open this page again.';

type Color = 'success' | 'info' | 'warning' | 'error';

const KEY_STATES: Record<SignInState, { label: string; color: Color }> = {
  sign_in_required: { label: 'Key needed', color: 'warning' },
  connected: { label: 'Connected', color: 'success' },
  failed: { label: 'Key not working', color: 'error' },
  waiting_for_receiver: { label: 'Checking the key', color: 'info' },
};

/** How the state of an account with an entered key is shown. */
export const keyStateView = (state: SignInState) => KEY_STATES[state] ?? { label: state, color: 'info' as Color };

/** What the seal helper's fixed messages mean for the user. The key is never part of them. */
function sealFailure(err: unknown): string {
  const message = err instanceof Error ? err.message : '';
  if (message === 'Sealed content is too large') return 'The key is too long. Check that you pasted only the key.';
  if (message === 'Invalid public key') {
    return "The service that stores keys sent an encryption key that this app can't use, so nothing was sent. Ask the person who runs this WorkFort installation.";
  }
  return 'The key could not be encrypted on this device, so it was not sent. Check your connection and try again.';
}

/**
 * Enters or replaces the API key of an account with a keeper. The key is encrypted in this
 * page to the keeper's open request and only the encrypted file goes to Hive.
 */
export function ApiKeyDrawer(props: {
  store: ProfilesStore;
  account: ProviderAccount;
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
  const [now, setNow] = createSignal(Date.now());
  /** Since when this drawer waits for the keeper to open a request. */
  const [waitingSince, setWaitingSince] = createSignal(Date.now());
  // The key lives only here, and only until it is sent or the drawer closes.
  const [key, setKey] = createSignal('');
  /** The request that the key was sent for, and when. */
  const [sentFor, setSentFor] = createSignal('');
  const [sentAt, setSentAt] = createSignal(0);
  const [sending, setSending] = createSignal(false);
  const [failure, setFailure] = createSignal('');
  let closed = false;
  let locked = false;

  const read = async () => {
    await signIn.reload();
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
  const live = () => {
    const r = state()?.request;
    if (!r) return null;
    const at = Date.parse(r.expires_at);
    return Number.isFinite(at) && at <= now() ? null : r;
  };
  /** The account had a working key when the drawer opened, or has one now. */
  const replacing = () => !!state()?.connected;
  const sent = () => !!sentFor();
  const checking = () => sent() && state()?.state === 'waiting_for_receiver';
  const checkingSlow = () => checking() && now() - sentAt() >= KEY_CHECK_SLOW_MS;
  /** The keeper answered the key this drawer sent. */
  const answered = () => sent() && !!state() && state()!.state !== 'waiting_for_receiver' && live()?.request_id !== sentFor();
  /** The delivery ran out before the keeper took it. */
  const unanswered = () => sent() && !!state() && state()!.state !== 'waiting_for_receiver' && live()?.request_id === sentFor();
  const stored = () => answered() && state()!.state === 'connected';
  const refused = () => answered() && state()!.state !== 'connected';
  const helperMissing = () => now() >= 0 && !canSeal();
  /** The field is shown: an open request, the helper, and nothing under way. */
  const asking = () => !helperMissing() && !!live() && !checking() && !stored();
  const preparing = () => !helperMissing() && !!state() && !live() && !checking() && !stored();
  const noRequest = () => preparing() && now() - waitingSince() >= SIGN_IN_OPEN_MS;

  const send = async () => {
    const r = live();
    const value = key().trim();
    if (!r || !value || locked || closed) return;
    if (/\s/.test(value)) {
      setFailure('The key must not contain spaces or line breaks. Paste only the key and try again.');
      return;
    }
    const helper = window.__WORKFORT_SEAL__;
    if (typeof helper?.seal !== 'function') {
      setFailure(KEY_UPDATE_APP);
      return;
    }
    locked = true;
    setSending(true);
    setFailure('');
    try {
      let sealed: string;
      try {
        sealed = await helper.seal({
          publicKey: r.public_key,
          content: JSON.stringify({
            version: 1,
            kind: 'api-key',
            request_id: r.request_id,
            account_id: r.account_id,
            host_id: r.host_id,
            api_key: value,
          }),
        });
      } catch (err) {
        setFailure(sealFailure(err));
        return;
      }
      if (closed) return;
      try {
        await store.client().sendSealed(account.name, r.request_id, sealed);
      } catch (err) {
        if (err instanceof APIError && err.status === 409) {
          setFailure('The request for the key changed in the meantime, so the key was not stored. Enter it again.');
        } else if (err instanceof APIError && err.status === 403) {
          setFailure("You don't have the permission to change this account's key. Ask the person who runs this WorkFort installation.");
        } else {
          // Say nothing of what was sent.
          setFailure(`The key was not sent: ${errorText(err)}`);
        }
        await read();
        return;
      }
      // Hive waits for the keeper now; a read that started before the send must not look like its answer.
      signIn.mutate((s) => (s ? { ...s, state: 'waiting_for_receiver' } : s));
      setSentFor(r.request_id);
      setSentAt(Date.now());
      await read();
    } finally {
      // Sent or not, the key does not stay in the form.
      setKey('');
      locked = false;
      setSending(false);
    }
  };

  /** Starts over: a new key for the request that is open now. */
  const again = () => {
    setSentFor('');
    setFailure('');
    setWaitingSince(Date.now());
    void read();
  };

  const close = () => {
    closed = true;
    setKey('');
    props.onClose();
  };

  const title = () => `${replacing() && !stored() ? 'Replace key' : 'Enter key'}: ${account.name}`;

  return (
    <void-drawer open size="lg" ref={on('void-drawer', { 'void-close': close })}>
      <void-drawer-title>{title()}</void-drawer-title>
      <void-drawer-description>
        The key is encrypted in this window for the service that stores it. Hive never sees it.
      </void-drawer-description>
      <void-drawer-body>
        <void-stack gap="stack">
          <ErrorAlert title="The key state could not be loaded" message={signIn.error() ? errorText(signIn.error()) : ''} />
          <ErrorAlert title="Key not stored" message={failure()} />
          <Show when={state()} fallback={<p>{signIn.error() ? '' : 'Loading...'}</p>}>
            {(s) => (
              <div role="status" data-key-state={checking() ? 'waiting_for_receiver' : s().state}>
                <void-state color={keyStateView(checking() ? 'waiting_for_receiver' : s().state).color}>
                  {keyStateView(checking() ? 'waiting_for_receiver' : s().state).label}
                </void-state>
                <div data-void-type="caption">
                  <Show when={s().state === 'failed' && !checking()}>
                    <div data-key-reason>{reasonText(s().reason) || 'The key did not work.'}</div>
                  </Show>
                  <Show when={s().state !== 'connected' && s().connected}>
                    <div data-key-still-works>The current key is still in use.</div>
                  </Show>
                  <Show when={s().updated_at}>
                    <div>Updated {new Date(s().updated_at!).toLocaleString()}</div>
                  </Show>
                </div>
              </div>
            )}
          </Show>
          <Show when={helperMissing()}>
            <p role="status" data-key-update-app>
              {KEY_UPDATE_APP}
            </p>
          </Show>
          <Show when={checking()}>
            <p role="status" data-key-checking>
              {checkingSlow()
                ? 'Checking the key is taking longer than usual. You can keep waiting or close this window; the result will show in the account list.'
                : 'Checking the key with the provider. This can take a moment.'}
            </p>
          </Show>
          <Show when={stored()}>
            <p role="status" data-key-stored>
              The key works and is stored. Agents on this account use it from now on.
            </p>
          </Show>
          <Show when={refused()}>
            <p role="status" data-key-refused>
              The key was not stored. {replacing() ? 'The current key is still in use. ' : ''}You can enter another key.
            </p>
          </Show>
          <Show when={unanswered()}>
            <p role="status" data-key-unanswered>
              The service that stores keys did not take the key in time. Enter it again.
            </p>
          </Show>
          <Show when={preparing() && !noRequest()}>
            <p role="status" data-key-preparing>
              Waiting for the service that stores keys. This can take up to a minute.
            </p>
          </Show>
          <Show when={noRequest()}>
            <p role="status" data-key-no-request>
              The service that stores keys did not answer within a minute. Try again later. If this happens again, ask the person who runs
              this WorkFort installation.
            </p>
          </Show>
          <Show when={asking()}>
            <form
              novalidate
              onSubmit={(ev) => {
                ev.preventDefault();
                void send();
              }}
            >
              <void-stack gap="inside">
                <void-field
                  label="API key"
                  helper={
                    replacing()
                      ? 'The current key stays in use until the new one is checked and stored.'
                      : 'The provider checks the key before it is stored.'
                  }
                >
                  <void-input
                    type="password"
                    value={key()}
                    autocomplete="off"
                    spellcheck="false"
                    autocapitalize="off"
                    disabled={sending()}
                    data-key-input
                    ref={on('void-input', { 'void-input': (ev) => setKey(ev.detail.value) })}
                  />
                </void-field>
                <button type="submit" hidden />
              </void-stack>
            </form>
          </Show>
        </void-stack>
      </void-drawer-body>
      <void-drawer-actions>
        <void-button ref={on('void-button', { 'void-click': close })}>{stored() ? 'Close' : 'Cancel'}</void-button>
        <Show when={noRequest() || unanswered()}>
          <void-button ref={on('void-button', { 'void-click': again })}>Try again</void-button>
        </Show>
        <Show when={asking()}>
          <void-button variant="filled" disabled={sending() || !key().trim()} ref={on('void-button', { 'void-click': () => void send() })}>
            {replacing() ? 'Replace key' : 'Store key'}
          </void-button>
        </Show>
        <Show when={stored()}>
          <void-button variant="filled" ref={on('void-button', { 'void-click': () => props.onChooseModel() })}>
            Choose a model
          </void-button>
        </Show>
      </void-drawer-actions>
    </void-drawer>
  );
}
