import { For, Show, createSignal } from 'solid-js';
import { on } from '../events';
import { toast } from '@voidable/ui';
import type { HiveClient, RuntimeImage } from '../api';
import { createReload } from '../reactive';
import { RowMenu } from '../ui';
import { ConfirmDialog, ErrorAlert, FormDrawer, ListProblemNotice, Text, listProblem } from './shared';
import { errorText } from './store';

/** The image of every runtime and tool set. Shown to catalog admins only. */
export function RuntimeImagesView(props: { client: HiveClient; refresh: number }) {
  // Undefined until the list is first read, so that no empty state shows before.
  const images = createReload(
    () => [props.client, props.refresh],
    () => props.client.listRuntimeImages(),
    undefined as RuntimeImage[] | undefined,
  );
  const [editing, setEditing] = createSignal<{ image?: RuntimeImage }>();
  const [removing, setRemoving] = createSignal<RuntimeImage>();
  const rows = () => images.value() ?? [];

  const remove = async (i: RuntimeImage) => {
    await props.client.deleteRuntimeImage(i.runtime, i.tool_set);
    toast({ color: 'success', description: `Image of ${i.runtime} ${i.tool_set} removed.` });
    void images.reload();
  };

  return (
    <void-section aria-label="Runtime images">
      <void-section-head>
        <h2>Runtime images</h2>
        <p>The image each runtime starts on with a tool set. An image is listed only once.</p>
        <void-actions>
          <void-button size="sm" variant="filled" ref={on('void-button', { 'void-click': () => setEditing({}) })}>
            Add image
          </void-button>
        </void-actions>
      </void-section-head>
      <ListProblemNotice
        problem={images.error() ? listProblem(images.error()) : undefined}
        what="the runtime images"
        capability="agent:manage"
      />
      <Show
        when={rows().length > 0}
        fallback={
          <Show when={images.value() && !images.error()}>
            <void-empty size="sm">
              <h3>No runtime images</h3>
              <p>Add the image of each runtime and tool set.</p>
            </void-empty>
          </Show>
        }
      >
        <void-table stack="48rem" hoverable aria-label="Runtime images">
          <table>
            <thead>
              <tr>
                <th data-stack="title">Runtime</th>
                <th>Tool set</th>
                <th>Image</th>
                <th data-stack="actions">Actions</th>
              </tr>
            </thead>
            <tbody>
              <For each={rows()}>
                {(i) => (
                  <tr>
                    <td>
                      <strong>{i.runtime}</strong>
                    </td>
                    <td>{i.tool_set}</td>
                    <td>
                      <span data-void-type="code">{i.image}</span>
                    </td>
                    <td>
                      <void-actions>
                        <void-button
                          variant="outline"
                          size="sm"
                          aria-label={`Edit ${i.runtime} ${i.tool_set}`}
                          ref={on('void-button', { 'void-click': () => setEditing({ image: i }) })}
                        >
                          Edit
                        </void-button>
                        <RowMenu
                          label={`More actions for ${i.runtime} ${i.tool_set}`}
                          items={[{ value: 'delete', label: 'Remove', destructive: true }]}
                          onSelect={() => setRemoving(i)}
                        />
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
          <ImageEditor
            client={props.client}
            image={e.image}
            listed={rows()}
            onSaved={() => void images.reload()}
            onClose={() => setEditing(undefined)}
          />
        )}
      </Show>
      <Show when={removing()} keyed>
        {(i) => (
          <ConfirmDialog
            title={`Remove the image of ${i.runtime} ${i.tool_set}?`}
            description={`Teams no longer starts ${i.runtime} with the tool set ${i.tool_set} on ${i.image}.`}
            action="Remove image"
            onConfirm={() => remove(i)}
            onClose={() => setRemoving(undefined)}
          />
        )}
      </Show>
    </void-section>
  );
}

function ImageEditor(props: {
  client: HiveClient;
  /** The entry to change; none when adding. */
  image?: RuntimeImage;
  listed: RuntimeImage[];
  onSaved: () => void;
  onClose: () => void;
}) {
  const { client, image: entry } = props;
  const [runtime, setRuntime] = createSignal(entry?.runtime ?? '');
  const [toolSet, setToolSet] = createSignal(entry?.tool_set ?? '');
  const [image, setImage] = createSignal(entry?.image ?? '');
  const [submitted, setSubmitted] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal('');

  const required = (value: string) => (submitted() && !value.trim() ? 'Required.' : undefined);

  const save = async () => {
    setSubmitted(true);
    setFailure('');
    const [r, t, i] = [runtime().trim(), toolSet().trim(), image().trim()];
    if (!r || !t || !i) return;
    // A PUT would silently replace the image of a listed entry.
    if (!entry && props.listed.some((l) => l.runtime === r.toLowerCase() && l.tool_set === t.toLowerCase())) {
      setFailure(`${r} ${t} already has an image; edit it instead.`);
      return;
    }
    setBusy(true);
    try {
      await client.putRuntimeImage(r, t, i);
      toast({ color: 'success', description: `Image of ${r} ${t} saved.` });
      props.onSaved();
      props.onClose();
    } catch (err) {
      setFailure(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <FormDrawer
      title={entry ? `Edit ${entry.runtime} ${entry.tool_set}` : 'Add runtime image'}
      description="Takes effect without a restart."
      busy={busy()}
      submitLabel={entry ? 'Save' : 'Add image'}
      onSubmit={() => void save()}
      onClose={props.onClose}
    >
      <ErrorAlert title="Not saved" message={failure()} />
      <Show when={!entry}>
        <Text label="Runtime" required value={runtime()} error={required(runtime())} placeholder="adjutant-acp" onChange={setRuntime} />
        <Text label="Tool set" required value={toolSet()} error={required(toolSet())} placeholder="dev" onChange={setToolSet} />
      </Show>
      <Text label="Image" required value={image()} error={required(image())} placeholder="localhost/agent:v1" onChange={setImage} />
    </FormDrawer>
  );
}
