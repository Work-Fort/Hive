import { For, Show, createEffect, createMemo, createSignal } from "solid-js";
import { toast } from "@voidable/ui";
import { on } from "../events";
import type { HiveClient, Revision } from "../api";
import { useBusy } from "../busy";
import { DocumentBody } from "../ui";
import { createReload } from "../reactive";
import {
  ErrorAlert,
  PermissionNotice,
  formatTime,
  isDenied,
} from "../profiles/shared";
import { errorText } from "../profiles/store";
import { changed, diffLines, versionLines } from "./diff";
import { PurgeDialog } from "./PurgeDialog";
import { DiffView, actionLabel } from "./shared";

/** What the history is of. */
export interface HistoryTarget {
  id: string;
  title: string;
  /** Where the document lives, such as "Team memory: Core". */
  where: string;
  /** The team that decides who may purge, if known. */
  teamID?: string;
  /** Hides restore and purge: the document is shown from another role. */
  readOnly?: boolean;
  /** The owner no longer exists, so nothing can be restored; purging is still possible. */
  ownerGone?: boolean;
}

const MAX_PAGES = 20;

async function readAll(client: HiveClient, id: string): Promise<Revision[]> {
  const all: Revision[] = [];
  let before: number | undefined;
  for (let i = 0; i < MAX_PAGES; i++) {
    const page = await client.listRevisions(id, before);
    all.push(...(page?.Revisions ?? []));
    before = page?.NextBefore;
    if (!before) break;
  }
  return all;
}

const fetchVersion = (client: HiveClient, id: string, n: number) =>
  client.getRevision(id, n);

