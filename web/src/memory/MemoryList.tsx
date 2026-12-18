import { For, Show, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import type { Document, HiveClient, MemoryInput } from '../api';
import { createReload } from '../reactive';
import { ConfirmDialog, ErrorAlert, FormDrawer, Text, TextArea, formatTime } from '../profiles/shared';
import { errorText } from '../profiles/store';

export type MemoryLevel = 'org' | 'team' | 'project' | 'agent';

/** Whose memory: the organization, or one team, project or agent. */
export interface MemoryScope {
  level: MemoryLevel;
  /** The team, project or agent ID; unused for the organization. */
  id: string;
  /** Shown in titles, such as the team's name. */
  label: string;
}

/** A document to open, such as the target of a deep link. */
export interface MemoryFocus {
  level: MemoryLevel;
  /** The team, project or agent ID; unused for the organization. */
  ownerID: string;
  docID: string;
}

interface MemoryOps {
  list: () => Promise<Document[]>;
  create: (body: MemoryInput) => Promise<Document>;
  update: (docID: string, body: MemoryInput) => Promise<Document>;
  remove: (docID: string) => Promise<void>;
}

export function memoryOps(c: HiveClient, scope: MemoryScope): MemoryOps {
  const { id } = scope;
  switch (scope.level) {
    case 'org':
      return {
        list: () => c.listOrgMemory(),
        create: (b) => c.createOrgMemory(b),
        update: (d, b) => c.updateOrgMemory(d, b),
        remove: (d) => c.deleteOrgMemory(d),
      };
    case 'team':
      return {
        list: () => c.listTeamMemory(id),
        create: (b) => c.createTeamMemory(id, b),
        update: (d, b) => c.updateTeamMemory(id, d, b),
        remove: (d) => c.deleteTeamMemory(id, d),
      };
    case 'project':
      return {
        list: () => c.listProjectMemory(id),
        create: (b) => c.createProjectMemory(id, b),
        update: (d, b) => c.updateProjectMemory(id, d, b),
        remove: (d) => c.deleteProjectMemory(id, d),
      };
    case 'agent':
      return {
        list: () => c.listAgentMemory(id),
        create: (b) => c.createAgentMemory(id, b),
        update: (d, b) => c.updateDocument(d, b),
        remove: (d) => c.deleteDocument(d),
      };
  }
}

/** Most recently updated first. */
export function sortDocuments(docs: Document[]): Document[] {
  return [...docs].sort((a, b) => (b.UpdatedAt ?? '').localeCompare(a.UpdatedAt ?? '') || a.Title.localeCompare(b.Title));
}

const LEVEL_NAMES: Record<MemoryLevel, string> = {
  org: 'Organization',
  team: 'Team',
  project: 'Project',
  agent: 'Agent',
};

/** The memory documents of one scope, with create, view, edit and delete. */
export function MemoryList(props: {
  client: HiveClient;
  scope: MemoryScope;
  refresh: number;
  /** Opens this document in view mode whenever it changes. */
  open?: MemoryFocus;
}) {
  const ops = () => memoryOps(props.client, props.scope);
  const docs = createReload(
    () => [props.client, props.scope.level, props.scope.id, props.refresh],
    async () => sortDocuments((await ops().list()) ?? []),
    [] as Document[],
  );
  const [viewing, setViewing] = createSignal<string>((prev) => props.open?.docID ?? prev ?? '');
  const [editing, setEditing] = createSignal<{ doc?: Document }>();
  const [removing, setRemoving] = createSignal<Document>();
  const shown = () => docs.value().find((d) => d.ID === viewing());
  const name = () => `${LEVEL_NAMES[props.scope.level]} memory${props.scope.label ? `: ${props.scope.label}` : ''}`;

  const remove = async (doc: Document) => {
    await ops().remove(doc.ID);
    toast({ color: 'success', description: `Deleted ${doc.Title}.` });
    if (viewing() === doc.ID) setViewing('');
    void docs.reload();
  };

  return (
    <void-section aria-label={name()}>
      <void-section-head>
        <h2>{name()}</h2>
        <p>Markdown documents, most recently updated first.</p>
        <void-actions>
          <void-button size="sm" variant="filled" ref={on('void-button', { 'void-click': () => setEditing({}) })}>
            Add document
          </void-button>
        </void-actions>
      </void-section-head>
      <ErrorAlert title="Memory could not be loaded" message={docs.error() ? errorText(docs.error()) : ''} />
      <Show
        when={docs.value().length > 0}
        fallback={
          <void-empty bordered size="sm">
            <h3>{docs.loading() ? 'Loading...' : 'No documents'}</h3>
          </void-empty>
        }
      >
        <void-table stack="" hoverable aria-label="Memory documents">
          <table>
            <thead>
              <tr>
                <th data-stack="title">Title</th>
                <th>Author</th>
                <th>Updated by</th>
                <th>Updated</th>
                <th data-stack="actions">Actions</th>
              </tr>
            </thead>
            <tbody>
              <For each={docs.value()}>
                {(doc) => (
                  <tr>
                    <td>
                      <strong>{doc.Title}</strong>
                      <div data-void-type="caption">
                        <span data-void-type="code">{doc.ID}</span>
                      </div>
                    </td>
                    <td>{doc.AuthorID || '—'}</td>
                    <td>{doc.UpdatedBy || '—'}</td>
                    <td>{formatTime(doc.UpdatedAt)}</td>
                    <td>
                      <void-actions>
                        <void-button
                          variant="ghost"
                          size="sm"
                          aria-label={`View ${doc.Title}`}
                          ref={on('void-button', { 'void-click': () => setViewing((v) => (v === doc.ID ? '' : doc.ID)) })}
                        >
                          {viewing() === doc.ID ? 'Hide' : 'View'}
                        </void-button>
                        <void-button variant="ghost" size="sm" aria-label={`Edit ${doc.Title}`} ref={on('void-button', { 'void-click': () => setEditing({ doc }) })}>
                          Edit
                        </void-button>
                        <void-button variant="ghost" size="sm" aria-label={`Delete ${doc.Title}`} ref={on('void-button', { 'void-click': () => setRemoving(doc) })}>
                          Delete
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
      <Show when={shown()} keyed>
        {(doc) => (
          <void-card
            variant="bordered"
            aria-label="Document content"
            ref={(el: HTMLElement) => {
              if (props.open?.docID === doc.ID) queueMicrotask(() => el.scrollIntoView?.({ block: 'nearest' }));
            }}
          >
            <void-card-header>
              <void-card-title>{doc.Title}</void-card-title>
              <void-card-description>
                {doc.ID}
                {doc.AuthorID ? ` · created by ${doc.AuthorID}` : ''}
                {doc.UpdatedBy ? ` · updated by ${doc.UpdatedBy}` : ''} · {formatTime(doc.UpdatedAt)}
              </void-card-description>
            </void-card-header>
            <void-card-body>
              <pre style={{ 'white-space': 'pre-wrap', margin: '0' }}>{doc.Content}</pre>
            </void-card-body>
          </void-card>
        )}
      </Show>
      <Show when={editing()} keyed>
        {(e) => (
          <MemoryEditor
            title={e.doc ? `Edit ${e.doc.Title}` : `Add to ${name()}`}
            doc={e.doc}
            save={async (body) => {
              const saved = e.doc ? await ops().update(e.doc.ID, body) : await ops().create(body);
              toast({ color: 'success', description: `Saved ${saved?.Title ?? body.title}.` });
              void docs.reload();
            }}
            onClose={() => setEditing(undefined)}
          />
        )}
      </Show>
      <Show when={removing()} keyed>
        {(doc) => (
          <ConfirmDialog
            title={`Delete ${doc.Title}?`}
            description="The document is removed for every agent that reads this memory. This cannot be undone."
            action="Delete document"
            onConfirm={() => remove(doc)}
            onClose={() => setRemoving(undefined)}
          />
        )}
      </Show>
    </void-section>
  );
}

function MemoryEditor(props: {
  title: string;
  doc?: Document;
  save: (body: MemoryInput) => Promise<void>;
  onClose: () => void;
}) {
  const [title, setTitle] = createSignal(props.doc?.Title ?? '');
  const [content, setContent] = createSignal(props.doc?.Content ?? '');
  const [submitted, setSubmitted] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal('');
  const titleError = () => (submitted() && !title().trim() ? 'Required.' : '');

  const save = async () => {
    setSubmitted(true);
    setFailure('');
    if (!title().trim()) return;
    setBusy(true);
    try {
      await props.save({ title: title().trim(), content: content() });
      props.onClose();
    } catch (err) {
      setFailure(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <FormDrawer
      title={props.title}
      description="Markdown. Agents read it at their next turn."
      busy={busy()}
      submitLabel={props.doc ? 'Save' : 'Add document'}
      onSubmit={() => void save()}
      onClose={props.onClose}
    >
      <ErrorAlert title="Not saved" message={failure()} />
      <Text label="Title" required value={title()} error={titleError()} onChange={setTitle} />
      <TextArea label="Content" value={content()} helper="Markdown." onChange={setContent} />
    </FormDrawer>
  );
}
