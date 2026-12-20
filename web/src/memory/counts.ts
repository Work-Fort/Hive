import type { MemoryCounts, MemoryLevelCount, MemoryLevelName } from '../api';
import { plural } from '../ui';

export const MEMORY_LEVELS: MemoryLevelName[] = ['org', 'team', 'project', 'agent'];

type LoadCount = { always: number; reference: number };

export const total = (c?: LoadCount): number => (c ? c.always + c.reference : 0);

export const levelCount = (counts: MemoryCounts | undefined, level: MemoryLevelName): MemoryLevelCount | undefined =>
  counts?.levels.find((l) => l.level === level);

/** "6 docs (4 always, 2 reference)", "no documents". */
export function countText(c: LoadCount): string {
  if (total(c) === 0) return 'no documents';
  return `${plural(total(c), 'doc')} (${c.always} always, ${c.reference} reference)`;
}

/** The level to open: the broadest with documents, else the broadest that may be read. */
export function defaultLevel(counts?: MemoryCounts): MemoryLevelName {
  const first = (test: (l: MemoryLevelCount) => boolean) =>
    MEMORY_LEVELS.find((name) => {
      const l = levelCount(counts, name);
      return !!l && test(l);
    });
  return first((l) => total(l) > 0) ?? first((l) => l.access !== 'none') ?? 'org';
}

/** A picker option: the owner's name with its counts, when they are known. */
export function ownerLabel(name: string, level: MemoryLevelCount | undefined, id: string): string {
  if (!level) return name;
  const c = level.owners.find((o) => o.id === id);
  return `${name} · ${c ? countText(c) : 'not permitted'}`;
}
