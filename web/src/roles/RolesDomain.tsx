import { For, Show, createMemo } from 'solid-js';
import { on } from '../events';
import type { Document, HiveClient, Role, Team } from '../api';
import { DocumentList, MemoryOps } from '../memory/MemoryList';
import { mapLimit } from '../profiles/model';
import { BasePromptsPanel } from '../prompts/BasePromptsPanel';
import { createReload } from '../reactive';
import { plural } from '../ui';

export type RolesView = 'roles' | 'prompts';

/** A role and its ancestors, root first. A cycle or unknown parent ends the chain. */
export function roleChain(roles: Role[], id: string): Role[] {
  const byID = new Map(roles.map((r) => [r.ID, r]));
  const chain: Role[] = [];
  const seen = new Set<string>();
  for (let r = byID.get(id); r && !seen.has(r.ID); r = r.ParentID ? byID.get(r.ParentID) : undefined) {
    seen.add(r.ID);
    chain.unshift(r);
  }
  return chain;
}

export function roleDocOps(client: HiveClient, roleID: string): MemoryOps {
  return {
    list: () => client.listRoleDocuments(roleID),
    create: (b) => client.createRoleDocument(roleID, b),
    update: (d, b) => client.updateDocument(d, b),
    remove: (d) => client.deleteDocument(d),
  };
}

/** Roles with their documents, and the base prompts every agent starts from. */
export function RolesDomain(props: {
  client: HiveClient;
  teams: Team[];
  roles: Role[];
  refresh: number;
  view: RolesView;
  onView: (view: RolesView) => void;
  /** The role shown in the drawer, or empty. */
  openRole: string;
  onOpenRole: (roleID: string) => void;
  /** A deep-linked role document to open in the drawer. */
  highlightDocID: string;
}) {
  const docCounts = createReload(
    () => [props.client, props.roles, props.refresh],
    async () => {
      const counts = await mapLimit(props.roles, 6, async (r) => {
        const docs = await props.client.listRoleDocuments(r.ID).catch(() => undefined as Document[] | undefined);
        return [r.ID, docs?.length] as const;
      });
      return new Map(counts);
    },
    new Map<string, number | undefined>(),
  );
  const sorted = createMemo(() =>
    [...props.roles].sort((a, b) => {
      const pa = roleChain(props.roles, a.ID).map((r) => r.Name).join('/');
      const pb = roleChain(props.roles, b.ID).map((r) => r.Name).join('/');
      return pa.localeCompare(pb);
    }),
  );
  const open = () => props.roles.find((r) => r.ID === props.openRole);
  const parentText = (r: Role) =>
    roleChain(props.roles, r.ID)
      .slice(0, -1)
      .map((x) => x.Name)
      .join(' → ');

  return (
    <>
      <void-page-head>
        <span data-void-type="label">Fleet</span>
        <h1>Roles & Prompts</h1>
        <p>Role documents agents inherit down each role chain, and the base prompts matched to every agent's provider, runtime and model.</p>
      </void-page-head>
      <void-toolbar>
        <void-segmented-control
          aria-label="Roles or base prompts"
          value={props.view}
          ref={on('void-segmented-control', { 'void-change': (ev) => props.onView(ev.detail.value as RolesView) })}
        >
          <void-segmented-control-item value="roles">Roles</void-segmented-control-item>
          <void-segmented-control-item value="prompts">Base Prompts</void-segmented-control-item>
        </void-segmented-control>
      </void-toolbar>

      <Show when={props.view === 'roles'} fallback={<BasePromptsPanel client={props.client} teams={props.teams} refresh={props.refresh} />}>
        <void-section aria-label="Roles">
          <void-section-head>
            <h2>Roles</h2>
            <p>Select a role for its documents and the documents it inherits.</p>
          </void-section-head>
          <Show
            when={sorted().length > 0}
            fallback={
              <void-empty size="sm">
                <h3>No roles defined</h3>
              </void-empty>
            }
          >
            <void-table stack="40rem" hoverable aria-label="Roles">
              <table>
                <thead>
                  <tr>
                    <th data-stack="title">Role</th>
                    <th>Inherits from</th>
                    <th data-align="end">Docs</th>
                    <th data-stack="actions">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  <For each={sorted()}>
                    {(role) => (
                      <tr
                        data-inspectable=""
                        aria-current={props.openRole === role.ID ? 'true' : undefined}
                        onClick={(ev) => {
                          if ((ev.target as Element).closest('void-button')) return;
                          props.onOpenRole(role.ID);
                        }}
                      >
                        <td>
                          <strong>{role.Name}</strong>
                          <div data-void-type="caption">
                            <span data-void-type="code">{role.ID}</span>
                          </div>
                        </td>
                        <td>
                          <span data-void-type="caption">{parentText(role) || '—'}</span>
                        </td>
                        <td data-align="end">{docCounts.value().get(role.ID) ?? '—'}</td>
                        <td>
                          <void-button
                            variant="ghost"
                            size="sm"
                            aria-label={`Open ${role.Name}`}
                            ref={on('void-button', { 'void-click': () => props.onOpenRole(role.ID) })}
                          >
                            Open
                          </void-button>
                        </td>
                      </tr>
                    )}
                  </For>
                </tbody>
              </table>
            </void-table>
          </Show>
        </void-section>
      </Show>

      <Show when={open()} keyed>
        {(role) => (
          <RoleDrawer
            client={props.client}
            roles={props.roles}
            role={role}
            refresh={props.refresh}
            highlightDocID={props.highlightDocID}
            onOpenRole={props.onOpenRole}
            onClose={() => {
              props.onOpenRole('');
              void docCounts.reload();
            }}
          />
        )}
      </Show>
    </>
  );
}

