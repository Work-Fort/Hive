import { For, Show, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import type { AgentRole, HiveClient, Role } from '../api';
import { Picker } from '../picker';
import { createReload } from '../reactive';
import type { AgentRow } from './model';
import { ErrorAlert } from './shared';
import { errorText } from './store';

const byPriority = (roles: AgentRole[]) => [...roles].sort((a, b) => a.Priority - b.Priority);

/** The roles assigned to an agent, in order of precedence. Each change is saved at once. */
export function AgentRoles(props: { client: HiveClient; row: AgentRow; roles: Role[]; refresh: number; onSaved: () => void }) {
  const id = () => props.row.agent.ID;
  const assigned = createReload(
    () => [props.client, id(), props.refresh],
    async () => byPriority((await props.client.getAgent(id()))?.roles ?? []),
    undefined as AgentRole[] | undefined,
  );
  const [role, setRole] = createSignal('');
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');
  const list = () => assigned.value() ?? [];
  // A write replaces every role, so none is offered before the current ones are known.
  const mayChange = () => !!props.row.manageable && !!assigned.value() && !assigned.error();
  const nameOf = (roleID: string) => props.roles.find((r) => r.ID === roleID)?.Name ?? roleID;
  const free = () => props.roles.filter((r) => !list().some((a) => a.RoleID === r.ID));

  const save = async (next: AgentRole[]) => {
    setBusy(true);
    setError('');
    try {
      const saved = await props.client.setAgentRoles(id(), next);
      assigned.mutate(() => byPriority(Array.isArray(saved) ? saved : next));
      setRole('');
      toast({ color: 'success', description: `${props.row.agent.Name} saved.` });
      props.onSaved();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };
  /** Moves a role one place up; priorities are numbered again. */
  const raise = (i: number) => {
    const next = [...list()];
    [next[i - 1], next[i]] = [next[i], next[i - 1]];
    void save(next.map((r, at) => ({ RoleID: r.RoleID, Priority: at + 1 })));
  };
  const add = () => {
    const r = free().find((x) => x.ID === role());
    if (r) void save([...list(), { RoleID: r.ID, Priority: Math.max(0, ...list().map((a) => a.Priority)) + 1 }]);
  };

  return (
    <void-section aria-label="Agent roles">
      <void-section-head>
        <h3>Agent roles</h3>
      </void-section-head>
      <ErrorAlert title="Roles could not be loaded" message={assigned.error() ? errorText(assigned.error()) : ''} />
      <ErrorAlert title="Nothing was changed" message={error()} />
      <Show when={list().length > 0}>
        <void-rows>
          <For each={list()}>
            {(a, i) => (
              <void-row data-role={a.RoleID}>
                <void-row-text>
                  <span>{nameOf(a.RoleID)}</span>
                  <span data-void-type="caption">Priority {a.Priority}</span>
                </void-row-text>
                <Show when={mayChange()}>
                  <void-actions>
                    <Show when={i() > 0}>
                      <void-button
                        size="sm"
                        variant="outline"
                        aria-label={`Move up ${nameOf(a.RoleID)}`}
                        disabled={busy()}
                        ref={on('void-button', { 'void-click': () => raise(i()) })}
                      >
                        Move up
                      </void-button>
                    </Show>
                    <void-button
                      size="sm"
                      variant="outline"
                      aria-label={`Remove ${nameOf(a.RoleID)}`}
                      disabled={busy()}
                      ref={on('void-button', { 'void-click': () => void save(list().filter((o) => o.RoleID !== a.RoleID)) })}
                    >
                      Remove
                    </void-button>
                  </void-actions>
                </Show>
              </void-row>
            )}
          </For>
        </void-rows>
      </Show>
      <Show when={mayChange()}>
        <void-toolbar aria-label="Add role">
          <Picker label="Role" value={role()} options={free().map((r) => ({ value: r.ID, label: r.Name }))} onChange={setRole} />
          <void-button
            variant="outline"
            disabled={busy() || !free().some((r) => r.ID === role())}
            ref={on('void-button', { 'void-click': add })}
          >
            Add role
          </void-button>
        </void-toolbar>
      </Show>
    </void-section>
  );
}
