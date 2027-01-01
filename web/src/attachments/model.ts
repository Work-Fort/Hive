import { APIError, type DocumentAttachment } from '../api';
import { errorText } from '../profiles/store';

/** Hive's default limit of one file; a server may be set to another one. */
export const MAX_ATTACHMENT_BYTES = 10 * 1024 * 1024;

/** The only types shown in place. SVG and HTML can carry scripts: never add them. */
const PREVIEW_TYPES = new Set(['image/png', 'image/jpeg', 'image/webp', 'image/gif']);

/** A MIME type without its parameters. */
export const baseType = (contentType: string) => contentType.split(';')[0].trim().toLowerCase();

export const canPreview = (a: DocumentAttachment) => PREVIEW_TYPES.has(baseType(a.content_type));

/** "512 B", "1.5 KiB", "10 MiB": the units the limit is given in. */
export function formatSize(bytes: number): string {
  if (!Number.isFinite(bytes)) return '—';
  const units = ['B', 'KiB', 'MiB', 'GiB'];
  let value = bytes;
  let unit = 0;
  // From 1023.95 on, one decimal would round to 1024 of the smaller unit.
  while (value >= 1023.95 && unit < units.length - 1) {
    value /= 1024;
    unit++;
  }
  return `${value.toLocaleString('en-US', { maximumFractionDigits: 1 })} ${units[unit]}`;
}

/** Why a file cannot be attached, or '' when it can be tried. */
export const fileProblem = (file: File) =>
  file.size > MAX_ATTACHMENT_BYTES
    ? `${file.name} has ${formatSize(file.size)}. A file may have at most ${formatSize(MAX_ATTACHMENT_BYTES)}.`
    : '';

/** Why an upload failed, for the reader. */
export function uploadError(file: File, err: unknown): string {
  if (!(err instanceof APIError)) return `${file.name}: Teams could not be reached. Check your connection and try again.`;
  // A proxy in front of Hive refuses with no reason of its own.
  if (err.status === 413 && err.message === 'HTTP 413') return `${file.name} is too large for this server.`;
  return `${file.name}: ${errorText(err)}`;
}