/** Every version of one memory or role document: view, compare, restore and, with history:purge, purge. */
export function HistoryDrawer(props: {
  client: HiveClient;
  target: HistoryTarget;
  /** Called after a restore or a purge, so lists can reload. */
  onChanged?: () => void;
  onClose: () => void;
}) {
  useBusy();
  const revisions = createReload(
    () => [props.client, props.target.id],
    () => readAll(props.client, props.target.id),
    [] as Revision[],
  );
  const mayPurge = createReload(
    () => [props.client, props.target.teamID],
    () => props.client.can("history:purge", props.target.teamID),
    false,
  );
  const [viewing, setViewing] = createSignal<number>();
  const [picked, setPicked] = createSignal<number[]>([]);
  const [restoring, setRestoring] = createSignal<Revision>();
  const [purging, setPurging] = createSignal(false);

  const current = () => revisions.value()[0];
  const byNumber = (n: number) => revisions.value().find((r) => r.Number === n);
  const toggle = (n: number, on: boolean) =>
    setPicked((p) =>
      on
        ? [...p.filter((x) => x !== n), n].slice(-2)
        : p.filter((x) => x !== n),
    );
  const pair = () =>
    picked().length === 2
      ? ([...picked()].sort((a, b) => a - b) as [number, number])
      : undefined;
  const when = (r: Revision) => formatTime(r.CreatedAt);

  return (
    <void-drawer
      open
      size="lg"
      aria-label="History"
      ref={on("void-drawer", { "void-close": () => props.onClose() })}
    >
      <void-drawer-title>
        History of {props.target.title || props.target.id}
      </void-drawer-title>
      <void-drawer-description>
        {props.target.where}. Every version is kept until someone purges it; a
        restore writes a new version and never rewrites history.
      </void-drawer-description>
      <void-drawer-body>
        <void-stack gap="section">
          <Show
            when={
              isDenied(revisions.error())
                ? (revisions.error() as Error)
                : undefined
            }
            keyed
            fallback={
              <ErrorAlert
                title="History could not be loaded"
                message={revisions.error() ? errorText(revisions.error()) : ""}
              />
            }
          >
            {(err) => (
              <PermissionNotice
                what="the history of this document"
                capability="memory:read"
                detail={err.message}
              />
            )}
          </Show>
          <Show
            when={revisions.value().length > 0}
            fallback={
              <Show when={!revisions.error()}>
                <p>{revisions.loading() ? "Loading..." : "No versions."}</p>
              </Show>
            }
          >
            <void-table stack="40rem" hoverable aria-label="Versions">
              <table>
                <thead>
                  <tr>
                    <th>Compare</th>
                    <th data-stack="title">Version</th>
                    <th>Change</th>
                    <th>By</th>
                    <th>When</th>
                    <th data-stack="actions">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  <For each={revisions.value()}>
                    {(r) => (
                      <tr
                        data-revision={r.Number}
                        aria-current={
                          viewing() === r.Number ? "true" : undefined
                        }
                      >
                        <td>
                          <void-checkbox
                            aria-label={`Compare version ${r.Number}`}
                            checked={picked().includes(r.Number)}
                            ref={on("void-checkbox", {
                              "void-change": (ev) =>
                                toggle(r.Number, ev.detail.checked),
                            })}
                          />
                        </td>
                        <td>
                          <strong>#{r.Number}</strong>
                          <Show when={r.Number === current()?.Number}>
                            {" "}
                            <void-badge size="sm" variant="outline">
                              {r.Action === "delete" ? "Deleted" : "Current"}
                            </void-badge>
                          </Show>
                          <Show when={r.Purged}>
                            {" "}
                            <void-badge
                              size="sm"
                              variant="outline"
                              color="warning"
                            >
                              Purged
                            </void-badge>
                          </Show>
                          <div data-void-type="caption">
                            {r.Purged
                              ? `Content removed${r.PurgedBy ? ` by ${r.PurgedBy}` : ""}${r.PurgedAt ? `, ${formatTime(r.PurgedAt)}` : ""}`
                              : r.Title}
                          </div>
                        </td>
                        <td>{actionLabel(r)}</td>
                        <td>{r.Actor || "—"}</td>
                        <td>{when(r)}</td>
                        <td>
                          <void-actions>
                            <void-button
                              variant="outline"
                              size="sm"
                              aria-label={`View version ${r.Number}`}
                              disabled={!!r.Purged}
                              ref={on("void-button", {
                                "void-click": () =>
                                  setViewing((v) =>
                                    v === r.Number ? undefined : r.Number,
                                  ),
                              })}
                            >
                              {viewing() === r.Number ? "Hide" : "View"}
                            </void-button>
                            <Show when={!props.target.readOnly && !props.target.ownerGone}>
                              <void-button
                                variant="outline"
                                size="sm"
                                aria-label={`Restore version ${r.Number}`}
                                disabled={!!r.Purged}
                                ref={on("void-button", {
                                  "void-click": () => setRestoring(r),
                                })}
                              >
                                Restore
                              </void-button>
                            </Show>
                          </void-actions>
                        </td>
                      </tr>
                    )}
                  </For>
                </tbody>
              </table>
            </void-table>
            <Show when={revisions.value().length >= MAX_PAGES * 50}>
              <p data-void-type="caption">
                Only the newest {MAX_PAGES * 50} versions are shown.
              </p>
            </Show>
          </Show>
          <Show when={pair()} keyed>
            {([a, b]) => (
              <Compare
                client={props.client}
                id={props.target.id}
                from={byNumber(a)}
                to={byNumber(b)}
              />
            )}
          </Show>
          <Show when={viewing()} keyed>
            {(n) => (
              <VersionView
                client={props.client}
                id={props.target.id}
                revision={byNumber(n)}
              />
            )}
          </Show>
        </void-stack>
      </void-drawer-body>
      <void-drawer-actions>
        <Show when={mayPurge.value() && !props.target.readOnly}>
          <void-button
            variant="outline"
            ref={on("void-button", { "void-click": () => setPurging(true) })}
          >
            Purge versions...
          </void-button>
        </Show>
        <void-button
          variant="filled"
          ref={on("void-button", { "void-click": () => props.onClose() })}
        >
          Done
        </void-button>
      </void-drawer-actions>
      <Show when={restoring()} keyed>
        {(r) => (
          <RestoreDialog
            client={props.client}
            target={props.target}
            revision={r}
            current={current()}
            onDone={() => {
              void revisions.reload();
              props.onChanged?.();
            }}
            onClose={() => setRestoring(undefined)}
          />
        )}
      </Show>
      <Show when={purging()}>
        <PurgeDialog
          client={props.client}
          documentID={props.target.id}
          revisions={revisions.value()}
          onDone={() => {
            void revisions.reload();
            props.onChanged?.();
          }}
          onClose={() => setPurging(false)}
        />
      </Show>
    </void-drawer>
  );
}

/** Scrolls an element into view once its content is there: it sits below the whole list of versions. */
function scrollWhen(ready: () => unknown) {
  let el: HTMLElement | undefined;
  createEffect(
    () => !!ready(),
    (is) => {
      if (is) requestAnimationFrame(() => el?.scrollIntoView?.({ block: "start" }));
    },
  );
  return (e: HTMLElement) => {
    el = e;
  };
}

function VersionView(props: {
  client: HiveClient;
  id: string;
  revision?: Revision;
}) {
  const full = createReload(
    () => [props.id, props.revision?.Number],
    async () =>
      props.revision
        ? fetchVersion(props.client, props.id, props.revision.Number)
        : undefined,
    undefined as Revision | undefined,
  );
  const section = scrollWhen(() => full.value());
  return (
    <void-section aria-label="Version content" ref={section}>
      <void-section-head>
        <h3>
          Version {props.revision?.Number}: {full.value()?.Title}
        </h3>
      </void-section-head>
      <ErrorAlert
        title="Version could not be loaded"
        message={full.error() ? errorText(full.error()) : ""}
      />
      <Show when={full.value()} keyed>
        {(v) => (
          <DocumentBody
            source={v.Content ?? ""}
            label={`version ${v.Number}`}
          />
        )}
      </Show>
    </void-section>
  );
}

