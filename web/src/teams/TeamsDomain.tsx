import { For, Show, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import type { Agent, HiveClient, Team } from '../api';
import { ProjectsCard } from '../projects/ProjectsCard';
import { EditorTarget, ProfileEditor } from '../profiles/ProfileEditor';
import { ConfirmDialog, PermissionNotice } from '../profiles/shared';
import type { ProfilesStore, TeamRow } from '../profiles/store';
import { SettingsSummary } from '../profiles/TeamsView';
import { RowMenu } from '../ui';

/** Teams with their default profile and their projects, in one place. */
export function TeamsDomain(props: {
  client: HiveClient;
  store: ProfilesStore;
  teams: Team[];
  /** Why Hive refused the team list, or '' when it was listed. */
  teamsDenied?: string;
  agents: Agent[];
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
