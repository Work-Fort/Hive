import { For, Show, createMemo, createSignal } from "solid-js";
import type { Revision } from "../api";
import { on } from "../events";
import { plural } from "../ui";
import { type DiffFold, type DiffLine, foldDiff } from "./diff";

export const ACTIONS: Record<Revision["Action"], string> = {
  create: "Created",
  update: "Edited",
  delete: "Deleted",
  restore: "Restored",
  import: "Imported",
  baseline: "Baseline",
};

/** Plain-language kind of change, for the table. */
export const actionLabel = (r: Revision) => ACTIONS[r.Action] ?? r.Action;

/** One line of a diff, with a +/- mark as well as colour. */
function DiffRow(props: { line: DiffLine }) {
  return (
    <div
      data-diff={props.line.kind}
      style={
        props.line.kind === "add"
          ? { color: "var(--void-color-success, inherit)" }
          : props.line.kind === "del"
            ? { color: "var(--void-color-error, inherit)" }
            : {}
      }
    >
      {props.line.kind === "add" ? "+ " : props.line.kind === "del" ? "- " : "  "}
      {props.line.text}
    </div>
  );
}

/** Unchanged lines folded into one; a click shows them. */
function DiffFoldRow(props: { fold: DiffFold }) {
  const [open, setOpen] = createSignal(false);
  return (
    <Show
      when={open()}
      fallback={
        <div data-diff="fold">
          <void-button
            variant="outline"
            size="sm"
            aria-label={`Show ${plural(props.fold.lines.length, "unchanged line")}`}
            ref={on("void-button", { "void-click": () => setOpen(true) })}
          >
            {`… ${plural(props.fold.lines.length, "unchanged line")}`}
          </void-button>
        </div>
      }
    >
      <For each={props.fold.lines}>{(l) => <DiffRow line={l} />}</For>
    </Show>
  );
}

/**
 * A line diff, with +/- marks as well as colour. Long runs of unchanged lines
 * are folded, so that the change is easy to find in a long document.
 */
export function DiffView(props: { lines: DiffLine[]; label: string }) {
  const items = createMemo(() => foldDiff(props.lines));
  return (
    <void-code wrap aria-label={props.label}>
      <pre>
        <code>
          <For each={items()}>
            {(item) => (item.kind === "fold" ? <DiffFoldRow fold={item} /> : <DiffRow line={item} />)}
          </For>
        </code>
      </pre>
    </void-code>
  );
}
