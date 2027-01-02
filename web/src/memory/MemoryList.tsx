import { For, Show, createMemo, createSignal, untrack } from 'solid-js';
import type { JSX } from '@solidjs/web';
import { toast } from '@voidable/ui';
import { on } from '../events';
import type { Document, HiveClient, MemoryInput, MemoryLevelName, MemoryLoad } from '../api';
import { createReload } from '../reactive';
import { Choice, ConfirmDialog, ErrorAlert, FormDrawer, PermissionNotice, Text, TextArea, formatTime, isDenied } from '../profiles/shared';
import { errorText } from '../profiles/store';
import { DocumentBody, RowMenu } from '../ui';
import { DocumentAttachments } from '../attachments/DocumentAttachments';
import { MarksDrawer, marksText } from './MemoryMarks';
import { HistoryDrawer } from '../history/HistoryDrawer';
import { ConflictDialog } from './ConflictDialog';
import { type SaveProblem, saveProblem } from './conflict';
import { type Version, merge3 } from './merge';

export type MemoryLevel = MemoryLevelName;

/** Whose memory: the organization, or one team, project or agent. */
export interface MemoryScope {
  level: MemoryLevel;
  /** The team, project or agent ID; unused for the organization. */
  id: string;
  /** Shown in titles, such as the team's name. */
  label: string;
}

/** What to show, such as the target of a deep link: a level, an owner or a document. */
export interface MemoryFocus {
  level: MemoryLevel;
  /** The team, project or agent ID; empty for the organization or for any owner. */
  ownerID: string;
  /** The document to open, if any. */
  docID?: string;
}

export interface MemoryOps {
  list: () => Promise<Document[]>;
  create: (body: MemoryInput) => Promise<Document>;
  /** `revision`, if given, must be the current one. */
  update: (docID: string, body: MemoryInput, revision?: number) => Promise<Document>;
  remove: (docID: string) => Promise<void>;
}

export function memoryOps(c: HiveClient, scope: MemoryScope): MemoryOps {
  const { id } = scope;
  switch (scope.level) {
    case 'org':
      return {
        list: () => c.listOrgMemory(),
        create: (b) => c.createOrgMemory(b),
        update: (d, b, revision) => c.updateOrgMemory(d, b, revision),
        remove: (d) => c.deleteOrgMemory(d),
      };
    case 'team':
      return {
        list: () => c.listTeamMemory(id),
        create: (b) => c.createTeamMemory(id, b),
        update: (d, b, revision) => c.updateTeamMemory(id, d, b, revision),
        remove: (d) => c.deleteTeamMemory(id, d),
      };
    case 'project':
      return {
        list: () => c.listProjectMemory(id),
        create: (b) => c.createProjectMemory(id, b),
        update: (d, b, revision) => c.updateProjectMemory(id, d, b, revision),
        remove: (d) => c.deleteProjectMemory(id, d),
      };
    case 'agent':
      return {
        list: () => c.listAgentMemory(id),
        create: (b) => c.createAgentMemory(id, b),
        update: (d, b, revision) => c.updateDocument(d, b, revision),
        remove: (d) => c.deleteDocument(d),
      };
  }
}

/** A document's load; older servers leave it out, which means always. */
export function documentLoad(doc: Document): MemoryLoad {
  return doc.Load === 'reference' ? 'reference' : 'always';
}

export type LoadFilter = 'all' | MemoryLoad;

/** Most recently updated first. */
export function sortDocuments(docs: Document[]): Document[] {
  return [...docs].sort((a, b) => (b.UpdatedAt ?? '').localeCompare(a.UpdatedAt ?? '') || a.Title.localeCompare(b.Title));
}

export const LEVEL_NAMES: Record<MemoryLevel, string> = {
  org: 'Organization',
  team: 'Team',
  project: 'Project',
  agent: 'Agent',
};

/**
 * The narrowest capability that grants reading the memory of each level, and
 * where it must be held or what else grants it: the read rules in
 * internal/daemon/authz.go, and memory:read on the agent's team for agents.
 * Wider capabilities (team:manage; agent:read and agent:manage for the
 * organization) are left out, as nobody should ask for more than needed.
 */
