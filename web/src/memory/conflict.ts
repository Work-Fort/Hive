import { APIError, type Document, type HiveClient } from '../api';

/** Why a save of an open document was refused, for the window that asks what to do. */
export type SaveProblem<T = Document> =
  /** Someone else changed it: `theirs` is the current document, and who made it and when. */
  | { kind: 'changed'; theirs: T; by: string; at: string }
  /** Someone deleted it, in version `number`. */
  | { kind: 'deleted'; number: number; by: string; at: string }
  /** It was deleted or may no longer be read; Hive does not tell which. */
  | { kind: 'unavailable' };

const isMissing = (err: unknown) => err instanceof APIError && err.status === 404;

/** Finds out what happened to a document that is not there any more. */
async function missing(client: HiveClient, docID: string): Promise<SaveProblem | undefined> {
  try {
    const last = (await client.listRevisions(docID))?.Revisions?.[0];
    if (!last) return { kind: 'unavailable' };
    // Any other last version: it came back in the meantime, so saving again works.
    return last.Action === 'delete' ? { kind: 'deleted', number: last.Number, by: last.Actor, at: last.CreatedAt } : undefined;
  } catch (err) {
    if (isMissing(err)) return { kind: 'unavailable' };
    throw err;
  }
}

/**
 * What a refused write of document `docID` means; undefined for any other
 * error, which is shown as it is.
 */
export async function saveProblem(client: HiveClient, docID: string, err: unknown): Promise<SaveProblem | undefined> {
  if (isMissing(err)) return missing(client, docID);
  const conflict = err instanceof APIError ? err.conflict : undefined;
  if (!conflict) return undefined;
  let theirs: Document;
  try {
    theirs = await client.getDocument(docID);
  } catch (e) {
    if (isMissing(e)) return missing(client, docID);
    throw e;
  }
  if (theirs.Revision === conflict.currentRevision) return { kind: 'changed', theirs, by: conflict.updatedBy, at: conflict.updatedAt };
  // Changed once more since the refusal: who did that is in the history.
  const made = (await client.listRevisions(docID))?.Revisions?.find((r) => r.Number === theirs.Revision);
  return { kind: 'changed', theirs, by: made?.Actor ?? theirs.UpdatedBy ?? '', at: made?.CreatedAt ?? theirs.UpdatedAt };
}

/** How long ago, in words, such as "4 minutes ago"; empty when it was long ago. */
export function timeAgo(at: string, now = Date.now()): string {
  const seconds = Math.max(0, Math.round((now - new Date(at).getTime()) / 1000));
  const words = new Intl.RelativeTimeFormat('en', { numeric: 'auto' });
  if (Number.isNaN(seconds)) return '';
  if (seconds < 60) return words.format(-seconds, 'second');
  if (seconds < 3600) return words.format(-Math.floor(seconds / 60), 'minute');
  if (seconds < 86_400) return words.format(-Math.floor(seconds / 3600), 'hour');
  return seconds < 7 * 86_400 ? words.format(-Math.floor(seconds / 86_400), 'day') : '';
}
