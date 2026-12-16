import { createStore, reconcile } from 'solid-js/store';
import {
  APIError,
  Agent,
  AgentProfile,
  HiveClient,
  ModelPreset,
  ProviderAccount,
  Rollout,
  Team,
  TeamProfile,
} from '../api';
import { AgentRow, categorize, isReplacing, isSwitching, mapLimit, sortRows } from './model';
import { isActive, isRollout } from './rollout';

type TeamRef = Pick<Team, 'ID' | 'Name'>;

export interface TeamRow {
  team: TeamRef;
  editable: boolean;
  profile?: TeamProfile;
  error?: string;
}

interface ProfilesState {
  loading: boolean;
  loaded: boolean;
  error: string;
  /** agent:manage across all teams: accounts and presets can be changed. */
  catalogAdmin: boolean;
  accounts: ProviderAccount[];
  presets: ModelPreset[];
  agents: AgentRow[];
  teams: TeamRow[];
  /** The active account rollout, or the last one followed until it is dismissed. */
  rollout?: Rollout;
}

/** Profile reads in flight at once while the agent list loads. */
const CONCURRENCY = 8;

export function errorText(err: unknown): string {
  if (err instanceof APIError && err.status === 403) return `Permission denied: ${err.message}`;
  return err instanceof Error ? err.message : 'Request failed';
}

const denied = (err: unknown) => err instanceof APIError && err.status === 403;