export const MEMORY_READ: Record<MemoryLevel, { capability: string; scope: string }> = {
  org: { capability: 'memory:read', scope: 'across all teams, or being a registered agent' },
  team: { capability: 'team:read', scope: 'on the team, or being a member of it' },
  project: { capability: 'team:read', scope: "on the project's team, being a member of that team, or being one of the project's agents" },
  agent: { capability: 'memory:read', scope: "on the agent's team" },
};

/**
 * Whether the caller may bring back a deleted document of this memory: the
 * write rules in internal/daemon/authz.go.
 */
async function mayWriteMemory(client: HiveClient, level: MemoryLevel, id: string, teamID?: string): Promise<boolean> {
  switch (level) {
    case 'org':
      return client.can('agent:manage');
    case 'team':
      return (await client.can('team:memory:write', id)) || client.can('team:manage', id);
    case 'project':
      return client.can('agent:manage', teamID);
    case 'agent':
      return client.can('memory:write', teamID);
  }
}

/** The memory documents of one scope, with create, view, edit and delete. */
export function MemoryList(props: {
  client: HiveClient;
  scope: MemoryScope;
  /** The team of the owner, which decides who may purge. */
  teamID?: string;
  refresh: number;
  /** Opens this document in view mode whenever it changes. */
  open?: MemoryFocus;
  /** Where a document opens: a drawer (default) or a pane under the list. */
  viewIn?: 'drawer' | 'pane';
  /** Called after a document was created, updated or deleted. */
  onChanged?: () => void;
}) {
  const name = () => `${LEVEL_NAMES[props.scope.level]} memory${props.scope.label ? `: ${props.scope.label}` : ''}`;
  return (
    <DocumentList
      client={props.client}
      ops={memoryOps(props.client, props.scope)}
      deps={() => [props.client, props.scope.level, props.scope.id, props.refresh]}
      name={name()}
      description="Markdown documents, most recently updated first."
      deleteWarning="The document is removed for every agent that reads this memory. You can bring it back from Deleted documents."
      open={props.open?.docID}
      viewIn={props.viewIn}
      onChanged={props.onChanged}
      history={{ client: props.client, teamID: props.teamID }}
      mayRestore={() => mayWriteMemory(props.client, props.scope.level, props.scope.id, props.teamID)}
      denied={{ what: `${LEVEL_NAMES[props.scope.level].toLowerCase()} memory`, ...MEMORY_READ[props.scope.level] }}
      loads
    />
  );
}

