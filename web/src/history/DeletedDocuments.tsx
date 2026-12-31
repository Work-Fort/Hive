import { For, Show, createSignal } from "solid-js";
import { toast } from "@voidable/ui";
import { on } from "../events";
import { APIError, type DeletedDocument, type HiveClient } from "../api";
import { createReload } from "../reactive";
import { ErrorAlert, formatTime } from "../profiles/shared";
import { errorText } from "../profiles/store";
import { HistoryDrawer } from "./HistoryDrawer";

const KINDS: Record<string, string> = {
  org_memory: "Organization",
  team_memory: "Team",
  project_memory: "Project",
  memory: "Agent",
  role: "Role",
};

/** Deleted memory and role documents the caller may read, with their history and a restore. */
export function DeletedDocuments(props: {
  client: HiveClient;
  /** Reloads whenever this changes. */
  refresh: number;
  /** The name of a team, project, agent or role, by level. */
  ownerName: (kind: string, id: string) => string;
  /** The team that decides who may purge, if the owner has one. */
  teamOf: (kind: string, id: string) => string | undefined;
  /** Called after a document came back. */
  onRestored?: () => void;
}) {
  const [extra, setExtra] = createSignal<DeletedDocument[]>([]);
  const [cursor, setCursor] = createSignal<number>();
  const page = createReload(
    () => [props.client, props.refresh],
    async () => {
      setExtra([]);
      setCursor(undefined);
      return props.client.listDeletedDocuments();
    },
    { Documents: [] } as { Documents: DeletedDocument[]; NextCursor?: number },
  );
  const [more, setMore] = createSignal<string>("");
  const next = () =>
    cursor() !== undefined ? cursor() : page.value()?.NextCursor;
  const docs = () => [...(page.value()?.Documents ?? []), ...extra()];
  const [history, setHistory] = createSignal<DeletedDocument>();
  const [failure, setFailure] = createSignal("");
  const [busyID, setBusyID] = createSignal("");

  const loadMore = async () => {
    setMore("");
    try {
      const n = await props.client.listDeletedDocuments({ cursor: next() });
      setExtra((e) => [...e, ...(n?.Documents ?? [])]);
      setCursor(n?.NextCursor ?? 0);
    } catch (err) {
      setMore(errorText(err));
    }
  };

  const restore = async (d: DeletedDocument) => {
    setBusyID(d.DocumentID);
    setFailure("");
    try {
      // The deleting version holds the last content: restoring it brings the document back as it was.
      await props.client.restoreRevision(d.DocumentID, d.Number);
      toast({
        color: "success",
        description: `Restored ${d.Title || d.DocumentID}.`,
      });
      void page.reload();
      props.onRestored?.();
    } catch (err) {
      setFailure(`${d.Title || d.DocumentID}: ${errorText(err)}`);
    } finally {
      setBusyID("");
    }
  };

  /** An older Hive without the endpoint has nothing to show. */
  const unsupported = () =>
    page.error() instanceof APIError &&
    [404, 405].includes((page.error() as APIError).status);

  return (
    <Show when={!unsupported() && (docs().length > 0 || !!next() || !!page.error())}>
      <void-section aria-label="Deleted documents">
        <void-section-head>
          <h2>Deleted documents</h2>
          <p>
            Deleted documents keep every version. Restore one to bring it back
            as it was; open its history to choose an earlier version. Only what
            you could read while it existed is listed.
          </p>
        </void-section-head>
        <ErrorAlert
          title="Deleted documents could not be loaded"
          message={page.error() ? errorText(page.error()) : ""}
        />
        <ErrorAlert title="Not restored" message={failure()} />
        <Show
          when={docs().length > 0}
          fallback={
            <Show when={!page.error()}>
              <void-empty size="sm">
                <h3>
                  {page.loading() ? "Loading..." : "No deleted documents"}
                </h3>
              </void-empty>
            </Show>
          }
        >
          <void-table stack="40rem" hoverable aria-label="Deleted documents">
            <table>
              <thead>
                <tr>
                  <th data-stack="title">Title</th>
                  <th>Level</th>
                  <th>Owner</th>
                  <th>Deleted by</th>
                  <th>Deleted</th>
                  <th data-stack="actions">Actions</th>
                </tr>
              </thead>
              <tbody>
                <For each={docs()}>
                  {(d) => (
                    <tr data-doc-id={d.DocumentID}>
                      <td>
                        <strong>{d.Purged ? "(title purged)" : d.Title}</strong>
                        <div data-void-type="caption">
                          <span data-void-type="code">{d.DocumentID}</span>
                        </div>
                      </td>
                      <td>{KINDS[d.Kind] ?? d.Kind}</td>
                      <td>
                        {d.OwnerID ? props.ownerName(d.Kind, d.OwnerID) : "—"}
                        {d.OwnerExists ? "" : " (gone)"}
                      </td>
                      <td>{d.DeletedBy || "—"}</td>
                      <td>{formatTime(d.DeletedAt)}</td>
                      <td>
                        <void-actions>
                          <void-button
                            variant="outline"
                            size="sm"
                            aria-label={`History of deleted ${d.Title || d.DocumentID}`}
                            ref={on("void-button", {
                              "void-click": () => setHistory(d),
                            })}
                          >
                            History
                          </void-button>
                          <void-button
                            variant="outline"
                            size="sm"
                            aria-label={`Restore ${d.Title || d.DocumentID}`}
                            disabled={
                              !d.OwnerExists ||
                              !!d.Purged ||
                              busyID() === d.DocumentID
                            }
                            title={
                              d.OwnerExists
                                ? undefined
                                : "Its owner no longer exists, so it can't be restored."
                            }
                            ref={on("void-button", {
                              "void-click": () => void restore(d),
                            })}
                          >
                            Restore
                          </void-button>
                        </void-actions>
                      </td>
                    </tr>
                  )}
                </For>
              </tbody>
            </table>
          </void-table>
        </Show>
          <ErrorAlert title="More could not be loaded" message={more()} />
          <Show when={next()}>
            <void-button
              size="sm"
              ref={on("void-button", { "void-click": () => void loadMore() })}
            >
              Show more
            </void-button>
          </Show>
        <Show when={history()} keyed>
          {(d) => (
            <HistoryDrawer
              client={props.client}
              target={{
                id: d.DocumentID,
                title: d.Purged ? d.DocumentID : d.Title,
                where: `Deleted ${(KINDS[d.Kind] ?? d.Kind).toLowerCase()} document`,
                ownerGone: !d.OwnerExists,
                teamID: d.OwnerExists && d.OwnerID ? props.teamOf(d.Kind, d.OwnerID) : undefined,
              }}
              onChanged={() => {
                void page.reload();
                props.onRestored?.();
              }}
              onClose={() => setHistory(undefined)}
            />
          )}
        </Show>
      </void-section>
    </Show>
  );
}
