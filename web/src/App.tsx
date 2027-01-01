import { For, Show, createEffect, createMemo, createSignal, onSettled, untrack } from 'solid-js';
import type { JSX } from '@solidjs/web';
import { on } from './events';
import { APIError, Agent, Document, HealthReport, HiveClient, ModelIssue, Role, Team } from './api';
import { ModelIssuesView } from './profiles/ModelIssuesView';
import { issueSummary, modelIssueFromRoute } from './profiles/issues';
import { AccountsView } from './profiles/AccountsView';
import { AgentsView } from './profiles/AgentsView';
import { PresetsView } from './profiles/PresetsView';
import { KeepersView } from './profiles/KeepersView';
import { RuntimeEnvView } from './profiles/RuntimeEnvView';
import { RuntimeImagesView } from './profiles/RuntimeImagesView';
import { ToolSetsView } from './profiles/ToolSetsView';
import { ErrorAlert, ListProblem, listProblem } from './profiles/shared';
import { ROLLOUT_POLL_MS } from './profiles/rollout';
import { createProfilesStore } from './profiles/store';
import { MyDevices } from './devices/MyDevices';
import { PauseBar } from './pause/controls';
import { createPauseStore } from './pause/store';
import { createReload } from './reactive';
import { MemoryFocus, MemoryLevel } from './memory/MemoryList';
import { MemoryPanel } from './memory/MemoryPanel';
import { SetupGrantsView } from './policy/SetupGrantsView';
import { RolesDomain, RolesView } from './roles/RolesDomain';
import { TeamsDomain } from './teams/TeamsDomain';
import { NavIcon } from './icons';
import type { NavIconName } from './icons';
import { HIVE_CSS } from './ui';

/** The domains of the sidebar, and the model issues. */
export type HiveSection = 'agents' | 'teams' | 'roles' | 'memory' | 'devices' | 'policy' | 'accounts' | 'model-issues';

export type AccountsTab = 'accounts' | 'presets' | 'images' | 'tool-sets' | 'runtime-env' | 'keepers';

const ACCOUNTS_TABS: { value: AccountsTab; label: string }[] = [
  { value: 'accounts', label: 'Provider accounts' },
  { value: 'presets', label: 'Model presets' },
  { value: 'images', label: 'Runtime images' },
  { value: 'tool-sets', label: 'Tool sets' },
  { value: 'runtime-env', label: 'Runtime environment' },
  { value: 'keepers', label: 'Default keepers' },
];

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

/** How often the status of running replacements is read. */
export const REPLACEMENT_POLL_MS = 10_000;

