import { For, Show, createSignal, flush } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import type { RolloutPreview } from '../api';
import { useBusy } from '../busy';
import type { AgentRow } from './model';
import { ROLLOUT_ACTION_VIEW, RolloutForm, rolloutRequest } from './rollout';
import { Choice, ErrorAlert, Text } from './shared';
import { ProfilesStore, errorText } from './store';

const plural = (n: number, noun: string) => `${n} ${noun}${n === 1 ? '' : 's'}`;

/**
 * Switches the chosen agents to an account one at a time: previews what
 * happens to each, then starts the rollout. Closes with true once started.
 */
export function RolloutDialog(props: { store: ProfilesStore; rows: AgentRow[]; onClose: (started: boolean) => void }) {
  useBusy();
  const { store } = props;
  const [account, setAccount] = createSignal('');
  const [model, setModel] = createSignal('');
  const [preset, setPreset] = createSignal('');
  const [exclude, setExclude] = createSignal<string[]>([]);
  const [preview, setPreview] = createSignal<RolloutPreview>();
  const [confirmed, setConfirmed] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');

  const form = (): RolloutForm => ({
    agents: props.rows.map((r) => r.agent.ID),
    account: account(),
    model: model(),
    preset: preset(),
    exclude: exclude(),
  });

  /** Any change makes the preview stale. */
  const change = <T,>(set: (v: T) => void) => (v: T) => {
    set(v);
    setPreview(undefined);
    setConfirmed(false);
    setError('');
  };

  const nameOf = (id: string) =>
    preview()?.agents.find((a) => a.agent_id === id)?.agent_name ??
    props.rows.find((r) => r.agent.ID === id)?.agent.Name ??
    id;

  const runPreview = async () => {
    if (!account()) {
      setError('Choose the account to switch to.');
      return;
    }
    setBusy(true);
    setError('');
    try {
      const res = await store.client().createRollout(rolloutRequest(form(), { dryRun: true }));
      setPreview(res.preview);
      setConfirmed(false);
    } catch (err) {
      setPreview(undefined);
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  /** Keeps an agent on its account as a fallback and previews again. */
  const keep = (id: string) => {
    setExclude([...exclude(), id]);
    flush();
    void runPreview();
  };

  const include = (id: string) => {
    setExclude(exclude().filter((e) => e !== id));
    flush();
    void runPreview();
  };

  const start = async () => {
    const p = preview();
    if (!p) return;
    setBusy(true);
    setError('');
    try {
      const res = await store
        .client()
        .createRollout(rolloutRequest(form(), { dryRun: false, confirmAllAgents: p.requires_confirmation && confirmed() }));
      if (res.rollout) store.setRollout(res.rollout);
      toast({
        color: 'success',
        title: `Switching ${plural(p.switch + p.update, 'agent')} to ${p.account}`,
        description: 'One at a time. Follow the progress above the agent list.',
      });
    } catch (err) {
      setError(errorText(err));
      setBusy(false);
      return;
    }
    props.onClose(true);
  };

  const changes = () => (preview() ? preview()!.switch + preview()!.update : 0);
  const canStart = () =>
    !!preview() && !busy() && changes() > 0 && (!preview()!.requires_confirmation || confirmed());

  return (
    <void-dialog open size="lg" ref={on('void-dialog', { 'void-close': (ev) => (busy() ? ev.preventDefault() : props.onClose(false)) })}>
      <void-dialog-title>Switch {plural(props.rows.length, 'agent')} to another account</void-dialog-title>
      <void-dialog-description>
        One agent at a time: each finishes its turn, restarts on the new account and must come back before the next one
        starts. At the first failure that agent gets its previous profile back and the rollout pauses.
      </void-dialog-description>
      <void-dialog-body>
        <void-stack gap="stack">
          <Choice
            label="Account"
            required
            value={account()}
            groups={[
              { options: [{ value: '', label: 'Choose an account' }] },
              { options: store.state.accounts.map((a) => ({ value: a.name, label: `${a.name} (${a.kind})` })) },
            ]}
            onChange={change(setAccount)}
          />
          <void-split>
            <Text
              label="Model"
              value={model()}
              placeholder="Keep each agent's model"
              helper="Empty: each agent keeps its model when the account offers it, else gets the account's default model."
              onChange={change(setModel)}
            />
            <Choice
              label="Preset"
              value={preset()}
              groups={[
                { options: [{ value: '', label: 'Match automatically' }] },
                { options: store.state.presets.map((p) => ({ value: p.name, label: p.name })) },
              ]}
              onChange={change(setPreset)}
            />
          </void-split>
          <ErrorAlert title="The rollout was not started" message={error()} />
          <Show when={exclude().length > 0}>
            <p data-void-type="caption">
              Kept on their current account:{' '}
              <For each={exclude()}>
                {(id) => (
                  <>
                    {nameOf(id)}{' '}
                    <void-button
                      variant="outline"
                      size="sm"
                      aria-label={`Include ${nameOf(id)} again`}
                      disabled={busy()}
                      ref={on('void-button', { 'void-click': () => include(id) })}
                    >
                      Include again
                    </void-button>{' '}
                  </>
                )}
              </For>
            </p>
          </Show>
          <Show when={preview()}>{(p) => <PreviewView preview={p()} busy={busy()} confirmed={confirmed()} nameOf={nameOf} onKeep={keep} onConfirm={setConfirmed} />}</Show>
        </void-stack>
      </void-dialog-body>
      <void-dialog-actions>
        <void-button disabled={busy()} ref={on('void-button', { 'void-click': () => props.onClose(false) })}>
          Cancel
        </void-button>
        <void-button variant={preview() ? 'outline' : 'filled'} disabled={busy()} ref={on('void-button', { 'void-click': () => void runPreview() })}>
          {preview() ? 'Preview again' : 'Preview'}
        </void-button>
        <void-button
          variant="filled"
          color={preview()?.requires_confirmation ? 'error' : 'default'}
          disabled={!canStart()}
          ref={on('void-button', { 'void-click': () => void start() })}
        >
          Start rollout
        </void-button>
      </void-dialog-actions>
    </void-dialog>
  );
}

function PreviewView(props: {
  preview: RolloutPreview;
  busy: boolean;
  confirmed: boolean;
  nameOf: (id: string) => string;
  onKeep: (id: string) => void;
  onConfirm: (checked: boolean) => void;
}) {
  const p = () => props.preview;
  return (
    <void-stack gap="inside">
      <p role="status">
        {plural(p().switch, 'agent')} switched and restarted, {p().update} with only the profile updated,{' '}
        {p().skip} skipped.
        <Show when={p().default_model}>
          {' '}
          Agents whose model {p().account} does not offer get <span data-void-type="code">{p().default_model}</span>.
        </Show>
      </p>
      <Show when={p().danger}>
        <void-alert color="error" variant="filled" data-rollout-danger>
          <void-alert-title>All agents may stop answering</void-alert-title>
          <void-alert-description>{p().danger}</void-alert-description>
          <Show when={(p().fallback_candidates ?? []).length > 0}>
            <void-alert-actions>
              <For each={p().fallback_candidates}>
                {(id) => (
                  <void-button disabled={props.busy} ref={on('void-button', { 'void-click': () => props.onKeep(id) })}>
                    Keep {props.nameOf(id)} on its current account
                  </void-button>
                )}
              </For>
            </void-alert-actions>
          </Show>
        </void-alert>
      </Show>
      <Show when={(p().warnings ?? []).length > 0}>
        <void-alert color="warning">
          <void-alert-title>Check before you start</void-alert-title>
          <void-alert-description>
            <ul>
              <For each={p().warnings}>{(w) => <li>{w}</li>}</For>
            </ul>
          </void-alert-description>
        </void-alert>
      </Show>
      <void-table stack="40rem" aria-label="Rollout preview">
        <table>
          <thead>
            <tr>
              <th data-stack="title">Agent</th>
              <th>Now</th>
              <th>After</th>
              <th>What happens</th>
            </tr>
          </thead>
          <tbody>
            <For each={p().agents}>
              {(a) => (
                <tr data-value={a.agent_id}>
                  <td>
                    <strong>{a.agent_name}</strong>
                    <div data-void-type="caption">{a.team_name ?? a.team_id ?? ''}</div>
                  </td>
                  <td>
                    {a.from_account ?? '-'}
                    <div data-void-type="caption">
                      <span data-void-type="code">{a.from_model ?? ''}</span>
                    </div>
                  </td>
                  <td>
                    {a.action === 'skip' ? '-' : p().account}
                    <div data-void-type="caption">
                      <span data-void-type="code">{a.action === 'skip' ? '' : (a.to_model ?? '')}</span>
                    </div>
                  </td>
                  <td>
                    <void-state color={ROLLOUT_ACTION_VIEW[a.action].color}>{ROLLOUT_ACTION_VIEW[a.action].label}</void-state>
                    <div data-void-type="caption">
                      <Show when={a.reason}>
                        <div>{a.reason}</div>
                      </Show>
                      <For each={a.warnings ?? []}>{(w) => <div>Warning: {w}</div>}</For>
                    </div>
                  </td>
                </tr>
              )}
            </For>
          </tbody>
        </table>
      </void-table>
      <Show when={p().requires_confirmation}>
        <void-checkbox checked={props.confirmed} ref={on('void-checkbox', { 'void-change': (ev) => props.onConfirm(ev.detail.checked) })}>
          I understand that all agents may stop answering
        </void-checkbox>
      </Show>
    </void-stack>
  );
}
