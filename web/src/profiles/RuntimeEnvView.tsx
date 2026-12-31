import { For, Show, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import type { HiveClient, RuntimeEnv } from '../api';
import { on } from '../events';
import { createReload } from '../reactive';
import { ConfirmDialog, ErrorAlert, FormDrawer, ListProblemNotice, Text, listProblem } from './shared';
import { errorText } from './store';

const byName = ([a]: [string, string], [b]: [string, string]) => (a < b ? -1 : 1);
const variables = (e?: RuntimeEnv) => Object.entries(e?.env ?? {}).sort(byName);

/** The environment variables of every runtime. Shown to catalog admins only. */
export function RuntimeEnvView(props: { client: HiveClient; refresh: number }) {
  // Undefined until the list is first read, so that no empty state shows before.
  const entries = createReload(
    () => [props.client, props.refresh],
    () => props.client.listRuntimeEnv(),
    undefined as RuntimeEnv[] | undefined,
  );
  const [editing, setEditing] = createSignal<{ entry?: RuntimeEnv }>();
  const [removing, setRemoving] = createSignal<RuntimeEnv>();
  const rows = () => entries.value() ?? [];

  const remove = async (e: RuntimeEnv) => {
    await props.client.deleteRuntimeEnv(e.runtime);
    toast({ color: 'success', description: `Runtime environment removed for ${e.runtime}.` });
    void entries.reload();
  };

  return (
    <void-section aria-label="Runtime environment">
      <void-section-head>
        <h2>Runtime environment</h2>
        <p>Non-secret environment variables passed to agent VMs for each runtime.</p>
        <void-actions>
          <void-button size="sm" variant="filled" ref={on('void-button', { 'void-click': () => setEditing({}) })}>
            Add runtime
          </void-button>
        </void-actions>
      </void-section-head>
      <ListProblemNotice
        problem={entries.error() ? listProblem(entries.error()) : undefined}
        what="the runtime environment"
        capability="agent:manage"
      />
      <Show
        when={rows().length > 0}
        fallback={
          <Show when={entries.value() && !entries.error()}>
            <void-empty size="sm">
              <h3>No runtime environment variables</h3>
              <p>Add non-secret variables for a runtime when its VMs need them.</p>
            </void-empty>
          </Show>
        }
      >
        <void-table stack="48rem" hoverable aria-label="Runtime environment">
          <table>
            <thead>
              <tr>
                <th data-stack="title">Runtime</th>
                <th>Variables</th>
                <th data-stack="actions">Actions</th>
              </tr>
            </thead>
            <tbody>
              <For each={rows()}>
                {(e) => (
                  <tr>
                    <td>
                      <strong>{e.runtime}</strong>
                    </td>
                    <td>
                      <For each={variables(e)}>
                        {([key, value]) => (
                          <div>
                            <span data-void-type="code">{`${key}=${value}`}</span>
                          </div>
                        )}
                      </For>
                    </td>
                    <td>
                      <void-actions>
                        <void-button
                          variant="outline"
                          size="sm"
                          aria-label={`Edit ${e.runtime}`}
                          ref={on('void-button', { 'void-click': () => setEditing({ entry: e }) })}
                        >
                          Edit
                        </void-button>
                        <void-button
                          variant="outline"
                          size="sm"
                          color="error"
                          aria-label={`Remove ${e.runtime}`}
                          ref={on('void-button', { 'void-click': () => setRemoving(e) })}
                        >
                          Remove
                        </void-button>
                      </void-actions>
                    </td>
                  </tr>
                )}
              </For>
            </tbody>
          </table>
        </void-table>
      </Show>
      <Show when={editing()} keyed>
        {(e) => (
          <EnvEditor
            client={props.client}
            entry={e.entry}
            listed={rows()}
            onSaved={() => void entries.reload()}
            onClose={() => setEditing(undefined)}
          />
        )}
      </Show>
      <Show when={removing()} keyed>
        {(e) => (
          <ConfirmDialog
            title={`Remove environment for ${e.runtime}?`}
            description={`VMs for ${e.runtime} will no longer receive these variables.`}
            action="Remove"
            onConfirm={() => remove(e)}
            onClose={() => setRemoving(undefined)}
          />
        )}
      </Show>
    </void-section>
  );
}

/** One variable of the form, with its own signals so that typing keeps the focus. */
function createVariable(initialKey = '', initialValue = '') {
  const [key, setKey] = createSignal(initialKey);
  const [value, setValue] = createSignal(initialValue);
  return { key, setKey, value, setValue };
}

function EnvEditor(props: {
  client: HiveClient;
  /** The entry to change; none when adding. */
  entry?: RuntimeEnv;
  listed: RuntimeEnv[];
  onSaved: () => void;
  onClose: () => void;
}) {
  const { client, entry } = props;
  const [runtime, setRuntime] = createSignal(entry?.runtime ?? '');
  const [vars, setVars] = createSignal(entry ? variables(entry).map(([k, v]) => createVariable(k, v)) : [createVariable()]);
  const [submitted, setSubmitted] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal('');

  const runtimeError = () => (submitted() && !runtime().trim() ? 'Required.' : undefined);
  // A row left blank is not a variable.
  const lacksKey = (v: ReturnType<typeof createVariable>) => !v.key().trim() && v.value() !== '';

  const save = async () => {
    setSubmitted(true);
    setFailure('');
    const name = runtime().trim();
    if (!name || vars().some(lacksKey)) return;
    // Saving replaces every variable: adding to a listed runtime must keep those it has.
    const env: Record<string, string> = entry ? {} : { ...props.listed.find((l) => l.runtime === name.toLowerCase())?.env };
    for (const v of vars()) if (v.key().trim()) env[v.key().trim()] = v.value();
    setBusy(true);
    try {
      await client.putRuntimeEnv(name, env);
      toast({ color: 'success', description: 'Runtime environment saved.' });
      props.onSaved();
      props.onClose();
    } catch (err) {
      setFailure(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <FormDrawer title="Runtime environment" busy={busy()} submitLabel="Save" onSubmit={() => void save()} onClose={props.onClose}>
      <ErrorAlert title="Not saved" message={failure()} />
      <Text label="Runtime" required disabled={!!entry} value={runtime()} error={runtimeError()} placeholder="adjutant-acp" onChange={setRuntime} />
      <For each={vars()}>
        {(v) => (
          <void-stack gap="inside" data-variable>
            <Text label="Key" value={v.key()} error={submitted() && lacksKey(v) ? 'Required.' : undefined} onChange={v.setKey} />
            <Text label="Value" value={v.value()} onChange={v.setValue} />
            <void-actions>
              <void-button
                size="sm"
                variant="outline"
                ref={on('void-button', { 'void-click': () => setVars((all) => all.filter((o) => o !== v)) })}
              >
                Remove
              </void-button>
            </void-actions>
          </void-stack>
        )}
      </For>
      <void-actions>
        <void-button size="sm" ref={on('void-button', { 'void-click': () => setVars((all) => [...all, createVariable()]) })}>
          Add variable
        </void-button>
      </void-actions>
    </FormDrawer>
  );
}
