import { For, Show, createMemo, createSignal, flush } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import {
  AgentCategory,
  AgentFilters,
  AgentRow,
  CATEGORY_LABEL,
  NO_FILTERS,
  ProfileState,
  REPLACEMENT_VIEW,
  fieldSource,
  filterChoices,
  filterRows,
  hasFilters,
  isReplacing,
  isSwitching,
  profileState,
  rowCredential,
  rowProvider,
} from './model';
import { AgentSwitchCell, DisableDialog } from './AgentSwitch';
import { EditorTarget, ProfileEditor } from './ProfileEditor';
import { RolloutDialog } from './RolloutDialog';
import { RolloutProgress } from './RolloutProgress';
import { isActive } from './rollout';
import { ConfirmDialog } from './shared';
import type { ProfilesStore } from './store';

const STATE_VIEW: Record<ProfileState, { label: string; color: 'default' | 'info' | 'notice' | 'error' }> = {
  own: { label: 'Own profile', color: 'info' },
  partial: { label: 'Partly overridden', color: 'notice' },
  inherited: { label: 'Team default', color: 'default' },
  unresolved: { label: 'Does not resolve', color: 'error' },
  none: { label: 'Not configured', color: 'default' },
};

export function AgentsView(props: {
  store: ProfilesStore;
  /** Account name to show, or empty for all. */
  accountFilter: string;
  onAccountFilter: (account: string) => void;
}) {
  const { store } = props;
  const [search, setSearch] = createSignal('');
  const [category, setCategory] = createSignal<AgentCategory | 'all'>('all');
  const [provider, setProvider] = createSignal('');
  const [credential, setCredential] = createSignal('');
  const [selected, setSelected] = createSignal<string[]>([]);
  const [editing, setEditing] = createSignal<EditorTarget>();
  const [resetting, setResetting] = createSignal<AgentRow>();
  const [disabling, setDisabling] = createSignal<AgentRow>();
  const [replacing, setReplacing] = createSignal<AgentRow>();
  const [rollingOut, setRollingOut] = createSignal<AgentRow[]>();
  const [teamPick, setTeamPick] = createSignal('');
  let table: HTMLElementTagNameMap['void-table'] | undefined;

  const choices = createMemo(() => filterChoices(store.state.agents, store.state.accounts));
  const showSwitch = () => store.state.agents.some((r) => r.agent.Switch);
  const showCredentials = () => choices().credentials.length > 0;
  // A reload can drop the chosen value; a filter that is no longer offered must not apply.
  const offered = (value: string, list: string[]) => (list.includes(value) ? value : '');
  const filters = createMemo(
    (): AgentFilters => ({
      search: search(),
      category: category(),
      account: props.accountFilter,
      provider: offered(provider(), choices().providers),
      credential: offered(credential(), choices().credentials),
    }),
  );
  const clearFilters = () => {
    setSearch(NO_FILTERS.search);
    setCategory(NO_FILTERS.category);
    setProvider(NO_FILTERS.provider);
    setCredential(NO_FILTERS.credential);
    props.onAccountFilter(NO_FILTERS.account);
  };
  const visible = createMemo(() => filterRows(store.state.agents, store.state.accounts, filters()));
  const targets = () => visible().filter((r) => r.editable && selected().includes(r.agent.ID));
  const rolloutActive = () => !!store.state.rollout && isActive(store.state.rollout.state);
  /** Teams with agents the caller may switch. */
  const selectableTeams = createMemo(() =>
    store.state.teams
      .map((t) => t.team)
      .filter((t) => store.state.agents.some((r) => r.editable && r.agent.TeamID === t.ID)),
  );

  const select = (ids: string[]) => {
    if (table) table.value = ids;
    setSelected(ids);
  };

  /** Selects every agent of a team that the caller may switch, with no filter hiding one. */
  const selectTeam = (teamID: string) => {
    setTeamPick(teamID);
    if (!teamID) return;
    clearFilters();
    // The table is shown again only after the filters cleared.
    flush();
    select(store.state.agents.filter((r) => r.editable && r.agent.TeamID === teamID).map((r) => r.agent.ID));
  };

  const closeRollout = (started: boolean) => {
    if (started) select([]);
    setRollingOut(undefined);
  };

  const closeEditor = (saved: boolean) => {
    if (saved && editing()?.type === 'bulk') select([]);
    setEditing(undefined);
  };

  const reset = async (row: AgentRow, apply: boolean) => {
    store.applyAgentProfile(await store.client().deleteAgentProfile(row.agent.ID, apply));
    toast({
      color: 'success',
      title: `${row.agent.Name} was reset`,
      description: row.profile?.team_default ? 'It follows the team default now.' : 'It has no profile now.',
    });
  };

  const replace = async (row: AgentRow) => {
    await store.replaceAgent(row.agent.ID);
    toast({
      color: 'success',
      title: `${row.agent.Name} will be replaced`,
      description: 'It finishes its current turn first.',
    });
  };

  return (
    <void-section>
      <void-section-head>
        <h2>Agents</h2>
        <p>What each agent runs on. Select several to move them to another account at once.</p>
      </void-section-head>
      <RolloutProgress store={store} />
      <void-toolbar>
        <void-input
          type="search"
          placeholder="Search agents"
          aria-label="Search agents"
          value={search()}
          ref={on('void-input', { 'void-input': (ev) => setSearch(ev.detail.value) })}
        />
        <void-segmented-control
          aria-label="Agent type"
          value={category()}
          ref={on('void-segmented-control', { 'void-change': (ev) => setCategory(ev.detail.value as AgentCategory | 'all') })}
        >
          <void-segmented-control-item value="all">All</void-segmented-control-item>
          <void-segmented-control-item value="lead">Leads</void-segmented-control-item>
          <void-segmented-control-item value="project">Project defaults</void-segmented-control-item>
          <void-segmented-control-item value="other">Others</void-segmented-control-item>
        </void-segmented-control>
        <void-select
          aria-label="Account"
          value={props.accountFilter}
          ref={on('void-select', { 'void-change': (ev) => props.onAccountFilter(ev.detail.value) })}
        >
          <select>
            <option value="">All accounts</option>
            <For each={store.state.accounts}>{(a) => <option value={a.name}>{a.name}</option>}</For>
          </select>
        </void-select>
        <void-select
          aria-label="Provider"
          value={filters().provider}
          ref={on('void-select', { 'void-change': (ev) => setProvider(ev.detail.value) })}
        >
          <select>
            <option value="">All providers</option>
            <For each={choices().providers}>{(p) => <option value={p}>{p}</option>}</For>
          </select>
        </void-select>
        <Show when={showCredentials()}>
          <void-select
            aria-label="Credential"
            value={filters().credential}
            ref={on('void-select', { 'void-change': (ev) => setCredential(ev.detail.value) })}
          >
            <select>
              <option value="">All credentials</option>
              <For each={choices().credentials}>{(c) => <option value={c}>{c}</option>}</For>
            </select>
          </void-select>
        </Show>
        <Show when={selectableTeams().length > 0}>
          <void-select aria-label="Select the agents of a team" value={teamPick()} ref={on('void-select', { 'void-change': (ev) => selectTeam(ev.detail.value) })}>
            <select>
              <option value="">Select team</option>
              <For each={selectableTeams()}>{(t) => <option value={t.ID}>{t.Name}</option>}</For>
            </select>
          </void-select>
        </Show>
        <Show when={hasFilters(filters())}>
          <void-button variant="ghost" size="sm" ref={on('void-button', { 'void-click': clearFilters })}>
            Clear filters
          </void-button>
        </Show>
      </void-toolbar>
      <p role="status" data-void-type="caption">
        Showing {visible().length} of {store.state.agents.length} agents
      </p>
      <Show
        when={visible().length > 0}
        fallback={
          <void-empty bordered size="sm">
            <h3>No agents match</h3>
            <p>Change the search or filters.</p>
          </void-empty>
        }
      >
        <void-table
          selectable=""
          stack="60rem"
          hoverable
          aria-label="Agent profiles"
          ref={[
            (el) => (table = el),
            on('void-table', {
              'void-change': (ev) => {
                if (ev.target !== ev.currentTarget) return;
                setSelected(ev.detail.value);
                setTeamPick('');
              },
            }),
          ]}
        >
          <void-table-selection hidden>
            <span>
              <span data-count>{targets().length}</span> selected
            </span>
            <void-button
              size="sm"
              variant="filled"
              disabled={targets().length === 0}
              ref={on('void-button', { 'void-click': () => setEditing({ type: 'bulk', rows: targets() }) })}
            >
              Switch account or model
            </void-button>
            <void-button
              size="sm"
              disabled={targets().length === 0 || rolloutActive()}
              title={rolloutActive() ? 'Another rollout is active. Wait for it, or cancel it first.' : ''}
              ref={on('void-button', { 'void-click': () => setRollingOut(targets()) })}
            >
              Switch account one at a time
            </void-button>
          </void-table-selection>
          <table>
            <thead>
              <tr>
                <th data-stack="select">
                  <void-checkbox />
                </th>
                <th data-stack="title">Agent</th>
                <Show when={showSwitch()}>
                  <th>Enabled</th>
                </Show>
                <th>Account</th>
                <Show when={showCredentials()}>
                  <th>Credential name</th>
                </Show>
                <th>Model</th>
                <th>Runtime</th>
                <th>Source</th>
                <th>Revision</th>
                <th data-stack="actions">Actions</th>
              </tr>
            </thead>
            <tbody>
              <For each={visible()}>
                {(row) => (
                  <Row
                    store={store}
                    row={row}
                    showSwitch={showSwitch()}
                    showCredential={showCredentials()}
                    credential={rowCredential(row, store.state.accounts)}
                    onEdit={() => setEditing({ type: 'agent', row })}
                    onReset={() => setResetting(row)}
                    onReplace={() => setReplacing(row)}
                    onDisable={() => setDisabling(row)}
                  />
                )}
              </For>
            </tbody>
          </table>
        </void-table>
      </Show>
      <Show when={editing()} keyed>
        {(target) => <ProfileEditor store={store} target={target} onClose={closeEditor} />}
      </Show>
      <Show when={rollingOut()} keyed>
        {(rows) => <RolloutDialog store={store} rows={rows} onClose={closeRollout} />}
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
    </void-section>
  );
}

