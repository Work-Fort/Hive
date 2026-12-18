import { Match, Show, Switch, createSignal } from 'solid-js';
import { on } from '../events';
import type { Agent, HiveClient, Project, Team } from '../api';
import { createReload } from '../reactive';
import { Choice, ErrorAlert } from '../profiles/shared';
import { errorText } from '../profiles/store';
import { MemoryFocus, MemoryLevel, MemoryList } from './MemoryList';

/** Memory of the organization, a team, a project or an agent. */
export function MemoryPanel(props: {
  client: HiveClient;
  teams: Team[];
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
  const team = () => pick(props.teams, teamID());
  const project = () => pick(projects.value(), projectID());
  const agent = () => pick(props.agents, agentID());
  const teamName = (id: string) => props.teams.find((t) => t.ID === id)?.Name ?? id;

  return (
    <void-stack gap="stack">
      <void-tabs
        size="sm"
        value={level()}
        ref={on('void-tabs', {
          'void-change': (ev) => {
            if (ev.target === ev.currentTarget) setLevel(ev.detail.value as MemoryLevel);
          },
        })}
      >
        <void-tabs-list>
          <void-tabs-trigger value="org">Organization</void-tabs-trigger>
          <void-tabs-trigger value="team">Team</void-tabs-trigger>
          <void-tabs-trigger value="project">Project</void-tabs-trigger>
          <void-tabs-trigger value="agent">Agent</void-tabs-trigger>
        </void-tabs-list>
      </void-tabs>
      <Switch>
        <Match when={level() === 'org'}>
          <MemoryList client={props.client} scope={{ level: 'org', id: '', label: '' }} refresh={props.refresh} open={openIn('org', '')} />
        </Match>
        <Match when={level() === 'team'}>
          <Show when={team()} keyed fallback={<p>No teams found.</p>}>
            {(t) => (
              <void-stack gap="stack">
                <Choice
                  label="Team"
                  value={t.ID}
                  groups={[{ options: props.teams.map((x) => ({ value: x.ID, label: x.Name })) }]}
                  onChange={setTeamID}
                />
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
          <Show when={project()} keyed fallback={<p>{projects.loading() ? 'Loading projects...' : 'No projects found.'}</p>}>
            {(p) => (
              <void-stack gap="stack">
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
              <void-stack gap="stack">
                <Choice
                  label="Agent"
                  value={a.ID}
                  helper={`Team: ${teamName(a.TeamID)}${a.Project ? ` · Project: ${a.Project}` : ''}`}
                  groups={[{ options: props.agents.map((x) => ({ value: x.ID, label: x.Name || x.ID })) }]}
                  onChange={setAgentID}
                />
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
    </void-stack>
  );
}
