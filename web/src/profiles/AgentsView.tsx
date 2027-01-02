import { For, Show, createEffect, createMemo, createSignal, untrack } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import { APIError, type Agent, type Role, type Team } from '../api';
import { createRights } from '../rights';
import { AgentProjectDialog } from '../projects/ProjectsCard';
import { FleetIcon } from '../icons';
import { FortActions, StopDialog } from '../pause/controls';
import { type StopRequest, isStop, ownPause, pauseCaption, stopAgents, stopAll } from '../pause/model';
import type { PauseStore } from '../pause/store';
import { formatMoment } from '../time';
import { MenuItem, RowMenu, plural } from '../ui';
import {
  AUTO_SWITCH_FILTERS,
  AgentFilters,
  AgentRow,
  AutoSwitchFilter,
  LIFECYCLES,
  Lifecycle,
  NO_FILTERS,
  PAGE_SIZES,
  Persistence,
  ProfileState,
  SWITCH_FILTERS,
  SwitchFilter,
  agentState,
  autoSwitchState,
  filterChoices,
  modelFilterChoices,
  filterRows,
  hasFilters,
  isLeased,
  isOnDemand,
  isPersistent,
  isReplacing,
  driftView,
  profileDrift,
  isSwitching,
  paginate,
  popoverFilterCount,
  profileState,
  roleOf,
  rowCredential,
  rowProvider,
} from './model';
import { DisableDialog } from './AgentSwitch';
import { AgentInspector, InspectorTab } from './AgentInspector';
import { CreateAgentDrawer } from './CreateAgentDrawer';
import { EditorTarget, ProfileEditor } from './ProfileEditor';
import { RolloutDialog } from './RolloutDialog';
import { RolloutProgress } from './RolloutProgress';
import { isActive } from './rollout';
import { ConfirmDialog } from './shared';
import { ProfilesStore, errorText } from './store';

const SOURCE_LABEL: Record<ProfileState, string> = {
  own: 'Own profile',
  partial: 'Partly overridden',
  inherited: 'Team default',
  unresolved: 'Does not resolve',
  none: 'Not configured',
};

const PERSISTENCE_LABEL: Record<Exclude<Persistence, ''>, string> = {
  persistent: 'Persistent VM',
  ondemand: 'On-demand',
};

export const DEFAULT_PAGE_SIZE = 50;

/** A status of Hive, such as already_running, as words. */
const words = (status: string) => status.replaceAll('_', ' ');

