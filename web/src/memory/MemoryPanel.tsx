import { Match, Show, Switch, createSignal } from 'solid-js';
import { on } from '../events';
import type { Agent, HiveClient, Project, Team } from '../api';
import { createReload } from '../reactive';
import { Choice, ErrorAlert, PermissionNotice } from '../profiles/shared';
import { errorText } from '../profiles/store';
import { MEMORY_READ, MemoryFocus, MemoryLevel, MemoryList } from './MemoryList';

/** Memory of the organization, a team, a project or an agent. */
export function MemoryPanel(props: {
  client: HiveClient;
  teams: Team[];
  /** Why Hive refused the team list, or '' when it was listed. */
  teamsDenied?: string;
  agents: Agent[];
  /** Reloads whenever this changes. */
  refresh: number;
  /** Shows this document, with its level and owner, whenever it changes. */
  focus?: MemoryFocus;
}) {
  const focusOwner = (lvl: MemoryLevel, prev?: string) =>
    props.focus?.level === lvl ? props.focus.ownerID : (prev ?? '');
  const [level, setLevel] = createSignal<MemoryLevel>((prev) => props.focus?.level ?? prev ?? 'org');
  const [teamID, setTeamID] = createSignal<string>((prev) => focusOwner('team', prev));
  const [projectID, setProjectID] = createSignal<string>((prev) => focusOwner('project', prev));
  const [agentID, setAgentID] = createSignal<string>((prev) => focusOwner('agent', prev));
  /** The focused document when it belongs to this list. */
  const openIn = (lvl: MemoryLevel, ownerID: string) => {
    const f = props.focus;
    return f && f.level === lvl && (lvl === 'org' || f.ownerID === ownerID) ? f : undefined;
  };
  const projects = createReload(
    () => [props.client, props.refresh],
    async () => (await props.client.listProjects()) ?? [],
    [] as Project[],
  );

  // A chosen ID that no longer exists falls back to the first one.
  const pick = <T extends { ID: string }>(items: T[], id: string) => items.find((i) => i.ID === id) ?? items[0];
  /** Listed teams or, when listing is refused, the teams of the agents shown (a Team Lead's own team), by ID. */
  const teams = (): Pick<Team, 'ID' | 'Name'>[] =>
    props.teams.length > 0 || !props.teamsDenied
      ? props.teams
      : [...new Set(props.agents.map((a) => a.TeamID).filter(Boolean))].map((id) => ({ ID: id, Name: id }));
  const team = () => pick(teams(), teamID());
  const project = () => pick(projects.value(), projectID());
  const agent = () => pick(props.agents, agentID());
  const teamName = (id: string) => props.teams.find((t) => t.ID === id)?.Name ?? id;

  return (
    <>
      <void-page-head>
        <span data-void-type="label">Fleet</span>
        <h1>Memory</h1>
        <p>Shared Markdown memory, from the whole organization down to one agent. Agents read every level that applies to them.</p>
      </void-page-head>
      <void-toolbar>
        <void-segmented-control
          aria-label="Memory level"
          value={level()}
          ref={on('void-segmented-control', { 'void-change': (ev) => setLevel(ev.detail.value as MemoryLevel) })}
        >
          <void-segmented-control-item value="org">Org</void-segmented-control-item>
          <void-segmented-control-item value="team">Team</void-segmented-control-item>
          <void-segmented-control-item value="project">Project</void-segmented-control-item>
          <void-segmented-control-item value="agent">Agent</void-segmented-control-item>
        </void-segmented-control>
      </void-toolbar>
      <Switch>
        <Match when={level() === 'org'}>
          <MemoryList client={props.client} scope={{ level: 'org', id: '', label: '' }} refresh={props.refresh} open={openIn('org', '')} />
        </Match>
        <Match when={level() === 'team'}>
          <Show when={props.teamsDenied}>
            <PermissionNotice
              what="the team list"
              capability="team:read"
              instead={
                teams().length > 0
                  ? 'Only the teams of the agents you can read are offered, by ID.'
                  : 'No team can be offered.'
              }
              detail={props.teamsDenied}
            />
          </Show>
          <Show when={team()} keyed fallback={<Show when={!props.teamsDenied}><p>No teams found.</p></Show>}>
            {(t) => (
              <void-stack gap="section">
                <void-toolbar>
                <Choice
                  label="Team"
                  value={t.ID}
                  groups={[{ options: teams().map((x) => ({ value: x.ID, label: x.Name })) }]}
                  onChange={setTeamID}
                />
                </void-toolbar>
                <MemoryList
                  client={props.client}
                  scope={{ level: 'team', id: t.ID, label: t.Name }}
                  refresh={props.refresh}
                  open={openIn('team', t.ID)}
                />
              </void-stack>
            )}
          </Show>
        </Match>
        <Match when={level() === 'project'}>
          <ErrorAlert title="Projects could not be loaded" message={projects.error() ? errorText(projects.error()) : ''} />
          <Show
            when={project()}
            keyed
            fallback={
              <p>
                {projects.loading()
                  ? 'Loading projects...'
                  : `No projects found. Only projects of teams whose memory you may read are listed: that needs ${MEMORY_READ.project}.`}
              </p>
            }
          >
            {(p) => (
              <void-stack gap="section">
                <void-toolbar>
                <Choice
                  label="Project"
                  value={p.ID}
                  helper={`Team: ${teamName(p.TeamID)}`}
                  groups={[
                    {
                      options: projects.value().map((x) => ({ value: x.ID, label: `${x.Name} (${teamName(x.TeamID)})` })),
                    },
                  ]}
                  onChange={setProjectID}
                />
                </void-toolbar>
                <MemoryList
                  client={props.client}
                  scope={{ level: 'project', id: p.ID, label: `${p.Name} (${teamName(p.TeamID)})` }}
                  refresh={props.refresh}
                  open={openIn('project', p.ID)}
                />
              </void-stack>
            )}
          </Show>
        </Match>
        <Match when={level() === 'agent'}>
          <Show when={agent()} keyed fallback={<p>No agents registered.</p>}>
            {(a) => (
              <void-stack gap="section">
                <void-toolbar>
                <Choice
                  label="Agent"
                  value={a.ID}
                  helper={`Team: ${teamName(a.TeamID)}${a.Project ? ` · Project: ${a.Project}` : ''}`}
                  groups={[{ options: props.agents.map((x) => ({ value: x.ID, label: x.Name || x.ID })) }]}
                  onChange={setAgentID}
                />
                </void-toolbar>
                <MemoryList
                  client={props.client}
                  scope={{ level: 'agent', id: a.ID, label: a.Name || a.ID }}
                  refresh={props.refresh}
                  open={openIn('agent', a.ID)}
                />
              </void-stack>
            )}
          </Show>
        </Match>
      </Switch>
    </>
  );
}
