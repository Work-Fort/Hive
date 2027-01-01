import { For, Show, createEffect, createStore } from 'solid-js';
import { on } from '../events';
import type { AutoSwitchAgent, AutoSwitchTarget, ProviderAccount } from '../api';
import { APIError } from '../api';
import { createReload } from '../reactive';
import { AgentRow, offListAccounts } from './model';
import { plural } from '../ui';
import { ROLLOUT_STATE_VIEW, ROLLOUT_STATUS_VIEW } from './rollout';
import { AutoSwitchForm, AutoRolloutOfAgent, MAX_AUTO_SWITCH_ACCOUNTS, autoSwitchToForm, lastAutoRollout, moveEntry, sameAutoSwitch } from './autoswitchform';
import { FieldHelper } from './shared';
import { ProfilesStore, errorText } from './store';

const SAME_MODEL = '';

/**
 * The auto switch setting of one agent: a switch and an ordered list of
 * accounts (best first), each with an optional model. Read only without
 * agent:manage. For an agent with it on, shows whether a switch to each
 * account can work now and the agent's last automatic rollout.
 *
 * With `rows` it edits one setting for many agents at once, without the status
 * of any single agent.
 */
export function AutoSwitchSection(props: {
  store: ProfilesStore;
  /** The agent; absent in a bulk edit. */
  row?: AgentRow;
  /** The agents of a bulk edit. */
  rows?: AgentRow[];
  form: AutoSwitchForm;
  /** Absent: read only. */
  onChange?: (form: AutoSwitchForm) => void;
  error?: string;
  refresh?: number;
  /** The account the agent is on, or will be on after a save; default: its effective account. */
  account?: string;
}) {
  const { store } = props;
  const editable = () => !!props.onChange;
  const agentID = () => props.row?.agent.ID ?? '';
  const storedOn = () => !!props.row?.profile?.profile?.auto_switch?.enabled;
  const inherits = () => !!props.row && !props.row.profile?.profile;

  const change = (update: (f: AutoSwitchForm) => AutoSwitchForm) => props.onChange?.(update(props.form));

  // Models of each listed account, read once per account.
  const [models, setModels] = createStore<Record<string, { ids: string[]; loading: boolean; error: string }>>({});
  createEffect(
    () => (editable() ? props.form.accounts.map((e) => e.account).join('\n') : ''),
    (joined) => {
      for (const name of joined ? joined.split('\n') : []) {
        if (models[name]) continue;
        setModels((m) => {
          m[name] = { ids: [], loading: true, error: '' };
        });
        void store
          .client()
          .listModels(name)
          .then(
            (r) => ({ ids: (r?.models ?? []).map((x) => x.id), error: '' }),
            (err: unknown) => ({ ids: [] as string[], error: errorText(err) }),
          )
          .then((r) =>
            setModels((m) => {
              m[name] = { ...r, loading: false };
            }),
          );
      }
    },
  );

  const status = createReload(
    () => [store.client(), agentID(), storedOn(), props.refresh],
    async (): Promise<AutoSwitchAgent | undefined> => {
      if (!storedOn()) return undefined;
      try {
        return (await store.client().listAutoSwitchAgents()).find((a) => a.id === agentID());
      } catch (err) {
        if (err instanceof APIError && (err.status === 401 || err.status === 403 || err.status === 404)) return undefined;
        throw err;
      }
    },
    undefined as AutoSwitchAgent | undefined,
  );
  const last = createReload(
    () => [store.client(), agentID(), storedOn(), props.refresh],
    async () => (storedOn() ? lastAutoRollout(store.client(), agentID()) : undefined),
    undefined as AutoRolloutOfAgent | undefined,
  );
  const target = (account: string): AutoSwitchTarget | undefined =>
    status.value()?.accounts.find((t) => t.account === account);

  const known = (name: string) => store.state.accounts.some((a) => a.name === name);
  const addable = () => store.state.accounts.filter((a) => !props.form.accounts.some((e) => e.account === a.name));
  /** The accounts to add: in a bulk edit those of the agents' own providers come first, apart from the rest. */
  const addGroups = () => {
    const providers = new Set((props.rows ?? []).map((r) => r.profile?.effective?.provider || store.account(r.profile?.effective?.account)?.provider));
    const own = addable().filter((a) => providers.has(a.provider));
    if (own.length === 0) return [{ label: '', accounts: addable() }];
    return [
      { label: 'Same provider', accounts: own },
      { label: 'Other providers', accounts: addable().filter((a) => !providers.has(a.provider)) },
    ].filter((g) => g.accounts.length > 0);
  };
  const full = () => props.form.accounts.length >= MAX_AUTO_SWITCH_ACCOUNTS;
  const current = () => props.account ?? props.row?.profile?.effective?.account ?? '';
  // On, but the agent is on an account outside its own list: a switch would move it back.
  const offList = () => props.form.enabled && !!current() && !props.form.accounts.some((e) => e.account === current());
  const bulkOffList = () => (props.form.enabled && props.rows ? offListAccounts(props.rows, props.form) : []);
  const bulkOffListAgents = () => bulkOffList().reduce((n, o) => n + o.agents, 0);
  /** Agents of a bulk edit whose own, different account list a save replaces. */
  const replaced = () =>
    (props.rows ?? []).filter((r) => {
      const own = autoSwitchToForm(r.profile?.profile?.auto_switch);
      return own.accounts.length > 0 && !sameAutoSwitch({ ...own, enabled: props.form.enabled }, props.form);
    }).length;
  // Only accounts that exist can be saved.
  const bulkMissing = () => bulkOffList().filter((o) => known(o.account));

  return (
    <void-section aria-label="Automatic account switching" data-auto-switch={props.form.enabled ? 'on' : 'off'}>
      <void-section-head>
        <h3>Automatic account switching</h3>
        <p>
          {props.rows
            ? 'When an account resets, Workflows may move each of these agents to the first listed account that works. Saving this does not restart them.'
            : 'When an account resets, Workflows may move this agent to the first listed account that works. Saving this does not restart the agent.'}
        </p>
      </void-section-head>
      <void-stack gap="inside">
        <void-field
          label="Switch accounts automatically"
          error={props.error ?? ''}
        >
          <void-switch
            aria-label="Switch accounts automatically"
            checked={props.form.enabled}
            disabled={!editable()}
            ref={on('void-switch', { 'void-change': (ev) => change((f) => ({ ...f, enabled: !!ev.detail.checked })) })}
          />
          <FieldHelper text={editable() ? '' : 'Read only: changing this needs agent:manage on the agent\u2019s team.'} />
        </void-field>
        <Show when={editable() && inherits() && props.form.enabled && !storedOn()}>
          <p data-void-type="caption" data-auto-switch-inherits="">
            This agent follows the team default. Saving gives it a profile of its own with the same account and model.
          </p>
        </Show>
        <Show when={offList()}>
          <void-alert color="warning" data-auto-switch-off-list="">
            <void-alert-title>{current()} is not in the list</void-alert-title>
            <void-alert-description>
              When an account resets, Workflows would move this agent back to a listed account.{' '}
              {editable() ? `Turn automatic switching off, or add ${current()} to the list.` : 'Someone with agent:manage can turn it off or add the account.'}
            </void-alert-description>
            <Show when={editable()}>
              <void-actions>
                <void-button size="sm" ref={on('void-button', { 'void-click': () => change((f) => ({ ...f, enabled: false })) })}>
                  Turn off
                </void-button>
                <void-button
                  size="sm"
                  variant="outline"
                  disabled={full()}
                  ref={on('void-button', {
                    'void-click': () => change((f) => ({ ...f, accounts: [...f.accounts, { account: current(), model: '' }] })),
                  })}
                >
                  Add {current()}
                </void-button>
              </void-actions>
            </Show>
          </void-alert>
        </Show>
        <Show when={replaced() > 0}>
          <p data-void-type="caption" data-auto-switch-replaces="">
            Saving replaces the account list {plural(replaced(), 'agent')} already {replaced() === 1 ? 'has' : 'have'}.
          </p>
        </Show>
        <Show when={bulkOffListAgents() > 0}>
          <void-alert color="warning" data-auto-switch-off-list="">
            <void-alert-title>
              {plural(bulkOffListAgents(), 'agent')} on {bulkOffList().length === 1 ? 'an account' : 'accounts'} not in the list
            </void-alert-title>
            <void-alert-description>
              {bulkOffList()
                .map((o) => `${o.account} (${plural(o.agents, 'agent')})`)
                .join(', ')}
              . When an account resets, Workflows would move them onto the listed accounts.
            </void-alert-description>
            <Show when={bulkMissing().length > 0 && props.form.accounts.length + bulkMissing().length <= MAX_AUTO_SWITCH_ACCOUNTS}>
              <void-actions>
                <void-button
                  size="sm"
                  variant="outline"
                  ref={on('void-button', {
                    'void-click': () => {
                      const missing = bulkMissing().map((o) => ({ account: o.account, model: SAME_MODEL }));
                      change((f) => ({ ...f, accounts: [...f.accounts, ...missing] }));
                    },
                  })}
                >
                  Add {bulkMissing().map((o) => o.account).join(', ')}
                </void-button>
              </void-actions>
            </Show>
          </void-alert>
        </Show>
        <Show when={status.value()?.switching}>
          <p data-void-type="caption">An account rollout is switching this agent now.</p>
        </Show>

        <Show
          when={props.form.accounts.length > 0}
          fallback={<p data-void-type="caption">No accounts listed{editable() ? ': add the accounts it may switch to, best first.' : '.'}</p>}
        >
          <void-rows aria-label="Accounts to switch to">
            <For each={props.form.accounts}>
              {(entry, i) => {
                const t = () => target(entry.account);
                const m = () => models[entry.account];
                return (
                  <void-row data-value={entry.account}>
                    <void-row-text>
                      <span>
                        {i() + 1}. {entry.account}
                      </span>
                      <span data-void-type="caption">
                        <Show when={!known(entry.account) && store.state.accounts.length > 0}>No longer exists · </Show>
                        <Show when={!editable()}>{entry.model || 'Keeps its model'}</Show>
                        <Show when={editable() && m()?.error}> Models unavailable: {m()!.error}</Show>
                        <Show when={t()}>
                          {(x) => (
                            <>
                              {' '}
                              <void-badge size="sm" variant="outline" color={x().usable ? 'success' : 'warning'} data-usable={x().usable ? 'yes' : 'no'}>
                                {x().usable ? 'Can switch now' : 'Not usable now'}
                              </void-badge>
                              <Show when={!x().usable && x().reason}> {x().reason}</Show>
                            </>
                          )}
                        </Show>
                      </span>
                    </void-row-text>
                    <Show when={editable()}>
                      <void-actions>
                        <void-select
                          aria-label={`Model on ${entry.account}`}
                          value={entry.model}
                          ref={on('void-select', {
                            'void-change': (ev) =>
                              change((f) => ({
                                ...f,
                                accounts: f.accounts.map((e, j) => (j === i() ? { ...e, model: ev.detail.value } : e)),
                              })),
                          })}
                        >
                          <select>
                            <option value={SAME_MODEL}>{m()?.loading ? 'Loading models...' : 'Keeps its model'}</option>
                            <Show when={entry.model && !m()?.ids.includes(entry.model)}>
                              <option value={entry.model}>{entry.model}</option>
                            </Show>
                            <For each={m()?.ids ?? []}>{(id) => <option value={id}>{id}</option>}</For>
                          </select>
                        </void-select>
                        <void-button
                          size="sm"
                          variant="outline"
                          aria-label={`Move ${entry.account} up`}
                          disabled={i() === 0}
                          ref={on('void-button', { 'void-click': () => change((f) => ({ ...f, accounts: moveEntry(f.accounts, i(), -1) })) })}
                        >
                          ↑
                        </void-button>
                        <void-button
                          size="sm"
                          variant="outline"
                          aria-label={`Move ${entry.account} down`}
                          disabled={i() === props.form.accounts.length - 1}
                          ref={on('void-button', { 'void-click': () => change((f) => ({ ...f, accounts: moveEntry(f.accounts, i(), 1) })) })}
                        >
                          ↓
                        </void-button>
                        <void-button
                          size="sm"
                          variant="outline"
                          color="error"
                          aria-label={`Remove ${entry.account}`}
                          ref={on('void-button', {
                            'void-click': () => change((f) => ({ ...f, accounts: f.accounts.filter((_, j) => j !== i()) })),
                          })}
                        >
                          Remove
                        </void-button>
                      </void-actions>
                    </Show>
                  </void-row>
                );
              }}
            </For>
          </void-rows>
        </Show>

        <Show when={editable() && addable().length > 0 && !full()}>
          <void-field label="Add account">
            <void-select
              value=""
              ref={on('void-select', {
                'void-change': (ev) => {
                  const name = ev.detail.value;
                  const field = ev.currentTarget as HTMLElement & { value: string };
                  if (name) change((f) => ({ ...f, accounts: [...f.accounts, { account: name, model: SAME_MODEL }] }));
                  field.value = '';
                },
              })}
            >
              <select>
                <option value="">Choose an account</option>
                <For each={addGroups()}>
                  {(g) => (
                    <Show when={g.label} fallback={<AccountOptions accounts={g.accounts} />}>
                      <optgroup label={g.label}>
                        <AccountOptions accounts={g.accounts} />
                      </optgroup>
                    </Show>
                  )}
                </For>
              </select>
            </void-select>
            <void-field-helper>Only existing accounts. The list is best first.</void-field-helper>
          </void-field>
        </Show>

        <Show when={storedOn()}>
          <LastAutoRollout last={last.value()} loading={last.loading()} error={last.error()} />
        </Show>
      </void-stack>
    </void-section>
  );
}

