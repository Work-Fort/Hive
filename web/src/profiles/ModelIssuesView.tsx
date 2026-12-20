import { For, Show } from 'solid-js';
import { on } from '../events';
import type { ModelIssue } from '../api';
import { reasonText } from './issues';

/**
 * The filtered list of models that are no longer offered, with the agents and
 * teams that use them. `focus` is the issue a deep link opened.
 */
export function ModelIssuesView(props: {
  issues: ModelIssue[];
  loaded: boolean;
  focus?: string;
  onOpenAgent: (id: string) => void;
  onOpenTeams: () => void;
}) {
  const missing = () => props.loaded && !!props.focus && !props.issues.some((i) => i.id === props.focus);
  return (
    <>
      <void-page-head>
        <span data-void-type="label">Fleet</span>
        <h1>Models no longer offered</h1>
        <p>Agents and teams whose model is gone from the provider's list or hidden by an admin. Choose another model for each.</p>
      </void-page-head>
      <Show when={missing()}>
        <void-alert color="notice" data-model-issue-missing="">
          <void-alert-description>This issue no longer exists: the model is offered again or nobody uses it.</void-alert-description>
        </void-alert>
      </Show>
      <Show when={props.loaded && props.issues.length === 0}>
        <p data-void-type="caption" data-model-issues-empty="">
          No agent or team uses a model that is no longer offered.
        </p>
      </Show>
      <For each={props.issues}>
        {(is) => (
          <void-card data-model-issue={is.id} data-focused={props.focus === is.id ? '' : undefined} aria-current={props.focus === is.id ? 'true' : undefined}>
            <void-stack gap="stack">
              <h2>
                <span data-void-type="code">{is.model}</span>
                <Show when={is.display_name && is.display_name !== is.model}> ({is.display_name})</Show>
              </h2>
              <span data-void-type="caption">
                Account {is.account}: no longer offered, {reasonText(is.reason)}, since {new Date(is.since).toLocaleString()}.
              </span>
              <Show when={is.teams.length > 0}>
                <void-stack gap="inside">
                  <For each={is.teams}>
                    {(t) => (
                      <span data-model-issue-team={t.id}>
                        Team {t.name}: default model
                        <Show when={t.inheriting_agents > 0}>
                          {' '}
                          for {t.inheriting_agents === 1 ? '1 agent' : `${t.inheriting_agents} agents`}
                        </Show>{' '}
                        <void-button variant="outline" size="sm" ref={on('void-button', { 'void-click': () => props.onOpenTeams() })}>
                          Choose another model
                        </void-button>
                      </span>
                    )}
                  </For>
                </void-stack>
              </Show>
              <Show when={is.agents.length > 0}>
                <void-stack gap="inside">
                  <For each={is.agents}>
                    {(a) => (
                      <span data-model-issue-agent={a.id}>
                        Agent {a.name}{' '}
                        <void-button variant="outline" size="sm" ref={on('void-button', { 'void-click': () => props.onOpenAgent(a.id) })}>
                          Choose another model
                        </void-button>
                      </span>
                    )}
                  </For>
                </void-stack>
              </Show>
            </void-stack>
          </void-card>
        )}
      </For>
    </>
  );
}
