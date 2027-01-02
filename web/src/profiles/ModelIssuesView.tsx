import { For, Show } from 'solid-js';
import { on } from '../events';
import type { ModelIssue } from '../api';
import { reasonText } from './issues';
import { formatTime } from './shared';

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
  /** The issue a link opened comes first. */
  const ordered = () => [...props.issues].sort((a, b) => Number(b.id === props.focus) - Number(a.id === props.focus));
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
      <For each={ordered()}>
        {(is) => (
          <void-card data-model-issue={is.id} data-focused={props.focus === is.id ? '' : undefined} aria-current={props.focus === is.id ? 'true' : undefined}>
            <void-card-header>
              <void-card-title>
                {is.display_name || is.model}
                <Show when={props.focus === is.id}>
                  {' '}
                  <void-badge size="sm" variant="outline" color="notice">
                    opened from your link
                  </void-badge>
                </Show>
              </void-card-title>
              <void-card-description>
                <span data-void-type="code">{is.model}</span> on {is.account}: {reasonText(is.reason)}, since {formatTime(is.since)}
              </void-card-description>
            </void-card-header>
            <void-card-body>
              <void-stack gap="stack">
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
            </void-card-body>
          </void-card>
        )}
      </For>
    </>
  );
}
