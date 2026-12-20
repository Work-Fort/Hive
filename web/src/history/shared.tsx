import { For } from "solid-js";
import type { Revision } from "../api";
import { type DiffLine } from "./diff";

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

/** A line diff, with +/- marks as well as colour. */
export function DiffView(props: { lines: DiffLine[]; label: string }) {
  return (
    <void-code wrap aria-label={props.label}>
      <pre>
        <code>
          <For each={props.lines}>
            {(l) => (
              <div
                data-diff={l.kind}
                style={
                  l.kind === "add"
                    ? { color: "var(--void-color-success, inherit)" }
                    : l.kind === "del"
                      ? { color: "var(--void-color-error, inherit)" }
                      : {}
                }
              >
                {l.kind === "add" ? "+ " : l.kind === "del" ? "- " : "  "}
                {l.text}
              </div>
            )}
          </For>
        </code>
      </pre>
    </void-code>
  );
}
