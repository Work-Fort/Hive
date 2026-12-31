import { For, Show, createEffect, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import type { Agent, HiveClient, Role, RoleLock, Team } from '../api';
import { ProjectsCard } from '../projects/ProjectsCard';
import { EditorTarget, ProfileEditor } from '../profiles/ProfileEditor';
import { ConfirmDialog, ErrorAlert, ListProblem, ListProblemNotice, PermissionNotice } from '../profiles/shared';
import { errorText } from '../profiles/store';
import { EXEMPT_HELP, LOCK_HELP, LOCK_LABELS, lockOf } from '../roles/access';
import type { ProfilesStore, TeamRow } from '../profiles/store';
import { SettingsSummary } from '../profiles/TeamsView';
import { StopDialog } from '../pause/controls';
import { isStop, ownPause, stopTeam } from '../pause/model';
import type { PauseStore } from '../pause/store';
import { createReload } from '../reactive';
import { createRights } from '../rights';
import { type MenuItem, RowMenu, plural } from '../ui';
import { CreateTeamDrawer } from './CreateTeamDrawer';
import { TeamDetailsDialog, teamLabel } from './TeamDetailsDialog';

/** Teams with their default profile and their projects, in one place. */
export function TeamsDomain(props: {
  client: HiveClient;
  store: ProfilesStore;
  pauses: PauseStore;
  teams: Team[];
  /** Why Hive refused the team list, or '' when it was listed. */
  teamsDenied?: string;
  /** Why the team list could not be read (refused or failed). */
  teamsProblem?: ListProblem;
  agents: Agent[];
  /** Why the agent list could not be read; agent counts are then unknown. */
  agentsProblem?: ListProblem;
  roles?: Role[];
  /** Called after a lock changed, to reload teams and roles. */
  onRolesChanged?: () => void;
  /** Called after a team's details changed, to reload the team list. */
  onTeamsChanged?: () => void;
  refresh: number;
  onShowAgents: (teamID: string) => void;
}) {
  const { store } = props;
  const [focus, setFocus] = createSignal('');
  const [editing, setEditing] = createSignal<EditorTarget>();
  const [removing, setRemoving] = createSignal<TeamRow>();
  const [stopping, setStopping] = createSignal<TeamRow>();
  const [renaming, setRenaming] = createSignal<Team>();
  const [creating, setCreating] = createSignal(false);
  const [deleting, setDeleting] = createSignal<Team>();
  const can = createRights(() => ({ client: props.client, teams: props.teams.map((t) => t.ID), refresh: props.refresh }), ['team:manage']);
  const listedTeam = (id: string) => props.teams.find((t) => t.ID === id);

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

  const removeTeam = async (t: Team) => {
    await props.client.deleteTeam(t.ID);
    toast({ color: 'success', description: `${t.Name} deleted.` });
    if (focus() === t.ID) setFocus('');
    props.onTeamsChanged?.();
    void store.load();
  };

  const menuFor = (row: TeamRow): MenuItem[] => {
    const { ID } = row.team;
    const listed = !!listedTeam(ID);
    const mayPause = props.pauses.mayTeam(ID);
    const pause = ownPause(props.pauses.snapshot().teams, ID);
    const destructive: MenuItem[] = [
      ...(mayPause && !isStop(pause) ? [{ value: 'stop', label: 'Stop team' }] : []),
      ...(row.editable && row.profile?.profile ? [{ value: 'remove', label: 'Remove default' }] : []),
      ...(can('team:manage', ID) && listed ? [{ value: 'delete', label: 'Delete team' }] : []),
    ].map((item, i) => ({ ...item, destructive: true, separated: i === 0 }));
    return [
      { value: 'agents', label: 'View agents' },
      ...(listed ? [can('team:manage', ID) ? { value: 'details', label: 'Edit team details' } : { value: 'members', label: 'Members' }] : []),
      ...(mayPause ? [pause ? { value: 'resume', label: 'Resume team' } : { value: 'pause', label: 'Pause team' }] : []),
      ...destructive,
    ];
  };
  const onMenu = (row: TeamRow, value: string) => {
    const { ID } = row.team;
    if (value === 'agents') props.onShowAgents(ID);
    else if (value === 'details' || value === 'members') setRenaming(listedTeam(ID));
    else if (value === 'pause') void props.pauses.pause({ team_ids: [ID] });
    else if (value === 'resume') void props.pauses.resume([{ team_ids: [ID] }]);
    else if (value === 'stop') setStopping(row);
    else if (value === 'delete') setDeleting(listedTeam(ID));
    else if (value === 'remove') setRemoving(row);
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
          <Show when={can('team:manage')}>
            <void-actions>
              <void-button size="sm" variant="filled" ref={on('void-button', { 'void-click': () => setCreating(true) })}>
                New team
              </void-button>
            </void-actions>
          </Show>
        </void-section-head>
        <Show when={props.teamsDenied}>
          <PermissionNotice
            what="the team list"
            capability="team:read"
            instead={props.agentsProblem ? undefined : 'Only the teams of the agents you can read are shown, by ID.'}
            detail={props.teamsDenied}
          />
        </Show>
        <Show when={props.teamsProblem && !props.teamsProblem.denied}>
          <ListProblemNotice problem={props.teamsProblem} what="the team list" capability="team:read" />
        </Show>
        <ListProblemNotice
          problem={props.agentsProblem}
          what="the agent list"
          capability="agent:read"
          instead="Agent counts are not shown."
        />
        <Show
          when={rows().length > 0}
          fallback={
            // A team list that could not be read is not an empty one.
            <Show when={!(props.teamsProblem && (!props.teamsProblem.denied || props.agentsProblem))}>
              <void-empty size="sm">
                <h3>No teams</h3>
                <p>{props.teamsDenied ? 'None of the agents you can read belong to a team.' : 'Teams appear here once one exists.'}</p>
              </void-empty>
            </Show>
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
                    /** The listed team has the details; a team only known from its agents has a name. */
                    const team = (): Pick<Team, 'Name' | 'DisplayName' | 'Slug' | 'SharkfinHandle'> => listedTeam(row.team.ID) ?? row.team;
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
                          <strong>{teamLabel(team())}</strong>
                          <div data-void-type="caption" data-team-details="">
                            <Show when={teamLabel(team()) !== team().Name}>
                              <span>{team().Name} · </span>
                            </Show>
                            <span data-void-type="code" title={team().Slug ? 'Slug' : 'ID'}>
                              {team().Slug || row.team.ID}
                            </span>
                            <Show when={team().SharkfinHandle}>
                              <span> · @{team().SharkfinHandle}</span>
                            </Show>
                          </div>
                        </td>
                        <td data-align="end">{props.agentsProblem ? '—' : members(row.team.ID).length}</td>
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
                        <td>
                          <Show when={spec()} fallback={<span data-void-type="caption">Not set</span>}>
                            {props.agentsProblem ? '—' : `${followers(row)} of ${members(row.team.ID).length}`}
                          </Show>
                        </td>
                        <td>
                          <void-actions>
                            <void-button
                              variant="outline"
                              size="sm"
                              aria-label={`Edit ${row.team.Name} default`}
                              disabled={!row.editable || !row.profile}
                              ref={on('void-button', { 'void-click': () => setEditing({ type: 'team', row }) })}
                            >
                              {spec() ? 'Edit default' : 'Set default'}
                            </void-button>
                            <RowMenu
                              label={`More actions for ${row.team.Name}`}
                              items={menuFor(row)}
                              onSelect={(v) => onMenu(row, v)}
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
        teamsUnread={!!props.teamsProblem}
        roles={props.roles ?? []}
        refresh={props.refresh}
        onChanged={() => props.onRolesChanged?.()}
      />

      <ProjectsCard client={props.client} teams={teamList()} refresh={props.refresh} teamID={focus()} agents={props.agents} />

      <Show when={editing()} keyed>
        {(target) => <ProfileEditor store={store} target={target} onClose={() => setEditing(undefined)} />}
      </Show>
      <Show when={renaming()} keyed>
        {(team) => (
          <TeamDetailsDialog
            client={props.client}
            team={team}
            mayManage={can('team:manage', team.ID)}
            onSaved={() => props.onTeamsChanged?.()}
            onClose={() => setRenaming(undefined)}
          />
        )}
      </Show>
      <Show when={creating()}>
        <CreateTeamDrawer
          client={props.client}
          onSaved={() => {
            props.onTeamsChanged?.();
            void store.load();
          }}
          onClose={() => setCreating(false)}
        />
      </Show>
      <Show when={stopping()} keyed>
        {(row) => <StopDialog pauses={props.pauses} request={stopTeam(row.team)} onClose={() => setStopping(undefined)} />}
      </Show>
      <Show when={deleting()} keyed>
        {(team) => (
          <ConfirmDialog
            title={`Delete ${team.Name}?`}
            description="Delete this team? This hides the team from the directory."
            action="Delete team"
            onConfirm={() => removeTeam(team)}
            onClose={() => setDeleting(undefined)}
          />
        )}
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
function RoleLocks(props: {
  client: HiveClient;
  teams: Team[];
  /** Whether the team list could not be read, so that no teams is not an empty list. */
  teamsUnread?: boolean;
  roles: Role[];
  refresh: number;
  onChanged: () => void;
}) {
  const [error, setError] = createSignal('');
  const [busy, setBusy] = createSignal('');
  const owned = (t: Team) => props.roles.filter((r) => r.owner_team_id === t.ID && !r.builtin);
  const may = createReload(
    () => [props.client, props.teams, props.refresh],
    async () => {
      const out = new Map<string, { team: boolean; roles: boolean }>();
      const can = (cap: string, id: string) => props.client.can(cap, id).catch(() => false);
      await Promise.all(
        props.teams.map(async (t) => {
          const [lock, manage, write] = await Promise.all([can('role:lock', t.ID), can('team:manage', t.ID), can('role:write', t.ID)]);
          out.set(t.ID, { team: lock && manage, roles: lock && write });
        }),
      );
      return out;
    },
    new Map<string, { team: boolean; roles: boolean }>(),
  );
  /** The switches' new positions until the teams are read again; a refused one goes back. */
  const [pending, setPending] = createSignal<Record<string, boolean>>({});
  createEffect(
    () => props.teams,
    () => {
      setPending({});
    },
  );
  const [confirming, setConfirming] = createSignal<{ team: Team; lock: RoleLock }>();
  const run = async (key: string, what: string, change: () => Promise<unknown>) => {
    setBusy(key);
    setError('');
    try {
      await change();
      toast({ color: 'success', description: what });
      props.onChanged();
    } catch (err) {
      setError(errorText(err));
      setPending({});
    } finally {
      setBusy('');
    }
  };
  const toChange = (t: Team, lock: RoleLock) => owned(t).filter((r) => lockOf(r) !== lock);
  /** Changes one role after the other. A failure says how many were changed before it. */
  const setAll = async (t: Team, lock: RoleLock) => {
    const roles = toChange(t, lock);
    let done = 0;
    try {
      for (const r of roles) {
        await props.client.setRoleLock(r.ID, lock);
        done++;
      }
      toast({ color: 'success', description: `${t.Name}: ${plural(done, 'role')} set to "${LOCK_LABELS[lock]}".` });
    } catch (err) {
      throw new Error(`${done} of ${plural(roles.length, 'role')} changed before this failed. ${errorText(err)}`);
    } finally {
      if (done > 0) props.onChanged();
    }
  };

  return (
    <void-section aria-label="Role locks">
      <void-section-head>
        <h2>Role locks</h2>
        <p>{LOCK_HELP} {EXEMPT_HELP}</p>
      </void-section-head>
      <ErrorAlert title="Nothing was changed" message={error()} />
      <Show when={props.teams.length > 0} fallback={
          <p data-void-type="caption">{props.teamsUnread ? 'The team list could not be read, so no team locks are shown.' : 'No teams to show.'}</p>
        }>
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
                  const mayLockTeam = () => may.value().get(t.ID)?.team === true;
                  const mayLockRoles = () => may.value().get(t.ID)?.roles === true;
                  return (
                    <tr data-team-lock={t.ID}>
                      <td><strong>{t.Name}</strong></td>
                      <td data-align="end">{owned(t).length}</td>
                      <td>
                        <void-switch
                          size="sm"
                          aria-label={`${t.Name} roles locked`}
                          checked={pending()[t.ID] ?? !!t.roles_locked}
                          disabled={!mayLockTeam() || busy() === t.ID}
                          ref={on('void-switch', {
                            'void-change': (ev) => {
                              const next = !!(ev.target as HTMLInputElement & { checked: boolean }).checked;
                              if (next === !!t.roles_locked) return;
                              setPending({ ...pending(), [t.ID]: next });
                              void run(t.ID, `${t.Name}: roles ${next ? 'locked' : 'unlocked'}.`, () => props.client.setTeamRolesLocked(t.ID, next));
                            },
                          })}
                        />
                        <div data-void-type="caption">
                          {t.roles_locked ? 'Locked, except roles set to "Unlocked".' : 'Not locked, except roles set to "Locked".'}
                          {mayLockTeam() ? '' : " You don't have permission to change this."}
                        </div>
                      </td>
                      <td>
                        <void-actions>
                          <For each={Object.keys(LOCK_LABELS) as RoleLock[]}>
                            {(k) => (
                              <void-button
                                size="sm"
                                variant="outline"
                                aria-label={`Set all ${t.Name} roles to ${LOCK_LABELS[k]}`}
                                disabled={!mayLockRoles() || toChange(t, k).length === 0}
                                ref={on('void-button', { 'void-click': () => setConfirming({ team: t, lock: k }) })}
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
      <Show when={confirming()} keyed>
        {(c) => (
          <ConfirmDialog
            title={`Set ${plural(toChange(c.team, c.lock).length, 'role')} of ${c.team.Name} to "${LOCK_LABELS[c.lock]}"?`}
            description="This replaces the lock setting of each of these roles."
            action="Change the roles"
            failure="Not all roles were changed"
            onConfirm={() => setAll(c.team, c.lock)}
            onClose={() => setConfirming(undefined)}
          />
        )}
      </Show>
    </void-section>
  );
}