/** The default Agents view: the whole fleet, filtered, paged and inspectable. */
export function AgentsView(props: {
  store: ProfilesStore;
  pauses: PauseStore;
  /** Account name to show, or empty for all. */
  accountFilter: string;
  onAccountFilter: (account: string) => void;
  /** Team ID to show, or empty for all. */
  teamFilter: string;
  onTeamFilter: (teamID: string) => void;
  /** Teams the caller can read, for the Team filter and project dialog. */
  teams: Team[];
  /** Reloads inspector reads whenever this changes. */
  refresh: number;
  /** Offered when assigning roles to an agent. */
  roles: Role[];
  /** Called after an agent was created or deleted. */
  onAgentsChanged?: () => void;
  /** Opens the inspector of this agent; each new object opens it again. */
  inspect?: { id: string };
  /** Called when the inspector is closed. */
  onInspectorClose?: () => void;
}) {
  const { store } = props;
  const [search, setSearch] = createSignal('');
  const [lifecycle, setLifecycle] = createSignal<Lifecycle>('all');
  const [model, setModel] = createSignal('');
  const [autoSwitch, setAutoSwitch] = createSignal<AutoSwitchFilter>('');
  const [provider, setProvider] = createSignal('');
  const [credential, setCredential] = createSignal('');
  const [switchState, setSwitchState] = createSignal<SwitchFilter>('');
  const [source, setSource] = createSignal<'' | ProfileState>('');
  const [persistence, setPersistence] = createSignal<Persistence>('');
  const [advanced, setAdvanced] = createSignal(false);
  const [page, setPage] = createSignal(1);
  const [pageSize, setPageSize] = createSignal(DEFAULT_PAGE_SIZE);
  const [selected, setSelected] = createSignal<string[]>([]);
  const [inspecting, setInspecting] = createSignal('');
  const [inspectorTab, setInspectorTab] = createSignal<InspectorTab>('profile');
  const [editing, setEditing] = createSignal<EditorTarget>();
  const [resetting, setResetting] = createSignal<AgentRow>();
  const [disabling, setDisabling] = createSignal<AgentRow>();
  const [replacing, setReplacing] = createSignal<AgentRow>();
  const [projectFor, setProjectFor] = createSignal<Agent>();
  const [rollingOut, setRollingOut] = createSignal<AgentRow[]>();
  const [creating, setCreating] = createSignal(false);
  const [deleting, setDeleting] = createSignal<AgentRow>();
  /** The agent that Nexus kept from being deleted. */
  const [forcing, setForcing] = createSignal<AgentRow>();
  const [recovering, setRecovering] = createSignal<AgentRow>();
  const [stopping, setStopping] = createSignal<StopRequest>();
  const can = createRights(
    () => ({ client: store.client(), teams: props.teams.map((t) => t.ID), refresh: props.refresh }),
    ['agent:manage', 'team:manage', 'agent:wake'],
  );
  /** Creating an agent also makes it a member of its team. */
  const createTeams = () => props.teams.filter((t) => can('agent:manage', t.ID) && can('team:manage', t.ID));
  let table: HTMLElementTagNameMap['void-table'] | undefined;

  const rows = () => store.state.agents;
  const choices = createMemo(() => filterChoices(rows(), store.state.accounts));
  const showCredentials = () => choices().credentials.length > 0;
  const teamOptions = createMemo(() => {
    const known = new Map(props.teams.map((t) => [t.ID, t.Name]));
    for (const r of rows()) if (!known.has(r.agent.TeamID)) known.set(r.agent.TeamID, r.teamName);
    return [...known].filter(([id]) => id).map(([ID, Name]) => ({ ID, Name })).sort((a, b) => a.Name.localeCompare(b.Name));
  });
  // A reload can drop the chosen value; a filter that is no longer offered must not apply.
  const offered = (value: string, list: string[]) => (list.includes(value) ? value : '');
  // Models used on the chosen account; a model no agent there runs does not apply.
  const modelOptions = createMemo(() => modelFilterChoices(rows(), store.state.accounts, { model: '', account: props.accountFilter }).models);
  const modelFilter = createMemo(() => offered(model(), modelOptions()));
  // Accounts serving an agent on the chosen model, or every account.
  const accountOptions = createMemo(() => modelFilterChoices(rows(), store.state.accounts, { model: modelFilter(), account: '' }).accounts);
  /** Picks a model, dropping an account that serves no agent on it. */
  const pickModel = (value: string) => {
    setModel(value);
    if (value && props.accountFilter && !modelFilterChoices(rows(), store.state.accounts, { model: value, account: '' }).accounts.includes(props.accountFilter)) {
      props.onAccountFilter('');
    }
  };
  /** Picks an account, dropping a model no agent on it runs. */
  const pickAccount = (value: string) => {
    if (value && model() && !modelFilterChoices(rows(), store.state.accounts, { model: '', account: value }).models.includes(model())) setModel('');
    props.onAccountFilter(value);
  };
  const filters = createMemo(
    (): AgentFilters => ({
      search: search(),
      category: lifecycle(),
      team: props.teamFilter,
      account: props.accountFilter,
      model: modelFilter(),
      autoSwitch: autoSwitch(),
      provider: offered(provider(), choices().providers),
      credential: offered(credential(), choices().credentials),
      switchState: switchState(),
      source: source(),
      persistence: persistence(),
    }),
  );
  const clearFilters = () => {
    setSearch(NO_FILTERS.search);
    setLifecycle(NO_FILTERS.category);
    props.onTeamFilter(NO_FILTERS.team);
    setModel(NO_FILTERS.model);
    setAutoSwitch(NO_FILTERS.autoSwitch);
    setProvider(NO_FILTERS.provider);
    setCredential(NO_FILTERS.credential);
    setSwitchState(NO_FILTERS.switchState);
    setSource(NO_FILTERS.source);
    setPersistence(NO_FILTERS.persistence);
    props.onAccountFilter(NO_FILTERS.account);
  };
  const visible = createMemo(() => filterRows(rows(), store.state.accounts, filters()));
  // Any change of the filters starts again at the first page.
  createEffect(
    () => JSON.stringify(filters()),
    () => {
      setPage(1);
    },
  );
  const shown = createMemo(() => paginate(visible(), page(), pageSize()));
  const pageIDs = () => shown().items.map((r) => r.agent.ID);

  // Read the replacement status of the persistent agents in view only.
  createEffect(
    () => [...pageIDs(), inspecting()].join(' '),
    (ids) => untrack(() => void store.hydrateReplacements(ids.split(' ').filter(Boolean))),
  );

  const anyEditable = () => rows().some((r) => r.editable);
  const targets = () => rows().filter((r) => r.editable && selected().includes(r.agent.ID));
  /** The selected agents that the user may pause, by the pause each has itself. */
  const pausable = createMemo(() => {
    const ids = new Set(selected());
    const paused = props.pauses.snapshot().agents;
    const list = rows()
      .filter((r) => ids.has(r.agent.ID) && props.pauses.mayTeam(r.agent.TeamID))
      .map((r) => ({ agent: r.agent, pause: ownPause(paused, r.agent.ID) }));
    return {
      any: list.length > 0,
      running: list.filter((a) => !a.pause).map((a) => a.agent),
      paused: list.filter((a) => a.pause).map((a) => a.agent),
      // Paused agents can still be stopped at once.
      stoppable: list.filter((a) => !isStop(a.pause)).map((a) => a.agent),
    };
  });
  const pauseSelected = async () => {
    if (await props.pauses.pause({ agent_ids: pausable().running.map((a) => a.ID) })) select([]);
  };
  const resumeSelected = async () => {
    if (await props.pauses.resume([{ agent_ids: pausable().paused.map((a) => a.ID) }])) select([]);
  };
  const rolloutActive = () => !!store.state.rollout && isActive(store.state.rollout.state);

  // The table only knows the rows of this page; the rest of the selection is kept here.
  createEffect(
    () => {
      const ids = new Set(pageIDs());
      return selected().filter((id) => ids.has(id));
    },
    (onPage) => {
      if (table) table.value = onPage;
    },
  );
  const select = (ids: string[]) => setSelected([...new Set(ids)]);
  /** Every agent the filters match that can be selected, on all pages. */
  const matching = createMemo(() => visible().filter((r) => r.editable).map((r) => r.agent.ID));
  const allSelected = createMemo(() => {
    const ids = new Set(selected());
    return matching().every((id) => ids.has(id));
  });

  const inspected = () => rows().find((r) => r.agent.ID === inspecting());
  const inspect = (id: string, tab: InspectorTab = 'profile') => {
    setInspectorTab(tab);
    setInspecting(id);
  };
  createEffect(
    () => props.inspect,
    (req) => {
      if (req) untrack(() => inspect(req.id));
    },
  );

  const closeRollout = (started: boolean) => {
    if (started) select([]);
    setRollingOut(undefined);
  };
  const closeEditor = (saved: boolean) => {
    if (saved && editing()?.type === 'bulk') select([]);
    setEditing(undefined);
  };

  const reset = async (row: AgentRow, apply: boolean) => {
    const saved = await store.client().deleteAgentProfile(row.agent.ID, apply);
    store.applyAgentProfile(saved);
    const followed = row.profile?.team_default ? 'It follows the team default now.' : 'It has no profile now.';
    toast(
      saved.warnings?.length
        ? { color: 'warning', title: `${row.agent.Name} was reset, but it needs a replacement`, description: `${followed} ${saved.warnings.join(' ')}` }
        : { color: 'success', title: `${row.agent.Name} was reset`, description: followed },
    );
  };

  const replace = async (row: AgentRow) => {
    await store.replaceAgent(row.agent.ID);
    toast({ color: 'success', title: `${row.agent.Name} will be replaced`, description: 'It finishes its current turn first.' });
  };

  const enable = async (row: AgentRow) => {
    try {
      await store.switchAgent(row.agent.ID, true);
    } catch (err) {
      toast({ color: 'error', title: `${row.agent.Name} was not changed`, description: String((err as Error).message ?? err) });
    }
  };

  const wake = async (row: AgentRow) => {
    try {
      const { status } = await store.client().wakeAgent(row.agent.ID);
      toast({ color: 'success', description: `${row.agent.Name}: ${words(status)}` });
      void store.refreshReplacements((r) => r.agent.ID === row.agent.ID);
    } catch (err) {
      toast({ color: 'error', title: `${row.agent.Name} was not changed`, description: errorText(err) });
    }
  };

  const recover = async (row: AgentRow) => {
    const { action, reason } = await store.client().recoverAgent(row.agent.ID);
    toast({
      color: action === 'queued' ? 'success' : 'warning',
      description: `${row.agent.Name}: ${words(action)}${reason ? ` (${words(reason)})` : ''}`,
    });
    void store.refreshReplacements((r) => r.agent.ID === row.agent.ID);
  };

  const changed = () => {
    void store.load();
    props.onAgentsChanged?.();
  };

  const remove = async (row: AgentRow, force = false) => {
    const { ID, Name } = row.agent;
    try {
      await store.client().deleteAgent(ID, force);
    } catch (err) {
      // Forcing needs the right on all teams.
      if (force || !(err instanceof APIError) || err.code !== 'nexus_unreachable' || !can('agent:manage')) throw err;
      setForcing(row);
      return;
    }
    toast({ color: 'success', description: `Deleted ${Name}.` });
    if (inspecting() === ID) {
      setInspecting('');
      props.onInspectorClose?.();
    }
    setSelected((ids) => ids.filter((id) => id !== ID));
    changed();
  };

  /** Starting, recovering and deleting the agent, as far as the user may. */
  const lifecycleMenu = (row: AgentRow): { start: MenuItem[]; remove: MenuItem[] } => ({
    start: [
      ...(row.manageable || can('agent:wake', row.agent.TeamID)
        ? [{ value: 'wake', label: 'Wake agent', disabled: row.agent.Switch?.enabled === false }]
        : []),
      ...(row.editable ? [{ value: 'recover', label: 'Recover agent' }] : []),
    ],
    remove: row.manageable ? [{ value: 'delete', label: 'Delete agent', destructive: true, separated: true }] : [],
  });
  const menuFor = (row: AgentRow): MenuItem[] => {
    const { start, remove } = lifecycleMenu(row);
    return [...profileMenu(row), ...start, ...switchMenu(row), ...remove];
  };
  const profileMenu = (row: AgentRow): MenuItem[] => {
    if (!row.editable) return [];
    const items: MenuItem[] = [{ value: 'project', label: row.agent.Project ? 'Change project' : 'Set project' }];
    if (row.replacements?.available) {
      items.push({
        value: 'replace',
        label: 'Replace',
        disabled: isReplacing(row) || isSwitching(row) || row.agent.Switch?.enabled === false,
      });
    }
    if (row.profile?.profile) items.push({ value: 'reset', label: 'Reset to default' });
    return items;
  };
  const switchMenu = (row: AgentRow): MenuItem[] => {
    if (!row.editable || !row.agent.Switch || !row.replacements?.available) return [];
    return [
      row.agent.Switch.enabled
        ? { value: 'disable', label: 'Disable', destructive: true, separated: true, disabled: isSwitching(row) }
        : { value: 'enable', label: 'Enable', separated: true, disabled: isSwitching(row) },
    ];
  };
  const onMenu = (row: AgentRow, value: string) => {
    if (value === 'project') setProjectFor(row.agent);
    else if (value === 'replace') setReplacing(row);
    else if (value === 'reset') setResetting(row);
    else if (value === 'disable') setDisabling(row);
    else if (value === 'enable') void enable(row);
    else if (value === 'wake') void wake(row);
    else if (value === 'recover') setRecovering(row);
    else if (value === 'delete') setDeleting(row);
  };

  /** Removable chips for the filters in force. */
  const chips = createMemo(() => {
    const f = filters();
    const list: { key: string; label: string; clear: () => void }[] = [];
    if (f.search.trim()) list.push({ key: 'search', label: `Search: ${f.search.trim()}`, clear: () => setSearch('') });
    if (f.category !== 'all') {
      list.push({ key: 'lifecycle', label: LIFECYCLES.find((l) => l.value === f.category)!.label, clear: () => setLifecycle('all') });
    }
    if (f.team) list.push({ key: 'team', label: `Team: ${teamOptions().find((t) => t.ID === f.team)?.Name ?? f.team}`, clear: () => props.onTeamFilter('') });
    if (f.account) list.push({ key: 'account', label: `Account: ${f.account}`, clear: () => props.onAccountFilter('') });
    if (f.model) list.push({ key: 'model', label: `Model: ${f.model}`, clear: () => setModel('') });
    if (f.autoSwitch) {
      list.push({ key: 'auto-switch', label: AUTO_SWITCH_FILTERS.find((s) => s.value === f.autoSwitch)!.label, clear: () => setAutoSwitch('') });
    }
    if (f.provider) list.push({ key: 'provider', label: `Provider: ${f.provider}`, clear: () => setProvider('') });
    if (f.credential) list.push({ key: 'credential', label: `Credential: ${f.credential}`, clear: () => setCredential('') });
    if (f.switchState) {
      list.push({ key: 'switch', label: SWITCH_FILTERS.find((s) => s.value === f.switchState)!.label, clear: () => setSwitchState('') });
    }
    if (f.source) list.push({ key: 'source', label: `Source: ${SOURCE_LABEL[f.source]}`, clear: () => setSource('') });
    if (f.persistence) list.push({ key: 'persistence', label: PERSISTENCE_LABEL[f.persistence], clear: () => setPersistence('') });
    return list;
  });
  // At most four controls in the line: three chips and Clear all, or two chips, Clear all and the menu with the rest.
  const inlineChips = () => (chips().length > 3 ? chips().slice(0, 2) : chips());
  const hiddenChips = () => chips().slice(inlineChips().length);

  return (
    <>
      <void-page-head data-agents-head="">
        <h1>Agents</h1>
        <p>Persistent leads and on-demand workers in one roster. Select any row to open the inspector.</p>
        <FortActions pauses={props.pauses} onStop={() => setStopping(stopAll(rows().length))} />
      </void-page-head>

      <FleetFigures store={store} />
      <RolloutProgress store={store} />

      <void-section aria-label="Agent roster">
        <void-toolbar aria-label="Agent filters">
          <void-input
            type="search"
            placeholder="Search agents, models, IDs…"
            aria-label="Search agents"
            value={search()}
            ref={on('void-input', { 'void-input': (ev) => setSearch(ev.detail.value) })}
          />
          <void-select aria-label="Team" value={props.teamFilter} ref={on('void-select', { 'void-change': (ev) => props.onTeamFilter(ev.detail.value) })}>
            <select>
              <option value="">All teams</option>
              <For each={teamOptions()}>{(t) => <option value={t.ID}>{t.Name}</option>}</For>
            </select>
          </void-select>
          <void-popover align="end">
            <void-popover-trigger>
              <void-button variant="outline" aria-label="Filters">
                Filters
                <Show when={popoverFilterCount(filters()) > 0}>
                  {' '}
                  <void-badge size="sm" color="info">
                    {popoverFilterCount(filters())}
                  </void-badge>
                </Show>
              </void-button>
            </void-popover-trigger>
            <void-popover-content aria-label="More filters">
              <void-stack gap="inside">
                <FilterSelect label="Account" value={props.accountFilter} any="All accounts" options={accountOptions().map((a) => ({ value: a, label: a }))} onChange={pickAccount} />
                <FilterSelect label="Model" value={modelFilter()} any="All models" options={modelOptions().map((m) => ({ value: m, label: m }))} onChange={pickModel} />
                <FilterSelect
                  label="Auto switch"
                  value={autoSwitch()}
                  any={AUTO_SWITCH_FILTERS[0].label}
                  options={AUTO_SWITCH_FILTERS.slice(1)}
                  onChange={(v) => setAutoSwitch(v as AutoSwitchFilter)}
                />
                <FilterSelect
                  label="Lifecycle"
                  value={lifecycle() === 'all' ? '' : lifecycle()}
                  any={LIFECYCLES[0].label}
                  options={LIFECYCLES.slice(1)}
                  onChange={(v) => setLifecycle((v || 'all') as Lifecycle)}
                />
                <FilterSelect label="Provider" value={filters().provider} any="All providers" options={choices().providers.map((p) => ({ value: p, label: p }))} onChange={setProvider} />
                <Show when={showCredentials()}>
                  <FilterSelect
                    label="Credential"
                    value={filters().credential}
                    any="All credentials"
                    options={choices().credentials.map((c) => ({ value: c, label: c }))}
                    onChange={setCredential}
                  />
                </Show>
                <FilterSelect
                  label="Switch / State"
                  value={switchState()}
                  any={SWITCH_FILTERS[0].label}
                  options={SWITCH_FILTERS.slice(1)}
                  onChange={(v) => setSwitchState(v as SwitchFilter)}
                />
                <FilterSelect
                  label="Profile source"
                  value={source()}
                  any="Any source"
                  options={(Object.keys(SOURCE_LABEL) as ProfileState[]).map((k) => ({ value: k, label: SOURCE_LABEL[k] }))}
                  onChange={(v) => setSource(v as '' | ProfileState)}
                />
                <void-field label="Persistence">
                  <void-segmented-control
                    size="sm"
                    aria-label="Persistence"
                    value={persistence() || 'all'}
                    ref={on('void-segmented-control', {
                      'void-change': (ev) => setPersistence((ev.detail.value === 'all' ? '' : ev.detail.value) as Persistence),
                    })}
                  >
                    <void-segmented-control-item value="all">All</void-segmented-control-item>
                    <void-segmented-control-item value="persistent">Persistent VM</void-segmented-control-item>
                    <void-segmented-control-item value="ondemand">On-demand</void-segmented-control-item>
                  </void-segmented-control>
                </void-field>
                <void-actions>
                  <void-button variant="outline" size="sm" disabled={!hasFilters(filters())} ref={on('void-button', { 'void-click': clearFilters })}>
                    Clear all
                  </void-button>
                </void-actions>
              </void-stack>
            </void-popover-content>
          </void-popover>
          <RowMenu
            label="More actions"
            items={[
              ...(createTeams().length > 0 ? [{ value: 'create', label: 'New agent' }] : []),
              { value: 'advanced', label: advanced() ? 'Hide advanced columns' : 'Show advanced columns' },
              { value: 'reset', label: 'Reset filters', disabled: !hasFilters(filters()) },
            ]}
            onSelect={(v) => (v === 'create' ? setCreating(true) : v === 'advanced' ? setAdvanced((on) => !on) : clearFilters())}
          />
        </void-toolbar>

        <Show when={chips().length > 0}>
          <void-toolbar aria-label="Active filters">
            <For each={inlineChips()}>
              {(chip) => (
                <void-tag size="sm" removable ref={on('void-tag', { 'void-remove': () => chip.clear() })}>
                  {chip.label}
                </void-tag>
              )}
            </For>
            <void-button variant="outline" size="sm" ref={on('void-button', { 'void-click': clearFilters })}>
              Clear all
            </void-button>
            <RowMenu
              label="More actions"
              items={hiddenChips().map((c) => ({ value: c.key, label: `Remove ${c.label}` }))}
              onSelect={(key) => hiddenChips().find((c) => c.key === key)?.clear()}
            />
          </void-toolbar>
        </Show>

        <p role="status" data-void-type="caption">
          <Show when={shown().total > 0} fallback="No agents match">
            Showing {shown().first} to {shown().last} of {plural(shown().total, 'agent')}
          </Show>
          {shown().total !== rows().length ? ` (filtered from ${rows().length.toLocaleString('en-US')})` : ''}
        </p>

        <Show when={selected().length > 0}>
          <void-toolbar aria-label="Selected agents">
            <span>
              <strong>{selected().length.toLocaleString('en-US')}</strong> selected
            </span>
            <void-button
              size="sm"
              variant="filled"
              disabled={targets().length === 0}
              ref={on('void-button', { 'void-click': () => setEditing({ type: 'bulk', rows: targets() }) })}
            >
              Edit selected
            </void-button>
            {/* Four controls fit in the line: the pause buttons send the rollout to the menu. */}
            <Show when={!pausable().any}>
              <void-button
                size="sm"
                disabled={targets().length === 0 || rolloutActive()}
                title={
                  rolloutActive()
                    ? store.state.rollout?.scope === 'auto'
                      ? 'An automatic rollout is active. Wait for it to finish.'
                      : 'Another rollout is active. Wait for it, or cancel it first.'
                    : ''
                }
                ref={on('void-button', { 'void-click': () => setRollingOut(targets()) })}
              >
                Move or roll out
              </void-button>
            </Show>
            <Show when={pausable().running.length > 0}>
              <void-button size="sm" variant="outline" disabled={props.pauses.busy()} ref={on('void-button', { 'void-click': () => void pauseSelected() })}>
                <FleetIcon name="pause" />
                Pause selected
              </void-button>
            </Show>
            <Show when={pausable().any && pausable().running.length === 0}>
              <void-button size="sm" variant="outline" disabled={props.pauses.busy()} ref={on('void-button', { 'void-click': () => void resumeSelected() })}>
                <FleetIcon name="resume" />
                Resume selected
              </void-button>
            </Show>
            <Show when={pausable().stoppable.length > 0}>
              <void-button size="sm" variant="outline" color="error" ref={on('void-button', { 'void-click': () => setStopping(stopAgents(pausable().stoppable)) })}>
                <FleetIcon name="stop" />
                Stop selected
              </void-button>
            </Show>
            <RowMenu
              label="More actions"
              items={[
                ...(pausable().any ? [{ value: 'rollout', label: 'Move or roll out', disabled: targets().length === 0 || rolloutActive() }] : []),
                ...(pausable().running.length > 0 && pausable().paused.length > 0 ? [{ value: 'resume', label: 'Resume selected' }] : []),
                { value: 'all', label: 'Select all matching', disabled: allSelected() },
                { value: 'clear', label: 'Clear selection' },
              ]}
              onSelect={(v) => {
                if (v === 'rollout') setRollingOut(targets());
                else if (v === 'resume') void resumeSelected();
                else select(v === 'all' ? matching() : []);
              }}
            />
          </void-toolbar>
        </Show>

        <Show
          when={shown().items.length > 0}
          fallback={
            <void-empty size="sm">
              <h3>{store.state.loading && !store.state.loaded ? 'Loading agents…' : 'No agents match'}</h3>
              <p>{hasFilters(filters()) ? 'Change the search or filters.' : 'Agents appear here once they are registered.'}</p>
            </void-empty>
          }
        >
          <void-table
            selectable={anyEditable() ? '' : undefined}
            stack="48rem"
            hoverable
            aria-label="Agent profiles"
            ref={[
              (el) => (table = el),
              on('void-table', {
                'void-change': (ev) => {
                  if (ev.target !== ev.currentTarget) return;
                  const ids = new Set(untrack(pageIDs));
                  select([...untrack(selected).filter((id) => !ids.has(id)), ...ev.detail.value]);
                },
              }),
            ]}
          >
            <table>
              <thead>
                <tr>
                  <Show when={anyEditable()}>
                    <th data-stack="select">
                      <void-checkbox aria-label="Select all agents on this page" />
                    </th>
                  </Show>
                  <th data-stack="title">Agent</th>
                  <th>State</th>
                  <th>Team / Project</th>
                  <th>Role</th>
                  <th>Model / Account</th>
                  <Show when={advanced()}>
                    <th>Runtime</th>
                    <th>Credential</th>
                    <th>Source</th>
                    <th data-align="end">Revision</th>
                    <th>VM / Lease</th>
                  </Show>
                  <th data-stack="actions">Actions</th>
                </tr>
              </thead>
              <tbody>
                <For each={shown().items}>
                  {(row) => (
                    <AgentTableRow
                      row={row}
                      selectable={anyEditable()}
                      advanced={advanced()}
                      active={inspecting() === row.agent.ID}
                      credential={rowCredential(row, store.state.accounts)}
                      pause={pauseCaption(props.pauses.snapshot(), row.agent, row.teamName)}
                      menu={menuFor(row)}
                      onInspect={(tab) => inspect(row.agent.ID, tab)}
                      onMenu={(v) => onMenu(row, v)}
                    />
                  )}
                </For>
              </tbody>
            </table>
          </void-table>
        </Show>

        <Show when={shown().total > 0}>
          <void-toolbar aria-label="Pages">
            <span data-void-type="caption">Rows per page</span>
            <void-select
              size="sm"
              aria-label="Rows per page"
              value={String(pageSize())}
              ref={on('void-select', {
                'void-change': (ev) => {
                  setPageSize(Number(ev.detail.value) || DEFAULT_PAGE_SIZE);
                  setPage(1);
                },
              })}
            >
              <select>
                <For each={PAGE_SIZES}>{(n) => <option value={String(n)}>{n}</option>}</For>
              </select>
            </void-select>
            <void-spacer />
            <Show when={shown().pages > 1}>
              <void-pagination
                size="sm"
                total={shown().pages}
                value={shown().page}
                aria-label="Agent pages"
                ref={on('void-pagination', { 'void-change': (ev) => setPage(ev.detail.value) })}
              />
            </Show>
          </void-toolbar>
        </Show>
      </void-section>

      <Show when={inspected()} keyed>
        {(row) => (
          <AgentInspector
            store={store}
            row={row}
            tab={inspectorTab()}
            onTab={setInspectorTab}
            refresh={props.refresh}
            roles={props.roles}
            menu={[...lifecycleMenu(row).start, ...lifecycleMenu(row).remove]}
            onMenu={(v) => onMenu(row, v)}
            onReset={() => setResetting(row)}
            onReplace={() => setReplacing(row)}
            onDisable={() => setDisabling(row)}
            onClose={() => {
              setInspecting('');
              props.onInspectorClose?.();
            }}
          />
        )}
      </Show>
      <Show when={editing()} keyed>
        {(target) => <ProfileEditor store={store} target={target} onClose={closeEditor} />}
      </Show>
      <Show when={rollingOut()} keyed>
        {(list) => <RolloutDialog store={store} rows={list} onClose={closeRollout} />}
      </Show>
      <Show when={projectFor()} keyed>
        {(ag) => (
          <AgentProjectDialog
            client={store.client()}
            agent={ag}
            teams={props.teams}
            onSaved={(updated) => store.patchAgent(updated)}
            onClose={() => setProjectFor(undefined)}
          />
        )}
      </Show>
      <Show when={resetting()} keyed>
        {(row) => (
          <ConfirmDialog
            title={`Reset ${row.agent.Name}?`}
            description={
              row.profile?.team_default?.model
                ? `Its own profile is removed. It will use the team default: ${row.profile.team_default.model} on ${row.profile.team_default.account}.`
                : 'Its own profile is removed. The team has no default, so it will have no profile.'
            }
            action="Reset profile"
            offerApply
            onConfirm={(apply) => reset(row, apply)}
            onClose={() => setResetting(undefined)}
          />
        )}
      </Show>
      <Show when={disabling()} keyed>
        {(row) => (
          <DisableDialog
            name={row.agent.Name}
            onDisable={(now) => store.switchAgent(row.agent.ID, false, now)}
            onClose={() => setDisabling(undefined)}
          />
        )}
      </Show>
      <Show when={stopping()} keyed>
        {(request) => (
          <StopDialog
            pauses={props.pauses}
            request={request}
            onStopped={() => {
              if (!request.targets.all) select([]);
            }}
            onClose={() => setStopping(undefined)}
          />
        )}
      </Show>
      <Show when={creating()}>
        <CreateAgentDrawer store={store} teams={createTeams()} onSaved={changed} onClose={() => setCreating(false)} />
      </Show>
      <Show when={recovering()} keyed>
        {(row) => (
          <ConfirmDialog
            title="Recover agent"
            description={`${row.agent.Name}: recover an agent that cannot start to its last verified image and own profile.`}
            action="Recover agent"
            harmless
            onConfirm={() => recover(row)}
            onClose={() => setRecovering(undefined)}
          />
        )}
      </Show>
      <Show when={deleting()} keyed>
        {(row) => (
          <ConfirmDialog
            title="Delete agent"
            description={`${row.agent.Name} (${row.agent.ID})`}
            action="Delete agent"
            onConfirm={() => remove(row)}
            onClose={() => setDeleting(undefined)}
          />
        )}
      </Show>
      <Show when={forcing()} keyed>
        {(row) => (
          <ConfirmDialog
            title="Delete agent"
            description={`${row.agent.Name} (${row.agent.ID})`}
            action="Force delete"
            onConfirm={() => remove(row, true)}
            onClose={() => setForcing(undefined)}
          >
            <void-alert color="warning">
              <void-alert-description>
                Compute is unreachable. The VM may still exist on that host. Force-deleting revokes this agent's credentials and removes its record anyway.
              </void-alert-description>
            </void-alert>
          </ConfirmDialog>
        )}
      </Show>
      <Show when={replacing()} keyed>
        {(row) => (
          <ConfirmDialog
            title={`Replace ${row.agent.Name}?`}
            description="It finishes its current turn. Its VM then restarts with the current profile and image."
            action="Replace agent"
            failure="The agent was not replaced"
            onConfirm={() => replace(row)}
            onClose={() => setReplacing(undefined)}
          />
        )}
      </Show>
    </>
  );
}

