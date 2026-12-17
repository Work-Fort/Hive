import { Show, createEffect, createSignal, onSettled } from 'solid-js';
import { on } from '../events';
import type { HiveClient } from '../api';
import { AccountsView } from './AccountsView';
import { AgentsView } from './AgentsView';
import { PresetsView } from './PresetsView';
import { ErrorAlert } from './shared';
import { ROLLOUT_POLL_MS } from './rollout';
import { createProfilesStore } from './store';
import { TeamsView } from './TeamsView';

export type ProfilesTab = 'profiles' | 'team-defaults' | 'accounts' | 'presets';

/** How often the status of running replacements is read. */
export const REPLACEMENT_POLL_MS = 10_000;

const TABS: ProfilesTab[] = ['profiles', 'team-defaults', 'accounts', 'presets'];

/** The tab a service route such as /hive/accounts points at. */
export function profilesTabFromRoute(route: string | undefined): ProfilesTab | undefined {
  const segments = (route ?? '').toLowerCase().split(/[/?#]/);
  return TABS.find((t) => segments.includes(t));
}

export function ProfilesPanel(props: {
  client: HiveClient;
  tab: ProfilesTab;
  onTab: (tab: ProfilesTab) => void;
  /** Reloads whenever this changes. */
  refresh: number;
}) {
  const store = createProfilesStore(() => props.client);
  const [accountFilter, setAccountFilter] = createSignal('');

  createEffect(
    () => [props.client, props.refresh],
    () => {
      void store.load();
      void store.refreshRollout(true);
    },
  );
  onSettled(() => {
    const poll = setInterval(() => void store.refreshReplacements(), REPLACEMENT_POLL_MS);
    // Follows the shown rollout, or looks for one started elsewhere.
    const rolloutPoll = setInterval(() => void store.refreshRollout(), ROLLOUT_POLL_MS);
    return () => {
      clearInterval(poll);
      clearInterval(rolloutPoll);
    };
  });

  // Accounts and presets are admin views; a deep link to one falls back.
  const tab = () =>
    store.state.catalogAdmin || props.tab === 'team-defaults' ? props.tab : 'profiles';

  return (
    <void-stack gap="stack">
      <ErrorAlert title="Profiles could not be loaded" message={store.state.error} />
      <Show when={store.state.loaded} fallback={<p>{store.state.loading ? 'Loading profiles...' : ''}</p>}>
        <void-tabs
          size="sm"
          value={tab()}
          ref={on('void-tabs', {
            'void-change': (ev) => {
              if (ev.target === ev.currentTarget) props.onTab(ev.detail.value as ProfilesTab);
            },
          })}
        >
          <void-tabs-list>
            <void-tabs-trigger value="profiles">Agents</void-tabs-trigger>
            <void-tabs-trigger value="team-defaults">Team defaults</void-tabs-trigger>
            <Show when={store.state.catalogAdmin}>
              <void-tabs-trigger value="accounts">Provider accounts</void-tabs-trigger>
              <void-tabs-trigger value="presets">Model presets</void-tabs-trigger>
            </Show>
          </void-tabs-list>
          <void-tabs-content value="profiles">
            <AgentsView store={store} accountFilter={accountFilter()} onAccountFilter={setAccountFilter} />
          </void-tabs-content>
          <void-tabs-content value="team-defaults">
            <TeamsView store={store} />
          </void-tabs-content>
          <Show when={store.state.catalogAdmin}>
            <void-tabs-content value="accounts">
              <AccountsView
                store={store}
                onShowAgents={(account) => {
                  setAccountFilter(account);
                  props.onTab('profiles');
                }}
              />
            </void-tabs-content>
            <void-tabs-content value="presets">
              <PresetsView store={store} />
            </void-tabs-content>
          </Show>
        </void-tabs>
      </Show>
    </void-stack>
  );
}