export function createProfilesStore(client: () => HiveClient) {
  const [state, setState] = createStore<ProfilesState>({
    loading: false,
    loaded: false,
    error: '',
    catalogAdmin: false,
    accounts: [],
    presets: [],
    agents: [],
    teams: [],
  });
  let generation = 0;

  async function load(): Promise<void> {
    const gen = ++generation;
    const c = client();
    setState({ loading: true, error: '' });
    try {
      // Reading the catalog needs more than agent:read, so a caller without it
      // still gets a read-only agent list.
      const optional = <T,>(p: Promise<T[]>) =>
        p.catch((err: unknown) => {
          if (denied(err)) return [] as T[];
          throw err;
        });
      const [accounts, presets, listedTeams, agents, me, catalogAdmin] = await Promise.all([
        optional(c.listAccounts()),
        optional(c.listPresets()),
        optional(c.listTeams()),
        c.listAgents(),
        c.getMe().catch(() => undefined),
        c.canManageCatalog(),
      ]);

      // Listing teams needs team:manage; Team Leads see the teams of the agents
      // they can read, by ID.
      const teams: TeamRef[] =
        listedTeams.length > 0
          ? listedTeams
          : [...new Set(agents.map((a) => a.TeamID).filter(Boolean))].map((id) => ({ ID: id, Name: id }));
      const managed = await managedTeams(c, agents, catalogAdmin);
      const canManage = (teamID: string) => catalogAdmin || managed.has(teamID);
      const leadIDs = new Set(agents.map((a) => a.LeadID).filter((id): id is string => !!id));
      const teamNames = new Map(teams.map((t) => [t.ID, t.Name]));

      const [agentRows, teamRows] = await Promise.all([
        mapLimit(agents, CONCURRENCY, async (agent): Promise<AgentRow> => {
          const row = {
            agent,
            teamName: teamNames.get(agent.TeamID) ?? agent.TeamID,
            category: categorize(agent, leadIDs),
            editable: canManage(agent.TeamID) || (!!me && agent.LeadID === me.ID),
          };
          // The status is an extra: a failure to read it must not hide the profile.
          const replacements = agent.NexusVMID ? await c.getReplacements(agent.ID).catch(() => undefined) : undefined;
          try {
            return { ...row, replacements, profile: await c.getAgentProfile(agent.ID) };
          } catch (err) {
            return { ...row, replacements, error: errorText(err) };
          }
        }),
        mapLimit(teams, CONCURRENCY, async (team): Promise<TeamRow> => {
          const row = { team, editable: canManage(team.ID) };
          try {
            return { ...row, profile: await c.getTeamProfile(team.ID) };
          } catch (err) {
            return { ...row, error: errorText(err) };
          }
        }),
      ]);
      if (gen !== generation) return;
      setState('accounts', reconcile(accounts, { key: 'name' }));
      setState('presets', reconcile(presets, { key: 'name' }));
      setState({ catalogAdmin, agents: sortRows(agentRows), teams: teamRows, loaded: true });
    } catch (err) {
      if (gen === generation) setState('error', errorText(err));
    } finally {
      if (gen === generation) setState('loading', false);
    }
  }

  /** Replaces one agent's profile after a save, without a full reload. */
  function applyAgentProfile(profile: AgentProfile): void {
    setState('agents', (r) => r.agent.ID === profile.agent_id, (r) => ({ ...r, profile, error: undefined }));
    void refreshReplacements((r) => r.agent.ID === profile.agent_id);
  }

  /** Reads the replacement and switch status again; a failed read keeps the last one. */
  async function refreshReplacements(
    which: (row: AgentRow) => boolean = (r) => isReplacing(r) || isSwitching(r),
  ): Promise<void> {
    const c = client();
    const rows = state.agents
      .filter((r) => r.agent.NexusVMID && which(r))
      .map((r) => ({ id: r.agent.ID, switchable: !!r.agent.Switch, changedAt: r.agent.Switch?.changed_at }));
    await mapLimit(rows, CONCURRENCY, async ({ id, switchable, changedAt }) => {
      const [replacements, agent] = await Promise.all([
        c.getReplacements(id).catch(() => undefined),
        switchable ? c.getAgent(id).catch(() => undefined) : undefined,
      ]);
      if (c !== client()) return;
      setState('agents', (r) => r.agent.ID === id, (r) => ({
        ...r,
        ...(replacements && { replacements }),
        // The user may have used the switch during the read.
        ...(agent?.Switch && r.agent.Switch?.changed_at === changedAt && { agent: { ...r.agent, Switch: agent.Switch } }),
      }));
    });
  }

  async function switchAgent(id: string, enabled: boolean, now = false): Promise<void> {
    const agent = await client().switchAgent(id, enabled, now);
    setState('agents', (r) => r.agent.ID === id, (r) => ({ ...r, agent: { ...r.agent, Switch: agent.Switch } }));
  }

  async function replaceAgent(id: string): Promise<void> {
    await client().replaceAgent(id);
    await refreshReplacements((r) => r.agent.ID === id);
  }

  /**
   * Shows a rollout. One that just ended reloads the agents, whose profiles it
   * changed. An older copy of the shown rollout is ignored.
   */
  function setRollout(next: Rollout | undefined): void {
    const current = state.rollout;
    // Read before the store changes: current is a live view of it.
    const ended = !!next && current?.id === next.id && isActive(current.state) && !isActive(next.state);
    if (next && current?.id === next.id) {
      if (Date.parse(next.updated_at) < Date.parse(current.updated_at)) return;
      next = { ...next, agents: next.agents ?? current.agents };
    }
    setState('rollout', next && reconcile(next, { key: 'agent_id' }));
    if (ended) void load();
  }

  /** Set when the caller may not read rollouts; only an initial read tries again. */
  let rolloutDenied = false;

  /**
   * Reads the shown rollout while it is active; otherwise looks for an active
   * one, which may have been started elsewhere (the CLI or another browser).
   * An ended rollout stays shown until another one starts or it is dismissed.
   * Without permission to read rollouts there is nothing to show; other
   * failures keep the last state.
   */
  async function refreshRollout(initial = false): Promise<void> {
    if (initial) rolloutDenied = false;
    if (rolloutDenied) return;
    const c = client();
    const current = state.rollout;
    const following = !!current && isActive(current.state);
    try {
      const next = await c.getRollout(following ? current.id : 'active');
      if (c !== client() || state.rollout?.id !== current?.id) return;
      if (isRollout(next)) setRollout(next);
      else if (!current) setState('rollout', undefined);
    } catch (err) {
      if (c === client() && err instanceof APIError && (err.status === 401 || err.status === 403)) {
        rolloutDenied = true;
        setState('rollout', undefined);
      }
    }
  }

  const dismissRollout = () => setState('rollout', undefined);

  const account = (name: string | undefined) => state.accounts.find((a) => a.name === name);

  /** Models that agents already run on an account. */
  const modelsInUse = (name: string): string[] => [
    ...new Set(
      state.agents
        .map((r) => r.profile?.effective)
        .filter((e) => e?.account === name)
        .map((e) => e!.model),
    ),
  ];

  return {
    state,
    client,
    load,
    applyAgentProfile,
    refreshReplacements,
    replaceAgent,
    switchAgent,
    account,
    modelsInUse,
    setRollout,
    refreshRollout,
    dismissRollout,
  };
}

/** Team IDs the caller manages, found by probing one agent in each team. */
async function managedTeams(
  c: HiveClient,
  agents: Agent[],
  catalogAdmin: boolean,
): Promise<Set<string>> {
  if (catalogAdmin) return new Set();
  const sample = new Map(agents.map((a) => [a.TeamID, a.ID]));
  const checks = await mapLimit([...sample], CONCURRENCY, async ([teamID, agentID]) =>
    (await c.canManageAgent(agentID)) ? teamID : undefined,
  );
  return new Set(checks.filter((id): id is string => id !== undefined));
}

export type ProfilesStore = ReturnType<typeof createProfilesStore>;