function FilterSelect(props: {
  label: string;
  value: string;
  any: string;
  options: { value: string; label: string }[];
  onChange: (value: string) => void;
}) {
  return (
    <void-field label={props.label}>
      <void-select size="sm" value={props.value} ref={on('void-select', { 'void-change': (ev) => props.onChange(ev.detail.value) })}>
        <select>
          <option value="">{props.any}</option>
          <For each={props.options}>{(o) => <option value={o.value}>{o.label}</option>}</For>
        </select>
      </void-select>
    </void-field>
  );
}

/** Interactive parts of a row that must not open the inspector. */
const CONTROLS = 'void-checkbox, void-button, void-dropdown-menu, void-switch, a, button, input, select';

function AgentTableRow(props: {
  row: AgentRow;
  selectable: boolean;
  advanced: boolean;
  active: boolean;
  credential: string | undefined;
  /** The pause that applies to the agent, shown under its state. */
  pause: { text: string; stop: boolean } | undefined;
  menu: MenuItem[];
  onInspect: (tab?: InspectorTab) => void;
  onMenu: (value: string) => void;
}) {
  const agent = () => props.row.agent;
  const eff = () => props.row.profile?.effective;
  const state = () => agentState(props.row);
  const overriding = () => ['own', 'partial'].includes(profileState(props.row.profile));
  const lifecycleText = () => {
    if (isLeased(props.row)) return `leased · ${agent().CurrentWorkflowID}`;
    if (isOnDemand(props.row)) return 'on-demand';
    return isPersistent(props.row) ? 'persistent' : 'registered';
  };

  return (
    <tr
      data-value={agent().ID}
      data-inspectable=""
      tabindex="0"
      aria-current={props.active ? 'true' : undefined}
      onClick={(ev) => {
        if ((ev.target as Element).closest(CONTROLS)) return;
        props.onInspect();
      }}
      onKeyDown={(ev) => {
        if (ev.key === 'Enter' && ev.target === ev.currentTarget) props.onInspect();
      }}
    >
      <Show when={props.selectable}>
        <td>
          <void-checkbox aria-label={`Select ${agent().Name}`} disabled={!props.row.editable} />
        </td>
      </Show>
      <td>
        <strong>{agent().Name}</strong>
        <div data-void-type="caption">
          <Show when={agent().ID !== agent().Name}>
            <span data-void-type="code">{agent().ID}</span> ·{' '}
          </Show>
          {lifecycleText()}
        </div>
      </td>
      <td>
        <void-state color={state().color}>{state().label}</void-state>
        <Show when={props.pause}>
          {(p) => (
            <div data-void-type="caption" data-state-caption="" data-pause-caption={p().stop ? 'stop' : 'pause'}>
              {p().text}
            </div>
          )}
        </Show>
        <Show when={agent().AssignedRole && isLeased(props.row)}>
          <div data-void-type="caption" data-state-caption="">{agent().AssignedRole}</div>
        </Show>
      </td>
      <td>
        {props.row.teamName}
        <Show when={agent().Project}>
          <span data-void-type="caption"> / {agent().Project}</span>
        </Show>
      </td>
      <td>
        <span data-void-type="caption">{roleOf(props.row)}</span>
      </td>
      <td>
        <span data-void-type="code">{eff()?.model ?? agent().Model ?? '—'}</span>
        <Show when={eff()?.model_unavailable}>
          {' '}
          <void-badge size="sm" variant="outline" color="warning" data-model-retired="" title="This model is no longer offered on the account. Open the agent and choose another.">
            model no longer offered
          </void-badge>
        </Show>
        <Show when={profileDrift(props.row)}>
          {(d) => (
            <>
              {' '}
              <void-badge size="sm" variant="outline" color={driftView(d()).color} data-drift={d().kind} title={driftView(d()).title}>
                {driftView(d()).badge}
              </void-badge>
            </>
          )}
        </Show>
        <div data-void-type="caption">
          {eff()?.account ?? (props.row.error ? 'Profile unreadable' : 'No account')}
          {/* Routine settings are plain caption text; a badge marks a problem only. */}
          <Show when={overriding()}>
            {' · '}
            <span data-override="">Override</span>
          </Show>
          <Show when={autoSwitchState(props.row)}>
            {(s) => (
              <Show
                when={s() === 'on' && props.row.profile?.auto_switch_off_list}
                fallback={
                  <>
                    {' · '}
                    <span data-auto-switch-state={s()} title={s() === 'on' ? 'Automatic account switching is on.' : 'Automatic account switching is off.'}>
                      {s() === 'on' ? 'Auto-switch' : 'Auto-switch off'}
                    </span>
                  </>
                }
              >
                {' '}
                <void-badge
                  size="sm"
                  variant="outline"
                  color="warning"
                  data-auto-switch-state="on"
                  title="Automatic account switching is on, but this account is not in the agent’s list."
                >
                  Auto-switch off list
                </void-badge>
              </Show>
            )}
          </Show>
        </div>
      </td>
      <Show when={props.advanced}>
        <td>
          {eff()?.runtime ?? agent().Runtime ?? '—'}
          <div data-void-type="caption">{eff()?.harness}</div>
        </td>
        <td>
          <span data-void-type="code">{props.credential ?? '—'}</span>
          <div data-void-type="caption">{rowProvider(props.row)}</div>
        </td>
        <td>{props.row.error ? 'Unreadable' : SOURCE_LABEL[profileState(props.row.profile)]}</td>
        <td data-align="end">
          {eff()?.profile_revision ?? '—'}
          <Show when={(eff()?.restart_requested_revision ?? 0) > 0}>
            <div data-void-type="caption">restart at {eff()!.restart_requested_revision}</div>
          </Show>
        </td>
        <td>
          <span data-void-type="code">{agent().NexusVMID ?? '—'}</span>
          <Show when={agent().LeaseExpiresAt && isLeased(props.row)}>
            <div data-void-type="caption">until {formatMoment(agent().LeaseExpiresAt!, { hour: 'numeric', minute: '2-digit', second: '2-digit' })}</div>
          </Show>
        </td>
      </Show>
      <td>
        <void-actions>
          <void-button
            variant="outline"
            size="sm"
            aria-label={`${props.row.editable && props.row.profile ? 'Edit' : 'Inspect'} ${agent().Name}`}
            ref={on('void-button', { 'void-click': () => props.onInspect('profile') })}
          >
            {props.row.editable && props.row.profile ? 'Edit' : 'Inspect'}
          </void-button>
          <RowMenu label={`More actions for ${agent().Name}`} items={props.menu} onSelect={props.onMenu} />
        </void-actions>
      </td>
    </tr>
  );
}