function Row(props: {
  store: ProfilesStore;
  row: AgentRow;
  showSwitch: boolean;
  showCredential: boolean;
  credential: string | undefined;
  onEdit: () => void;
  onReset: () => void;
  onReplace: () => void;
  onDisable: () => void;
}) {
  const agent = () => props.row.agent;
  const eff = () => props.row.profile?.effective;
  const state = () => STATE_VIEW[profileState(props.row.profile)];
  // Only a mixed profile needs its inherited fields pointed out.
  const fromTeam = (field: 'account' | 'model') =>
    profileState(props.row.profile) === 'partial' && fieldSource(props.row.profile, field) === 'team';

  return (
    <tr data-value={agent().ID}>
      <td>
        <void-checkbox aria-label={`Select ${agent().Name}`} disabled={!props.row.editable} />
      </td>
      <td>
        <strong>{agent().Name}</strong>{' '}
        <Show when={props.row.category !== 'other'}>
          <void-badge size="sm" variant="outline">{CATEGORY_LABEL[props.row.category]}</void-badge>
        </Show>
        <div data-void-type="caption">
          {props.row.teamName}
          {agent().Project ? ` · project ${agent().Project}` : ''}
        </div>
      </td>
      <Show when={props.showSwitch}>
        <td>
          <Show when={agent().Switch} fallback="-">
            <AgentSwitchCell store={props.store} row={props.row} onDisable={props.onDisable} />
          </Show>
        </td>
      </Show>
      <td>
        {eff()?.account ?? '-'}
        <div data-void-type="caption">
          {[eff()?.account_kind, rowProvider(props.row)].filter(Boolean).join(' · ')}
          {fromTeam('account') ? ' (team default)' : ''}
        </div>
      </td>
      <Show when={props.showCredential}>
        <td>{props.credential ?? '-'}</td>
      </Show>
      <td>
        <span data-void-type="code">{eff()?.model ?? agent().Model ?? '-'}</span>
        <div data-void-type="caption">
          <Show when={eff()} fallback={agent().Model ? 'From the agent record' : ''}>
            {eff()!.preset ? `Preset ${eff()!.preset}` : 'No preset'}
            {fromTeam('model') ? ' (team default)' : ''}
          </Show>
        </div>
      </td>
      <td>
        {eff()?.runtime ?? agent().Runtime ?? '-'}
        <div data-void-type="caption">{eff()?.harness}</div>
      </td>
      <td>
        <Show when={!props.row.error} fallback={<void-state color="error">{props.row.error}</void-state>}>
          <void-state color={state().color}>{state().label}</void-state>
        </Show>
      </td>
      <td>
        <Show when={eff()} fallback="-">
          {eff()!.profile_revision}
          <div data-void-type="caption">
            {eff()!.restart_requested_revision > 0
              ? `Restart requested at ${eff()!.restart_requested_revision}`
              : 'No restart requested'}
          </div>
        </Show>
        <ReplacementStatus row={props.row} />
      </td>
      <td>
        <void-actions>
          <void-button
            variant="ghost"
            size="sm"
            aria-label={`Edit ${agent().Name}`}
            disabled={!props.row.editable || !props.row.profile}
            ref={on('void-button', { 'void-click': () => props.onEdit() })}
          >
            Edit
          </void-button>
          <Show when={props.row.editable && props.row.profile?.profile}>
            <void-button variant="ghost" size="sm" aria-label={`Reset ${agent().Name}`} ref={on('void-button', { 'void-click': () => props.onReset() })}>
              Reset
            </void-button>
          </Show>
          <Show when={props.row.editable && props.row.replacements?.available}>
            <void-button
              variant="ghost"
              size="sm"
              aria-label={`Replace ${agent().Name}`}
              disabled={isReplacing(props.row) || isSwitching(props.row) || agent().Switch?.enabled === false}
              ref={on('void-button', { 'void-click': () => props.onReplace() })}
            >
              Replace
            </void-button>
          </Show>
        </void-actions>
      </td>
    </tr>
  );
}

/** Progress of the agent's latest replacement, with the reason when it failed. */
function ReplacementStatus(props: { row: AgentRow }) {
  const latest = () => props.row.replacements?.replacements[0];
  const view = () => REPLACEMENT_VIEW[latest()!.state];
  const lock = () => props.row.replacements?.lock;
  return (
    <Show when={latest()}>
      <div role="status">
        <void-state color={view().color}>{view().label}</void-state>
        <div data-void-type="caption">
          <Show when={latest()!.state === 'pending' && lock()}>
            Waiting for {lock()!.holder}, which holds the agent until {new Date(lock()!.expires_at).toLocaleTimeString()}
          </Show>
          <Show when={!isReplacing(props.row)}>{new Date(latest()!.updated_at).toLocaleString()}</Show>
          <Show when={latest()!.error}>
            <div>{latest()!.error}</div>
          </Show>
        </div>
      </div>
    </Show>
  );
}