const segmentsOf = (route?: string) => (route ?? '').toLowerCase().split(/[/?#]/);

/**
 * The domain a service route points at. Every route of the earlier tabbed UI
 * still lands on the domain that took its place; /hive/tasks, retired from
 * the navigation, shows the agents.
 */
export function sectionFromRoute(route?: string): HiveSection {
  // Its owner may be named like a domain.
  if (memoryScopeFromRoute(route)) return 'memory';
  const s = segmentsOf(route);
  if (modelIssueFromRoute(route)) return 'model-issues';
  if (['accounts', 'presets', 'images', 'tool-sets', 'runtime-env', 'keepers'].some((tab) => s.includes(tab))) return 'accounts';
  if (s.includes('base-prompts') || s.includes('prompts') || s.includes('roles') || s.includes('docs')) return 'roles';
  if (s.includes('memory')) return 'memory';
  if (s.includes('teams') || s.includes('team-defaults')) return 'teams';
  if (s.includes('devices')) return 'devices';
  if (s.includes('policy') || s.includes('setup-grants')) return 'policy';
  return 'agents';
}

/** Roles or base prompts, for a route of the Roles & Prompts domain. */
export function rolesViewFromRoute(route?: string): RolesView | undefined {
  const s = segmentsOf(route);
  if (s.includes('base-prompts') || s.includes('prompts')) return 'prompts';
  if (s.includes('roles') || s.includes('docs')) return 'roles';
  return undefined;
}

export function accountsTabFromRoute(route?: string): AccountsTab | undefined {
  const s = segmentsOf(route);
  if (s.includes('presets')) return 'presets';
  if (s.includes('images')) return 'images';
  if (s.includes('tool-sets')) return 'tool-sets';
  if (s.includes('runtime-env')) return 'runtime-env';
  if (s.includes('keepers')) return 'keepers';
  if (s.includes('accounts')) return 'accounts';
  return undefined;
}

const DOC_ID = /^doc_[0-9a-f]{16}$/;

/**
 * The document a deep link points at: `/hive/documents/<id>` (canonical) or
 * `/hive/memory/<id>`, optionally under `/forts/<fort>`.
 */
export function documentIDFromRoute(route?: string): string | undefined {
  if (!route) return undefined;
  const path = route.split(/[?#]/)[0].replace(/^\/?forts\/[^/]+/, '');
  const m = /^\/?(?:hive\/)?(?:documents|memory)\/([^/]+)\/?$/.exec(path);
  return m && DOC_ID.test(m[1]) ? m[1] : undefined;
}

/**
 * The memory a route points at: `/hive/memory/<level>` or
 * `/hive/memory/<level>/<owner>`, optionally under `/forts/<fort>`. The owner
 * is a URL-decoded team, project or agent ID.
 */
export function memoryScopeFromRoute(route?: string): MemoryFocus | undefined {
  if (!route) return undefined;
  const path = route.split(/[?#]/)[0].replace(/^\/?forts\/[^/]+/, '');
  const m = /^\/?(?:hive\/)?memory\/(org|team|project|agent)(?:\/([^/]+))?\/?$/.exec(path);
  if (!m) return undefined;
  try {
    return { level: m[1] as MemoryLevel, ownerID: m[1] === 'org' ? '' : decodeURIComponent(m[2] ?? '') };
  } catch {
    return undefined;
  }
}

const memoryRoute = (level: MemoryLevel, ownerID: string) =>
  `memory/${level}${ownerID ? `/${encodeURIComponent(ownerID)}` : ''}`;

/**
 * The agent a deep link points at: `/hive/agents/<id>`, optionally under
 * `/forts/<fort>`. The ID is URL-decoded; bare `/hive/agents` and longer
 * paths point at no agent.
 */
export function agentIDFromRoute(route?: string): string | undefined {
  if (!route) return undefined;
  const path = route.split(/[?#]/)[0].replace(/^\/?forts\/[^/]+/, '');
  const m = /^\/?hive\/agents\/([^/]+)\/?$/.exec(path);
  if (!m) return undefined;
  try {
    return decodeURIComponent(m[1]) || undefined;
  } catch {
    return undefined;
  }
}

/**
 * The canonical shallow route of a domain and its sub-view, relative to the
 * Hive prefix.
 */
export function routeForState(section: HiveSection, rolesView: RolesView, accountsTab: AccountsTab): string {
  switch (section) {
    case 'roles':
      return rolesView === 'prompts' ? 'base-prompts' : 'roles';
    case 'accounts':
      return accountsTab;
    default:
      return section;
  }
}

const HIVE_ROUTE = /^(?:\/forts\/[^/]+)?\/hive(?:\/|$)/i;
const FORT_PREFIX = /^(\/forts\/[^/]+)\/hive(?:\/|$)/i;

/** Whether a pathname belongs to Hive, standalone or under a fort. */
export function isHiveRoute(pathname: string): boolean {
  return HIVE_ROUTE.test(pathname);
}

/** Where memory documents of each kind are shown. */
const MEMORY_LEVELS: Record<string, { level: MemoryLevel; owner: (d: Document) => string }> = {
  org_memory: { level: 'org', owner: () => '' },
  team_memory: { level: 'team', owner: (d) => d.TeamID ?? '' },
  project_memory: { level: 'project', owner: (d) => d.ProjectID ?? '' },
  memory: { level: 'agent', owner: (d) => d.AgentID },
};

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

function linkErrorFor(id: string, err: unknown): { title: string; message: string } {
  if (err instanceof APIError && err.status === 404) {
    return { title: 'Document not found', message: `Document ${id} does not exist or was deleted.` };
  }
  if (err instanceof APIError && err.status === 403) {
    return { title: 'Permission denied', message: `You may not read document ${id}.` };
  }
  const detail = err instanceof Error ? err.message : 'Request failed';
  return { title: 'Document could not be opened', message: `${id}: ${detail}` };
}

const NAV: { section: NavIconName; label: string; path: string; group: 'fleet' | 'providers' }[] = [
  { section: 'agents', label: 'Agents', path: 'agents', group: 'fleet' },
  { section: 'teams', label: 'Teams', path: 'teams', group: 'fleet' },
  { section: 'roles', label: 'Roles & Prompts', path: 'roles', group: 'fleet' },
  { section: 'memory', label: 'Memory', path: 'memory', group: 'fleet' },
  { section: 'devices', label: 'My devices', path: 'devices', group: 'fleet' },
  { section: 'policy', label: 'Policy', path: 'policy', group: 'fleet' },
  { section: 'accounts', label: 'Accounts & Models', path: 'accounts', group: 'providers' },
];

export function App(props: HiveAppProps) {
  const client = createMemo(() => new HiveClient(props.apiBase || ''));
  const store = createProfilesStore(client);

  // Follow the route the host passes; navigation inside the app overrides it
  // until the route changes again.
  const [section, setSection] = createSignal<HiveSection>((prev) =>
    props.route ? (agentIDFromRoute(props.route) ? 'agents' : sectionFromRoute(props.route)) : (prev ?? 'agents'),
  );
  const [rolesView, setRolesView] = createSignal<RolesView>((prev) => rolesViewFromRoute(props.route) ?? prev ?? 'roles');
  const [accountsTab, setAccountsTab] = createSignal<AccountsTab>((prev) => accountsTabFromRoute(props.route) ?? prev ?? 'accounts');
  const [accountFilter, setAccountFilter] = createSignal('');
  const [teamFilter, setTeamFilter] = createSignal('');
  // Domains load on first visit and keep their state afterwards.
  const opened = (s: HiveSection) => createMemo<boolean>((was) => !!was || section() === s);
  const teamsOpened = opened('teams');
  const rolesOpened = opened('roles');
  const memoryOpened = opened('memory');
  const devicesOpened = opened('devices');
  const policyOpened = opened('policy');
  const accountsOpened = opened('accounts');

  const [refreshCount, setRefreshCount] = createSignal(0);
  const [loading, setLoading] = createSignal(false);
  /** Whether teams and agents were read once, or failed to. */
  const [ready, setReady] = createSignal(false);
  const [errorMsg, setErrorMsg] = createSignal<string | null>(null);
  const [health, setHealth] = createSignal<HealthReport | null>(null);
  const [teams, setTeams] = createSignal<Team[]>([]);
  const [roles, setRoles] = createSignal<Role[]>([]);
  const [agents, setAgents] = createSignal<Agent[]>([]);
  // Each list loads on its own: one that is refused or fails says so, and the others still show.
  const [teamsProblem, setTeamsProblem] = createSignal<ListProblem>();
  const [rolesProblem, setRolesProblem] = createSignal<ListProblem>();
  const [agentsProblem, setAgentsProblem] = createSignal<ListProblem>();
  const pauses = createPauseStore(() => ({ client: client(), teams: teams(), agents: agents(), refresh: refreshCount() }));
  /** Why Hive refused the team list (403), or '' when it was listed. */
  const teamsDenied = () => (teamsProblem()?.denied ? teamsProblem()!.message || 'team:read required' : '');
  /** The models in use that are no longer offered, and whether they were read. */
  const [modelIssues, setModelIssues] = createSignal<ModelIssue[]>([]);
  const [issuesLoaded, setIssuesLoaded] = createSignal(false);
  /** The issue a deep link opened. */
  const [issueFocus, setIssueFocus] = createSignal<string | undefined>((prev) => modelIssueFromRoute(props.route)?.id ?? prev);

  const [openRole, setOpenRole] = createSignal('');
  // The deep-linked role document, opened in its role's drawer.
  const [highlightDocID, setHighlightDocID] = createSignal('');
  // The deep-linked memory document or scope, shown in the memory domain.
  const [memoryFocus, setMemoryFocus] = createSignal<MemoryFocus | undefined>(
    (prev) => memoryScopeFromRoute(props.route) ?? prev,
  );
  /** The route of the memory scope shown, once a link or the user chose one. */
  const [memoryPath, setMemoryPath] = createSignal<string>((prev) => {
    const scope = memoryScopeFromRoute(props.route);
    return scope ? memoryRoute(scope.level, scope.ownerID) : (prev ?? 'memory');
  });
  const [linkError, setLinkError] = createSignal<{ title: string; message: string; label?: string } | null>(null);
  // The deep-linked agent, waiting for the roster to load.
  const [pendingAgent, setPendingAgent] = createSignal('');
  // The agent to open in the inspector; a new object for every deep link.
  const [agentRequest, setAgentRequest] = createSignal<{ id: string }>();

  // The default keepers need more than the other account views.
  const keeperAdmin = createReload(
    () => [client(), accountsOpened() && store.state.catalogAdmin],
    async () => accountsOpened() && store.state.catalogAdmin && (await client().canManageKeepers()),
    false,
  );

  /** Whether the user may manage setup grants; undefined until Hive answered. */
  const policyAdmin = createReload(
    () => [client(), refreshCount()],
    () => client().canManageSetupGrants(),
    undefined as boolean | undefined,
  );

  const offeredTabs = createMemo(() => ACCOUNTS_TABS.filter((t) => t.value !== 'keepers' || keeperAdmin.value()));
  const pickAccountsTab = (tab: AccountsTab) => {
    setAccountsTab(tab);
    if (shown() === 'accounts') syncHistory(routeForState('accounts', rolesView(), tab), 'push');
  };

  // The policy, account and model views are for admins; a deep link to them falls back to the agents.
  const refused = () =>
    (section() === 'accounts' && store.state.loaded && !store.state.catalogAdmin) || (section() === 'policy' && policyAdmin.value() === false);
  const shown = (): HiveSection => (refused() ? 'agents' : section());

  // Only the newest deep link may apply its document: older answers are stale.
  let linkSeq = 0;
  /** Cancels every pending deep link. */
  const cancelLinks = () => {
    linkSeq++;
    setPendingAgent('');
    setLinkError(null);
  };
  const openDocument = async (id: string) => {
    cancelLinks();
    const seq = linkSeq;
    try {
      const doc = await client().getDocument(id);
      if (seq !== linkSeq) return;
      showDocument(doc);
    } catch (err) {
      if (seq !== linkSeq) return;
      setLinkError(linkErrorFor(id, err));
    }
  };

  const showDocument = (doc: Document) => {
    if (doc.Kind === 'role') {
      setSection('roles');
      setRolesView('roles');
      setHighlightDocID(doc.ID);
      setOpenRole(doc.RoleID);
      return;
    }
    const where = MEMORY_LEVELS[doc.Kind];
    if (!where) {
      setLinkError({ title: 'Document could not be opened', message: `Unknown document kind ${doc.Kind}.` });
      return;
    }
    setSection('memory');
    setMemoryFocus({ level: where.level, ownerID: where.owner(doc), docID: doc.ID });
    setMemoryPath(memoryRoute(where.level, where.owner(doc)));
  };

  /** Opens the inspector of agent id once the roster has loaded. */
  const openAgent = (id: string) => {
    cancelLinks();
    setSection('agents');
    setPendingAgent(id);
  };

  // Resolve the deep-linked agent against the loaded roster: agents missing
  // from it do not exist or may not be read.
  createEffect(
    () => {
      const id = pendingAgent();
      if (!id || !store.state.loaded) return undefined;
      return { id, found: store.state.agents.some((r) => r.agent.ID === id) };
    },
    (r) => {
      if (!r) return;
      untrack(() => {
        setPendingAgent('');
        if (r.found) {
          setAgentRequest({ id: r.id });
        } else {
          setLinkError({
            title: 'Agent not found',
            message: `Agent ${r.id} does not exist or you may not read it.`,
            label: 'Agent link',
          });
        }
      });
    },
  );

  const navigate = (route: string) => {
    const docID = documentIDFromRoute(route);
    if (docID) {
      void openDocument(docID);
      return;
    }
    const agentID = agentIDFromRoute(route);
    if (agentID) {
      openAgent(agentID);
      return;
    }
    cancelLinks();
    setSection(sectionFromRoute(route));
    const issue = modelIssueFromRoute(route);
    if (issue) {
      setIssueFocus(issue.id);
      void refreshIssues();
    }
    const scope = memoryScopeFromRoute(route);
    if (scope) {
      setMemoryFocus(scope);
      setMemoryPath(memoryRoute(scope.level, scope.ownerID));
    }
    const view = rolesViewFromRoute(route);
    if (view) setRolesView(view);
    const tab = accountsTabFromRoute(route);
    if (tab) setAccountsTab(tab);
  };

  createEffect(
    () => documentIDFromRoute(props.route),
    (docID) => {
      if (docID) untrack(() => void openDocument(docID));
    },
  );
  createEffect(
    () => agentIDFromRoute(props.route),
    (agentID) => {
      if (agentID) untrack(() => openAgent(agentID));
    },
  );

  /**
   * The route of a domain: under the fort the host passed, else under the fort
   * already in the location, else standalone.
   */
  const hrefFor = (path: string) => {
    if (props.fort) return `/forts/${encodeURIComponent(props.fort)}/hive/${path}`;
    const m = FORT_PREFIX.exec(window.location.pathname);
    return `${m ? m[1] : ''}/hive/${path}`;
  };

  /**
   * Reflects the shown view in the location (Scope's shallow route-sync
   * contract), without duplicate entries and dropping one-shot jump params.
   */
  const syncHistory = (path: string, mode: 'push' | 'replace' = 'push') => {
    const target = hrefFor(path);
    const loc = window.location;
    if (loc.pathname === target && !loc.search && !loc.hash) return;
    if (mode === 'replace') window.history.replaceState(null, '', target);
    else window.history.pushState(null, '', target);
  };

  // Non-admins may not stay on the policy or accounts route: normalize it to the agents.
  createEffect(
    refused,
    (denied) => {
      if (!denied) return;
      untrack(() => {
        const path = window.location.pathname;
        if (isHiveRoute(path) && ['policy', 'accounts'].includes(sectionFromRoute(path))) syncHistory('agents', 'replace');
      });
    },
  );

  const showAgents = () => {
    cancelLinks();
    setSection('agents');
    syncHistory('agents', 'push');
  };

  const onPopState = () => {
    const path = window.location.pathname;
    // Back may leave Hive before the host unmounts it.
    if (!isHiveRoute(path)) return;
    navigate(path);
  };

  const onDeepLink = (ev: Event) => {
    const ce = ev as CustomEvent<DeepLinkDetail>;
    const target = ce.detail?.path ?? ce.detail?.serviceRoute ?? ce.detail?.rawRoute;
    if (target) navigate(target);
  };
  onSettled(() => {
    window.addEventListener('workfort:deep-link', onDeepLink);
    window.addEventListener('popstate', onPopState);
    const poll = setInterval(() => {
      void store.refreshReplacements();
      void refreshIssues();
    }, REPLACEMENT_POLL_MS);
    // Follows the shown rollout, or looks for one started elsewhere.
    const rolloutPoll = setInterval(() => void store.refreshRollout(), ROLLOUT_POLL_MS);
    return () => {
      window.removeEventListener('workfort:deep-link', onDeepLink);
      window.removeEventListener('popstate', onPopState);
      clearInterval(poll);
      clearInterval(rolloutPoll);
    };
  });

  /** Reads the model issues; a denied or failed read leaves the last answer. */
  const refreshIssues = async () => {
    try {
      setModelIssues(await client().listModelIssues());
      setIssuesLoaded(true);
    } catch (err) {
      // 403: the caller may read no team's agents, so there is nothing to show.
      if (err instanceof APIError && err.status === 403) {
        setModelIssues([]);
        setIssuesLoaded(true);
      }
    }
  };

  const showIssues = () => {
    cancelLinks();
    setIssueFocus(undefined);
    setSection('model-issues');
    syncHistory('model-issues', 'push');
  };

  /**
   * Reads one list. A refused list is emptied, since nothing of it may be shown;
   * a failed one keeps its last answer. Either way its problem is recorded and returned.
   */
  const readList = async <T,>(
    read: Promise<T[]>,
    set: (v: T[]) => void,
    setProblem: (p: ListProblem | undefined) => void,
  ): Promise<ListProblem | undefined> => {
    try {
      const v = await read;
      set(v);
      setProblem(undefined);
      return undefined;
    } catch (err) {
      const p = listProblem(err);
      if (p.denied) set([]);
      setProblem(p);
      return p;
    }
  };

  const refreshAll = async () => {
    setLoading(true);
    setErrorMsg(null);
    const c = client();
    try {
      const [, teamsP, rolesP, agentsP] = await Promise.all([
        c.health().then(
          (h) => setHealth(h),
          () => setHealth(null),
        ),
        // Team Leads may read agents without team:read: the pages say why
        // teams are missing and fall back to the teams of their agents.
        readList(c.listTeams(), setTeams, setTeamsProblem),
        readList(c.listRoles(), setRoles, setRolesProblem),
        readList(c.listAgents(), setAgents, setAgentsProblem),
      ]);
      // The team list's refusal is explained on the pages that use it.
      const problems: [string, ListProblem | undefined][] = [
        ['Teams', teamsP?.denied ? undefined : teamsP],
        ['Roles', rolesP],
        ['Agents', agentsP],
      ];
      const notes = problems.flatMap(([what, p]) => (p ? [`${what}: ${p.denied ? `Permission denied: ${p.message}` : p.message}`] : []));
      if (notes.length > 0) setErrorMsg(notes.join(' · '));
    } finally {
      setLoading(false);
      setReady(true);
    }
  };

  createEffect(
    () => [client(), refreshCount()],
    () =>
      untrack(() => {
        void refreshAll();
        void refreshIssues();
        void store.load();
        void store.refreshRollout(true);
      }),
  );

  const navLink = (item: (typeof NAV)[number]) => {
    const path = () => (item.section === 'memory' ? memoryPath() : routeForState(item.section, rolesView(), accountsTab()));
    return (
      <a
        href={hrefFor(path())}
        aria-current={shown() === item.section ? 'page' : undefined}
        onClick={(ev) => {
          ev.preventDefault();
          cancelLinks();
          setSection(item.section);
          syncHistory(path(), 'push');
        }}
      >
        <NavIcon name={item.section} />
        {item.label}
      </a>
    );
  };

  // On a narrow screen the links scroll sideways: keep the current one in sight, also when it arrives late.
  let navLinks: HTMLElement | undefined;
  createEffect(
    () => [shown(), store.state.catalogAdmin, policyAdmin.value()],
    () => {
      const link = navLinks?.querySelector('a[aria-current="page"]');
      if (!navLinks || !link) return;
      const row = navLinks.getBoundingClientRect();
      const box = link.getBoundingClientRect();
      if (box.left < row.left || box.right > row.right) navLinks.scrollLeft += box.left + box.width / 2 - (row.left + row.width / 2);
    },
  );

  const alerts = (): JSX.Element => (
    <>
      <PauseBar pauses={pauses} teams={teams()} agents={agents()} />
      <Show when={modelIssues().length > 0 && shown() !== 'model-issues'}>
        <void-alert color="warning" data-model-issues-banner="">
          <void-alert-title>{issueSummary(modelIssues())}</void-alert-title>
          <void-alert-description>
            <a
              href={hrefFor('model-issues')}
              onClick={(ev) => {
                ev.preventDefault();
                showIssues();
              }}
            >
              Show the list
            </a>{' '}
            and choose another model.
          </void-alert-description>
        </void-alert>
      </Show>
      <Show when={linkError()} keyed>
        {(e) => (
          <void-alert
            color="error"
            aria-label={e.label ?? 'Document link'}
            ref={on('void-alert', {
              'void-close': (ev) => {
                ev.preventDefault();
                setLinkError(null);
              },
            })}
          >
            <void-alert-title>{e.title}</void-alert-title>
            <void-alert-description>{e.message}</void-alert-description>
            <void-alert-close>
              <button type="button" aria-label="Dismiss">
                &times;
              </button>
            </void-alert-close>
          </void-alert>
        )}
      </Show>
      <Show when={errorMsg()}>
        <void-alert color="warning">
          <void-alert-title>Unable to load full workspace data</void-alert-title>
          <void-alert-description>{errorMsg()}</void-alert-description>
        </void-alert>
      </Show>
    </>
  );

  /** One domain's page; kept in the DOM once opened so it keeps its state. */
  const Page = (p: { section: HiveSection; children: JSX.Element }) => (
    <void-page width="full" data-domain={p.section} hidden={shown() !== p.section}>
      <Show when={shown() === p.section}>{alerts()}</Show>
      {p.children}
    </void-page>
  );

  return (
    <div data-hive-app="">
      <style>{HIVE_CSS}</style>
      <void-shell nav="side">
        <void-sidebar aria-label="Teams">
          <void-brand>
            <span>Teams</span>
          </void-brand>
          {/* One list, so that a narrow screen keeps every link on one line that scrolls sideways. */}
          <void-nav-links aria-label="Teams" ref={(e: HTMLElement) => (navLinks = e)}>
            <span data-void-type="label" data-void-hide="narrow">
              Fleet
            </span>
            <For each={NAV.filter((n) => n.group === 'fleet' && (n.section !== 'policy' || policyAdmin.value()))}>{navLink}</For>
            <Show when={store.state.catalogAdmin}>
              <span data-void-type="label" data-void-hide="narrow">
                Providers
              </span>
              <For each={NAV.filter((n) => n.group === 'providers')}>{navLink}</For>
            </Show>
          </void-nav-links>
          <void-spacer />
          <void-stack gap="tight" aria-label="Teams status">
            {/* A narrow screen shows the status only when something is wrong. */}
            <void-state color={healthColor(health()?.status)} data-void-hide={!ready() || health()?.status === 'healthy' ? 'narrow' : undefined}>
              Teams {health()?.status ?? 'unknown'}
            </void-state>
            <void-button
              variant="outline"
              size="sm"
              data-void-hide="narrow"
              disabled={loading()}
              ref={on('void-button', { 'void-click': () => setRefreshCount((n) => n + 1) })}
            >
              {loading() ? 'Refreshing...' : 'Refresh'}
            </void-button>
          </void-stack>
        </void-sidebar>
        <main>
          <Page section="agents">
            <ErrorAlert title="Profiles could not be loaded" message={store.state.error} />
            <AgentsView
              store={store}
              pauses={pauses}
              teams={teams()}
              accountFilter={accountFilter()}
              onAccountFilter={setAccountFilter}
              teamFilter={teamFilter()}
              onTeamFilter={setTeamFilter}
              refresh={refreshCount()}
              roles={roles()}
              onAgentsChanged={() => void refreshAll()}
              inspect={agentRequest()}
              onInspectorClose={() => setPendingAgent('')}
            />
          </Page>
          <Page section="teams">
            <Show when={teamsOpened()}>
              <TeamsDomain
                client={client()}
                store={store}
                pauses={pauses}
                teams={teams()}
                teamsDenied={teamsDenied()}
                teamsProblem={teamsProblem()}
                agents={agents()}
                agentsProblem={agentsProblem()}
                roles={roles()}
                onRolesChanged={() => void refreshAll()}
                onTeamsChanged={() => void refreshAll()}
                refresh={refreshCount()}
                onShowAgents={(teamID) => {
                  setTeamFilter(teamID);
                  showAgents();
                }}
              />
            </Show>
          </Page>
          <Page section="roles">
            <Show when={rolesOpened()}>
              <RolesDomain
                client={client()}
                teams={teams()}
                teamsProblem={teamsProblem()}
                roles={roles()}
                rolesProblem={rolesProblem()}
                refresh={refreshCount()}
                view={rolesView()}
                onView={(view) => {
                  setRolesView(view);
                  if (shown() === 'roles') syncHistory(routeForState('roles', view, accountsTab()), 'push');
                }}
                openRole={openRole()}
                onOpenRole={(id) => {
                  setOpenRole(id);
                  if (!id) setHighlightDocID('');
                }}
                highlightDocID={highlightDocID()}
                onChanged={() => void refreshAll()}
              />
            </Show>
          </Page>
          <Page section="memory">
            <Show when={memoryOpened()}>
              <MemoryPanel
                client={client()}
                teams={teams()}
                teamsDenied={teamsDenied()}
                agents={agents()}
                refresh={refreshCount()}
                focus={memoryFocus()}
                ready={ready()}
                onScope={(level, ownerID) => {
                  cancelLinks();
                  const path = memoryRoute(level, ownerID);
                  setMemoryPath(path);
                  if (shown() === 'memory') syncHistory(path, 'replace');
                }}
                rolesHref={hrefFor('roles')}
                onShowRoles={() => {
                  cancelLinks();
                  setSection('roles');
                  setRolesView('roles');
                  syncHistory('roles', 'push');
                }}
              />
            </Show>
          </Page>
          <Page section="devices">
            <Show when={devicesOpened()}>
              <MyDevices client={client()} refresh={refreshCount()} />
            </Show>
          </Page>
          <Page section="policy">
            <Show when={policyOpened() && policyAdmin.value()}>
              <SetupGrantsView client={client()} teams={teams()} refresh={refreshCount()} />
            </Show>
          </Page>
          <Page section="model-issues">
            <ModelIssuesView
              issues={modelIssues()}
              loaded={issuesLoaded()}
              focus={issueFocus()}
              onOpenAgent={(id) => {
                openAgent(id);
                syncHistory('agents', 'push');
              }}
              onOpenTeams={() => {
                cancelLinks();
                setSection('teams');
                syncHistory('teams', 'push');
              }}
            />
          </Page>
          <Page section="accounts">
            <Show when={accountsOpened() && store.state.catalogAdmin}>
              <void-page-head>
                <span data-void-type="label">Providers</span>
                <h1>Accounts & Models</h1>
                <p>Provider accounts agents run on, the presets that tune their models, and the images of their runtimes.</p>
              </void-page-head>
              <void-tabs
                variant="underline"
                value={accountsTab()}
                ref={on('void-tabs', {
                  'void-change': (ev) => {
                    if (ev.target === ev.currentTarget) pickAccountsTab(ev.detail.value as AccountsTab);
                  },
                })}
              >
                <void-tabs-list aria-label="Accounts & Models">
                  <For each={offeredTabs()}>{(t) => <void-tabs-trigger value={t.value}>{t.label}</void-tabs-trigger>}</For>
                </void-tabs-list>
                <void-tabs-content value="accounts">
                  <Show when={accountsTab() === 'accounts'}>
                    <void-stack gap="group">
                      <AccountsView
                        store={store}
                        onShowAgents={(account) => {
                          setAccountFilter(account);
                          showAgents();
                        }}
                      />
                    </void-stack>
                  </Show>
                </void-tabs-content>
                <void-tabs-content value="presets">
                  <Show when={accountsTab() === 'presets'}>
                    <void-stack gap="group">
                      <PresetsView store={store} />
                    </void-stack>
                  </Show>
                </void-tabs-content>
                <void-tabs-content value="images">
                  <Show when={accountsTab() === 'images'}>
                    <void-stack gap="group">
                      <RuntimeImagesView client={client()} refresh={refreshCount()} />
                    </void-stack>
                  </Show>
                </void-tabs-content>
                <void-tabs-content value="tool-sets">
                  <Show when={accountsTab() === 'tool-sets'}>
                    <void-stack gap="group">
                      <ToolSetsView client={client()} refresh={refreshCount()} />
                    </void-stack>
                  </Show>
                </void-tabs-content>
                <void-tabs-content value="runtime-env">
                  <Show when={accountsTab() === 'runtime-env'}>
                    <void-stack gap="group">
                      <RuntimeEnvView client={client()} refresh={refreshCount()} />
                    </void-stack>
                  </Show>
                </void-tabs-content>
                <void-tabs-content value="keepers">
                  <Show when={accountsTab() === 'keepers'}>
                    <void-stack gap="group">
                      <KeepersView client={client()} refresh={refreshCount()} />
                    </void-stack>
                  </Show>
                </void-tabs-content>
              </void-tabs>
            </Show>
          </Page>
        </main>
      </void-shell>
    </div>
  );
}
