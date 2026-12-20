import { For, Show, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import type { Agent, HiveClient, Role, RoleLock, Team } from '../api';
import { ProjectsCard } from '../projects/ProjectsCard';
import { EditorTarget, ProfileEditor } from '../profiles/ProfileEditor';
import { ConfirmDialog, ErrorAlert, PermissionNotice } from '../profiles/shared';
import { errorText } from '../profiles/store';
import { EXEMPT_HELP, LOCK_HELP, LOCK_LABELS, lockOf } from '../roles/access';
import type { ProfilesStore, TeamRow } from '../profiles/store';
import { SettingsSummary } from '../profiles/TeamsView';
import { createReload } from '../reactive';
import { RowMenu } from '../ui';

/** Teams with their default profile and their projects, in one place. */
export function TeamsDomain(props: {
  client: HiveClient;
  store: ProfilesStore;
  teams: Team[];
  /** Why Hive refused the team list, or '' when it was listed. */
  teamsDenied?: string;
  agents: Agent[];
  roles?: Role[];
  /** Called after a lock changed, to reload teams and roles. */
  onRolesChanged?: () => void;
  refresh: number;
  onShowAgents: (teamID: string) => void;
}) {
  const { store } = props;
  const [focus, setFocus] = createSignal('');
  const [editing, setEditing] = createSignal<EditorTarget>();
  const [removing, setRemoving] = createSignal<TeamRow>();

  /** Every team known: listed ones, and those the profile store derived from agents. */
  const rows = () => {
    const byID = new Map(store.state.teams.map((r) => [r.team.ID, r]));
    const listed = props.teams.map((t) => byID.get(t.ID) ?? { team: t, editable: false });
    const extra = store.state.teams.filter((r) => !props.teams.some((t) => t.ID === r.team.ID));
    return [...listed, ...extra];
  };
  const members = (id: string) => store.state.agents.filter((r) => r.agent.TeamID === id);
  const followers = (row: TeamRow) =>
    members(row.team.ID).filter((r) => !r.profile?.profile?.account || !r.profile.profile.model).length;
  const teamList = () => rows().map((r) => ({ ...r.team, CreatedAt: '', UpdatedAt: '' }) as Team);

  const remove = async (row: TeamRow, apply: boolean) => {
    await store.client().deleteTeamProfile(row.team.ID, apply);
    toast({ color: 'success', description: `${row.team.Name} default removed.` });
    void store.load();
  };

  return (
    <>
      <void-page-head>
        <span data-void-type="label">Fleet</span>
        <h1>Teams</h1>
        <p>Each team's default model and account, and the projects it owns. Agents without a profile of their own follow their team's default.</p>
      </void-page-head>

      <void-section aria-label="Teams">
        <void-section-head>
          <h2>Teams</h2>
          <p>Select a team to show only its projects.</p>
        </void-section-head>
        <Show when={props.teamsDenied}>
          <PermissionNotice
            what="the team list"
            capability="team:read"
            instead="Only the teams of the agents you can read are shown, by ID."
            detail={props.teamsDenied}
          />
        </Show>
        <Show
          when={rows().length > 0}
          fallback={
            <void-empty size="sm">
              <h3>No teams</h3>
              <p>{props.teamsDenied ? 'None of the agents you can read belong to a team.' : 'Teams appear here once one exists.'}</p>
            </void-empty>
          }
        >
          <void-table stack="48rem" hoverable aria-label="Team defaults">
            <table>
              <thead>
                <tr>
                  <th data-stack="title">Team</th>
                  <th data-align="end">Agents</th>
                  <th>Default model / account</th>
                  <th>Settings</th>
                  <th>Following default</th>
                  <th data-stack="actions">Actions</th>
                </tr>
              </thead>
              <tbody>
                <For each={rows()}>
                  {(row) => {
                    const spec = () => row.profile?.profile;
                    return (
                      <tr
                        data-inspectable=""
                        aria-current={focus() === row.team.ID ? 'true' : undefined}
                        onClick={(ev) => {
                          if ((ev.target as Element).closest('void-button, void-dropdown-menu')) return;
                          setFocus((f) => (f === row.team.ID ? '' : row.team.ID));
                        }}
                      >
                        <td>
                          <strong>{row.team.Name}</strong>
                          <div data-void-type="caption">
                            <span data-void-type="code">{row.team.ID}</span>
                          </div>
                        </td>
                        <td data-align="end">{members(row.team.ID).length}</td>
                        <td>
                          <Show when={!row.error} fallback={<void-state color="error">{row.error}</void-state>}>
                            <Show when={spec()} fallback={<span data-void-type="caption">Not set</span>}>
                              <span data-void-type="code">{spec()!.model ?? '—'}</span>
                              <div data-void-type="caption">
                                {spec()!.account ?? 'No account'}
                                {spec()!.preset ? ` · preset ${spec()!.preset}` : ''}
                              </div>
                            </Show>
                          </Show>
                        </td>
                        <td>
                          <SettingsSummary settings={spec()?.settings} />
                        </td>
                        <td>{spec() ? `${followers(row)} of ${members(row.team.ID).length}` : '—'}</td>
                        <td>
                          <void-actions>
                            <void-button
                              variant="ghost"
                              size="sm"
                              aria-label={`Edit ${row.team.Name} default`}
                              disabled={!row.editable || !row.profile}
                              ref={on('void-button', { 'void-click': () => setEditing({ type: 'team', row }) })}
                            >
                              {spec() ? 'Edit default' : 'Set default'}
                            </void-button>
                            <RowMenu
                              label={`More actions for ${row.team.Name}`}
                              items={[
                                { value: 'agents', label: 'View agents' },
                                ...(row.editable && spec() ? [{ value: 'remove', label: 'Remove default', destructive: true, separated: true }] : []),
                              ]}
                              onSelect={(v) => (v === 'agents' ? props.onShowAgents(row.team.ID) : setRemoving(row))}
                            />
                          </void-actions>
                        </td>
                      </tr>
                    );
                  }}
                </For>
              </tbody>
            </table>
          </void-table>
        </Show>
      </void-section>

      <RoleLocks
        client={props.client}
        teams={props.teams}
        roles={props.roles ?? []}
        refresh={props.refresh}
        onChanged={() => props.onRolesChanged?.()}
      />

      <ProjectsCard client={props.client} teams={teamList()} refresh={props.refresh} teamID={focus()} agents={props.agents} />

      <Show when={editing()} keyed>
        {(target) => <ProfileEditor store={store} target={target} onClose={() => setEditing(undefined)} />}
      </Show>
      <Show when={removing()} keyed>
        {(row) => (
          <ConfirmDialog
            title={`Remove the ${row.team.Name} default?`}
            description={`${followers(row)} of its agents rely on this default and may be left without an account or model.`}
            action="Remove default"
            offerApply
            onConfirm={(apply) => remove(row, apply)}
            onClose={() => setRemoving(undefined)}
          />
        )}
      </Show>
    </>
  );
}

/** Locks a team's roles as a whole, or sets the lock of each role it owns. */
function RoleLocks(props: { client: HiveClient; teams: Team[]; roles: Role[]; refresh: number; onChanged: () => void }) {
  const [error, setError] = createSignal('');
  const [busy, setBusy] = createSignal('');
  const owned = (t: Team) => props.roles.filter((r) => r.owner_team_id === t.ID && !r.builtin);
  const may = createReload(
    () => [props.client, props.teams, props.refresh],
    async () => {
      const out = new Map<string, boolean>();
      await Promise.all(props.teams.map(async (t) => out.set(t.ID, await props.client.can('role:lock', t.ID).catch(() => false))));
      return out;
    },
    new Map<string, boolean>(),
  );
  const run = async (key: string, what: string, change: () => Promise<unknown>) => {
    setBusy(key);
    setError('');
    try {
      await change();
      toast({ color: 'success', description: what });
      props.onChanged();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy('');
    }
  };
  const setAll = (t: Team, lock: RoleLock) =>
    run(t.ID, `${t.Name}: all ${owned(t).length} roles set to ${LOCK_LABELS[lock]}.`, async () => {
      for (const r of owned(t)) if (lockOf(r) !== lock) await props.client.setRoleLock(r.ID, lock);
    });

  return (
    <void-section aria-label="Role locks">
      <void-section-head>
        <h2>Role locks</h2>
        <p>{LOCK_HELP} {EXEMPT_HELP}</p>
      </void-section-head>
      <ErrorAlert title="Nothing was changed" message={error()} />
      <Show when={props.teams.length > 0} fallback={<p data-void-type="caption">No teams to show.</p>}>
        <void-table stack="48rem" aria-label="Role locks by team">
          <table>
            <thead>
              <tr>
                <th data-stack="title">Team</th>
                <th data-align="end">Roles</th>
                <th>Lock the team's roles</th>
                <th>All roles of the team</th>
              </tr>
            </thead>
            <tbody>
              <For each={props.teams}>
                {(t) => {
                  const allowed = () => may.value().get(t.ID) === true;
                  return (
                    <tr data-team-lock={t.ID}>
                      <td><strong>{t.Name}</strong></td>
                      <td data-align="end">{owned(t).length}</td>
                      <td>
                        <void-switch
                          size="sm"
                          aria-label={`${t.Name} roles locked`}
                          checked={!!t.roles_locked}
                          disabled={!allowed() || busy() === t.ID}
                          ref={on('void-switch', {
                            'void-change': (ev) => {
                              const next = !!(ev.target as HTMLInputElement & { checked: boolean }).checked;
                              if (next === !!t.roles_locked) return;
                              void run(t.ID, `${t.Name}: roles ${next ? 'locked' : 'unlocked'}.`, () => props.client.setTeamRolesLocked(t.ID, next));
                            },
                          })}
                        />
                        <div data-void-type="caption">
                          {allowed() ? (t.roles_locked ? 'Locked, except roles set to Unlocked.' : 'Roles follow the team: not locked.') : 'You lack role:lock for this team.'}
                        </div>
                      </td>
                      <td>
                        <void-actions>
                          <For each={Object.keys(LOCK_LABELS) as RoleLock[]}>
                            {(k) => (
                              <void-button
                                size="sm"
                                variant="ghost"
                                aria-label={`Set all ${t.Name} roles to ${LOCK_LABELS[k]}`}
                                disabled={!allowed() || owned(t).length === 0 || busy() === t.ID}
                                ref={on('void-button', { 'void-click': () => void setAll(t, k) })}
                              >
                                {LOCK_LABELS[k]}
                              </void-button>
                            )}
                          </For>
                        </void-actions>
                      </td>
                    </tr>
                  );
                }}
              </For>
            </tbody>
          </table>
        </void-table>
      </Show>
    </void-section>
  );
}
