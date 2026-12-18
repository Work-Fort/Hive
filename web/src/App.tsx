import { For, Show, createEffect, createMemo, createSignal, onSettled } from 'solid-js';
import { on } from './events';
import {
  APIError,
  Agent,
  Document,
  HealthReport,
  HiveClient,
  Role,
  Task,
  Team,
} from './api';
import { ProfilesPanel, ProfilesTab, profilesTabFromRoute } from './profiles/ProfilesPanel';
import { BasePromptsPanel } from './prompts/BasePromptsPanel';
import { MemoryList } from './memory/MemoryList';
import { MemoryPanel } from './memory/MemoryPanel';
import { AgentProjectDialog, ProjectsCard } from './projects/ProjectsCard';

export type HiveSection = 'teams' | 'roles' | 'agents' | 'tasks' | 'profiles' | 'prompts' | 'memory';

export interface DeepLinkDetail {
  rawRoute?: string;
  serviceRoute?: string;
  path?: string;
  search?: string;
  hash?: string;
}

export interface HiveAppProps {
  fort?: string;
  apiBase: string;
  connected?: boolean;
  route?: string;
}

export function sectionFromRoute(route?: string): HiveSection {
  const clean = (route ?? '').toLowerCase();
  if (profilesTabFromRoute(route)) return 'profiles';
  const segments = clean.split(/[/?#]/);
  if (segments.includes('base-prompts') || segments.includes('prompts')) return 'prompts';
  if (segments.includes('memory')) return 'memory';
  if (clean.includes('/roles') || clean.includes('/docs')) return 'roles';
  if (clean.includes('/agents') || clean.includes('/pool')) return 'agents';
  if (clean.includes('/tasks')) return 'tasks';
  return 'teams';
}

function healthColor(status?: string): 'success' | 'warning' | 'error' | 'default' {
  switch (status) {
    case 'healthy':
      return 'success';
    case 'degraded':
      return 'warning';
    case 'unhealthy':
      return 'error';
    default:
      return 'default';
  }
}

function taskStatusColor(status: string): 'default' | 'notice' | 'success' {
  switch (status) {
    case 'completed':
      return 'success';
    case 'in_progress':
      return 'notice';
    default:
      return 'default';
  }
}

export function App(props: HiveAppProps) {
  const client = createMemo(() => new HiveClient(props.apiBase || ''));

  // Follow the route the host passes; navigation inside the app overrides it
  // until the route changes again.
  const [section, setSection] = createSignal<HiveSection>((prev) =>
    props.route ? sectionFromRoute(props.route) : (prev ?? 'teams'),
  );
  const [profilesTab, setProfilesTab] = createSignal<ProfilesTab>(
    (prev) => profilesTabFromRoute(props.route) ?? prev ?? 'profiles',
  );
  // The panel reads every agent's profile, so it loads on first visit only.
  const profilesOpened = createMemo<boolean>((opened) => !!opened || section() === 'profiles');
  const promptsOpened = createMemo<boolean>((opened) => !!opened || section() === 'prompts');
  const memoryOpened = createMemo<boolean>((opened) => !!opened || section() === 'memory');
  const [projectFor, setProjectFor] = createSignal<Agent>();
  const [refreshCount, setRefreshCount] = createSignal(0);
  const [loading, setLoading] = createSignal(false);
  const [errorMsg, setErrorMsg] = createSignal<string | null>(null);
  const [health, setHealth] = createSignal<HealthReport | null>(null);
  const [teams, setTeams] = createSignal<Team[]>([]);
  const [roles, setRoles] = createSignal<Role[]>([]);
  const [agents, setAgents] = createSignal<Agent[]>([]);

  const [selectedRoleID, setSelectedRoleID] = createSignal<string>('');
  const [roleDocs, setRoleDocs] = createSignal<Document[]>([]);

  const [selectedAgentID, setSelectedAgentID] = createSignal<string>('');

  const [selectedTeamID, setSelectedTeamID] = createSignal<string>('');
  const [tasks, setTasks] = createSignal<Task[]>([]);

  const navigate = (route: string) => {
    setSection(sectionFromRoute(route));
    const tab = profilesTabFromRoute(route);
    if (tab) setProfilesTab(tab);
  };

  const onDeepLink = (ev: Event) => {
    const ce = ev as CustomEvent<DeepLinkDetail>;
    const target = ce.detail?.path ?? ce.detail?.serviceRoute ?? ce.detail?.rawRoute;
    if (target) navigate(target);
  };
  onSettled(() => {
    window.addEventListener('workfort:deep-link', onDeepLink);
    return () => window.removeEventListener('workfort:deep-link', onDeepLink);
  });

  const formatErr = (err: unknown): string => {
    if (err instanceof APIError) {
      if (err.status === 403) return `Permission denied: ${err.message}`;
      return err.message;
    }
    return err instanceof Error ? err.message : 'Request failed';
  };

  const loadRoleDocs = async (roleID: string) => {
    setSelectedRoleID(roleID);
    if (!roleID) {
      setRoleDocs([]);
      return;
    }
    try {
      setRoleDocs(await client().listRoleDocuments(roleID));
    } catch (err) {
      setErrorMsg(formatErr(err));
    }
  };

  const selectedAgent = () => agents().find((a) => a.ID === selectedAgentID());

  const loadTasks = async (teamID: string) => {
    setSelectedTeamID(teamID);
    if (!teamID) {
      setTasks([]);
      return;
    }
    try {
      setTasks(await client().listTeamTasks(teamID));
    } catch (err) {
      setErrorMsg(formatErr(err));
    }
  };

  const refreshAll = async () => {
    setLoading(true);
    setErrorMsg(null);
    const c = client();
    try {
      const [h, ts, rs, ags] = await Promise.all([
        c.health().catch(() => null),
        c.listTeams(),
        c.listRoles(),
        c.listAgents(),
      ]);
      setHealth(h);
      setTeams(ts);
      setRoles(rs);
      setAgents(ags);

      if (ts.length > 0) {
        const nextTeam = ts.some((t) => t.ID === selectedTeamID()) ? selectedTeamID() : ts[0].ID;
        await loadTasks(nextTeam);
      } else {
        setSelectedTeamID('');
        setTasks([]);
      }

      if (rs.length > 0) {
        const nextRole = rs.some((r) => r.ID === selectedRoleID()) ? selectedRoleID() : rs[0].ID;
        await loadRoleDocs(nextRole);
      } else {
        setSelectedRoleID('');
        setRoleDocs([]);
      }

      setSelectedAgentID(ags.some((a) => a.ID === selectedAgentID()) ? selectedAgentID() : (ags[0]?.ID ?? ''));
    } catch (err) {
      setErrorMsg(formatErr(err));
    } finally {
      setLoading(false);
    }
  };

  createEffect(
    () => client(),
    () => void refreshAll(),
  );

  return (
    <section style={{ padding: '1rem', display: 'grid', gap: '1rem' }}>
      <header style={{ display: 'flex', 'align-items': 'center', 'justify-content': 'space-between', gap: '0.75rem', 'flex-wrap': 'wrap' }}>
        <div style={{ display: 'flex', 'align-items': 'center', gap: '0.75rem' }}>
          <h1 style={{ margin: '0', 'font-size': '1.25rem' }}>Hive</h1>
          <void-badge color={healthColor(health()?.status)}>
            {health()?.status ?? 'unknown'}
          </void-badge>
          <Show when={props.fort}>
            <void-badge variant="outline">{props.fort}</void-badge>
          </Show>
        </div>
        <void-button
          variant="outline"
          disabled={loading()}
          onClick={() => {
            setRefreshCount((n) => n + 1);
            void refreshAll();
          }}
        >
          {loading() ? 'Refreshing...' : 'Refresh'}
        </void-button>
      </header>

      {/* These panels load, and report errors, on their own. */}
      <Show when={!['profiles', 'prompts', 'memory'].includes(section()) && errorMsg()}>
        <void-alert color="warning">
          <void-alert-title>Unable to load full workspace data</void-alert-title>
          <void-alert-description>{errorMsg()}</void-alert-description>
        </void-alert>
      </Show>

      <void-tabs
        value={section()}
        ref={on('void-tabs', {
          'void-change': (ev) => {
            // Controls inside the panels bubble their own void-change.
            if (ev.target !== ev.currentTarget) return;
            const v = ev.detail?.value as HiveSection | undefined;
            if (v) setSection(v);
          },
        })}
      >
        <void-tabs-list>
          <void-tabs-trigger value="teams">Teams ({teams().length})</void-tabs-trigger>
          <void-tabs-trigger value="roles">Roles & Docs ({roles().length})</void-tabs-trigger>
          <void-tabs-trigger value="agents">Agents & Pool ({agents().length})</void-tabs-trigger>
          <void-tabs-trigger value="tasks">Tasks ({tasks().length})</void-tabs-trigger>
          <void-tabs-trigger value="prompts">Base Prompts</void-tabs-trigger>
          <void-tabs-trigger value="memory">Memory</void-tabs-trigger>
          <void-tabs-trigger value="profiles">Accounts & Models</void-tabs-trigger>
        </void-tabs-list>

        <void-tabs-content value="teams">
          <void-card variant="bordered">
            <void-card-header>
              <void-card-title>Teams</void-card-title>
              <void-card-description>Configured Hive teams and IDs</void-card-description>
            </void-card-header>
            <void-card-body>
              <Show when={teams().length > 0} fallback={<p>No teams found.</p>}>
                <div style={{ display: 'grid', gap: '0.5rem' }}>
                  <For each={teams()}>
                    {(team) => (
                      <div style={{ display: 'flex', 'justify-content': 'space-between', 'align-items': 'center', padding: '0.5rem 0', 'border-bottom': '1px solid var(--void-border, #333)' }}>
                        <strong>{team.Name}</strong>
                        <code>{team.ID}</code>
                      </div>
                    )}
                  </For>
                </div>
              </Show>
            </void-card-body>
          </void-card>
          <div style={{ 'margin-top': '1rem' }}>
            <ProjectsCard client={client()} teams={teams()} refresh={refreshCount()} />
          </div>
        </void-tabs-content>

        <void-tabs-content value="roles">
          <div style={{ display: 'grid', gap: '1rem', 'grid-template-columns': 'repeat(auto-fit, minmax(280px, 1fr))' }}>
            <void-card variant="bordered">
              <void-card-header>
                <void-card-title>Roles</void-card-title>
                <void-card-description>Select a role to view inherited documents</void-card-description>
              </void-card-header>
              <void-card-body>
                <Show when={roles().length > 0} fallback={<p>No roles defined.</p>}>
                  <div style={{ display: 'grid', gap: '0.5rem' }}>
                    <For each={roles()}>
                      {(role) => (
                        <void-button
                          variant={selectedRoleID() === role.ID ? 'filled' : 'ghost'}
                          onClick={() => void loadRoleDocs(role.ID)}
                        >
                          {role.Name}{role.ParentID ? ` (parent: ${role.ParentID})` : ''}
                        </void-button>
                      )}
                    </For>
                  </div>
                </Show>
              </void-card-body>
            </void-card>

            <void-card variant="bordered">
              <void-card-header>
                <void-card-title>Role Documents</void-card-title>
                <void-card-description>{selectedRoleID() || 'None selected'}</void-card-description>
              </void-card-header>
              <void-card-body>
                <Show when={roleDocs().length > 0} fallback={<p>No documents attached.</p>}>
                  <div style={{ display: 'grid', gap: '0.75rem' }}>
                    <For each={roleDocs()}>
                      {(doc) => (
                        <article style={{ padding: '0.5rem', 'border-bottom': '1px solid var(--void-border, #333)' }}>
                          <strong>{doc.Title}</strong>
                          <pre style={{ 'white-space': 'pre-wrap', margin: '0.5rem 0 0' }}>{doc.Content}</pre>
                        </article>
                      )}
                    </For>
                  </div>
                </Show>
              </void-card-body>
            </void-card>
          </div>
        </void-tabs-content>

        <void-tabs-content value="agents">
          <div style={{ display: 'grid', gap: '1rem', 'grid-template-columns': 'repeat(auto-fit, minmax(300px, 1fr))' }}>
            <void-card variant="bordered">
              <void-card-header>
                <void-card-title>Agents & Pool Leases</void-card-title>
                <void-card-description>Select an agent to manage its memory documents</void-card-description>
              </void-card-header>
              <void-card-body>
                <Show when={agents().length > 0} fallback={<p>No agents registered.</p>}>
                  <div style={{ display: 'grid', gap: '0.5rem' }}>
                    <For each={agents()}>
                      {(ag) => (
                        <div style={{ display: 'flex', 'justify-content': 'space-between', 'align-items': 'center', gap: '0.5rem', padding: '0.5rem 0', 'border-bottom': '1px solid var(--void-border, #333)' }}>
                          <div>
                            <void-button
                              variant={selectedAgentID() === ag.ID ? 'filled' : 'ghost'}
                              onClick={() => setSelectedAgentID(ag.ID)}
                            >
                              {ag.ID}
                            </void-button>
                            <div style={{ 'font-size': '0.85rem', opacity: '0.8' }}>
                              team={ag.TeamID}{ag.Model ? ` model=${ag.Model}` : ''}{ag.Runtime ? ` runtime=${ag.Runtime}` : ''}
                            </div>
                            <div style={{ display: 'flex', gap: '0.5rem', 'align-items': 'center', 'margin-top': '0.25rem' }}>
                              <Show when={ag.Project} fallback={<span data-void-type="caption">No project</span>}>
                                <void-badge size="sm" variant="outline" color="info">project: {ag.Project}</void-badge>
                              </Show>
                              <void-button
                                size="sm"
                                variant="ghost"
                                aria-label={`Set project of ${ag.Name || ag.ID}`}
                                ref={on('void-button', { 'void-click': () => setProjectFor(ag) })}
                              >
                                {ag.Project ? 'Change project' : 'Set project'}
                              </void-button>
                            </div>
                          </div>
                          <Show
                            when={ag.CurrentWorkflowID}
                            fallback={<void-badge color="success" variant="outline">free</void-badge>}
                          >
                            <void-badge color="notice">
                              {ag.AssignedRole}: {ag.CurrentWorkflowID}
                            </void-badge>
                          </Show>
                        </div>
                      )}
                    </For>
                  </div>
                </Show>
              </void-card-body>
            </void-card>

            <void-card variant="bordered">
              <void-card-body>
                <Show when={selectedAgent()} keyed fallback={<p>No agent selected.</p>}>
                  {(ag) => (
                    <MemoryList
                      client={client()}
                      scope={{ level: 'agent', id: ag.ID, label: ag.Name || ag.ID }}
                      refresh={refreshCount()}
                    />
                  )}
                </Show>
              </void-card-body>
            </void-card>
          </div>
          <Show when={projectFor()} keyed>
            {(ag) => (
              <AgentProjectDialog
                client={client()}
                agent={ag}
                teams={teams()}
                onSaved={(updated) => setAgents((list) => list.map((a) => (a.ID === updated.ID ? updated : a)))}
                onClose={() => setProjectFor(undefined)}
              />
            )}
          </Show>
        </void-tabs-content>

        <void-tabs-content value="tasks">
          <void-card variant="bordered">
            <void-card-header>
              <void-card-title>Team Tasks</void-card-title>
              <void-card-description>
                <Show when={teams().length > 0}>
                  <div style={{ display: 'flex', gap: '0.5rem', 'flex-wrap': 'wrap', 'margin-top': '0.25rem' }}>
                    <For each={teams()}>
                      {(t) => (
                        <void-button
                          size="sm"
                          variant={selectedTeamID() === t.ID ? 'filled' : 'outline'}
                          onClick={() => void loadTasks(t.ID)}
                        >
                          {t.Name}
                        </void-button>
                      )}
                    </For>
                  </div>
                </Show>
              </void-card-description>
            </void-card-header>
            <void-card-body>
              <Show when={tasks().length > 0} fallback={<p>No tasks for selected team.</p>}>
                <div style={{ display: 'grid', gap: '0.5rem' }}>
                  <For each={tasks()}>
                    {(tk) => (
                      <div style={{ display: 'flex', 'justify-content': 'space-between', 'align-items': 'center', gap: '0.5rem', padding: '0.5rem 0', 'border-bottom': '1px solid var(--void-border, #333)' }}>
                        <div>
                          <strong>{tk.Title}</strong>
                          <Show when={tk.Description}>
                            <div style={{ 'font-size': '0.85rem', opacity: '0.8' }}>{tk.Description}</div>
                          </Show>
                        </div>
                        <void-badge color={taskStatusColor(tk.Status)}>{tk.Status}</void-badge>
                      </div>
                    )}
                  </For>
                </div>
              </Show>
            </void-card-body>
          </void-card>
        </void-tabs-content>

        <void-tabs-content value="prompts">
          <Show when={promptsOpened()}>
            <BasePromptsPanel client={client()} teams={teams()} refresh={refreshCount()} />
          </Show>
        </void-tabs-content>

        <void-tabs-content value="memory">
          <Show when={memoryOpened()}>
            <MemoryPanel client={client()} teams={teams()} agents={agents()} refresh={refreshCount()} />
          </Show>
        </void-tabs-content>

        <void-tabs-content value="profiles">
          <Show when={profilesOpened()}>
            <ProfilesPanel
              client={client()}
              tab={profilesTab()}
              onTab={setProfilesTab}
              refresh={refreshCount()}
            />
          </Show>
        </void-tabs-content>
      </void-tabs>
    </section>
  );
}
