import { Match, Show, Switch, createMemo, createSignal } from 'solid-js';
import { on } from '../events';
import type { Agent, HiveClient, MemoryCounts, Project, Team } from '../api';
import { createReload } from '../reactive';
import { Choice, ErrorAlert, PermissionNotice } from '../profiles/shared';
import { errorText } from '../profiles/store';
import { MEMORY_READ, MemoryFocus, MemoryLevel, MemoryList } from './MemoryList';
import { MemoryOverview } from './MemoryOverview';
import { DeletedDocuments } from '../history/DeletedDocuments';
import { defaultLevel, levelCount, ownerLabel, total } from './counts';

type Owner = { ID: string; Name: string };

/** Memory of the organization, a team, a project or an agent. */
export function MemoryPanel(props: {
  client: HiveClient;
  teams: Team[];
  /** Why Hive refused the team list, or '' when it was listed. */
  teamsDenied?: string;
  agents: Agent[];
  /** Whether teams and agents were read, or failed to. */
  ready: boolean;
  /** Reloads whenever this changes. */
  refresh: number;
  /** Shows this level and owner, and its document if any, whenever it changes. */
  focus?: MemoryFocus;
  /** The user chose a level, or an owner of it. */
  onScope: (level: MemoryLevel, ownerID: string) => void;
  /** Where the role documents are. */
  rolesHref: string;
  onShowRoles: () => void;
}) {
  const focusOwner = (lvl: MemoryLevel, prev?: string) =>
    (props.focus?.level === lvl && props.focus.ownerID) || (prev ?? '');
  // What a link or the user chose; without a choice the counts decide.
  const [chosenLevel, setChosenLevel] = createSignal<MemoryLevel | ''>((prev) => props.focus?.level ?? prev ?? '');
  const [chosenTeam, setChosenTeam] = createSignal<string>((prev) => focusOwner('team', prev));
  const [chosenProject, setChosenProject] = createSignal<string>((prev) => focusOwner('project', prev));
  const [chosenAgent, setChosenAgent] = createSignal<string>((prev) => focusOwner('agent', prev));
  /** The focused document when it belongs to this list. */
  const openIn = (lvl: MemoryLevel, ownerID: string) => {
    const f = props.focus;
    return f?.docID && f.level === lvl && (lvl === 'org' || f.ownerID === ownerID) ? f : undefined;
  };
  const projects = createReload(
    () => [props.client, props.refresh],
    async () => (await props.client.listProjects()) ?? [],
    [] as Project[],
  );
  const counts = createReload<MemoryCounts | undefined>(
    () => [props.client, props.refresh],
    () => props.client.countMemory(),
    undefined,
  );
  const level = (lvl: MemoryLevel) => levelCount(counts.value(), lvl);
  const countsSettled = () => !!counts.value() || !!counts.error();
  /** Whether the defaults can be decided. */
  const settled = () => props.ready && countsSettled();

  /** Adds the owners that Hive counts but the caller may not list, by ID. */
  const withCounted = (listed: Owner[], lvl: MemoryLevel): Owner[] => {
    if (!settled()) return listed;
    const known = new Set(listed.map((o) => o.ID));
    const others = (level(lvl)?.owners ?? []).filter((o) => !known.has(o.id));
    return [...listed, ...others.map((o) => ({ ID: o.id, Name: o.id }))];
  };
  /** Listed teams or, when listing is refused, the teams of the agents shown (a Team Lead's own team), by ID. */
  const teams = (): Owner[] =>
    withCounted(
      props.teams.length > 0 || !props.teamsDenied
        ? props.teams
        : [...new Set(props.agents.map((a) => a.TeamID).filter(Boolean))].map((id) => ({ ID: id, Name: id })),
      'team',
    );
  const agents = (): Owner[] => withCounted(props.agents, 'agent');

  // Defaults stay as first decided, so that a refresh or a new document never
  // moves the user to another level or owner.
  const shownLevel = createMemo<MemoryLevel | ''>(
    (prev) => chosenLevel() || prev || (countsSettled() ? defaultLevel(counts.value()) : ''),
  );
  /** The owner shown: the chosen one, else the first with documents. '' when there is none yet. */
  const shownOwner = (lvl: MemoryLevel, chosen: () => string, items: () => Owner[]) =>
    createMemo<string>((prev) => {
      const all = items();
      const has = (id?: string) => !!id && all.some((i) => i.ID === id);
      if (has(chosen())) return chosen();
      if (!settled()) return '';
      if (has(prev)) return prev!;
      const full = new Set((level(lvl)?.owners ?? []).filter((o) => total(o) > 0).map((o) => o.id));
      return (all.find((i) => full.has(i.ID)) ?? all[0])?.ID ?? '';
    });
  const teamID = shownOwner('team', chosenTeam, teams);
  const projectID = shownOwner('project', chosenProject, projects.value);
  const agentID = shownOwner('agent', chosenAgent, agents);

  const teamName = (id: string) => props.teams.find((t) => t.ID === id)?.Name ?? id;
  const projectOf = (id: string) => projects.value().find((p) => p.ID === id);
  const agentOf = (id: string) => props.agents.find((a) => a.ID === id);
  const ownerName = (lvl: MemoryLevel, id: string): string => {
    switch (lvl) {
      case 'team':
        return teamName(id);
      case 'project': {
        const p = projectOf(id);
        return p ? `${p.Name} (${teamName(p.TeamID)})` : id;
      }
      default:
        return agentOf(id)?.Name || id;
    }
  };
  /** The team of an owner, which decides who may purge its documents. */
  const ownerTeam = (lvl: MemoryLevel, id: string): string | undefined =>
    lvl === 'team' ? id : lvl === 'project' ? projectOf(id)?.TeamID : lvl === 'agent' ? agentOf(id)?.TeamID : undefined;
  const agentHelper = (id: string) => {
    const a = agentOf(id);
    return a ? `Team: ${teamName(a.TeamID)}${a.Project ? ` · Project: ${a.Project}` : ''}` : '';
  };

  /** Shows a level, with the owner given or else the one chosen before. */
  const choose = (lvl: MemoryLevel, ownerID = '') => {
    setChosenLevel(lvl);
    const owners = {
      team: [chosenTeam, setChosenTeam],
      project: [chosenProject, setChosenProject],
      agent: [chosenAgent, setChosenAgent],
    } as const;
    if (lvl === 'org') {
      props.onScope(lvl, '');
      return;
    }
    const [chosen, setChosen] = owners[lvl];
    if (ownerID) setChosen(ownerID);
    props.onScope(lvl, ownerID || chosen());
  };

  /** The owner picker of a level and the memory of the owner shown. */
  const ownerMemory = (lvl: MemoryLevel, items: () => Owner[], helper: (id: string) => string) => (id: string) => (
    <void-stack gap="section">
      <void-toolbar>
        <Choice
          label={lvl === 'team' ? 'Team' : lvl === 'project' ? 'Project' : 'Agent'}
          value={id}
          helper={helper(id)}
          groups={[{ options: items().map((x) => ({ value: x.ID, label: ownerLabel(ownerName(lvl, x.ID), level(lvl), x.ID) })) }]}
          onChange={(v) => choose(lvl, v)}
        />
      </void-toolbar>
      <MemoryList
        client={props.client}
        scope={{ level: lvl, id, label: ownerName(lvl, id) }}
        teamID={ownerTeam(lvl, id)}
        refresh={props.refresh}
        open={openIn(lvl, id)}
        onChanged={() => void counts.reload()}
      />
    </void-stack>
  );

  return (
    <>
      <void-page-head>
        <span data-void-type="label">Fleet</span>
        <h1>Memory</h1>
        <p>Shared Markdown memory, from the whole organization down to one agent. Agents read every level that applies to them.</p>
      </void-page-head>
      <MemoryOverview
        counts={counts.value()}
        error={counts.error() ? errorText(counts.error()) : ''}
        ownerName={ownerName}
        onOpen={choose}
        rolesHref={props.rolesHref}
        onShowRoles={props.onShowRoles}
      />
      <void-toolbar>
        <void-segmented-control
          aria-label="Memory level"
          value={shownLevel()}
          ref={on('void-segmented-control', { 'void-change': (ev) => choose(ev.detail.value as MemoryLevel) })}
        >
          <void-segmented-control-item value="org">Org</void-segmented-control-item>
          <void-segmented-control-item value="team">Team</void-segmented-control-item>
          <void-segmented-control-item value="project">Project</void-segmented-control-item>
          <void-segmented-control-item value="agent">Agent</void-segmented-control-item>
        </void-segmented-control>
      </void-toolbar>
      <Switch>
        <Match when={shownLevel() === 'org'}>
          <MemoryList
            client={props.client}
            scope={{ level: 'org', id: '', label: '' }}
            refresh={props.refresh}
            open={openIn('org', '')}
            onChanged={() => void counts.reload()}
          />
        </Match>
        <Match when={shownLevel() === 'team'}>
          <Show when={props.teamsDenied}>
            <PermissionNotice
              what="the team list"
              capability="team:read"
              instead={teams().length > 0 ? 'Only the teams Hive lets you see are offered, by ID.' : 'No team can be offered.'}
              detail={props.teamsDenied}
            />
          </Show>
          <Show
            when={teamID()}
            keyed
            fallback={<Show when={!props.teamsDenied}><p>{settled() ? 'No teams found.' : 'Loading teams...'}</p></Show>}
          >
            {ownerMemory('team', teams, () => '')}
          </Show>
        </Match>
        <Match when={shownLevel() === 'project'}>
          <ErrorAlert title="Projects could not be loaded" message={projects.error() ? errorText(projects.error()) : ''} />
          <Show
            when={projectID()}
            keyed
            fallback={
              <p>
                {projects.loading() || !settled()
                  ? 'Loading projects...'
                  : `No projects found. Only projects of teams whose memory you may read are listed: that needs ${MEMORY_READ.project}.`}
              </p>
            }
          >
            {ownerMemory('project', projects.value, (id) => `Team: ${teamName(projectOf(id)?.TeamID ?? '')}`)}
          </Show>
        </Match>
        <Match when={shownLevel() === 'agent'}>
          <Show when={agentID()} keyed fallback={<p>{settled() ? 'No agents registered, or none you may read.' : 'Loading agents...'}</p>}>
            {ownerMemory('agent', agents, agentHelper)}
          </Show>
        </Match>
      </Switch>
      <DeletedDocuments
        client={props.client}
        refresh={props.refresh}
        ownerName={(kind, id) =>
          kind === 'team_memory' ? ownerName('team', id) : kind === 'project_memory' ? ownerName('project', id) : kind === 'memory' ? ownerName('agent', id) : id
        }
        teamOf={(kind, id) => ownerTeam(kind === 'team_memory' ? 'team' : kind === 'project_memory' ? 'project' : kind === 'memory' ? 'agent' : 'org', id)}
        onRestored={() => void counts.reload()}
      />
    </>
  );
}