/** Markdown documents with create, view (rendered or as source), edit and delete. */
export function DocumentList(props: {
  /** Reads and changes the files attached to the documents. */
  client: HiveClient;
  ops: MemoryOps;
  /** Reloads whenever this changes. */
  deps: () => unknown;
  name: string;
  description: string;
  deleteWarning: string;
  /** Opens this document whenever it changes. */
  open?: string;
  /** Marks this document in the list, such as the target of a deep link. */
  highlight?: string;
  viewIn?: 'drawer' | 'pane';
  /** Hides create, edit and delete. */
  readOnly?: boolean;
  /** Named when Hive refuses the list: what it is, the capability that grants it and where. */
  denied?: { what: string; capability: string; scope?: string };
  /** Memory: shows each document's load (badge, filter, editor field). */
  loads?: boolean;
  /** Called after a document was created, updated or deleted. */
  onChanged?: () => void;
  /** Offers each document's history; teamID decides who may purge. */
  history?: { client: HiveClient; teamID?: string };
  /** Asks whether the caller may bring back a deleted document; whoever may edit here may, when left out. */
  mayRestore?: () => Promise<boolean>;
}) {
  const docs = createReload(props.deps, async () => sortDocuments((await props.ops.list()) ?? []), [] as Document[]);
  const [loadFilter, setLoadFilter] = createSignal<LoadFilter>('all');
  const listed = () => docs.value().filter((d) => loadFilter() === 'all' || documentLoad(d) === loadFilter());
  const [viewing, setViewing] = createSignal<string>((prev) => props.open ?? prev ?? '');
  const [editing, setEditing] = createSignal<{ doc?: Document }>();
  const [removing, setRemoving] = createSignal<Document>();
  const [marking, setMarking] = createSignal<Document>();
  const [historyOf, setHistoryOf] = createSignal<Document>();
  // Shared by the viewer and the editor, so that a change in one shows in both.
  const [attachmentsVersion, setAttachmentsVersion] = createSignal(0);
  const attachments = (doc: Document, note?: string) => (
    <DocumentAttachments
      client={props.client}
      docID={doc.ID}
      readOnly={props.readOnly}
      note={note}
      version={attachmentsVersion()}
      onChanged={() => setAttachmentsVersion((v) => v + 1)}
    />
  );
  const shown = () => docs.value().find((d) => d.ID === viewing());

  const remove = async (doc: Document) => {
    await props.ops.remove(doc.ID);
    toast({ color: 'success', description: `Deleted ${doc.Title}.` });
    if (viewing() === doc.ID) setViewing('');
    void docs.reload();
    props.onChanged?.();
  };

  const detail = (doc: Document) => (
    <void-stack gap="inside">
      <p data-void-type="caption">
        <span data-void-type="code">{doc.ID}</span>
        {doc.AuthorID ? ` · created by ${doc.AuthorID}` : ''}
        {doc.UpdatedBy ? ` · updated by ${doc.UpdatedBy}` : ''} · {formatTime(doc.UpdatedAt)}
        <Show when={props.loads && documentLoad(doc) === 'reference'}>
          {' '}
          <ReferenceBadge />
        </Show>
      </p>
      <Show when={props.loads}>
        <For each={marksText(doc)}>{(line) => <p data-void-type="caption">{line}</p>}</For>
      </Show>
      <DocumentBody source={doc.Content} label={doc.Title} />
      {attachments(doc)}
    </void-stack>
  );

  return (
    <void-section aria-label={props.name}>
      <void-section-head>
        <h2>{props.name}</h2>
        <p>{props.description}</p>
        <Show when={!props.readOnly || props.loads}>
          <void-actions>
            <Show when={props.loads}>
              <void-segmented-control
                size="sm"
                aria-label="Load filter"
                value={loadFilter()}
                ref={on('void-segmented-control', { 'void-change': (ev) => setLoadFilter(ev.detail.value as LoadFilter) })}
              >
                <void-segmented-control-item value="all">All</void-segmented-control-item>
                <void-segmented-control-item value="always">Always</void-segmented-control-item>
                <void-segmented-control-item value="reference">Reference</void-segmented-control-item>
              </void-segmented-control>
            </Show>
            <Show when={!props.readOnly}>
              <void-button size="sm" variant="filled" ref={on('void-button', { 'void-click': () => setEditing({}) })}>
                Add document
              </void-button>
            </Show>
          </void-actions>
        </Show>
      </void-section-head>
      <Show
        when={props.denied && isDenied(docs.error()) ? (docs.error() as Error) : undefined}
        keyed
        fallback={<ErrorAlert title="Documents could not be loaded" message={docs.error() ? errorText(docs.error()) : ''} />}
      >
        {(err) => <PermissionNotice what={`this ${props.denied!.what}`} capability={props.denied!.capability} scope={props.denied!.scope} detail={err.message} />}
      </Show>
      <Show
        when={listed().length > 0}
        fallback={
          <Show when={!docs.error()}>
            <void-empty size="sm">
              <h3>{docs.loading() ? 'Loading...' : docs.value().length > 0 ? `No ${loadFilter()} documents` : 'No documents'}</h3>
            </void-empty>
          </Show>
        }
      >
        <void-table stack="40rem" hoverable aria-label="Memory documents">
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
              <For each={listed()}>
                {(doc) => (
                  <tr
                    data-doc-id={doc.ID}
                    data-inspectable=""
                    aria-current={viewing() === doc.ID || props.highlight === doc.ID ? 'true' : undefined}
                    ref={(el: HTMLElement) => {
                      if (props.highlight === doc.ID || props.open === doc.ID) queueMicrotask(() => el.scrollIntoView?.({ block: 'nearest' }));
                    }}
                    onClick={(ev) => {
                      if ((ev.target as Element).closest('void-button, void-dropdown-menu')) return;
                      setViewing(doc.ID);
                    }}
                  >
                    <td>
                      <strong>{doc.Title}</strong>
                      <Show when={props.loads && documentLoad(doc) === 'reference'}>
                        {' '}
                        <ReferenceBadge />
                      </Show>
                      <div data-void-type="caption">
                        <span data-void-type="code">{doc.ID}</span>
                        <Show when={props.loads && doc.GivenBy}> · Given by {doc.GivenBy}</Show>
                      </div>
                    </td>
                    <td>{doc.AuthorID || '—'}</td>
                    <td>{doc.UpdatedBy || '—'}</td>
                    <td>{formatTime(doc.UpdatedAt)}</td>
                    <td>
                      <void-actions>
                        <void-button
                          variant="outline"
                          size="sm"
                          aria-label={`View ${doc.Title}`}
                          ref={on('void-button', { 'void-click': () => setViewing((v) => (v === doc.ID ? '' : doc.ID)) })}
                        >
                          {viewing() === doc.ID ? 'Hide' : 'View'}
                        </void-button>
                        <RowMenu
                          label={`More actions for ${doc.Title}`}
                          items={[
                            ...(props.history ? [{ value: 'history', label: 'History' }] : []),
                            ...(props.readOnly
                              ? []
                              : [
                                  { value: 'edit', label: 'Edit' },
                                  ...(props.loads ? [{ value: 'marks', label: 'Edit marks' }] : []),
                                  { value: 'delete', label: 'Delete', destructive: true, separated: true },
                                ]),
                          ]}
                          onSelect={(v) =>
                            v === 'history' ? setHistoryOf(doc) : v === 'edit' ? setEditing({ doc }) : v === 'marks' ? setMarking(doc) : setRemoving(doc)
                          }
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
      <Show when={shown()} keyed>
        {(doc) => (
          <Show
            when={props.viewIn === 'pane'}
            fallback={
              <void-drawer
                open
                size="lg"
                aria-label="Document content"
                ref={on('void-drawer', { 'void-close': () => setViewing('') })}
              >
                <void-drawer-title>{doc.Title}</void-drawer-title>
                <void-drawer-description>{props.name}</void-drawer-description>
                <void-drawer-body>{detail(doc)}</void-drawer-body>
                <Show when={!props.readOnly}>
                  <void-drawer-actions>
                    <void-button variant="outline" ref={on('void-button', { 'void-click': () => setRemoving(doc) })}>
                      Delete
                    </void-button>
                    <Show when={props.loads}>
                      <void-button variant="outline" ref={on('void-button', { 'void-click': () => setMarking(doc) })}>
                        Edit marks
                      </void-button>
                    </Show>
                    <void-button variant="filled" ref={on('void-button', { 'void-click': () => setEditing({ doc }) })}>
                      Edit
                    </void-button>
                  </void-drawer-actions>
                </Show>
              </void-drawer>
            }
          >
            <void-section
              aria-label="Document content"
              ref={(el: HTMLElement) => {
                if (props.open === doc.ID) queueMicrotask(() => el.scrollIntoView?.({ block: 'nearest' }));
              }}
            >
              <void-section-head>
                <h3>{doc.Title}</h3>
              </void-section-head>
              {detail(doc)}
            </void-section>
          </Show>
        )}
      </Show>
      <Show when={historyOf()} keyed>
        {(doc) => (
          <HistoryDrawer
            client={props.history!.client}
            target={{ id: doc.ID, title: doc.Title, where: props.name, teamID: props.history!.teamID, readOnly: props.readOnly }}
            onChanged={() => {
              void docs.reload();
              props.onChanged?.();
            }}
            onClose={() => setHistoryOf(undefined)}
          />
        )}
      </Show>
      <Show when={editing()} keyed>
        {(e) => (
          <MemoryEditor
            title={e.doc ? `Edit ${e.doc.Title}` : `Add to ${props.name}`}
            doc={e.doc}
            client={props.client}
            mayRestore={props.mayRestore}
            loads={props.loads}
            attachments={e.doc && attachments(e.doc, 'Files are attached and removed right away, without Save.')}
            onRestored={() => {
              void docs.reload();
              props.onChanged?.();
            }}
            save={async (body, update) => {
              const saved = update ? await props.ops.update(update.docID, body, update.revision) : await props.ops.create(body);
              toast({ color: 'success', description: `Saved ${saved?.Title ?? body.title}.` });
              void docs.reload();
              props.onChanged?.();
            }}
            onClose={() => setEditing(undefined)}
          />
        )}
      </Show>
      <Show when={marking()} keyed>
        {(doc) => (
          <MarksDrawer
            client={props.client}
            doc={doc}
            onSaved={() => {
              void docs.reload();
              props.onChanged?.();
            }}
            onClose={() => setMarking(undefined)}
          />
        )}
      </Show>
      <Show when={removing()} keyed>
        {(doc) => (
          <ConfirmDialog
            title={`Delete ${doc.Title}?`}
            description={`${props.deleteWarning} Attached files are deleted for good.`}
            action="Delete document"
            onConfirm={() => remove(doc)}
            onClose={() => setRemoving(undefined)}
          />
        )}
      </Show>
    </void-section>
  );
}

/** Marks a reference document: left out of provisioning, fetched on demand. */
export function ReferenceBadge() {
  return (
    <void-badge size="sm" variant="outline" color="info" title="Left out of provisioning; agents find it with memory search">
      Reference
    </void-badge>
  );
}

const LOAD_OPTIONS = [
  { value: 'always', label: 'Always: in every agent start' },
  { value: 'reference', label: 'Reference: fetched on demand' },
];

const loadLabel = (load: MemoryLoad) => LOAD_OPTIONS.find((o) => o.value === load)?.label ?? load;

const versionOf = (doc: Document): Version => ({ title: doc.Title, content: doc.Content, load: documentLoad(doc) });

function MemoryEditor(props: {
  title: string;
  doc?: Document;
  /** Shows the load field (memory documents). */
  loads?: boolean;
  /** The files of an existing document. */
  attachments?: JSX.Element;
  client: HiveClient;
  mayRestore?: () => Promise<boolean>;
  /** Updates a document, if `revision` is its current one; creates one without `update`. */
  save: (body: MemoryInput, update?: { docID: string; revision?: number }) => Promise<void>;
  /** Called after a deleted document was brought back. */
  onRestored: () => void;
  onClose: () => void;
}) {
  // The document as it was opened: what is written here is based on it,
  // whatever the list reads later.
  const doc = untrack(() => props.doc);
  const opened = doc && versionOf(doc);
  const [title, setTitle] = createSignal(doc?.Title ?? '');
  const [content, setContent] = createSignal(doc?.Content ?? '');
  const [load, setLoad] = createSignal<MemoryLoad>(doc ? documentLoad(doc) : 'always');
  const [submitted, setSubmitted] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal('');
  const [problem, setProblem] = createSignal<SaveProblem>();
  const [mayRestore, setMayRestore] = createSignal(false);
  const titleError = () => (submitted() && !title().trim() ? 'Required.' : '');
  const mine = (): Version => ({ title: title().trim(), content: content(), load: load() });
  const merge = createMemo(() => {
    const p = problem();
    return p?.kind === 'changed' && opened ? merge3(opened, mine(), versionOf(p.theirs), loadLabel) : undefined;
  });

  const input = (v: Version, current?: Document): MemoryInput => {
    const body: MemoryInput = { title: v.title, content: v.content };
    // Only a changed load is sent: Hive keeps the current one (always for new documents) otherwise.
    if (props.loads && v.load !== (current ? documentLoad(current) : 'always')) body.load = v.load;
    return body;
  };

  /** Runs a write. When the document changed or is gone, asks what to do; the text stays here in any case. */
  const attempt = async (write: () => Promise<void>, creates = false) => {
    setFailure('');
    setBusy(true);
    try {
      await write();
      props.onClose();
    } catch (err) {
      try {
        const found = doc && !creates ? await saveProblem(props.client, doc.ID, err) : undefined;
        if (found?.kind === 'deleted') setMayRestore(props.mayRestore ? await props.mayRestore().catch(() => false) : true);
        if (found) setProblem(found);
        else setFailure(errorText(err));
      } catch (e) {
        setFailure(errorText(e));
      }
    } finally {
      setBusy(false);
    }
  };
  const update = (v: Version, current: Document) => props.save(input(v, current), { docID: current.ID, revision: current.Revision });

  const save = () => {
    setSubmitted(true);
    setFailure('');
    if (title().trim()) void attempt(() => (doc ? update(mine(), doc) : props.save(input(mine()))));
  };
  /** Saves over the version shown in the window, and no later one. */
  const saveOver = (v: Version) => {
    const p = problem();
    if (p?.kind === 'changed') void attempt(() => update(v, p.theirs));
  };
  const restore = async () => {
    const p = problem();
    if (p?.kind !== 'deleted' || !doc || !opened) return;
    let changed: SaveProblem | undefined;
    setFailure('');
    setBusy(true);
    try {
      const back = await props.client.restoreRevision(doc.ID, p.number, p.number);
      props.onRestored();
      const now = versionOf(back);
      if (now.title !== opened.title || now.content !== opened.content || now.load !== opened.load) {
        // It was also changed before it was deleted: ask, as for any change.
        const made = (await props.client.listRevisions(doc.ID, p.number).catch(() => undefined))?.Revisions?.[0];
        changed = { kind: 'changed', theirs: back, by: made?.Actor ?? p.by, at: made?.CreatedAt ?? p.at };
      } else {
        await attempt(() => update(mine(), back));
        return;
      }
    } catch (err) {
      await attempt(() => Promise.reject(err));
      return;
    }
    setProblem(changed);
    setBusy(false);
  };
  const saveAsNew = () => {
    // A load that the editor does not offer is kept too.
    const body = input(mine());
    if (props.loads && doc?.Load && load() === documentLoad(doc) && doc.Load !== 'always') body.load = doc.Load;
    void attempt(() => props.save(body), true);
  };

  return (
    <>
      <FormDrawer
        title={props.title}
        description="Markdown. Agents read it at their next turn."
        busy={busy()}
        submitLabel={doc ? 'Save' : 'Add document'}
        onSubmit={save}
        onClose={props.onClose}
      >
        <ErrorAlert title="Not saved" message={problem() ? '' : failure()} />
        <Text label="Title" required value={title()} error={titleError()} onChange={setTitle} />
        <Show when={props.loads}>
          <Choice
            label="Load"
            value={load()}
            groups={[{ options: LOAD_OPTIONS }]}
            helper="Reference documents stay out of agents' startup memory; agents see how many exist and find them with memory search."
            onChange={(v) => setLoad(v as MemoryLoad)}
          />
        </Show>
        <TextArea label="Content" value={content()} helper="Markdown." onChange={setContent} />
        {props.attachments}
      </FormDrawer>
      <Show when={problem()}>
        {(p) => (
          <ConflictDialog
            problem={p()}
            mine={mine()}
            merge={merge()}
            busy={busy()}
            failure={failure()}
            mayRestore={mayRestore()}
            onSaveMine={() => saveOver(mine())}
            onSaveCombined={saveOver}
            onRestore={() => void restore()}
            onSaveAsNew={saveAsNew}
            onBack={() => {
              setFailure('');
              setProblem(undefined);
            }}
          />
        )}
      </Show>
    </>
  );
}
