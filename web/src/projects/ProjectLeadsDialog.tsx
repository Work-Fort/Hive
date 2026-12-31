import { For, Show, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import { APIError } from '../api';
import type { Agent, HiveClient, Project, ProjectLeads } from '../api';
import { useBusy } from '../busy';
import { Picker } from '../picker';
import { ErrorAlert } from '../profiles/shared';
import { errorText } from '../profiles/store';
import { createReload } from '../reactive';

/** The Leads of a project; those who may choose them add and remove them. Each change is saved at once. */
export function ProjectLeadsDialog(props: {
  client: HiveClient;
  project: Project;
  agents: Agent[];
  mayManage: boolean;
  onClose: () => void;
}) {
  useBusy();
  const leads = createReload(
    () => [props.client, props.project.ID],
    () => props.client.getProjectLeads(props.project.ID),
    undefined as ProjectLeads | undefined,
  );
  const [agent, setAgent] = createSignal('');
  const [submitted, setSubmitted] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');

  const nameOf = (id: string) => props.agents.find((a) => a.ID === id)?.Name || id;
  const ids = () => leads.value()?.lead_agent_ids ?? [];
  /** A Lead must be an agent of the project's team. */
  const candidates = () =>
    props.agents
      .filter((a) => a.TeamID === props.project.TeamID && !ids().includes(a.ID))
      .map((a) => ({ value: a.ID, label: a.Name && a.Name !== a.ID ? `${a.Name} (${a.ID})` : a.ID }));

  /** Saves a change of the list as it was read; Hive refuses it if the list changed since. */
  const change = async (next: string[], done: string) => {
    const current = leads.value();
    if (!current) return;
    setBusy(true);
    setError('');
    try {
      const saved = await props.client.setProjectLeads(props.project.ID, current.revision, next);
      leads.mutate(() => saved);
      toast({ color: 'success', description: done });
      setAgent('');
      setSubmitted(false);
    } catch (err) {
      setError(errorText(err));
      // Changed elsewhere: show the current Leads, to decide again.
      if (err instanceof APIError && err.status === 409) void leads.reload();
    } finally {
      setBusy(false);
    }
  };
  const add = () => {
    setSubmitted(true);
    const id = agent();
    if (!id || ids().includes(id)) return;
    void change([...ids(), id], `${nameOf(id)} added.`);
  };

  return (
    <void-dialog
      open
      size="md"
      aria-label={`Project leads: ${props.project.Name}`}
      ref={on('void-dialog', { 'void-close': (ev) => (busy() ? ev.preventDefault() : props.onClose()) })}
    >
      <void-dialog-title>Project leads: {props.project.Name}</void-dialog-title>
      <void-dialog-body>
        <void-stack gap="inside">
          <ErrorAlert title="Project leads could not be loaded" message={leads.error() ? errorText(leads.error()) : ''} />
          <ErrorAlert title="Nothing was changed" message={error()} />
          <Show
            when={ids().length > 0}
            fallback={
              <Show when={!leads.error()}>
                <p data-void-type="caption">{leads.value() ? 'No project leads.' : 'Loading project leads...'}</p>
              </Show>
            }
          >
            <void-rows>
              <For each={ids()}>
                {(id) => (
                  <void-row data-lead={id}>
                    <void-row-text>
                      <span>{nameOf(id)}</span>
                      <span data-void-type="caption">{id}</span>
                    </void-row-text>
                    <Show when={props.mayManage}>
                      <void-button
                        size="sm"
                        variant="outline"
                        disabled={busy()}
                        aria-label={`Remove lead ${nameOf(id)}`}
                        ref={on('void-button', {
                          'void-click': () => void change(ids().filter((x) => x !== id), `${nameOf(id)} removed.`),
                        })}
                      >
                        Remove lead
                      </void-button>
                    </Show>
                  </void-row>
                )}
              </For>
            </void-rows>
          </Show>
          <Show when={props.mayManage && leads.value()}>
            <Picker
              label="Agent"
              required
              value={agent()}
              options={candidates()}
              error={submitted() && !agent() ? 'Required.' : ''}
              helper="Must be an active agent of the project's team."
              onChange={setAgent}
            />
            <void-actions>
              <void-button size="sm" variant="outline" disabled={busy()} ref={on('void-button', { 'void-click': add })}>
                Add lead
              </void-button>
            </void-actions>
          </Show>
        </void-stack>
      </void-dialog-body>
      <void-dialog-actions>
        <void-button disabled={busy()} ref={on('void-button', { 'void-click': () => props.onClose() })}>
          Close
        </void-button>
      </void-dialog-actions>
    </void-dialog>
  );
}
