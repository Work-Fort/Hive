import { For, Show, createMemo, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import type { Document, HiveClient, Role, RoleLock, Team } from '../api';
import { DocumentList, MemoryOps } from '../memory/MemoryList';
import { mapLimit } from '../profiles/model';
import { BasePromptsPanel } from '../prompts/BasePromptsPanel';
import { createReload } from '../reactive';
import { Choice, ConfirmDialog, ErrorAlert, ListProblem, ListProblemNotice } from '../profiles/shared';
import { errorText } from '../profiles/store';
import { createRights } from '../rights';
import { RowMenu, plural } from '../ui';
import { RoleEditor } from './RoleEditor';
import { RoleGrants } from './RoleGrants';
import { EXEMPT_HELP, LOCK_HELP, LOCK_LABELS, RoleAccess, lockOf, lockSummary, mayWriteRole, roleAccess, roleChain, teamName, whyReadOnly } from './access';

export type RolesView = 'roles' | 'prompts';

export function roleDocOps(client: HiveClient, roleID: string): MemoryOps {
  return {
    list: () => client.listRoleDocuments(roleID),
    create: (b) => client.createRoleDocument(roleID, b),
    update: (d, b, revision) => client.updateDocument(d, b, revision),
    remove: (d) => client.deleteDocument(d),
  };
}

/** Roles with their documents, and the base prompts every agent starts from. */
export function RolesDomain(props: {
  client: HiveClient;
  teams: Team[];
  /** Why the team list could not be read; owner teams then show by ID. */
  teamsProblem?: ListProblem;
  roles: Role[];
  /** Why the role list could not be read; no empty state is shown then. */
  rolesProblem?: ListProblem;
  refresh: number;
  view: RolesView;
  onView: (view: RolesView) => void;
  /** The role shown in the drawer, or empty. */
  openRole: string;
  onOpenRole: (roleID: string) => void;
  /** A deep-linked role document to open in the drawer. */
  highlightDocID: string;
  /** Called after an owner or a lock changed, to reload roles and teams. */
  onChanged?: () => void;
}) {
  const [teamFilter, setTeamFilter] = createSignal('');
  /** The role in the editor; an empty object creates one. */
  const [editing, setEditing] = createSignal<{ role?: Role }>();
  const [deleting, setDeleting] = createSignal<Role>();
  const can = createRights(
    () => ({
      client: props.client,
      teams: [...props.teams.map((t) => t.ID), ...props.roles.map((r) => r.owner_team_id ?? '')],
      refresh: props.refresh,
    }),
    ['role:write', 'role:lock', 'team:manage'],
  );
  const mayCreate = () =>
    can('role:write') || props.teams.some((t) => can('role:write', t.ID) && (!t.roles_locked || can('role:lock', t.ID)));
  const removeRole = async (r: Role) => {
    await props.client.deleteRole(r.ID);
    toast({ color: 'success', description: `${r.Name} deleted.` });
    if (props.openRole === r.ID) props.onOpenRole('');
    props.onChanged?.();
  };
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
    [...props.roles]
      .filter((r) => !teamFilter() || (teamFilter() === 'none' ? !r.owner_team_id : r.owner_team_id === teamFilter()))
      .sort((a, b) => {
      const pa = roleChain(props.roles, a.ID).map((r) => r.Name).join('/');
      const pb = roleChain(props.roles, b.ID).map((r) => r.Name).join('/');
      return pa.localeCompare(pb);
    }),
  );
  const open = () => props.roles.find((r) => r.ID === props.openRole);
  /** Listed teams, and the owners of roles that are not listed, by ID. */
  const ownerTeams = () => {
    const listed = new Set(props.teams.map((t) => t.ID));
    const others = [...new Set(props.roles.map((r) => r.owner_team_id).filter((id): id is string => !!id && !listed.has(id)))];
    return [...props.teams.map((t) => ({ value: t.ID, label: t.Name })), ...others.map((id) => ({ value: id, label: id }))];
  };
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
            <p>Select a role for its documents, its team and its lock.</p>
            <Show when={mayCreate()}>
              <void-actions>
                <void-button size="sm" variant="filled" ref={on('void-button', { 'void-click': () => setEditing({}) })}>
                  New role
                </void-button>
              </void-actions>
            </Show>
          </void-section-head>
          <void-toolbar aria-label="Role filters">
            <Choice
              label="Team"
              value={teamFilter()}
              onChange={setTeamFilter}
              groups={[
                {
                  options: [
                    { value: '', label: 'All teams' },
                    { value: 'none', label: 'No owner' },
                    ...ownerTeams(),
                  ],
                },
              ]}
            />
          </void-toolbar>
          <ListProblemNotice problem={props.rolesProblem} what="the role list" capability="role:read" />
          <Show when={props.roles.length > 0}>
            <ListProblemNotice problem={props.teamsProblem} what="the team list" capability="team:read" instead="Teams are shown by ID." />
          </Show>
          <Show
            when={sorted().length > 0}
            fallback={
              <Show when={!props.rolesProblem}>
                <void-empty size="sm">
                  <h3>No roles defined</h3>
                </void-empty>
              </Show>
            }
          >
            <void-table stack="40rem" hoverable aria-label="Roles">
              <table>
                <thead>
                  <tr>
                    <th data-stack="title">Role</th>
                    <th>Inherits from</th>
                    <th>Team</th>
                    <th>Lock</th>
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
                          if ((ev.target as Element).closest('void-button, void-dropdown-menu')) return;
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
                        <td>
                          <span data-void-type="caption">{teamName(props.teams, role.owner_team_id) || '—'}</span>
                        </td>
                        <td>
                          <void-state color={role.locked ? 'warning' : undefined}>{lockSummary(role)}</void-state>
                        </td>
                        <td data-align="end">{docCounts.value().get(role.ID) ?? '—'}</td>
                        <td>
                          <void-actions>
                            <void-button
                              variant="outline"
                              size="sm"
                              aria-label={`Open ${role.Name}`}
                              ref={on('void-button', { 'void-click': () => props.onOpenRole(role.ID) })}
                            >
                              Open
                            </void-button>
                            <RowMenu
                              label={`More actions for ${role.Name}`}
                              items={
                                // Built-in roles ship inside Hive and never change.
                                !role.builtin && mayWriteRole(role, can)
                                  ? [
                                      { value: 'edit', label: 'Edit role' },
                                      { value: 'delete', label: 'Delete role', destructive: true, separated: true },
                                    ]
                                  : []
                              }
                              onSelect={(v) => (v === 'edit' ? setEditing({ role }) : setDeleting(role))}
                            />
                          </void-actions>
                        </td>
                      </tr>
                    )}
                  </For>
                </tbody>
              </table>
            </void-table>
          </Show>
        </void-section>
        <RoleGrants client={props.client} teams={props.teams} roles={props.roles} can={can} refresh={props.refresh} />
      </Show>

      <Show when={editing()} keyed>
        {(target) => (
          <RoleEditor
            client={props.client}
            roles={props.roles}
            teams={props.teams}
            can={can}
            role={target.role}
            onSaved={() => props.onChanged?.()}
            onClose={() => setEditing(undefined)}
          />
        )}
      </Show>
      <Show when={deleting()} keyed>
        {(role) => (
          <ConfirmDialog
            title={`Delete ${role.Name}?`}
            description="Its documents are deleted too."
            action="Delete role"
            onConfirm={() => removeRole(role)}
            onClose={() => setDeleting(undefined)}
          />
        )}
      </Show>
      <Show when={open()} keyed>
        {(role) => (
          <RoleDrawer
            client={props.client}
            roles={props.roles}
            teams={props.teams}
            onChanged={() => props.onChanged?.()}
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
  teams: Team[];
  onChanged: () => void;
  role: Role;
  refresh: number;
  highlightDocID: string;
  onOpenRole: (roleID: string) => void;
  onClose: () => void;
}) {
  const chain = () => roleChain(props.roles, props.role.ID);
  const ancestors = () => chain().slice(0, -1).reverse();
  const access = createReload(
    () => [props.client, props.role.ID, props.role.owner_team_id, props.role.locked, props.refresh],
    () => roleAccess(props.client, props.role),
    undefined as RoleAccess | undefined,
  );
  const readOnlyWhy = () => whyReadOnly(props.role, access.value(), props.teams);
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
          <RoleAccessCard
            client={props.client}
            role={props.role}
            teams={props.teams}
            access={access.value()}
            readOnlyWhy={readOnlyWhy()}
            onChanged={props.onChanged}
          />
          <DocumentList
            client={props.client}
            readOnly={!!readOnlyWhy()}
            ops={roleDocOps(props.client, props.role.ID)}
            deps={() => [props.client, props.role.ID, props.refresh]}
            name={`${props.role.Name} documents`}
            description="Given to every agent filling this role, and to roles that inherit from it."
            deleteWarning="Agents filling this role, or a role that inherits from it, stop reading it at their next turn."
            open={props.highlightDocID || undefined}
            highlight={props.highlightDocID}
            viewIn="pane"
            history={{ client: props.client }}
          />
          <For each={ancestors()}>
            {(r) => (
              <DocumentList
                client={props.client}
                ops={roleDocOps(props.client, r.ID)}
                deps={() => [props.client, r.ID, props.refresh]}
                name={`Inherited from ${r.Name}`}
                description={`Open ${r.Name} to change these.`}
                deleteWarning=""
                viewIn="pane"
                readOnly
                history={{ client: props.client }}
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

/** The team and the lock of a role: shown to everyone, changed by those who may. */
function RoleAccessCard(props: {
  client: HiveClient;
  role: Role;
  teams: Team[];
  access: RoleAccess | undefined;
  readOnlyWhy: string;
  onChanged: () => void;
}) {
  const [error, setError] = createSignal('');
  const [busy, setBusy] = createSignal(false);
  /** What was chosen until the role is read again; a refused choice goes back. */
  const [chosen, setChosen] = createSignal<{ owner?: string; lock?: string }>({});
  const run = async (what: string, change: () => Promise<unknown>) => {
    setBusy(true);
    setError('');
    try {
      await change();
      toast({ color: 'success', description: `${props.role.Name}: ${what}.` });
      props.onChanged();
    } catch (err) {
      setError(errorText(err));
      setChosen({});
    } finally {
      setBusy(false);
    }
  };
  const mayChange = () => !props.role.builtin && !!props.access?.write && !!props.access?.lock;
  const lockHelp = () =>
    props.role.locked
      ? `${LOCK_HELP} ${props.role.locked_reason ? `It is locked because: ${props.role.locked_reason}` : ''}`
      : 'Not locked now. ' + EXEMPT_HELP;
  return (
    <void-card data-role-access="">
      <void-card-header>
        <void-card-title>Team and lock</void-card-title>
      </void-card-header>
      <void-card-body>
        <void-stack gap="stack">
          <ErrorAlert title="Nothing was changed" message={error()} />
          <Show when={props.readOnlyWhy}>
            <void-alert color="info" aria-label="Read-only">
              <void-alert-title>Read-only</void-alert-title>
              <void-alert-description>{props.readOnlyWhy}</void-alert-description>
            </void-alert>
          </Show>
          <Choice
            label="Team"
            disabled={!mayChange() || busy()}
            value={chosen().owner ?? props.role.owner_team_id ?? ''}
            helper="The team that owns this role. Without one, only people or agents who may edit all roles can change it."
            groups={[
              {
                options: [
                  { value: '', label: 'No owner' },
                  ...props.teams.map((t) => ({ value: t.ID, label: t.Name })),
                  // An owner whose team may not be listed still shows, by ID.
                  ...(props.role.owner_team_id && !props.teams.some((t) => t.ID === props.role.owner_team_id)
                    ? [{ value: props.role.owner_team_id, label: props.role.owner_team_id }]
                    : []),
                ],
              },
            ]}
            onChange={(v) => {
              if (v === (props.role.owner_team_id ?? '')) return;
              setChosen({ owner: v });
              void run(v ? `owner is now ${teamName(props.teams, v)}` : 'owner removed', () => props.client.setRoleOwner(props.role.ID, v));
            }}
          />
          <Choice
            label="Lock"
            disabled={!mayChange() || busy()}
            value={chosen().lock ?? lockOf(props.role)}
            helper={lockHelp()}
            groups={[
              {
                options: (Object.keys(LOCK_LABELS) as RoleLock[]).map((k) => ({ value: k, label: LOCK_LABELS[k] })),
              },
            ]}
            onChange={(v) => {
              if (v === lockOf(props.role)) return;
              setChosen({ lock: v });
              void run(`lock set to ${LOCK_LABELS[v as RoleLock]}`, () => props.client.setRoleLock(props.role.ID, v as RoleLock));
            }}
          />
          <Show when={!mayChange() && !!props.access && !props.readOnlyWhy}>
            <p data-void-type="caption">You can edit this role, but not its team or lock: that also needs the permission to lock roles (role:lock).</p>
          </Show>
          <Show when={busy()}>
            <p data-void-type="caption">Saving...</p>
          </Show>
        </void-stack>
      </void-card-body>
    </void-card>
  );
}
