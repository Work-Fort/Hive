import { For, Show, createMemo, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import {
  AgentCategory,
  AgentRow,
  CATEGORY_LABEL,
  ProfileState,
  fieldSource,
  profileState,
} from './model';
import { EditorTarget, ProfileEditor } from './ProfileEditor';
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
  const [selected, setSelected] = createSignal<string[]>([]);
  const [editing, setEditing] = createSignal<EditorTarget>();
  const [resetting, setResetting] = createSignal<AgentRow>();
  let table: HTMLElementTagNameMap['void-table'] | undefined;

  const visible = createMemo(() => {
    const words = search().toLowerCase().split(/\s+/).filter(Boolean);
    return store.state.agents.filter((r) => {
      const eff = r.profile?.effective;
      if (category() !== 'all' && r.category !== category()) return false;
      if (props.accountFilter && eff?.account !== props.accountFilter) return false;
      const text = [r.agent.ID, r.agent.Name, r.teamName, eff?.account, eff?.account_kind, eff?.model, eff?.runtime]
        .join(' ')
        .toLowerCase();
      return words.every((w) => text.includes(w));
    });
  });
  const targets = () => visible().filter((r) => r.editable && selected().includes(r.agent.ID));

  const closeEditor = (saved: boolean) => {
    if (saved && editing()?.type === 'bulk' && table) {
      table.value = [];
      setSelected([]);
    }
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

  return (
    <void-section>
      <void-section-head>
        <h2>Agents</h2>
        <p>What each agent runs on. Select several to move them to another account at once.</p>
      </void-section-head>
      <void-toolbar>
        <void-input
          type="search"
          placeholder="Search agents"
          aria-label="Search agents"
          value={search()}
          on:void-input={(ev) => setSearch(ev.detail.value)}
        />
        <void-segmented-control
          aria-label="Agent type"
          value={category()}
          on:void-change={(ev) => setCategory(ev.detail.value as AgentCategory | 'all')}
        >
          <void-segmented-control-item value="all">All</void-segmented-control-item>
          <void-segmented-control-item value="lead">Leads</void-segmented-control-item>
          <void-segmented-control-item value="project">Project defaults</void-segmented-control-item>
          <void-segmented-control-item value="other">Others</void-segmented-control-item>
        </void-segmented-control>
        <void-select
          aria-label="Account"
          value={props.accountFilter}
          on:void-change={(ev) => props.onAccountFilter(ev.detail.value)}
        >
          <select>
            <option value="">All accounts</option>
            <For each={store.state.accounts}>{(a) => <option value={a.name}>{a.name}</option>}</For>
          </select>
        </void-select>
      </void-toolbar>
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
          ref={(el) => (table = el)}
          attr:selectable=""
          attr:stack="60rem"
          hoverable
          aria-label="Agent profiles"
          on:void-change={(ev) => {
            if (ev.target === ev.currentTarget) setSelected(ev.detail.value);
          }}
        >
          <void-table-selection hidden>
            <span>
              <span data-count>{targets().length}</span> selected
            </span>
            <void-button
              size="sm"
              variant="filled"
              disabled={targets().length === 0}
              on:void-click={() => setEditing({ type: 'bulk', rows: targets() })}
            >
              Switch account or model
            </void-button>
          </void-table-selection>
          <table>
            <thead>
              <tr>
                <th data-stack="select">
                  <void-checkbox />
                </th>
                <th data-stack="title">Agent</th>
                <th>Account</th>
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
                    row={row}
                    onEdit={() => setEditing({ type: 'agent', row })}
                    onReset={() => setResetting(row)}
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
    </void-section>
  );
}

function Row(props: { row: AgentRow; onEdit: () => void; onReset: () => void }) {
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
        <div data-void-type="caption">{props.row.teamName}</div>
      </td>
      <td>
        {eff()?.account ?? '-'}
        <div data-void-type="caption">
          {eff()?.account_kind}
          {fromTeam('account') ? ' (team default)' : ''}
        </div>
      </td>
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
          <void-state attr:color={state().color}>{state().label}</void-state>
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
      </td>
      <td>
        <void-actions>
          <void-button
            variant="ghost"
            size="sm"
            aria-label={`Edit ${agent().Name}`}
            disabled={!props.row.editable || !props.row.profile}
            on:void-click={props.onEdit}
          >
            Edit
          </void-button>
          <Show when={props.row.editable && props.row.profile?.profile}>
            <void-button variant="ghost" size="sm" aria-label={`Reset ${agent().Name}`} on:void-click={props.onReset}>
              Reset
            </void-button>
          </Show>
        </void-actions>
      </td>
    </tr>
  );
}