function RoleDrawer(props: {
  client: HiveClient;
  roles: Role[];
  role: Role;
  refresh: number;
  highlightDocID: string;
  onOpenRole: (roleID: string) => void;
  onClose: () => void;
}) {
  const chain = () => roleChain(props.roles, props.role.ID);
  const ancestors = () => chain().slice(0, -1).reverse();
  return (
    <void-drawer open size="lg" aria-label={`Role ${props.role.Name}`} ref={on('void-drawer', { 'void-close': () => props.onClose() })}>
      <void-drawer-title>{props.role.Name}</void-drawer-title>
      <void-drawer-description>
        <void-breadcrumbs landmark="none" separator="→" aria-label="Inheritance path">
          <void-breadcrumbs-list>
            <For each={chain()}>
              {(r) => (
                <void-breadcrumbs-item aria-current={r.ID === props.role.ID ? 'page' : undefined}>
                  <Show when={r.ID !== props.role.ID} fallback={r.Name}>
                    <a
                      href={`#role-${r.ID}`}
                      onClick={(ev) => {
                        ev.preventDefault();
                        props.onOpenRole(r.ID);
                      }}
                    >
                      {r.Name}
                    </a>
                  </Show>
                </void-breadcrumbs-item>
              )}
            </For>
          </void-breadcrumbs-list>
        </void-breadcrumbs>
      </void-drawer-description>
      <void-drawer-body>
        <void-stack gap="section">
          <DocumentList
            ops={roleDocOps(props.client, props.role.ID)}
            deps={() => [props.client, props.role.ID, props.refresh]}
            name={`${props.role.Name} documents`}
            description="Given to every agent filling this role, and to roles that inherit from it."
            deleteWarning="Agents filling this role, or a role that inherits from it, stop reading it at their next turn."
            open={props.highlightDocID || undefined}
            highlight={props.highlightDocID}
            viewIn="pane"
            history={{ client: props.client, role: true }}
          />
          <For each={ancestors()}>
            {(r) => (
              <DocumentList
                ops={roleDocOps(props.client, r.ID)}
                deps={() => [props.client, r.ID, props.refresh]}
                name={`Inherited from ${r.Name}`}
                description={`Open ${r.Name} to change these.`}
                deleteWarning=""
                viewIn="pane"
                readOnly
                history={{ client: props.client, role: true }}
              />
            )}
          </For>
          <Show when={ancestors().length === 0}>
            <p data-void-type="caption">{props.role.Name} inherits from no other role.</p>
          </Show>
        </void-stack>
      </void-drawer-body>
      <void-drawer-actions>
        <span data-void-type="caption">{plural(chain().length, 'role')} in the chain</span>
        <void-button variant="filled" ref={on('void-button', { 'void-click': () => props.onClose() })}>
          Done
        </void-button>
      </void-drawer-actions>
    </void-drawer>
  );
}
