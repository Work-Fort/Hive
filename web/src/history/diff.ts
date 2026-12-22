export interface DiffLine {
  kind: "same" | "add" | "del";
  text: string;
}

/** The lines of a version as compared: its title, then its content. */
export function versionLines(title: string, content: string): string[] {
  return [`Title: ${title}`, ...content.split("\n")];
}

/** A line diff from `before` to `after`, by longest common subsequence. */
export function diffLines(before: string[], after: string[]): DiffLine[] {
  const n = before.length;
  const m = after.length;
  // Beyond this a quadratic table is too big; show the change as a whole.
  if (n * m > 4_000_000) {
    return [
      ...before.map((text) => ({ kind: "del" as const, text })),
      ...after.map((text) => ({ kind: "add" as const, text })),
    ];
  }
  const width = m + 1;
  const lcs = new Uint32Array((n + 1) * width);
  for (let i = n - 1; i >= 0; i--) {
    for (let j = m - 1; j >= 0; j--) {
      lcs[i * width + j] =
        before[i] === after[j]
          ? lcs[(i + 1) * width + j + 1] + 1
          : Math.max(lcs[(i + 1) * width + j], lcs[i * width + j + 1]);
    }
  }
  const out: DiffLine[] = [];
  let i = 0;
  let j = 0;
  while (i < n && j < m) {
    if (before[i] === after[j]) {
      out.push({ kind: "same", text: before[i] });
      i++;
      j++;
    } else if (lcs[(i + 1) * width + j] >= lcs[i * width + j + 1]) {
      out.push({ kind: "del", text: before[i++] });
    } else {
      out.push({ kind: "add", text: after[j++] });
    }
  }
  while (i < n) out.push({ kind: "del", text: before[i++] });
  while (j < m) out.push({ kind: "add", text: after[j++] });
  return out;
}

export const changed = (d: DiffLine[]) => d.some((l) => l.kind !== "same");

/** A run of unchanged lines folded away, shown as one line until expanded. */
export interface DiffFold {
  kind: "fold";
  lines: DiffLine[];
}

/**
 * Folds runs of unchanged lines, keeping `context` lines next to each change.
 * A run is folded only when that hides more than `context` lines, so that a
 * fold never stands for just a line or two.
 */
export function foldDiff(lines: DiffLine[], context = 3): (DiffLine | DiffFold)[] {
  const out: (DiffLine | DiffFold)[] = [];
  let i = 0;
  while (i < lines.length) {
    if (lines[i].kind !== "same") {
      out.push(lines[i++]);
      continue;
    }
    let end = i;
    while (end < lines.length && lines[end].kind === "same") end++;
    const keepBefore = i === 0 ? 0 : context;
    const keepAfter = end === lines.length ? 0 : context;
    if (end - i - keepBefore - keepAfter > context) {
      out.push(...lines.slice(i, i + keepBefore));
      out.push({ kind: "fold", lines: lines.slice(i + keepBefore, end - keepAfter) });
      out.push(...lines.slice(end - keepAfter, end));
    } else {
      out.push(...lines.slice(i, end));
    }
    i = end;
  }
  return out;
}
