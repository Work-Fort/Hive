import { describe, expect, it } from 'vitest';
import { APIError, type DocumentAttachment } from '../api';
import { MAX_ATTACHMENT_BYTES, canPreview, fileProblem, formatSize, uploadError } from './model';

const typed = (content_type: string) => ({ content_type }) as DocumentAttachment;
const sized = (size: number) => {
  const file = new File(['x'], 'big.bin');
  Object.defineProperty(file, 'size', { value: size });
  return file;
};

describe('attachment model', () => {
  it.each(['image/png', 'image/jpeg', 'image/webp', 'image/gif', 'IMAGE/PNG', 'image/png; name=a'])('previews %s', (t) => {
    expect(canPreview(typed(t))).toBe(true);
  });

  it.each(['image/svg+xml', 'text/html', 'application/pdf', 'image/avif', 'text/plain; x=image/png', ''])('never previews %j', (t) => {
    expect(canPreview(typed(t))).toBe(false);
  });

  it('writes sizes in binary units', () => {
    expect([0, 512, 1024, 1536, 1024 * 1024 - 1, MAX_ATTACHMENT_BYTES].map(formatSize)).toEqual(['0 B', '512 B', '1 KiB', '1.5 KiB', '1 MiB', '10 MiB']);
    expect(formatSize(NaN)).toBe('—');
  });

  it('refuses only files over the limit', () => {
    expect(fileProblem(sized(MAX_ATTACHMENT_BYTES))).toBe('');
    expect(fileProblem(sized(MAX_ATTACHMENT_BYTES + 1))).toContain('at most 10 MiB');
  });

  it('says why an upload failed', () => {
    const file = sized(1);
    expect(uploadError(file, new APIError(413, 'attachment too large'))).toBe('big.bin: attachment too large');
    expect(uploadError(file, new APIError(413, 'HTTP 413'))).toBe('big.bin is too large for this server.');
    expect(uploadError(file, new APIError(403, 'no'))).toBe('big.bin: Permission denied: no');
    expect(uploadError(file, new APIError(409, 'full'))).toBe('big.bin: full');
    expect(uploadError(file, new TypeError('Failed to fetch'))).toContain('could not be reached');
  });
});
