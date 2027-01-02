import type { MemoryLoad } from '../api';
import { diffLines } from '../history/diff';

/** The parts of a document that its editor changes. */
export interface Version {
  title: string;
  content: string;
  load: MemoryLoad;
  /** Further fields, the same ones in each version; shown instead of the title. */
  fields?: Field[];
}

export interface Field {
  name: string;
  value: string;
  /** The value in words, when it is shown as something else. */
  text?: string;
}

export type Side = 'mine' | 'theirs';

/** A part that both sides changed, each in its own way. */
export interface Conflict {
  /** What the part is called: the heading it is under, or the field. */
  name: string;
  mine: string;
  theirs: string;
}

export interface Merge {
  conflicts: Conflict[];
  /** How many of their changes do not touch ours. */
  others: number;
  /** How many changes they made. */
  changes: number;
  /** Both sides put together, with one side picked for each conflict. */
  combine: (picks: Side[]) => Version;
}

interface Hunk {
  /** The lines of the base it replaces: from `start` up to `end`. */
  start: number;
  end: number;
  lines: string[];
  side: Side;
}

/** The changes from `base` to `side`, in the order of the base. */
function hunks(base: string[], changed: string[], side: Side): Hunk[] {
  const out: Hunk[] = [];
  let at = 0;
  let open: Hunk | undefined;
  for (const line of diffLines(base, changed)) {
    if (line.kind === 'same') {
      open = undefined;
      at++;
      continue;
    }
    if (!open) out.push((open = { start: at, end: at, lines: [], side }));
    if (line.kind === 'del') open.end = ++at;
    else open.lines.push(line.text);
  }
  return out;
}

/** A part of the merged text: settled, or a choice between two. */
type Part = { lines: string[] } | { mine: string[]; theirs: string[] };

/** The lines from `start` to `end` of the base, as one side has them. */
function applied(base: string[], start: number, end: number, changes: Hunk[]): string[] {
  const out: string[] = [];
  let at = start;
  for (const h of changes) {
    out.push(...base.slice(at, h.start), ...h.lines);
    at = h.end;
  }
  return [...out, ...base.slice(at, end)];
}

/** The last heading at or above the end of `above`, or the first line of `part` if that is one. */
function headingOf(above: string[], part: string[]): string {
  const heading = (line?: string) => /^#{1,6}\s+(.*?)\s*#*\s*$/.exec(line ?? '')?.[1];
  let fenced = false;
  let last = '';
  for (const line of above) {
    if (/^\s*(```|~~~)/.test(line)) fenced = !fenced;
    else if (!fenced) last = heading(line) || last;
  }
  return (!fenced && heading(part.find((l) => l.trim()))) || last;
}

/**
 * Puts two changes of one text together, line by line. Changes that overlap or
 * touch are a conflict, unless they are the same.
 */
export function merge3(base: Version, mine: Version, theirs: Version, loadLabel: (load: MemoryLoad) => string = (l) => l): Merge {
  const conflicts: Conflict[] = [];
  let others = 0;
  let same = 0;

  /** Settles a field; returns what it is for the picks. */
  const field = <T extends string>(name: string, b: T, m: T, t: T, show: (v: T) => string = (v) => v) => {
    if (t === b) return () => m;
    if (m === t) {
      same++;
      return () => m;
    }
    if (m === b) {
      others++;
      return () => t;
    }
    const at = conflicts.push({ name, mine: show(m), theirs: show(t) }) - 1;
    return (picks: Side[]) => (picks[at] === 'theirs' ? t : m);
  };
  // With fields, the name is one of them.
  const title = mine.fields ? () => mine.title : field('Title', base.title, mine.title, theirs.title);
  const load = field('Load', base.load, mine.load, theirs.load, loadLabel);

  const fields = mine.fields?.map((m, i) => {
    const t = theirs.fields?.[i] ?? m;
    const pick = field(m.name, base.fields?.[i]?.value ?? m.value, m.value, t.value, (v) => (v === t.value ? t : m).text ?? v);
    return (picks: Side[]) => (pick(picks) === t.value ? t : m);
  });

  const lines = base.content.split('\n');
  const all = [
    ...hunks(lines, mine.content.split('\n'), 'mine'),
    ...hunks(lines, theirs.content.split('\n'), 'theirs'),
  ].sort((a, b) => a.start - b.start || a.end - b.end);
  const parts: Part[] = [];
  /** Our text up to here, to find the heading of a conflict. */
  const above: string[] = [];
  const firstText = conflicts.length;
  let at = 0;
  for (let i = 0; i < all.length; ) {
    const group = [all[i]];
    const { start } = all[i];
    let { end } = all[i++];
    while (i < all.length && all[i].start <= end) {
      end = Math.max(end, all[i].end);
      group.push(all[i++]);
    }
    const kept = lines.slice(at, start);
    parts.push({ lines: kept });
    above.push(...kept);
    const ours = group.filter((h) => h.side === 'mine');
    const their = group.filter((h) => h.side === 'theirs');
    const m = applied(lines, start, end, ours);
    const t = applied(lines, start, end, their);
    if (their.length === 0) parts.push({ lines: m });
    else if (ours.length === 0) {
      others += their.length;
      parts.push({ lines: t });
    } else if (m.join('\n') === t.join('\n') && m.length === t.length) {
      same++;
      parts.push({ lines: m });
    } else {
      conflicts.push({ name: headingOf(above, m) || mine.title, mine: m.join('\n'), theirs: t.join('\n') });
      parts.push({ mine: m, theirs: t });
    }
    above.push(...m);
    at = end;
  }
  parts.push({ lines: lines.slice(at) });

  return {
    conflicts,
    others,
    changes: conflicts.length + others + same,
    combine: (picks) => {
      let choice = firstText;
      const text = parts.flatMap((p) => ('lines' in p ? p.lines : picks[choice++] === 'theirs' ? p.theirs : p.mine));
      return { title: title(picks), content: text.join('\n'), load: load(picks), ...(fields && { fields: fields.map((f) => f(picks)) }) };
    },
  };
}

export interface Word {
  text: string;
  /** Whether the other side does not have it. */
  changed: boolean;
}

/** So few unchanged words between two changed ones are marked with them: one piece reads easier than three. */
const MAX_BRIDGED = 2;

/** The words of `text`, with those marked that `other` does not have. */
export function changedWords(text: string, other: string): Word[] {
  const split = (s: string) => s.split(/(\s+)/).filter(Boolean);
  const words = diffLines(split(other), split(text))
    .filter((w) => w.kind !== 'del')
    .map((w) => ({ text: w.text, changed: w.kind === 'add' }));
  let last = -1; // the changed word before
  let between = 0; // unchanged words since then
  words.forEach((w, i) => {
    if (!w.text.trim()) return;
    if (!w.changed) between++;
    else {
      if (last >= 0 && between <= MAX_BRIDGED) for (let j = last + 1; j < i; j++) words[j].changed = true;
      last = i;
      between = 0;
    }
  });
  const out: Word[] = [];
  words.forEach((w, i) => {
    // A space between two changed words belongs to them.
    const space = !w.text.trim();
    const mark = space ? !!words[i - 1]?.changed && !!words[i + 1]?.changed : w.changed;
    const piece = out[out.length - 1];
    if (piece && piece.changed === mark) piece.text += w.text;
    else out.push({ text: w.text, changed: mark });
  });
  return out;
}
