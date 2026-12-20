import { describe, expect, it } from "vitest";
import { changed, diffLines, versionLines } from "./diff";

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
