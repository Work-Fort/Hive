import { For, Show, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import type { Rollout, RolloutAgent } from '../api';
import { ROLLOUT_STATE_VIEW, ROLLOUT_STATUS_VIEW, isActive, pendingFor, rolloutSummary } from './rollout';
import { ConfirmDialog } from './shared';
import { ProfilesStore, errorText } from './store';

/** Progress of the active account rollout, or the summary of the last one until dismissed. */
export function RolloutProgress(props: { store: ProfilesStore }) {
  const { store } = props;
  const [sending, setSending] = createSignal(false);
  const [cancelling, setCancelling] = createSignal(false);
  const rollout = () => store.state.rollout!;
  const view = () => ROLLOUT_STATE_VIEW[rollout().state];
  const active = () => isActive(rollout().state);
  // Started by auto switch: it never pauses and is not paused, resumed, skipped or cancelled by hand.
  const auto = () => rollout().scope === 'auto';
  const controls = () => active() && !auto();
  const teamName = (id?: string) => store.state.teams.find((t) => t.team.ID === id)?.team.Name ?? id ?? '';

  /** Runs one change; a failure shows as a toast and leaves the view as it is. */
  const send = async (what: string, change: (c: ReturnType<ProfilesStore['client']>, id: string) => Promise<Rollout>) => {
    setSending(true);
    try {
      store.setRollout(await change(store.client(), rollout().id));
    } catch (err) {
      toast({ color: 'error', title: what, description: errorText(err) });
    } finally {
      setSending(false);
    }
  };

  const skipAndContinue = (a: RolloutAgent) =>
    send(`${a.agent_name} was not skipped`, async (c, id) => {
      const skipped = await c.skipRolloutAgent(id, a.agent_id);
      return skipped.state === 'paused' ? c.resumeRollout(id) : skipped;
    });

  return (
    <Show when={store.state.rollout}>
      <void-section aria-label="Account rollout" data-rollout={rollout().id} data-rollout-scope={rollout().scope}>
        <void-section-head>
          <h3>
            {active() ? 'Switching agents' : 'Switched agents'}
            {auto() ? ' automatically' : ''} to {rollout().account}
            <Show when={rollout().model}> ({rollout().model})</Show>
          </h3>
          <span style={{ display: 'inline-flex', gap: '0.5rem', 'align-items': 'center' }}>
            <Show when={auto()}>
              <void-badge variant="outline" color="info" data-rollout-auto="">
                Automatic
              </void-badge>
            </Show>
            <void-badge color={view().color}>{view().label}</void-badge>
          </span>
        </void-section-head>
        <void-stack gap="inside">
          <p role="status">
            <strong>
              {rollout().switched} of {rollout().total} agents switched
            </strong>
            <Show when={!active()}>
              <span data-void-type="caption"> · {rolloutSummary(rollout())}</span>
            </Show>
          </p>
          <void-progress
            value={rollout().switched}
            max={Math.max(rollout().total, 1)}
            color={rollout().state === 'failed' ? 'error' : rollout().state === 'paused' ? 'warning' : 'default'}
            aria-label="Agents switched"
          />
          <Show when={rollout().message}>
            <p>{rollout().message}</p>
          </Show>
          <Show when={auto()}>
            <p data-void-type="caption">
              Started by automatic account switching. It never pauses: an agent that fails gets its previous profile back and the rollout goes on.
            </p>
          </Show>
          <Show when={rollout().state === 'paused' && !auto()}>
            <p data-void-type="caption">Resume retries the failed agents. Skip one to leave it on its current account.</p>
          </Show>
          <void-actions justify="start">
            <Show when={controls() && rollout().state === 'running'}>
              <void-button size="sm" disabled={sending()} ref={on('void-button', { 'void-click': () => void send('The rollout was not paused', (c, id) => c.pauseRollout(id)) })}>
                Pause
              </void-button>
            </Show>
            <Show when={controls() && rollout().state === 'paused'}>
              <void-button
                size="sm"
                variant="filled"
                disabled={sending()}
                ref={on('void-button', { 'void-click': () => void send('The rollout was not resumed', (c, id) => c.resumeRollout(id)) })}
              >
                Resume
              </void-button>
            </Show>
            <Show when={controls()}>
              <void-button
                size="sm"
                color="error"
                disabled={sending() || rollout().state === 'cancelling'}
                ref={on('void-button', { 'void-click': () => setCancelling(true) })}
              >
                Cancel rollout
              </void-button>
            </Show>
            <Show when={!active()}>
              <void-button size="sm" ref={on('void-button', { 'void-click': () => store.dismissRollout() })}>
                Dismiss
              </void-button>
            </Show>
          </void-actions>
          <Show when={(rollout().agents ?? []).length > 0}>
            <void-table stack="40rem" aria-label="Rollout agents">
              <table>
                <thead>
                  <tr>
                    <th data-stack="title">Agent</th>
                    <th>Model</th>
                    <th>Status</th>
                    <Show when={!auto()}>
                      <th data-stack="actions">Actions</th>
                    </Show>
                  </tr>
                </thead>
                <tbody>
                  <For each={rollout().agents}>
                    {(a) => (
                      <tr data-value={a.agent_id}>
                        <td>
                          <strong>{a.agent_name}</strong>
                          <div data-void-type="caption">{teamName(a.team_id)}</div>
                        </td>
                        <td>
                          <span data-void-type="code">{a.to_model ?? '-'}</span>
                          <div data-void-type="caption">
                            <Show when={a.from_account || a.from_model}>
                              From {[a.from_account, a.from_model].filter(Boolean).join(' · ')}
                            </Show>
                          </div>
                        </td>
                        <td>
                          <void-state color={ROLLOUT_STATUS_VIEW[a.status]?.color ?? 'default'}>
                            {ROLLOUT_STATUS_VIEW[a.status]?.label ?? a.status}
                          </void-state>
                          <Show when={a.status === 'pending' && pendingFor(a.pending_since)}>
                            <div data-void-type="caption">Pending for {pendingFor(a.pending_since)}</div>
                          </Show>
                          <Show when={a.reason}>
                            <div data-void-type="caption">{a.reason}</div>
                          </Show>
                        </td>
                        <Show when={!auto()}>
                          <td>
                            <Show when={controls() && a.status === 'failed'}>
                              <void-button
                                size="sm"
                                aria-label={`Skip ${a.agent_name} and continue`}
                                disabled={sending() || rollout().state === 'cancelling'}
                                ref={on('void-button', { 'void-click': () => void skipAndContinue(a) })}
                              >
                                Skip and continue
                              </void-button>
                            </Show>
                          </td>
                        </Show>
                      </tr>
                    )}
                  </For>
                </tbody>
              </table>
            </void-table>
          </Show>
        </void-stack>
      </void-section>
      <Show when={cancelling()}>
        <ConfirmDialog
          title="Cancel the rollout?"
          description="Agents already switched stay switched; the rest are left unchanged."
          action="Cancel rollout"
          failure="The rollout was not cancelled"
          onConfirm={async () => store.setRollout(await store.client().cancelRollout(rollout().id))}
          onClose={() => setCancelling(false)}
        />
      </Show>
    </Show>
  );
}
