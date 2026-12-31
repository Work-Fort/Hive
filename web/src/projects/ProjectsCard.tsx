import { For, Show, createSignal, untrack } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import { useBusy } from '../busy';
import type { Agent, HiveClient, Project, Team } from '../api';
import { createReload } from '../reactive';
import { Choice, ConfirmDialog, ErrorAlert, FormDrawer, Text, formatTime } from '../profiles/shared';
import { errorText } from '../profiles/store';
import { createRights } from '../rights';
import { RowMenu } from '../ui';
import { ProjectLeadsDialog } from './ProjectLeadsDialog';

/** Lowercase letters, digits and inner hyphens, as Hive accepts. */
const PROJECT_NAME = /^[a-z0-9]+(-[a-z0-9]+)*$/;

export function validateProjectName(name: string): string {
  if (!name) return 'Required.';
  if (name.length > 64) return 'At most 64 characters.';
  if (!PROJECT_NAME.test(name)) return 'Lowercase letters, digits and inner hyphens only.';
  return '';
}

/** Projects of every team, or of one, with their Leads, and create, edit and delete for those who may. */
export function ProjectsCard(props: {
  client: HiveClient;
  teams: Team[];
  refresh: number;
  /** Shows only this team's projects; empty shows all. */
  teamID?: string;
  /** Agents, to count those working on each project. */
  agents?: Agent[];
}) {
  const projects = createReload(
    () => [props.client, props.refresh],
    async () => ((await props.client.listProjects()) ?? []).sort((a, b) => a.Name.localeCompare(b.Name)),
    [] as Project[],
  );
  const [adding, setAdding] = createSignal(false);
  const [editing, setEditing] = createSignal<Project>();
  const [leading, setLeading] = createSignal<Project>();
  const can = createRights(
    () => ({
      client: props.client,
      teams: [...props.teams.map((t) => t.ID), ...projects.value().map((p) => p.TeamID)],
      refresh: props.refresh,
    }),
    ['agent:manage', 'project:lead:manage'],
  );
  /** The teams the user may create projects in and move them to. */
  const ownTeams = () => props.teams.filter((t) => can('agent:manage', t.ID));
  const [removing, setRemoving] = createSignal<Project>();
  const teamName = (id: string) => props.teams.find((t) => t.ID === id)?.Name ?? id;
  const shown = () => projects.value().filter((p) => !props.teamID || p.TeamID === props.teamID);
  const workers = (p: Project) => (props.agents ?? []).filter((a) => a.Project === p.Name).length;

  const remove = async (p: Project) => {
    await props.client.deleteProject(p.ID);
    toast({ color: 'success', description: `Project ${p.Name} deleted.` });
    void projects.reload();
  };

  return (
    <void-section aria-label="Projects">
      <void-section-head>
        <h2>Projects{props.teamID ? ` of ${teamName(props.teamID)}` : ''}</h2>
        <p>Projects agents work on, each owned by one team. An agent's project scopes the project memory it reads.</p>
        <void-actions>
          <void-button size="sm" variant="filled" disabled={ownTeams().length === 0} ref={on('void-button', { 'void-click': () => setAdding(true) })}>
            Add project
          </void-button>
        </void-actions>
      </void-section-head>
      <ErrorAlert title="Projects could not be loaded" message={projects.error() ? errorText(projects.error()) : ''} />
      <Show when={shown().length > 0} fallback={<p data-void-type="caption">{projects.loading() ? 'Loading projects...' : 'No projects found.'}</p>}>
        <void-table stack="40rem" hoverable aria-label="Projects">
          <table>
            <thead>
              <tr>
                <th data-stack="title">Project</th>
                <th>Team</th>
                <Show when={props.agents}>
                  <th data-align="end">Agents</th>
                </Show>
                <th>Created</th>
                <th data-stack="actions">Actions</th>
              </tr>
            </thead>
            <tbody>
              <For each={shown()}>
                {(p) => (
                  <tr>
                    <td>
                      <strong>{p.Name}</strong>
                      <div data-void-type="caption">
                        <span data-void-type="code">{p.ID}</span>
                      </div>
                    </td>
                    <td>{teamName(p.TeamID)}</td>
                    <Show when={props.agents}>
                      <td data-align="end">{workers(p)}</td>
                    </Show>
                    <td>{formatTime(p.CreatedAt)}</td>
                    <td>
                      <RowMenu
                        label={`More actions for ${p.Name}`}
                        items={[
                          ...(can('agent:manage', p.TeamID) ? [{ value: 'edit', label: 'Edit project' }] : []),
                          { value: 'leads', label: 'Project leads' },
                          ...(can('agent:manage', p.TeamID)
                            ? [{ value: 'delete', label: 'Delete project', destructive: true, separated: true }]
                            : []),
                        ]}
                        onSelect={(v) => (v === 'edit' ? setEditing(p) : v === 'leads' ? setLeading(p) : setRemoving(p))}
                      />
                    </td>
                  </tr>
                )}
              </For>
            </tbody>
          </table>
        </void-table>
      </Show>
      <Show when={adding()}>
        <ProjectEditor
          client={props.client}
          teams={ownTeams()}
          defaultTeam={props.teamID}
          onSaved={() => void projects.reload()}
          onClose={() => setAdding(false)}
        />
      </Show>
      <Show when={editing()} keyed>
        {(p) => (
          <ProjectEditor
            client={props.client}
            project={p}
            // The current team stays listed even if its name could not be read.
            teams={[...(props.teams.some((t) => t.ID === p.TeamID) ? [] : [{ ID: p.TeamID, Name: p.TeamID } as Team]), ...ownTeams()]}
            onSaved={() => void projects.reload()}
            onClose={() => setEditing(undefined)}
          />
        )}
      </Show>
      <Show when={leading()} keyed>
        {(p) => (
          <ProjectLeadsDialog
            client={props.client}
            project={p}
            agents={props.agents ?? []}
            mayManage={can('project:lead:manage', p.TeamID)}
            onClose={() => setLeading(undefined)}
          />
        )}
      </Show>
      <Show when={removing()} keyed>
        {(p) => (
          <ConfirmDialog
            title={`Delete ${p.Name}?`}
            description="Its project memory is deleted too. Hive refuses while an agent works on the project."
            action="Delete project"
            onConfirm={() => remove(p)}
            onClose={() => setRemoving(undefined)}
          />
        )}
      </Show>
    </void-section>
  );
}

