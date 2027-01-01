import { For, Show, createMemo, createSignal, onSettled } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import type { DiscoveredModel, ProviderAccount } from '../api';
import { createLoad, createReload } from '../reactive';
import { NO_MODEL, mapLimit, modelChoices, modelFromText, modelOptionGroups, signInProgram, suggestModel, teamInput, validateModelID } from './model';
import { ModelPicker } from './ProfileEditor';
import { ErrorAlert, FormDrawer } from './shared';
import { ProfilesStore, TeamRow, errorText } from './store';

/** How often the drawer looks for the models of an account that has none yet. */
export const MODELS_POLL_MS = 3_000;

/** How long the drawer looks for models by itself. */
export const MODELS_WAIT_MS = 60_000;

/** The last step of adding an account: the model, and the teams that use it by default. */
export function UseAccountDrawer(props: { store: ProfilesStore; account: ProviderAccount; onClose: () => void }) {
  const { store, account } = props;

  /** Whether the model list was read, so that an empty one is known to be empty. */
  const [listed, setListed] = createSignal(false);
  const catalog = createReload<DiscoveredModel[]>(
    () => account.name,
    async () => {
      const models = (await store.client().listModels(account.name))?.models ?? [];
      setListed(true);
      return models;
    },
    [],
  );
  /** A model to suggest for an account that has no list; a list that arrives later replaces it. */
  const fallback = () =>
    listed() && catalog.value().length === 0 ? signInProgram(account.kind)?.fallbackModel : undefined;
  /** Looking for models until some are there or the time is up. */
  const [waiting, setWaiting] = createSignal(true);
  let deadline = Date.now() + MODELS_WAIT_MS;
  const retryModels = () => {
    deadline = Date.now() + MODELS_WAIT_MS;
    setWaiting(true);
    void catalog.reload();
  };

  // A default set since the page loaded must not be replaced by surprise.
  const [teamsRead, setTeamsRead] = createSignal(false);
  const readTeams = async () => {
    setTeamsRead(false);
    await store.load();
    setTeamsRead(true);
  };
  const teamsReady = () => teamsRead() && !store.state.error;

  onSettled(() => {
    void readTeams();
    const poll = setInterval(() => {
      if (!waiting() || catalog.value().length > 0) return;
      if (Date.now() >= deadline) setWaiting(false);
      else if (!catalog.loading()) void catalog.reload();
    }, MODELS_POLL_MS);
    return () => clearInterval(poll);
  });

  // Only says which team to preselect, so a failed read is no problem.
  const settings = createLoad(() => store.client().getSignInSettings().catch(() => undefined));

  const choices = createMemo(() =>
    modelChoices(account, store.state.presets, catalog.value(), store.modelsInUse(account.name)),
  );
  const groups = createMemo(() => modelOptionGroups(choices()));
  /** The model the user chose; until then a suggested one. */
  const [picked, setPicked] = createSignal<string>();
  const [draft, setDraft] = createSignal<string>();
  const chosenModel = () => picked() ?? suggestModel(catalog.value(), store.modelsInUse(account.name)) ?? fallback() ?? NO_MODEL;
  const fromText = (text: string) => modelFromText(text, groups().flatMap((g) => g.options), chosenModel());
  const model = () => {
    const text = draft();
    return text === undefined ? chosenModel() : fromText(text);
  };
  const modelError = () => validateModelID(model() === NO_MODEL ? '' : model());

  const offered = () => store.state.teams.filter((t) => t.editable);
  const refused = () => store.state.teams.filter((t) => !t.editable);
  /** The teams the user chose; until then the local workers' team if it has no default. */
  const [pickedTeams, setPickedTeams] = createSignal<string[]>();
  const selected = (): TeamRow[] => {
    const ids = pickedTeams();
    return offered().filter((t) =>
      !t.error && (ids ? ids.includes(t.team.ID) : !t.profile?.profile && t.team.ID === settings.value()?.local_worker_team_id),
    );
  };
  const isSelected = (t: TeamRow) => selected().some((s) => s.team.ID === t.team.ID);
  const toggle = (id: string, checked: boolean) => {
    const others = selected().map((t) => t.team.ID).filter((other) => other !== id);
    setPickedTeams(checked ? [...others, id] : others);
  };

  const [submitted, setSubmitted] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [result, setResult] = createSignal<{ set: string[]; failed: string[] }>();

  const save = async () => {
    setSubmitted(true);
    const teams = [...selected()];
    if (modelError() || teams.length === 0) return;
    const id = model();
    setResult(undefined);
    setBusy(true);
    const outcomes = await mapLimit(teams, 4, async (t) => {
      const { ID, Name } = t.team;
      try {
        await store.client().putTeamProfile(ID, teamInput(t.profile?.profile, account, id));
        return { ID, Name, error: '' };
      } catch (err) {
        return { ID, Name, error: errorText(err) };
      }
    });
    setBusy(false);
    const set = outcomes.filter((o) => !o.error).map((o) => o.Name);
    const failed = outcomes.filter((o) => o.error);
    if (set.length > 0) void store.load();
    if (failed.length > 0) {
      // The next try uses the same model, for the teams that are left.
      setPicked(id);
      setDraft(undefined);
      setPickedTeams(failed.map((o) => o.ID));
      setResult({ set, failed: failed.map((o) => `${o.Name}: ${o.error}`) });
      return;
    }
    toast({ color: 'success', title: `${account.name} is ready`, description: `${set.join(', ')}: ${id} is now the default.` });
    props.onClose();
  };

  /** What the team uses now, and what choosing it changes. */
  const current = (t: TeamRow): string => {
    if (t.error) return `Its default could not be read: ${t.error}`;
    const spec = t.profile?.profile;
    if (!spec) return 'No default yet';
    const uses = spec.account === account.name ? `Uses this account with ${spec.model}` : `Uses ${spec.account} with ${spec.model}`;
    if (!isSelected(t)) return uses;
    return `${uses}. This replaces it${spec.canonical_model ? ' and removes its routing rules' : ''}.`;
  };

  return (
    <FormDrawer
      title={`Use ${account.name}`}
      description="Choose a model and the teams that use this account by default. Agents with a profile of their own keep it."
      busy={busy()}
      submitLabel={result() ? 'Try again' : 'Save'}
      submitDisabled={!teamsReady() || offered().length === 0}
      closeLabel="Finish later"
      onSubmit={() => void save()}
      onClose={props.onClose}
    >
      <Show when={result()}>
        {(r) => (
          <void-alert color="error" data-teams-failed>
            <void-alert-title>{r().set.length > 0 ? 'Some teams were not set' : 'Not saved'}</void-alert-title>
            <void-alert-description>
              <Show when={r().set.length > 0}>
                <div>Set: {r().set.join(', ')}.</div>
              </Show>
              <For each={r().failed}>{(f) => <div>Not set: {f}</div>}</For>
            </void-alert-description>
          </void-alert>
        )}
      </Show>
      <ModelPicker
        model={chosenModel()}
        groups={groups()}
        error={submitted() && modelError() ? 'Choose a model.' : undefined}
        loading={false}
        refreshedAt={choices().refreshedAt}
        onDraft={setDraft}
        onCommit={(text) => {
          setPicked(fromText(text));
          setDraft(undefined);
        }}
      />
      <Show when={catalog.value().length === 0}>
        <Show
          when={!waiting() || catalog.error() || fallback()}
          fallback={
            <p role="status" data-models-state="loading">
              Loading this account's models. This can take up to a minute.
            </p>
          }
        >
          <void-alert color={catalog.error() ? 'error' : 'info'} data-models-state={catalog.error() ? 'failed' : fallback() ? 'suggested' : 'none'}>
            <void-alert-title>{catalog.error() ? 'Models could not be loaded' : 'No models yet'}</void-alert-title>
            <void-alert-description>
              <void-stack gap="inside">
                <div>
                  {catalog.error()
                    ? errorText(catalog.error())
                    : fallback()
                      ? `This account has not reported its models, so ${fallback()} is suggested. You can type another model ID. Teams cannot check whether the account may use it.`
                      : 'This account has not reported its models. Try again, type a model ID, or finish later from the accounts list.'}
                </div>
                <void-actions>
                  <void-button size="sm" ref={on('void-button', { 'void-click': retryModels })}>
                    Look again
                  </void-button>
                </void-actions>
              </void-stack>
            </void-alert-description>
          </void-alert>
        </Show>
      </Show>
      <Show
        when={teamsReady()}
        fallback={
          <Show when={teamsRead()} fallback={<p role="status">Loading teams...</p>}>
            <ErrorAlert title="Teams could not be loaded" message={store.state.error} />
            <void-actions>
              <void-button size="sm" ref={on('void-button', { 'void-click': () => void readTeams() })}>
                Load teams again
              </void-button>
            </void-actions>
          </Show>
        }
      >
        <Show
          when={offered().length > 0}
          fallback={
            <p data-no-teams>
              {refused().length > 0 ? "You may not change any team's default." : 'There are no teams yet. Create one, then finish from the accounts list.'}
            </p>
          }
        >
          <void-field error={submitted() && selected().length === 0 ? 'Choose at least one team.' : ''}>
            <void-checkbox-group label="Use it for">
              {/* Keyed: the group moves its boxes, so rows made anew after a reload would appear twice. */}
              <For each={offered()} keyed={(t) => t.team.ID}>
                {(t) => (
                  <void-checkbox
                    value={t().team.ID}
                    checked={isSelected(t())}
                    disabled={busy() || !!t().error}
                    ref={on('void-checkbox', { 'void-change': (ev) => toggle(t().team.ID, ev.detail.checked) })}
                  >
                    {t().team.Name}
                    <div data-void-type="caption">{current(t())}</div>
                  </void-checkbox>
                )}
              </For>
            </void-checkbox-group>
          </void-field>
        </Show>
        <Show when={offered().length > 0 && refused().length > 0}>
          <p data-void-type="caption" data-teams-refused>
            You may not change: {refused().map((t) => t.team.Name).join(', ')}.
          </p>
        </Show>
      </Show>
    </FormDrawer>
  );
}