function AccountOptions(props: { accounts: ProviderAccount[] }) {
  return <For each={props.accounts}>{(a) => <option value={a.name}>{`${a.name} (${a.kind})`}</option>}</For>;
}

function LastAutoRollout(props: { last?: AutoRolloutOfAgent; loading: boolean; error: unknown }) {
  return (
    <void-rows aria-label="Last automatic rollout">
      <void-row data-last-auto-rollout={props.last?.rollout.id ?? ''}>
        <void-row-text>
          <span>Last automatic switch</span>
          <span data-void-type="caption">
            <Show
              when={props.last}
              fallback={props.error ? `Unavailable: ${errorText(props.error)}` : props.loading ? 'Loading…' : 'None yet.'}
            >
              {(l) => (
                <>
                  To {l().rollout.account}
                  {l().agent.to_model ? ` (${l().agent.to_model})` : ''} · {new Date(l().rollout.created_at).toLocaleString()}
                  {l().agent.reason ? ` · ${l().agent.reason}` : ''}
                </>
              )}
            </Show>
          </span>
        </void-row-text>
        <Show when={props.last}>
          {(l) => (
            <void-stack gap="inside">
              <void-state color={ROLLOUT_STATUS_VIEW[l().agent.status]?.color ?? 'default'}>
                {ROLLOUT_STATUS_VIEW[l().agent.status]?.label ?? l().agent.status}
              </void-state>
              <span data-void-type="caption">Rollout {ROLLOUT_STATE_VIEW[l().rollout.state]?.label.toLowerCase() ?? l().rollout.state}</span>
            </void-stack>
          )}
        </Show>
      </void-row>
    </void-rows>
  );
}