/** Creates a project, or renames one and moves it to another team. */
function ProjectEditor(props: {
  client: HiveClient;
  /** The teams to choose from. */
  teams: Team[];
  defaultTeam?: string;
  /** The project to edit; without one, a project is created. */
  project?: Project;
  onSaved: () => void;
  onClose: () => void;
}) {
  const editing = props.project;
  const [name, setName] = createSignal(editing?.Name ?? '');
  const [teamID, setTeamID] = createSignal(
    editing?.TeamID ?? untrack(() => (props.teams.find((t) => t.ID === props.defaultTeam) ?? props.teams[0])?.ID ?? ''),
  );
  const [submitted, setSubmitted] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal('');
  const nameError = () => (submitted() ? validateProjectName(name().trim()) : '');

  const changes = () => ({
    ...(name().trim() !== editing?.Name ? { name: name().trim() } : {}),
    ...(teamID() !== editing?.TeamID ? { team_id: teamID() } : {}),
  });

  const save = async () => {
    setSubmitted(true);
    setFailure('');
    const n = name().trim();
    if (validateProjectName(n) || !teamID()) return;
    setBusy(true);
    try {
      if (editing) await props.client.updateProject(editing.ID, changes());
      else await props.client.createProject({ name: n, team_id: teamID() });
      toast({ color: 'success', description: `Project ${n} ${editing ? 'saved' : 'added'}.` });
      props.onSaved();
      props.onClose();
    } catch (err) {
      setFailure(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <FormDrawer
      title={editing ? 'Edit project' : 'Add project'}
      description={editing ? undefined : 'Agents of the team can then be set to work on it and share its memory.'}
      busy={busy()}
      submitLabel={editing ? 'Save' : 'Add project'}
      submitDisabled={!!editing && Object.keys(changes()).length === 0}
      onSubmit={() => void save()}
      onClose={props.onClose}
    >
      <ErrorAlert title="Not saved" message={failure()} />
      <Text label="Name" required value={name()} error={nameError()} placeholder="sharkfin" onChange={setName} />
      <Choice
        label={editing ? 'Move to team' : 'Team'}
        required
        value={teamID()}
        groups={[{ options: props.teams.map((t) => ({ value: t.ID, label: t.Name })) }]}
        onChange={setTeamID}
      />
    </FormDrawer>
  );
}

/** Sets or clears the project an agent works on. */
export function AgentProjectDialog(props: {
  client: HiveClient;
  agent: Agent;
  teams: Team[];
  onSaved: (agent: Agent) => void;
  onClose: () => void;
}) {
  useBusy();
  const projects = createReload(
    () => props.client,
    async () => ((await props.client.listProjects()) ?? []).sort((a, b) => a.Name.localeCompare(b.Name)),
    [] as Project[],
  );
  const [project, setProject] = createSignal(props.agent.Project ?? '');
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal('');
  const teamName = (id: string) => props.teams.find((t) => t.ID === id)?.Name ?? id;
  const name = () => props.agent.Name || props.agent.ID;

  const options = () => {
    const known = projects.value().map((p) => ({ value: p.Name, label: `${p.Name} (${teamName(p.TeamID)})` }));
    // Keep a project the list does not hold, such as one of a team the caller cannot read.
    const current = props.agent.Project;
    if (current && !known.some((o) => o.value === current)) known.unshift({ value: current, label: current });
    return [{ value: '', label: 'No project' }, ...known];
  };

  const save = async () => {
    setBusy(true);
    setFailure('');
    const a = props.agent;
    try {
      const updated = await props.client.updateAgent(a.ID, {
        name: a.Name,
        team_id: a.TeamID,
        // Replaced on every update: keep them as they are.
        model: a.Model ?? '',
        runtime: a.Runtime ?? '',
        project: project(),
      });
      toast({ color: 'success', description: project() ? `${name()} now works on ${project()}.` : `${name()} has no project now.` });
      props.onSaved(updated ?? { ...a, Project: project() || undefined });
      props.onClose();
    } catch (err) {
      setFailure(errorText(err));
      setBusy(false);
    }
  };

  return (
    <void-dialog open size="sm" ref={on('void-dialog', { 'void-close': (ev) => (busy() ? ev.preventDefault() : props.onClose()) })}>
      <void-dialog-title>Project of {name()}</void-dialog-title>
      <void-dialog-description>The agent reads the project's memory. Setting it needs agent:manage on the project's team.</void-dialog-description>
      <void-dialog-body>
        <void-stack gap="inside">
          <ErrorAlert title="Projects could not be loaded" message={projects.error() ? errorText(projects.error()) : ''} />
          <ErrorAlert title="Nothing was changed" message={failure()} />
          <Choice label="Project" value={project()} groups={[{ options: options() }]} onChange={setProject} />
        </void-stack>
      </void-dialog-body>
      <void-dialog-actions>
        <void-button disabled={busy()} ref={on('void-button', { 'void-click': () => props.onClose() })}>
          Cancel
        </void-button>
        <void-button variant="filled" disabled={busy()} ref={on('void-button', { 'void-click': () => void save() })}>
          {busy() ? 'Saving...' : 'Save'}
        </void-button>
      </void-dialog-actions>
    </void-dialog>
  );
}
