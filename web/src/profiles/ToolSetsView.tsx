import { For, Show, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import type { HiveClient, ToolDownload, ToolSet, ToolSetInput } from '../api';
import { createReload } from '../reactive';
import { RowMenu } from '../ui';
import { Choice, ConfirmDialog, ErrorAlert, FormDrawer, ListProblemNotice, Text, TextArea, listProblem } from './shared';
import { errorText } from './store';

const KINDS = [
  { value: 'package', label: 'Package' },
  { value: 'binary', label: 'Binary' },
  { value: 'env', label: 'Environment variable' },
  { value: 'check', label: 'Check' },
] as const;
type Kind = (typeof KINDS)[number]['value'];
const kindLabel = (kind: Kind) => KINDS.find((k) => k.value === kind)!.label;

const ARCHES = ['amd64', 'arm64'];

/** Anything a tool set holds, with the fields of its kind. */
interface Item {
  kind: Kind;
  name: string;
  /** Packages. */
  source?: string;
  /** Binaries. */
  version?: string;
  arch?: Record<string, ToolDownload>;
  /** Environment variables. */
  value?: string;
  /** Checks. */
  script?: string;
}

export function itemsOf(t: ToolSetInput): Item[] {
  return [
    ...(t.packages ?? []).map((p): Item => ({ kind: 'package', ...p })),
    ...(t.binaries ?? []).map((b): Item => ({ kind: 'binary', ...b })),
    ...Object.entries(t.env ?? {}).map(([name, value]): Item => ({ kind: 'env', name, value })),
    ...(t.checks ?? []).map((c): Item => ({ kind: 'check', ...c })),
  ];
}

export function contentOf(items: Item[]): ToolSetInput {
  const of = (kind: Kind) => items.filter((i) => i.kind === kind);
  return {
    packages: of('package').map(({ name, source }) => ({ name, ...(source ? { source } : {}) })),
    binaries: of('binary').map(({ name, version, arch }) => ({ name, version: version ?? '', arch: arch ?? {} })),
    env: Object.fromEntries(of('env').map((i) => [i.name, i.value ?? ''])),
    checks: of('check').map(({ name, script }) => ({ name, script: script ?? '' })),
  };
}

/** What agent images are built from. Shown to catalog admins only. */
export function ToolSetsView(props: { client: HiveClient; refresh: number }) {
  // Undefined until the list is first read, so that no empty state shows before.
  const sets = createReload(
    () => [props.client, props.refresh],
    () => props.client.listToolSets(),
    undefined as ToolSet[] | undefined,
  );
  const [editing, setEditing] = createSignal<{ set?: ToolSet }>();
  const [removing, setRemoving] = createSignal<ToolSet>();
  const rows = () => sets.value() ?? [];

  const remove = async (t: ToolSet) => {
    await props.client.deleteToolSet(t.name);
    toast({ color: 'success', description: `Deleted ${t.name}.` });
    void sets.reload();
  };

  return (
    <void-section aria-label="Tool sets">
      <void-section-head>
        <h2>Tool sets</h2>
        <void-actions>
          <void-button size="sm" variant="filled" disabled={!sets.value()} ref={on('void-button', { 'void-click': () => setEditing({}) })}>
            New tool set
          </void-button>
        </void-actions>
      </void-section-head>
      <ListProblemNotice problem={sets.error() ? listProblem(sets.error()) : undefined} what="the tool sets" capability="agent:read" />
      <Show
        when={rows().length > 0}
        fallback={
          <Show when={sets.value() && !sets.error()}>
            <void-empty size="sm">
              <h3>No tool sets</h3>
            </void-empty>
          </Show>
        }
      >
        <void-table stack="48rem" hoverable aria-label="Tool sets">
          <table>
            <thead>
              <tr>
                <th data-stack="title">Name</th>
                <th data-align="end">Items</th>
                <th>Images</th>
                <th data-align="end">Revision</th>
                <th data-stack="actions">Actions</th>
              </tr>
            </thead>
            <tbody>
              <For each={rows()}>
                {(t) => (
                  <tr data-tool-set={t.name}>
                    <td>
                      <strong>{t.name}</strong>
                      <div data-void-type="caption">{t.description}</div>
                    </td>
                    <td data-align="end">{itemsOf(t).length}</td>
                    <td>
                      <For each={t.images ?? []} fallback="—">
                        {(i) => (
                          <div>
                            <span data-void-type="code">{i.image}</span>
                            <div data-void-type="caption">
                              {i.runtime} · {i.node_id}
                            </div>
                          </div>
                        )}
                      </For>
                    </td>
                    <td data-align="end">{t.revision}</td>
                    <td>
                      <void-actions>
                        <void-button
                          variant="outline"
                          size="sm"
                          aria-label={`Edit ${t.name}`}
                          ref={on('void-button', { 'void-click': () => setEditing({ set: t }) })}
                        >
                          Edit
                        </void-button>
                        <RowMenu
                          label={`More actions for ${t.name}`}
                          items={[{ value: 'delete', label: 'Delete tool set', destructive: true }]}
                          onSelect={() => setRemoving(t)}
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
          <ToolSetEditor client={props.client} set={e.set} listed={rows()} onSaved={() => void sets.reload()} onClose={() => setEditing(undefined)} />
        )}
      </Show>
      <Show when={removing()} keyed>
        {(t) => (
          <ConfirmDialog
            title="Delete tool set"
            description={t.name}
            action="Delete tool set"
            onConfirm={() => remove(t)}
            onClose={() => setRemoving(undefined)}
          />
        )}
      </Show>
    </void-section>
  );
}

function ToolSetEditor(props: {
  client: HiveClient;
  /** The set to change; none when creating. */
  set?: ToolSet;
  listed: ToolSet[];
  onSaved: () => void;
  onClose: () => void;
}) {
  const { client, set } = props;
  const [name, setName] = createSignal(set?.name ?? '');
  const [description, setDescription] = createSignal(set?.description ?? '');
  const [items, setItems] = createSignal<Item[]>(itemsOf(set ?? {}));
  const [editing, setEditing] = createSignal<{ item?: Item }>();
  const [submitted, setSubmitted] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal('');

  const save = async () => {
    setSubmitted(true);
    setFailure('');
    const n = name().trim();
    if (!n) return;
    // A PUT would silently replace a listed set.
    if (!set && props.listed.some((t) => t.name === n)) {
      setFailure(`${n} already exists.`);
      return;
    }
    setBusy(true);
    try {
      await client.putToolSet(n, { description: description().trim(), ...contentOf(items()) });
      toast({ color: 'success', description: `${n} saved.` });
      props.onSaved();
      props.onClose();
    } catch (err) {
      setFailure(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <FormDrawer
        title={set ? 'Edit tool set' : 'New tool set'}
        description={set?.name}
        busy={busy()}
        submitLabel="Save"
        onSubmit={() => void save()}
        onClose={props.onClose}
      >
        <ErrorAlert title="Not saved" message={failure()} />
        <Show when={!set}>
          <Text label="Name" required value={name()} error={submitted() && !name().trim() ? 'Required.' : ''} onChange={setName} />
        </Show>
        <Text label="Description" value={description()} onChange={setDescription} />
        <void-stack gap="inside" role="group" aria-label="Items">
          <h3>Items</h3>
          <Show when={items().length > 0}>
            <void-rows>
              <For each={items()}>
                {(i) => (
                  <void-row data-item={`${i.kind}:${i.name}`}>
                    <void-row-text>
                      <span>{i.name}</span>
                      <span data-void-type="caption">
                        {kindLabel(i.kind)}
                        {i.version ? ` · ${i.version}` : ''}
                        {i.source ? ` · ${i.source}` : ''}
                      </span>
                    </void-row-text>
                    <void-actions>
                      <void-button size="sm" variant="outline" aria-label={`Edit ${i.name}`} ref={on('void-button', { 'void-click': () => setEditing({ item: i }) })}>
                        Edit
                      </void-button>
                      <void-button
                        size="sm"
                        variant="outline"
                        aria-label={`Remove ${i.name}`}
                        ref={on('void-button', { 'void-click': () => setItems((all) => all.filter((o) => o !== i)) })}
                      >
                        Remove
                      </void-button>
                    </void-actions>
                  </void-row>
                )}
              </For>
            </void-rows>
          </Show>
          <void-actions justify="start">
            <void-button size="sm" variant="outline" ref={on('void-button', { 'void-click': () => setEditing({}) })}>
              Add item
            </void-button>
          </void-actions>
        </void-stack>
      </FormDrawer>
      <Show when={editing()} keyed>
        {(e) => (
          <ItemEditor
            item={e.item}
            others={items().filter((i) => i !== e.item)}
            onSave={(next) => {
              setItems((all) => (e.item ? all.map((i) => (i === e.item ? next : i)) : [...all, next]));
              setEditing(undefined);
            }}
            onClose={() => setEditing(undefined)}
          />
        )}
      </Show>
    </>
  );
}

/** Changes one item of the open tool set; saving the set stores it. */
function ItemEditor(props: { item?: Item; others: Item[]; onSave: (item: Item) => void; onClose: () => void }) {
  const [item, setItem] = createSignal<Item>(props.item ?? { kind: 'package', name: '' });
  const [submitted, setSubmitted] = createSignal(false);
  const set = (change: Partial<Item>) => setItem((i) => ({ ...i, ...change }));
  const download = (arch: string): ToolDownload => item().arch?.[arch] ?? { url: '', sha256: '' };
  const setDownload = (arch: string, change: Partial<ToolDownload>) =>
    set({ arch: { ...item().arch, [arch]: { ...download(arch), ...change } } });
  /** The downloads that have an address, trimmed. */
  const downloads = () =>
    Object.fromEntries(
      Object.entries(item().arch ?? {})
        .filter(([, d]) => d.url.trim())
        .map(([arch, d]) => [arch, { url: d.url.trim(), sha256: d.sha256.trim(), ...(d.path?.trim() ? { path: d.path.trim() } : {}) }]),
    );

  const nameError = () => {
    const name = item().name.trim();
    if (!name) return 'Required.';
    return props.others.some((o) => o.kind === item().kind && o.name === name) ? `${name} already exists.` : '';
  };
  const missing = (value?: string) => (value?.trim() ? '' : 'Required.');
  /** One download is enough, and each needs its checksum. */
  const urlError = (arch: string) => (arch === ARCHES[0] && Object.keys(downloads()).length === 0 ? 'Required.' : '');
  const shaError = (arch: string) => (download(arch).url.trim() ? missing(download(arch).sha256) : '');
  const errors = () => [
    nameError(),
    ...(item().kind === 'binary' ? [missing(item().version), ...ARCHES.flatMap((a) => [urlError(a), shaError(a)])] : []),
    ...(item().kind === 'check' ? [missing(item().script)] : []),
  ];
  const shown = (error: string) => (submitted() ? error : '');

  const save = () => {
    setSubmitted(true);
    if (errors().some(Boolean)) return;
    const i = item();
    props.onSave({
      ...i,
      name: i.name.trim(),
      ...(i.kind === 'package' ? { source: i.source?.trim() } : {}),
      ...(i.kind === 'binary' ? { version: i.version!.trim(), arch: downloads() } : {}),
    });
  };

  return (
    <FormDrawer title={props.item ? 'Edit item' : 'Add item'} busy={false} submitLabel={props.item ? 'Save item' : 'Add item'} onSubmit={save} onClose={props.onClose}>
      <Choice
        label="Kind"
        value={item().kind}
        disabled={!!props.item}
        groups={[{ options: [...KINDS] }]}
        onChange={(v) => set({ kind: v as Kind })}
      />
      <Text label="Name" required value={item().name} error={shown(nameError())} onChange={(name) => set({ name })} />
      <Show when={item().kind === 'package'}>
        <Text label="Source" value={item().source ?? ''} onChange={(source) => set({ source })} />
      </Show>
      <Show when={item().kind === 'binary'}>
        <Text label="Version" required value={item().version ?? ''} error={shown(missing(item().version))} onChange={(version) => set({ version })} />
        <For each={ARCHES}>
          {(arch) => (
            <>
              <Text label={`URL (${arch})`} value={download(arch).url} error={shown(urlError(arch))} onChange={(url) => setDownload(arch, { url })} />
              <Text label={`SHA-256 (${arch})`} value={download(arch).sha256} error={shown(shaError(arch))} onChange={(sha256) => setDownload(arch, { sha256 })} />
              <Text label={`Path in archive (${arch})`} value={download(arch).path ?? ''} onChange={(path) => setDownload(arch, { path })} />
            </>
          )}
        </For>
      </Show>
      <Show when={item().kind === 'env'}>
        <Text label="Value" value={item().value ?? ''} helper="Never secrets." onChange={(value) => set({ value })} />
      </Show>
      <Show when={item().kind === 'check'}>
        <TextArea label="Script" required rows={6} value={item().script ?? ''} error={shown(missing(item().script))} onChange={(script) => set({ script })} />
      </Show>
    </FormDrawer>
  );
}