function Compare(props: {
  client: HiveClient;
  id: string;
  from?: Revision;
  to?: Revision;
}) {
  const both = createReload(
    () => [props.id, props.from?.Number, props.to?.Number],
    async () => {
      if (!props.from || !props.to) return undefined;
      const [a, b] = await Promise.all([
        fetchVersion(props.client, props.id, props.from.Number),
        fetchVersion(props.client, props.id, props.to.Number),
      ]);
      return diffLines(
        versionLines(a.Title, a.Content ?? ""),
        versionLines(b.Title, b.Content ?? ""),
      );
    },
    undefined as ReturnType<typeof diffLines> | undefined,
  );
  const purged = () => props.from?.Purged || props.to?.Purged;
  const section = scrollWhen(() => both.value());
  return (
    <void-section aria-label="Comparison" ref={section}>
      <void-section-head>
        <h3>
          Version {props.from?.Number} to version {props.to?.Number}
        </h3>
      </void-section-head>
      <Show when={purged()}>
        <p data-void-type="caption">
          A purged version has no title or content: the comparison shows it as
          empty.
        </p>
      </Show>
      <ErrorAlert
        title="Comparison could not be loaded"
        message={both.error() ? errorText(both.error()) : ""}
      />
      <Show when={both.value()} keyed>
        {(d) => (
          <Show when={changed(d)} fallback={<p>No difference.</p>}>
            <DiffView lines={d} label="Difference" />
          </Show>
        )}
      </Show>
    </void-section>
  );
}

/** Shows what a restore changes, and asks. Refusals, such as a locked role, are shown with the server's reason. */
function RestoreDialog(props: {
  client: HiveClient;
  target: HistoryTarget;
  revision: Revision;
  current?: Revision;
  onDone: () => void;
  onClose: () => void;
}) {
  useBusy();
  const diff = createReload(
    () => [props.target.id, props.revision.Number, props.current?.Number],
    async () => {
      const [chosen, now] = await Promise.all([
        fetchVersion(props.client, props.target.id, props.revision.Number),
        props.current
          ? fetchVersion(props.client, props.target.id, props.current.Number)
          : Promise.resolve(undefined),
      ]);
      return diffLines(
        versionLines(now?.Title ?? "", now?.Content ?? ""),
        versionLines(chosen.Title, chosen.Content ?? ""),
      );
    },
    undefined as ReturnType<typeof diffLines> | undefined,
  );
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal("");
  const deleted = () => props.current?.Action === "delete";
  const same = createMemo(() => !!diff.value() && !changed(diff.value()!));

  const confirm = async () => {
    setBusy(true);
    setError("");
    try {
      await props.client.restoreRevision(
        props.target.id,
        props.revision.Number,
      );
    } catch (err) {
      setError(errorText(err));
      setBusy(false);
      return;
    }
    toast({
      color: "success",
      description: `Restored version ${props.revision.Number} as a new version.`,
    });
    props.onDone();
    props.onClose();
  };

  return (
    <void-dialog
      open
      size="lg"
      ref={on("void-dialog", {
        "void-close": (ev) => (busy() ? ev.preventDefault() : props.onClose()),
      })}
    >
      <void-dialog-title>
        Restore version {props.revision.Number}?
      </void-dialog-title>
      <void-dialog-description>
        {deleted()
          ? "The document is deleted: it comes back under its ID, with this content."
          : "This writes the title, content and load of this version as a new version. Nothing is removed from the history."}
      </void-dialog-description>
      <void-dialog-body>
        <void-stack gap="inside">
          <ErrorAlert title="Not restored" message={error()} />
          <ErrorAlert
            title="The difference could not be loaded"
            message={diff.error() ? errorText(diff.error()) : ""}
          />
          <Show
            when={diff.value()}
            keyed
            fallback={
              <Show when={!diff.error()}>
                <p>Loading the difference...</p>
              </Show>
            }
          >
            {(d) => (
              <Show
                when={changed(d)}
                fallback={
                  <p>
                    {deleted()
                      ? "The document comes back as it was when it was deleted."
                      : "This version equals the current one; restoring adds a version without a change."}
                  </p>
                }
              >
                <p data-void-type="caption">
                  {deleted() ? "Last version" : "Current version"} to version {props.revision.Number}:
                </p>
                <DiffView lines={d} label="What a restore changes" />
              </Show>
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
          variant="filled"
          disabled={busy() || !diff.value()}
          data-same={same() ? "" : undefined}
          ref={on("void-button", { "void-click": () => void confirm() })}
        >
          Restore version {props.revision.Number}
        </void-button>
      </void-dialog-actions>
    </void-dialog>
  );
}
