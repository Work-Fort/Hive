import { For, Show, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import type { Document, HiveClient, MemoryMarks, MemorySource } from '../api';
import { ErrorAlert, FormDrawer, Text } from '../profiles/shared';
import { errorText } from '../profiles/store';

/** A source as the CLI writes it: <level>:<owner-id>:<doc-id>. */
export const formatSource = (s: MemorySource) => `${s.level}:${s.owner_id}:${s.document_id}`;

/** Reads <level>:<owner-id>:<doc-id>; undefined when it is none. */
export function parseSource(text: string): MemorySource | undefined {
  const [level, owner_id, document_id, ...rest] = text.trim().split(':');
  if (!['agent', 'team', 'project'].includes(level) || !owner_id || !document_id || rest.length > 0) return undefined;
  return { level: level as MemorySource['level'], owner_id, document_id };
}

/** The review marks a document has, a line each. */
export const marksText = (doc: Document): string[] => [
  ...(doc.GivenBy ? [`Given by ${doc.GivenBy}`] : []),
  ...(doc.PromotedFrom?.length ? [`Promoted from ${doc.PromotedFrom.map(formatSource).join(', ')}`] : []),
];

/** Changes the review marks of a memory document. */
export function MarksDrawer(props: { client: HiveClient; doc: Document; onSaved: () => void; onClose: () => void }) {
  const { client, doc } = props;
  const [givenBy, setGivenBy] = createSignal(doc.GivenBy ?? '');
  const [sources, setSources] = createSignal<MemorySource[]>(doc.PromotedFrom ?? []);
  const [source, setSource] = createSignal('');
  const [sourceError, setSourceError] = createSignal('');
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal('');

  /** The sources with the typed one, or undefined when that is no source. */
  const withTyped = (): MemorySource[] | undefined => {
    if (!source().trim()) return sources();
    const s = parseSource(source());
    if (!s) {
      setSourceError('Use <level>:<owner-id>:<doc-id>. The level is agent, team or project.');
      return undefined;
    }
    return sources().some((o) => o.document_id === s.document_id) ? sources() : [...sources(), s];
  };
  const add = () => {
    const next = withTyped();
    if (!next) return;
    setSources(next);
    setSource('');
  };

  const save = async () => {
    setFailure('');
    const next = withTyped();
    if (!next) return;
    // Only changed marks are sent: each write is a new version of the document.
    const marks: MemoryMarks = {};
    if (givenBy().trim() !== (doc.GivenBy ?? '')) marks.given_by = givenBy().trim();
    if (next.map(formatSource).join() !== (doc.PromotedFrom ?? []).map(formatSource).join()) marks.promoted_from = next;
    if (Object.keys(marks).length === 0) {
      props.onClose();
      return;
    }
    setBusy(true);
    try {
      await client.setMemoryMarks(doc.ID, marks);
      toast({ color: 'success', description: `Saved ${doc.Title}.` });
      props.onSaved();
      props.onClose();
    } catch (err) {
      setFailure(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <FormDrawer title="Edit marks" description={doc.Title} busy={busy()} submitLabel="Save marks" onSubmit={() => void save()} onClose={props.onClose}>
      <ErrorAlert title="Not saved" message={failure()} />
      <Text label="Given by" value={givenBy()} helper="Person who gave this rule. Memory reviews will not delete it." onChange={setGivenBy} />
      <void-stack gap="inside">
        <Text
          label="Promoted from"
          value={source()}
          placeholder="<level>:<owner-id>:<doc-id>"
          error={sourceError()}
          onChange={(v) => {
            setSource(v);
            setSourceError('');
          }}
        />
        <void-actions justify="start">
          <void-button size="sm" variant="outline" disabled={!source().trim()} ref={on('void-button', { 'void-click': add })}>
            Add
          </void-button>
        </void-actions>
        <Show when={sources().length > 0}>
          <void-rows aria-label="Promoted from">
            <For each={sources()}>
              {(s) => (
                <void-row data-source={s.document_id}>
                  <void-row-text>
                    <span data-void-type="code">{formatSource(s)}</span>
                  </void-row-text>
                  <void-button
                    size="sm"
                    variant="outline"
                    aria-label={`Remove ${formatSource(s)}`}
                    ref={on('void-button', { 'void-click': () => setSources((all) => all.filter((o) => o !== s)) })}
                  >
                    Remove
                  </void-button>
                </void-row>
              )}
            </For>
          </void-rows>
        </Show>
      </void-stack>
    </FormDrawer>
  );
}
