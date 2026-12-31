import { For, Show, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import { APIError, type HiveClient, type SetupGrantRule, type SetupGrantRules } from '../api';
import { on } from '../events';
import { ConfirmDialog, ErrorAlert, FormDrawer, Text } from '../profiles/shared';
import { errorText } from '../profiles/store';
import { newKey, ruleIsOn, ruleStatus, suspensionText } from './model';
import { LoadingRows, OperationChecks } from './shared';

const ENABLE = 'Enable auto-grants';
const DISABLE = 'Disable auto-grants';

/** The rules that give services grants on new teams. */
export function RulesSection(props: {
  client: HiveClient;
  /** Undefined until they were read. */
  rules?: SetupGrantRules;
  failed: boolean;
  onReload: () => Promise<void>;
  onChanged: () => void;
}) {
  const [adding, setAdding] = createSignal(false);
  const [changing, setChanging] = createSignal<SetupGrantRule>();

  /** Saves on top of the rules as shown. After a change by someone else it shows theirs, to decide again. */
  const save = async (enable: boolean, service: string, operations: string[], note: string) => {
    const change = {
      idempotency_key: newKey(),
      service_principal: service,
      operations,
      base_revision: props.rules?.revision ?? '0',
      ...(note.trim() ? { note: note.trim() } : {}),
    };
    try {
      await (enable ? props.client.enableSetupGrants(change) : props.client.disableSetupGrants(change));
    } catch (err) {
      if (err instanceof APIError && err.status === 409) await props.onReload();
      throw err;
    }
    toast({ color: 'success', description: `${enable ? 'Active' : 'Disabled'}: ${service}` });
    props.onChanged();
  };

  return (
    <void-section aria-label="Auto-grant rules">
      <void-section-head>
        <h2>Auto-grant rules</h2>
        <void-actions>
          <void-button size="sm" variant="filled" disabled={!props.rules} ref={on('void-button', { 'void-click': () => setAdding(true) })}>
            {ENABLE}
          </void-button>
        </void-actions>
      </void-section-head>
      <Show when={props.rules} fallback={<Show when={!props.failed}><LoadingRows /></Show>}>
        {(loaded) => (
          <Show when={loaded().rules.length > 0} fallback={<p data-void-type="caption">No auto-grant rules.</p>}>
            <void-table stack="48rem" hoverable aria-label="Auto-grant rules">
              <table>
                <thead>
                  <tr>
                    <th data-stack="title">Service</th>
                    <th>Operation</th>
                    <th>Status</th>
                    <th data-align="end">Cutoff</th>
                    <th data-align="end">Issued grants</th>
                    <th data-stack="actions">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  <For each={loaded().rules}>
                    {(r) => {
                      const action = ruleIsOn(r) ? DISABLE : ENABLE;
                      return (
                        <tr>
                          <td>
                            <strong>{r.service_principal}</strong>
                          </td>
                          <td>
                            <span data-void-type="code">{r.operation}</span>
                          </td>
                          <td>
                            <void-state color={ruleStatus(r).color}>{ruleStatus(r).label}</void-state>
                            <Show when={suspensionText(r)}>{(why) => <div data-void-type="caption">{why()}</div>}</Show>
                          </td>
                          <td data-align="end">
                            <span data-void-type="code">{r.cutoff?.opt_in_after_seq ?? ''}</span>
                          </td>
                          <td data-align="end">{String(r.active_grant_count ?? 0)}</td>
                          <td>
                            <void-button
                              size="sm"
                              variant="outline"
                              aria-label={`${action} ${r.service_principal} ${r.operation}`}
                              ref={on('void-button', { 'void-click': () => setChanging(r) })}
                            >
                              {action}
                            </void-button>
                          </td>
                        </tr>
                      );
                    }}
                  </For>
                </tbody>
              </table>
            </void-table>
          </Show>
        )}
      </Show>
      <Show when={adding()}>
        <EnableDrawer
          operations={props.rules?.operations ?? []}
          onSave={(service, operations, note) => save(true, service, operations, note)}
          onClose={() => setAdding(false)}
        />
      </Show>
      <Show when={changing()} keyed>
        {(r) => <ChangeDialog rule={r} onSave={(note) => save(!ruleIsOn(r), r.service_principal, [r.operation], note)} onClose={() => setChanging(undefined)} />}
      </Show>
    </void-section>
  );
}

/** Enables or disables a rule of the list. */
function ChangeDialog(props: { rule: SetupGrantRule; onSave: (note: string) => Promise<void>; onClose: () => void }) {
  const [note, setNote] = createSignal('');
  const action = () => (ruleIsOn(props.rule) ? DISABLE : ENABLE);
  return (
    <ConfirmDialog
      title={action()}
      description={`${props.rule.service_principal} · ${props.rule.operation}`}
      action={action()}
      harmless={!ruleIsOn(props.rule)}
      onConfirm={() => props.onSave(note())}
      onClose={props.onClose}
    >
      <Text label="Note" value={note()} onChange={setNote} />
    </ConfirmDialog>
  );
}

/** Enables operations for a service, new or known. */
function EnableDrawer(props: {
  operations: string[];
  onSave: (service: string, operations: string[], note: string) => Promise<void>;
  onClose: () => void;
}) {
  const [service, setService] = createSignal('');
  const [operations, setOperations] = createSignal<string[]>([]);
  const [note, setNote] = createSignal('');
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal('');

  const save = async () => {
    setBusy(true);
    setFailure('');
    try {
      await props.onSave(service().trim(), operations(), note());
    } catch (err) {
      setFailure(errorText(err));
      setBusy(false);
      return;
    }
    props.onClose();
  };

  return (
    <FormDrawer
      title={ENABLE}
      busy={busy()}
      submitLabel={ENABLE}
      submitDisabled={!service().trim() || operations().length === 0}
      onSubmit={() => void save()}
      onClose={props.onClose}
    >
      <ErrorAlert title="Not saved" message={failure()} />
      <Text label="Service" required value={service()} placeholder="service-flow" onChange={setService} />
      <OperationChecks operations={props.operations} value={operations()} onChange={setOperations} />
      <Text label="Note" value={note()} onChange={setNote} />
    </FormDrawer>
  );
}
