import { Show, createSignal } from 'solid-js';
import type { HiveClient, SetupGrantRules, Team } from '../api';
import { ListProblemNotice, listProblem } from '../profiles/shared';
import { createReload } from '../reactive';
import { GrantsSection } from './GrantsSection';
import { RulesSection } from './RulesSection';

/** The setup grants of new teams: the rules that issue them, and those issued. For holders of policy:manage or policy:admin. */
export function SetupGrantsView(props: { client: HiveClient; teams: Team[]; refresh: number }) {
  const rules = createReload(
    () => [props.client, props.refresh],
    () => props.client.listSetupGrantRules(),
    undefined as SetupGrantRules | undefined,
  );
  const [changes, setChanges] = createSignal(0);
  /** Reads both lists again: rules count their grants. */
  const changed = () => {
    void rules.reload();
    setChanges((n) => n + 1);
  };
  const problem = () => (rules.error() ? listProblem(rules.error()) : undefined);

  return (
    <>
      <void-page-head>
        <span data-void-type="label">Policy</span>
        <h1>Setup grants</h1>
      </void-page-head>
      <ListProblemNotice problem={problem()} what="the auto-grant rules" capability="policy:manage" />
      <Show when={!problem()?.denied}>
        <RulesSection
          client={props.client}
          rules={rules.value()}
          failed={!!problem()}
          onReload={rules.reload}
          onChanged={changed}
        />
        <GrantsSection
          client={props.client}
          teams={props.teams}
          rules={rules.value()}
          refresh={props.refresh + changes()}
          onChanged={changed}
        />
      </Show>
    </>
  );
}