/** The wide fleet stat bar above the table. */
function FleetFigures(props: { store: ProfilesStore }) {
  const rows = () => props.store.state.agents;
  const stats = createMemo(() => {
    const list = rows();
    const leads = list.filter((r) => r.category === 'lead').length;
    const onDemand = list.filter(isOnDemand).length;
    const persistent = list.filter(isPersistent).length;
    const leased = list.filter(isLeased).length;
    const overrides = list.filter((r) => ['own', 'partial'].includes(profileState(r.profile))).length;
    const inherited = list.filter((r) => profileState(r.profile) === 'inherited').length;
    const unresolved = list.filter((r) => r.error || profileState(r.profile) === 'unresolved').length;
    const accountsInUse = new Set(list.map((r) => r.profile?.effective?.account).filter(Boolean)).size;
    return { total: list.length, leads, onDemand, persistent, leased, overrides, inherited, unresolved, accountsInUse };
  });
  const utilization = () => (stats().total ? Math.round((stats().leased / stats().total) * 100) : 0);
  const rollout = () => props.store.state.rollout;
  const accounts = () => props.store.state.accounts.length || stats().accountsInUse;

  return (
    <void-figures columns="4" aria-label="Fleet summary">
      <void-figure>
        <span data-void-type="label">Fleet</span>
        <span data-void-type="value">
          {stats().total.toLocaleString('en-US')} <span data-void-type="unit">agents</span>
        </span>
        <span data-void-type="caption">
          {plural(stats().leads, 'lead')} · {stats().onDemand.toLocaleString('en-US')} on-demand · {stats().persistent.toLocaleString('en-US')} persistent
        </span>
      </void-figure>
      <void-figure>
        <span data-void-type="label">Worker capacity</span>
        <span data-void-type="value">
          {utilization()} <span data-void-type="unit">%</span>
        </span>
        <void-progress size="sm" value={utilization()} aria-label="Agents holding a lease" />
        <span data-void-type="caption">
          {stats().leased.toLocaleString('en-US')} leased · {(stats().total - stats().leased).toLocaleString('en-US')} available
        </span>
      </void-figure>
      <void-figure>
        <span data-void-type="label">Provider accounts</span>
        <span data-void-type="value">
          {accounts()} <span data-void-type="unit">{accounts() === 1 ? 'account' : 'accounts'}</span>
        </span>
        <span data-void-type="caption">
          <Show when={rollout() && isActive(rollout()!.state)} fallback={`${stats().accountsInUse} in use`}>
            Rollout {rollout()!.state} to {rollout()!.account}
          </Show>
        </span>
      </void-figure>
      <void-figure>
        <span data-void-type="label">Profile overrides</span>
        <span data-void-type="value">
          {stats().overrides.toLocaleString('en-US')} <span data-void-type="unit">agents</span>
        </span>
        <span data-void-type="caption">
          {stats().inherited.toLocaleString('en-US')} follow team defaults
          {stats().unresolved ? ` · ${stats().unresolved} unresolved` : ''}
        </span>
      </void-figure>
    </void-figures>
  );
}
