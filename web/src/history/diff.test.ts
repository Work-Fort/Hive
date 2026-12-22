import { describe, expect, it } from "vitest";
import { changed, diffLines, foldDiff, versionLines } from "./diff";

describe("diffLines", () => {
  it("marks added and removed lines", () => {
    const d = diffLines(["a", "b", "c"], ["a", "x", "c", "d"]);
    expect(d.map((l) => `${l.kind[0]}:${l.text}`)).toEqual([
      "s:a",
      "d:b",
      "a:x",
      "s:c",
      "a:d",
    ]);
    expect(changed(d)).toBe(true);
  });
  it("sees no change in equal versions", () => {
    expect(
      changed(diffLines(versionLines("T", "x\ny"), versionLines("T", "x\ny"))),
    ).toBe(false);
  });
  it("includes the title", () => {
    const d = diffLines(versionLines("Old", "x"), versionLines("New", "x"));
    expect(d.filter((l) => l.kind !== "same").map((l) => l.text)).toEqual([
      "Title: Old",
      "Title: New",
    ]);
  });
});

describe("foldDiff", () => {
  const doc = (changed?: number) =>
    Array.from({ length: 200 }, (_, i) => (i === changed ? "edited" : `line ${i}`));

  it("folds the unchanged parts of a long document around one changed line", () => {
    const folded = foldDiff(diffLines(doc(), doc(100)));
    const shown = folded.map((x) => (x.kind === "fold" ? `fold:${x.lines.length}` : `${x.kind[0]}:${x.text}`));
    expect(shown).toEqual([
      "fold:97",
      "s:line 97",
      "s:line 98",
      "s:line 99",
      "d:line 100",
      "a:edited",
      "s:line 101",
      "s:line 102",
      "s:line 103",
      "fold:96",
    ]);
  });

  it("keeps short unchanged runs, and loses no line", () => {
    const d = diffLines(["a", "b", "c", "d", "e"], ["a", "b", "x", "d", "e"]);
    expect(foldDiff(d)).toEqual(d);
    const long = diffLines(doc(), doc(5));
    const lines = foldDiff(long).flatMap((x) => (x.kind === "fold" ? x.lines : [x]));
    expect(lines).toEqual(long);
  });
});
