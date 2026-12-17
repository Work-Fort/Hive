import { For, Show, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import { EditorTarget, ProfileEditor } from './ProfileEditor';
import { formatSetting } from './model';
import { ConfirmDialog } from './shared';
import type { ProfilesStore, TeamRow } from './store';

export function TeamsView(props: { store: ProfilesStore }) {
  const { store } = props;
  const [editing, setEditing] = createSignal<EditorTarget>();
  const [removing, setRemoving] = createSignal<TeamRow>();

  const members = (row: TeamRow) => store.state.agents.filter((r) => r.agent.TeamID === row.team.ID);
  const followers = (row: TeamRow) =>
    members(row).filter((r) => !r.profile?.profile?.account || !r.profile.profile.model).length;

  const remove = async (row: TeamRow, apply: boolean) => {
    await store.client().deleteTeamProfile(row.team.ID, apply);
    toast({ color: 'success', description: `${row.team.Name} default removed.` });
    void store.load();
  };

  return (
    <void-section>
      <void-section-head>
        <h2>Team defaults</h2>
        <p>The fallback for agents that do not set their own account or model.</p>
      </void-section-head>
      <Show
        when={store.state.teams.length > 0}
        fallback={
          <void-empty bordered size="sm">
            <h3>No teams</h3>
            <p>Team defaults appear here once a team exists.</p>
          </void-empty>
        }
      >
        <void-table stack="" hoverable aria-label="Team defaults">
          <table>
            <thead>
              <tr>
                <th data-stack="title">Team</th>
                <th>Account</th>
                <th>Model</th>
                <th>Settings</th>
                <th>Agents using it</th>
                <th data-stack="actions">Actions</th>
              </tr>
            </thead>
            <tbody>
              <For each={store.state.teams}>
                {(row) => {
                  const spec = () => row.profile?.profile;
                  return (
                    <tr>
                      <td>
                        <strong>{row.team.Name}</strong>
                      </td>
                      <td>
                        <Show when={!row.error} fallback={<void-state color="error">{row.error}</void-state>}>
                          {spec()?.account ?? <void-state>Not set</void-state>}
                        </Show>
                      </td>
                      <td>
                        <span data-void-type="code">{spec()?.model ?? '-'}</span>
                        <Show when={spec()?.preset}>
                          <div data-void-type="caption">Preset {spec()!.preset}</div>
                        </Show>
                      </td>
                      <td>
                        <SettingsSummary settings={spec()?.settings} />
                      </td>
                      <td>{spec() ? `${followers(row)} of ${members(row).length}` : '-'}</td>
                      <td>
                        <void-actions>
                          <void-button
                            variant="ghost"
                            size="sm"
                            aria-label={`Edit ${row.team.Name} default`}
                            disabled={!row.editable || !row.profile}
                            ref={on('void-button', { 'void-click': () => setEditing({ type: 'team', row }) })}
                          >
                            {spec() ? 'Edit' : 'Set default'}
                          </void-button>
                          <Show when={row.editable && spec()}>
                            <void-button
                              variant="ghost"
                              size="sm"
                              aria-label={`Remove ${row.team.Name} default`}
                              ref={on('void-button', { 'void-click': () => setRemoving(row) })}
                            >
                              Remove
                            </void-button>
                          </Show>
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
    </void-section>
  );
}

export function SettingsSummary(props: { settings?: Record<string, unknown> }) {
  const text = () =>
    Object.entries(props.settings ?? {})
      .map(([k, v]) => `${k}: ${formatSetting(v)}`)
      .join(', ');
  return <span data-void-type="caption">{text() || '-'}</span>;
}
