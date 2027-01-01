import { For, Show, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import type { AgentAccessState } from '../api';
import type { AgentRow } from './model';
import { ConfirmDialog, Text } from './shared';
import type { ProfilesStore } from './store';

const STATES: { value: AgentAccessState; label: string; action: string }[] = [
  { value: 'AGENT_ACCESS_STATE_ACTIVE', label: 'Enabled', action: 'Enable' },
  { value: 'AGENT_ACCESS_STATE_DISABLED', label: 'Disabled', action: 'Disable' },
];

/** Whether the agent may act at all, apart from whether its VM runs. */
export function AccessStateRow(props: { store: ProfilesStore; row: AgentRow }) {
  const agent = () => props.row.agent;
  const [wanted, setWanted] = createSignal<(typeof STATES)[number]>();
  const [reason, setReason] = createSignal('');
  let select: HTMLElementTagNameMap['void-select'] | undefined;
  const current = () => STATES.find((s) => s.value === agent().access_state);

  const save = async (state: (typeof STATES)[number]) => {
    const saved = await props.store.client().setAgentAccess(agent().ID, state.value, reason().trim());
    props.store.patchAgent({ ...agent(), access_state: saved?.access_state ?? state.value });
    toast({ color: 'success', description: `${agent().Name}: ${state.label}` });
  };

  return (
    // An older Hive reports no access state.
    <Show when={current()}>
      <void-row data-access={agent().access_state}>
        <void-row-text>
          <span>Access state</span>
        </void-row-text>
        <Show when={props.row.manageable} fallback={<span data-void-type="value">{current()!.label}</span>}>
          <void-select
            aria-label="Access state"
            value={agent().access_state}
            ref={[
              (el) => (select = el),
              on('void-select', {
                'void-change': (ev) => {
                  const next = STATES.find((s) => s.value === ev.detail.value);
                  // It shows the stored state until the change is confirmed.
                  if (select) select.value = agent().access_state!;
                  if (!next || next.value === agent().access_state) return;
                  setReason('');
                  setWanted(next);
                },
              }),
            ]}
          >
            <select>
              <For each={STATES}>{(s) => <option value={s.value}>{s.label}</option>}</For>
            </select>
          </void-select>
        </Show>
        <Show when={wanted()} keyed>
          {(state) => (
            <ConfirmDialog
              title={`${state.action} ${agent().Name}?`}
              description={
                state.value === 'AGENT_ACCESS_STATE_DISABLED'
                  ? 'Teams refuses its requests and removes its handoff. Enabling does not restore the handoff.'
                  : 'Teams accepts its requests again.'
              }
              action={state.action}
              harmless={state.value === 'AGENT_ACCESS_STATE_ACTIVE'}
              onConfirm={() => save(state)}
              onClose={() => setWanted(undefined)}
            >
              <Text label="Reason" value={reason()} onChange={setReason} />
            </ConfirmDialog>
          )}
        </Show>
      </void-row>
    </Show>
  );
}
