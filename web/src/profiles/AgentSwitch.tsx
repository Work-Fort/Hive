import { Show, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import { useBusy } from '../busy';
import { AgentRow, isSwitching, switchBlocked, switchView } from './model';
import { ErrorAlert } from './shared';
import { ProfilesStore, errorText } from './store';

/** Takes the agent offline and back, with its progress. */
export function AgentSwitchCell(props: {
  store: ProfilesStore;
  row: AgentRow;
  /** Asks how to disable the agent. */
  onDisable: () => void;
}) {
  const [sending, setSending] = createSignal(false);
  let toggle!: HTMLElementTagNameMap['void-switch'];
  const agent = () => props.row.agent;
  const sw = () => agent().Switch!;
  const view = () => switchView(sw());
  const blocked = () => switchBlocked(props.row);
  const noteID = () => `agent-switch-${agent().ID}`;
  const lock = () => props.row.replacements?.lock;
  // Hive's own switch lock is not worth waiting for.
  const waitingFor = () => (sw().step === 'queued' && lock()?.holder !== 'hive:switch' ? lock()?.holder : undefined);

  const send = async (enabled: boolean, now = false) => {
    setSending(true);
    try {
      await props.store.switchAgent(agent().ID, enabled, now);
    } catch (err) {
      toast({ color: 'error', title: `${agent().Name} was not changed`, description: errorText(err) });
    } finally {
      setSending(false);
    }
  };

  return (
    // Long reasons wrap here instead of squeezing the other columns.
    <void-stack gap="tight" style={{ 'max-width': '16rem' }}>
      <void-switch
        size="sm"
        aria-label={`${agent().Name} enabled`}
        aria-describedby={noteID()}
        checked={sw().enabled}
        disabled={!!blocked() || sending()}
        ref={[
          (el) => (toggle = el),
          on('void-switch', {
            'void-change': () => {
              // It shows the stored state, so a cancelled prompt leaves it on.
              toggle.checked = sw().enabled;
              if (sw().enabled) props.onDisable();
              else void send(true);
            },
          }),
        ]}
      />
      <div id={noteID()} role="status">
        <Show when={view()}>
          <void-state color={view()!.color}>{view()!.label}</void-state>
        </Show>
        <div data-void-type="caption">
          <Show when={waitingFor()}>
            <div>Waiting for {waitingFor()}</div>
          </Show>
          <Show when={sw().error}>
            <div>{sw().error}</div>
          </Show>
          <Show when={sw().step === 'off' && sw().changed_at}>
            <div>
              {sw().changed_by ? `By ${sw().changed_by}, ` : ''}
              {new Date(sw().changed_at!).toLocaleString()}
            </div>
          </Show>
          <Show when={blocked()}>
            <div>{blocked()}</div>
          </Show>
        </div>
      </div>
      <Show when={!blocked() && !sw().enabled && isSwitching(props.row) && !sw().now}>
        <void-actions justify="start">
          <void-button
            size="sm"
            color="error"
            aria-label={`Stop ${agent().Name} now`}
            disabled={sending()}
            ref={on('void-button', { 'void-click': () => void send(false, true) })}
          >
            Stop now
          </void-button>
        </void-actions>
      </Show>
      <Show when={!blocked() && sw().step === 'failed'}>
        <void-actions justify="start">
          <void-button
            size="sm"
            aria-label={`Start ${agent().Name} again`}
            disabled={sending()}
            ref={on('void-button', { 'void-click': () => void send(true) })}
          >
            Try again
          </void-button>
        </void-actions>
      </Show>
    </void-stack>
  );
}

/** Lets a running turn finish or cuts it off; closing it changes nothing. */
export function DisableDialog(props: { name: string; onDisable: (now: boolean) => Promise<void>; onClose: () => void }) {
  useBusy();
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');

  const disable = async (now: boolean) => {
    setBusy(true);
    setError('');
    try {
      await props.onDisable(now);
    } catch (err) {
      setError(errorText(err));
      setBusy(false);
      return;
    }
    props.onClose();
  };

  return (
    <void-dialog open size="md" ref={on('void-dialog', { 'void-close': (ev) => (busy() ? ev.preventDefault() : props.onClose()) })}>
      <void-dialog-title>Disable {props.name}?</void-dialog-title>
      <void-dialog-description>
        It goes offline until you enable it again. Its files, memory, profile and keys are kept.
      </void-dialog-description>
      <void-dialog-body>
        <void-stack gap="inside">
          <ErrorAlert title="The agent was not disabled" message={error()} />
          <p>If it is working on something, it can finish its current turn first. Stopping immediately loses that turn.</p>
        </void-stack>
      </void-dialog-body>
      <void-dialog-actions>
        <void-button disabled={busy()} ref={on('void-button', { 'void-click': () => props.onClose() })}>
          Cancel
        </void-button>
        <void-button color="error" disabled={busy()} ref={on('void-button', { 'void-click': () => void disable(true) })}>
          Stop immediately
        </void-button>
        <void-button variant="filled" disabled={busy()} ref={on('void-button', { 'void-click': () => void disable(false) })}>
          Wait for the current turn
        </void-button>
      </void-dialog-actions>
    </void-dialog>
  );
}
