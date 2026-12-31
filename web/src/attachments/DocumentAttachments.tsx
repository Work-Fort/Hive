import { For, Show, createSignal, onCleanup, useContext } from 'solid-js';
import { toast } from '@voidable/ui';
import type { DocumentAttachment, HiveClient } from '../api';
import { BusyContext } from '../busy';
import { on } from '../events';
import { ConfirmDialog, ErrorAlert, formatTime } from '../profiles/shared';
import { errorText } from '../profiles/store';
import { createReload } from '../reactive';
import { MAX_ATTACHMENT_BYTES, canPreview, fileProblem, formatSize, uploadError } from './model';

interface AttachmentsProps {
  client: HiveClient;
  docID: string;
  /** Hides attaching and removing, and the whole section while there are no files. */
  readOnly?: boolean;
  /** Shown to those who may change the files. */
  note?: string;
  /** Reads the files again whenever this changes. */
  version: number;
  /** A file was attached or removed: change `version`. */
  onChanged: () => void;
}

/** The files attached to a document: preview, download and, unless read-only, attach and remove. */
export function DocumentAttachments(props: AttachmentsProps) {
  // Keyed, so that nothing of one document is ever shown for another.
  return (
    <Show when={props.docID} keyed>
      {(docID) => <Attachments {...props} docID={docID} />}
    </Show>
  );
}

function Attachments(props: AttachmentsProps) {
  const files = createReload(
    () => [props.client, props.docID, props.version],
    () => props.client.listDocumentAttachments(props.docID),
    [] as DocumentAttachment[],
  );
  const [uploading, setUploading] = createSignal('');
  const [failure, setFailure] = createSignal('');
  const [removing, setRemoving] = createSignal<DocumentAttachment>();
  const acquireBusy = useContext(BusyContext);
  let picker: HTMLInputElement | undefined;
  let alive = true;
  onCleanup(() => {
    alive = false;
  });

  const upload = async (file: File) => {
    const problem = fileProblem(file);
    setFailure(problem);
    if (problem) return;
    // Held until the upload ends, even when the document is closed before.
    const release = acquireBusy?.();
    const changed = props.onChanged;
    setUploading(file.name);
    try {
      await props.client.uploadDocumentAttachment(props.docID, file);
      toast({ color: 'success', description: `Attached ${file.name}.` });
      changed();
    } catch (err) {
      const message = uploadError(file, err);
      if (alive) setFailure(message);
      else toast({ color: 'error', description: `Not attached. ${message}` });
    } finally {
      if (alive) setUploading('');
      release?.();
    }
  };

  const remove = async (a: DocumentAttachment) => {
    const changed = props.onChanged;
    await props.client.deleteDocumentAttachment(props.docID, a.id);
    toast({ color: 'success', description: `Removed ${a.filename}.` });
    changed();
  };

  return (
    <Show when={!props.readOnly || files.value().length > 0 || files.error()}>
      <void-section aria-label="Attachments">
        <void-section-head>
          <h3>Attachments</h3>
          <Show when={!props.readOnly}>
            <p>
              Up to {formatSize(MAX_ATTACHMENT_BYTES)} per file.{props.note ? ` ${props.note}` : ''}
            </p>
            <void-actions>
              <input
                type="file"
                hidden
                aria-label="File to attach"
                ref={(el: HTMLInputElement) => {
                  picker = el;
                }}
                onChange={(ev) => {
                  const input = ev.currentTarget;
                  const file = input.files?.[0];
                  // Lets the same file be chosen again, such as after an error.
                  input.value = '';
                  if (file) void upload(file);
                }}
              />
              <void-button size="sm" disabled={!!uploading()} ref={on('void-button', { 'void-click': () => picker?.click() })}>
                {uploading() ? 'Uploading...' : 'Attach file'}
              </void-button>
            </void-actions>
          </Show>
        </void-section-head>
        <ErrorAlert title="Attachments could not be loaded" message={files.error() ? errorText(files.error()) : ''} />
        <ErrorAlert title="File not attached" message={failure()} />
        <Show when={uploading()}>
          <p data-void-type="caption" role="status">
            Uploading {uploading()}...
          </p>
        </Show>
        <Show
          when={files.value().length > 0}
          fallback={
            <Show when={!files.error()}>
              <p data-void-type="caption">{files.loading() ? 'Loading...' : 'No files attached.'}</p>
            </Show>
          }
        >
          <void-table stack="40rem" aria-label="Attached files">
            <table>
              <thead>
                <tr>
                  <th data-stack="title">File</th>
                  <th>Type</th>
                  <th data-align="end">Size</th>
                  <th>Uploaded by</th>
                  <th>Uploaded</th>
                  <th data-stack="actions">Actions</th>
                </tr>
              </thead>
              <tbody>
                <For each={files.value()} keyed={(a) => a.id}>
                  {(a) => (
                    <tr data-attachment-id={a().id}>
                      <td>
                        <void-stack gap="tight">
                          <Show when={canPreview(a())}>
                            <void-image
                              lightbox
                              download-src={props.client.documentAttachmentUrl(props.docID, a().id)}
                              style={{ '--void-image-height': 'var(--void-space-20)' }}
                            >
                              <img src={props.client.documentAttachmentUrl(props.docID, a().id, { inline: true })} alt={a().filename} loading="lazy" />
                            </void-image>
                          </Show>
                          <strong>{a().filename}</strong>
                        </void-stack>
                      </td>
                      <td>
                        <span data-void-type="code">{a().content_type}</span>
                      </td>
                      <td data-align="end">{formatSize(Number(a().size_bytes))}</td>
                      <td>{a().created_by || '—'}</td>
                      <td>{formatTime(a().created_at)}</td>
                      <td>
                        <void-actions>
                          <void-button variant="outline" size="sm">
                            <a href={props.client.documentAttachmentUrl(props.docID, a().id)} download={a().filename} aria-label={`Download ${a().filename}`}>
                              Download
                            </a>
                          </void-button>
                          <Show when={!props.readOnly}>
                            <void-button
                              variant="outline"
                              size="sm"
                              aria-label={`Remove ${a().filename}`}
                              ref={on('void-button', { 'void-click': () => setRemoving(a()) })}
                            >
                              Remove
                            </void-button>
                          </Show>
                        </void-actions>
                      </td>
                    </tr>
                  )}
                </For>
              </tbody>
            </table>
          </void-table>
        </Show>
        <Show when={removing()} keyed>
          {(a) => (
            <ConfirmDialog
              title={`Remove ${a.filename}?`}
              description="The file is deleted from this document for everyone. It cannot be brought back."
              action="Remove file"
              failure="The file was not removed"
              onConfirm={() => remove(a)}
              onClose={() => setRemoving(undefined)}
            />
          )}
        </Show>
      </void-section>
    </Show>
  );
}
