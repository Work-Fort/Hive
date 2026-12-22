import { createStore, reconcile } from 'solid-js';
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

  /** Changes the row of one agent in place. */
  function updateAgent(id: string, change: (row: AgentRow) => void): void {
    setState((s) => {
      for (const row of s.agents) if (row.agent.ID === id) change(row);
    });
  }

  async function load(): Promise<void> {
    const gen = ++generation;
    const c = client();
    setState((s) => {
      s.loading = true;
      s.error = '';
    });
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

      const [profiles, teamRows] = await Promise.all([
        loadAgentProfiles(c, agents),
        mapLimit(teams, CONCURRENCY, async (team): Promise<TeamRow> => {
          const row = { team, editable: canManage(team.ID) };
          try {
            return { ...row, profile: await c.getTeamProfile(team.ID) };
          } catch (err) {
            return { ...row, error: errorText(err) };
          }
        }),
      ]);
      // Replacement status is read later, for the rows in view: never block
      // the list on one read per agent.
      const known = new Map(state.agents.map((r) => [r.agent.ID, r.replacements]));
      const agentRows = agents.map((agent): AgentRow => {
        const p = profiles.get(agent.ID);
        return {
          agent,
          teamName: teamNames.get(agent.TeamID) ?? agent.TeamID,
          category: categorize(agent, leadIDs),
          editable: canManage(agent.TeamID) || (!!me && agent.LeadID === me.ID),
          manageable: canManage(agent.TeamID),
          replacements: known.get(agent.ID),
          ...(p?.error ? { error: p.error } : p?.profile ? { profile: p.profile } : {}),
        };
      });
      if (gen !== generation) return;
      setState((s) => {
        reconcile(accounts, 'name')(s.accounts);
        reconcile(presets, 'name')(s.presets);
        s.catalogAdmin = catalogAdmin;
        s.agents = sortRows(agentRows);
        s.teams = teamRows;
        s.loaded = true;
      });
      hydrated.clear();
    } catch (err) {
      if (gen === generation) {
        const error = errorText(err);
        setState((s) => {
          s.error = error;
        });
      }
    } finally {
      if (gen === generation) {
        setState((s) => {
          s.loading = false;
        });
      }
    }
  }

  /** Agents whose replacement status was read since the last load. */
  const hydrated = new Set<string>();

  /**
   * Reads the replacement status of the given agents that run in a VM of
   * their own, once per load: the rows in view and the open inspector.
   */
  async function hydrateReplacements(ids: string[]): Promise<void> {
    const c = client();
    const wanted = ids.filter((id) => {
      if (hydrated.has(id)) return false;
      const row = state.agents.find((r) => r.agent.ID === id);
      return !!row?.agent.NexusVMID;
    });
    wanted.forEach((id) => hydrated.add(id));
    await mapLimit(wanted, CONCURRENCY, async (id) => {
      const replacements = await c.getReplacements(id).catch(() => undefined);
      if (c !== client() || !replacements) return;
      updateAgent(id, (r) => {
        r.replacements = replacements;
      });
    });
  }

  /** Replaces one agent's profile after a save, without a full reload. */
  function applyAgentProfile(profile: AgentProfile): void {
    updateAgent(profile.agent_id, (r) => {
      r.profile = profile;
      r.error = undefined;
    });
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
      updateAgent(id, (r) => {
        if (replacements) r.replacements = replacements;
        // The user may have used the switch during the read.
        if (agent?.Switch && r.agent.Switch?.changed_at === changedAt) r.agent = { ...r.agent, Switch: agent.Switch };
      });
    });
  }

  /** Replaces an agent's record after a change, such as its project. */
  function patchAgent(agent: Agent): void {
    updateAgent(agent.ID, (r) => {
      r.agent = { ...agent, Switch: agent.Switch ?? r.agent.Switch };
    });
  }

  async function switchAgent(id: string, enabled: boolean, now = false): Promise<void> {
    const agent = await client().switchAgent(id, enabled, now);
    updateAgent(id, (r) => {
      r.agent = { ...r.agent, Switch: agent.Switch };
    });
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
    setState((s) => {
      if (!next) s.rollout = undefined;
      else if (s.rollout?.id === next.id) reconcile(next, 'agent_id')(s.rollout);
      else s.rollout = next;
    });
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
      else if (!current) clearRollout();
    } catch (err) {
      if (c === client() && err instanceof APIError && (err.status === 401 || err.status === 403)) {
        rolloutDenied = true;
        clearRollout();
      }
    }
  }

  function clearRollout(): void {
    setState((s) => {
      s.rollout = undefined;
    });
  }

  const dismissRollout = clearRollout;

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
    hydrateReplacements,
    applyAgentProfile,
    refreshReplacements,
    replaceAgent,
    switchAgent,
    patchAgent,
    account,
    modelsInUse,
    setRollout,
    refreshRollout,
    dismissRollout,
  };
}

/**
 * Every agent's profile in one request. Agents the list leaves out (created
 * since, or a server without GET /v1/agent-profiles) are read one by one.
 */
async function loadAgentProfiles(
  c: HiveClient,
  agents: Agent[],
): Promise<Map<string, { profile?: AgentProfile; error?: string }>> {
  const listed = await c.listAgentProfiles().catch((err: unknown) => {
    if (denied(err)) return undefined;
    throw err;
  });
  const out = new Map<string, { profile?: AgentProfile; error?: string }>((listed ?? []).map((p) => [p.agent_id, { profile: p }]));
  const missing = agents.filter((a) => !out.has(a.ID));
  await mapLimit(missing, CONCURRENCY, async (a) => {
    try {
      out.set(a.ID, { profile: await c.getAgentProfile(a.ID) });
    } catch (err) {
      out.set(a.ID, { error: errorText(err) });
    }
  });
  return out;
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
