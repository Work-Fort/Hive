import { For, Show, createSignal } from "solid-js";
import { toast } from "@voidable/ui";
import { on } from "../events";
import type { HiveClient, PurgeRequest, PurgeResult, Revision } from "../api";
import { useBusy } from "../busy";
import { Choice, ErrorAlert, Text, formatTime } from "../profiles/shared";
import { errorText } from "../profiles/store";
import { plural } from "../ui";

type Mode = "before" | "keep" | "chosen";

/** The rule as the request body, or why it is not one yet. */
export function purgeRule(
  mode: Mode,
  before: string,
  keep: string,
  chosen: number[],
): {
  rule?: Pick<PurgeRequest, "before" | "keep_last" | "revisions">;
  problem?: string;
} {
  switch (mode) {
    case "before": {
      // A purge is final, so only a full date counts: Date would read "5" as a
      // year and 2026-02-31 as a day in March.
      const day = before.trim();
      const t = /^\d{4}-\d{2}-\d{2}$/.test(day) ? new Date(`${day}T00:00:00Z`) : undefined;
      if (!t || Number.isNaN(t.getTime()) || t.toISOString().slice(0, 10) !== day)
        return { problem: "Enter a full date, such as 2026-06-30." };
      return { rule: { before: t.toISOString() } };
    }
    case "keep": {
      const n = Number(keep);
      if (!Number.isInteger(n) || n < 1)
        return {
          problem: "Enter a whole number of versions to keep, at least 1.",
        };
      return { rule: { keep_last: n } };
    }
    default:
      return chosen.length === 0
        ? { problem: "Choose at least one version." }
        : { rule: { revisions: [...chosen].sort((a, b) => a - b) } };
  }
}

/**
 * Purges old versions of one document for good. The dry run always comes
 * first: the confirmation stays disabled until it was shown for the rule as
 * entered now.
 */
export function PurgeDialog(props: {
  client: HiveClient;
  documentID: string;
  /** Newest first. */
  revisions: Revision[];
  onDone: () => void;
  onClose: () => void;
}) {
  useBusy();
  const [mode, setMode] = createSignal<Mode>("before");
  const [before, setBefore] = createSignal("");
  const [keep, setKeep] = createSignal("10");
  const [chosen, setChosen] = createSignal<number[]>([]);
  const [reason, setReason] = createSignal("");
  const [preview, setPreview] = createSignal<{
    key: string;
    result: PurgeResult;
  }>();
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal("");

  const rule = () => purgeRule(mode(), before(), keep(), chosen());
  const key = () => JSON.stringify(rule().rule ?? null);
  const shown = () =>
    preview()?.key === key() ? preview()!.result : undefined;
  const request = (dry: boolean): PurgeRequest => ({
    target: { document: props.documentID },
    ...rule().rule,
    reason: reason().trim() || undefined,
    dry_run: dry,
  });
  /** Every version of a deleted document may go; otherwise the current one stays. */
  const deleted = () => props.revisions[0]?.Action === "delete";
  const candidates = () =>
    (deleted() ? props.revisions : props.revisions.slice(1)).filter((r) => !r.Purged);

  const run = async (dry: boolean) => {
    if (!rule().rule) return;
    setBusy(true);
    setError("");
    const k = key();
    try {
      const result = await props.client.purgeRevisions(request(dry));
      if (dry) {
        setPreview({ key: k, result });
        setBusy(false);
        return;
      }
      toast({
        color: "success",
        description: `Purged ${plural(result.Revisions, "version")}.`,
      });
      props.onDone();
      props.onClose();
    } catch (err) {
      setError(errorText(err));
      setBusy(false);
    }
  };

  return (
    <void-dialog
      open
      size="md"
      ref={on("void-dialog", {
        "void-close": (ev) => (busy() ? ev.preventDefault() : props.onClose()),
      })}
    >
      <void-dialog-title>Purge versions</void-dialog-title>
      <void-dialog-description>
        Removes the title and content of old versions for good. Their rows stay,
        with who purged them and when.{" "}
        {deleted()
          ? "This document is deleted, so its last version can be purged too. A purged version can't be restored."
          : "The current version is never purged."}
      </void-dialog-description>
      <void-dialog-body>
        <void-stack gap="inside">
          <ErrorAlert title="Nothing was purged" message={error()} />
          <Choice
            label="Which versions"
            value={mode()}
            groups={[
              {
                options: [
                  { value: "before", label: "Older than a date" },
                  { value: "keep", label: "All but the newest N" },
                  { value: "chosen", label: "Chosen versions" },
                ],
              },
            ]}
            onChange={(v) => setMode(v as Mode)}
          />
          <Show when={mode() === "before"}>
            <Text
              label="Older than"
              value={before()}
              placeholder="2026-06-30"
              helper="Versions made before this date (from 00:00 UTC)."
              error={before() && rule().problem ? rule().problem : ""}
              onChange={setBefore}
            />
          </Show>
          <Show when={mode() === "keep"}>
            <Text
              label="Keep the newest"
              value={keep()}
              helper="Versions to keep; the rest are purged."
              error={rule().problem ?? ""}
              onChange={setKeep}
            />
          </Show>
          <Show when={mode() === "chosen"}>
            <void-stack gap="inside" aria-label="Versions to purge">
              <Show
                when={candidates().length > 0}
                fallback={
                  <p data-void-type="caption">
                    No older version is left to purge.
                  </p>
                }
              >
                <For each={candidates()}>
                  {(r) => (
                    <void-checkbox
                      aria-label={`Purge version ${r.Number}`}
                      checked={chosen().includes(r.Number)}
                      ref={on("void-checkbox", {
                        "void-change": (ev) =>
                          setChosen((c) =>
                            ev.detail.checked
                              ? [...c, r.Number]
                              : c.filter((n) => n !== r.Number),
                          ),
                      })}
                    >
                      #{r.Number} · {r.Title} · {r.Actor} ·{" "}
                      {formatTime(r.CreatedAt)}
                    </void-checkbox>
                  )}
                </For>
              </Show>
            </void-stack>
          </Show>
          <Text
            label="Reason"
            value={reason()}
            helper="Optional, for the audit log."
            onChange={setReason}
          />
          <Show
            when={shown()}
            keyed
            fallback={
              <p data-void-type="caption">
                Preview what would be purged before you confirm.
              </p>
            }
          >
            {(r) => (
              <void-alert
                color={r.Revisions > 0 ? "warning" : "info"}
                aria-label="Preview"
              >
                <void-alert-title>Preview</void-alert-title>
                <void-alert-description>
                  {r.Revisions > 0
                    ? `${plural(r.Revisions, "version")} would be purged for good. This cannot be undone.`
                    : "No version matches: nothing would be purged."}
                </void-alert-description>
              </void-alert>
            )}
          </Show>
        </void-stack>
      </void-dialog-body>
      <void-dialog-actions>
        <void-button
          disabled={busy()}
          ref={on("void-button", { "void-click": () => props.onClose() })}
        >
          Cancel
        </void-button>
        <void-button
          disabled={busy() || !rule().rule}
          ref={on("void-button", { "void-click": () => void run(true) })}
        >
          Preview
        </void-button>
        <void-button
          variant="filled"
          color="error"
          disabled={busy() || !shown() || shown()!.Revisions === 0}
          ref={on("void-button", { "void-click": () => void run(false) })}
        >
          Purge for good
        </void-button>
      </void-dialog-actions>
    </void-dialog>
  );
}
