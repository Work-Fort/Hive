import { Show, createEffect, createMemo, createResource, createSignal, on } from 'solid-js';
import { SetStoreFunction, createStore } from 'solid-js/store';
import { toast } from '@voidable/ui';
import type { ProfileSpec, Settings } from '../api';
import {
  AgentRow,
  CATEGORY_LABEL,
  CUSTOM_MODEL,
  Errors,
  NO_MODEL,
  ProfileForm,
  SettingsForm,
  bulkInput,
  formToInput,
  hasModel,
  isACP,
  isEmpty,
  mapLimit,
  matchPreset,
  mergeSettings,
  modelChoices,
  specToForm,
} from './model';
import { ApplyImmediately, Choice, ErrorAlert, FormDrawer, SettingsFields, Text } from './shared';
import { ProfilesStore, TeamRow, errorText } from './store';

export type EditorTarget =
  | { type: 'agent'; row: AgentRow }
  | { type: 'team'; row: TeamRow }
  | { type: 'bulk'; rows: AgentRow[] };

const plural = (n: number, noun: string) => `${n} ${noun}${n === 1 ? '' : 's'}`;

/** Edits the profile of one agent, one team, or the account and model of many agents. */
export function ProfileEditor(props: { store: ProfilesStore; target: EditorTarget; onClose: (saved: boolean) => void }) {
  const { store } = props;
  const target = props.target;
  const bulk = target.type === 'bulk';

  // Only a single agent has a layer beneath it to inherit from.
  const team: ProfileSpec | undefined =
    target.type === 'agent' ? target.row.profile?.team_default : undefined;
  const own: ProfileSpec | undefined = target.type === 'bulk' ? undefined : target.row.profile?.profile;

  const [form, setForm] = createStore<ProfileForm>(specToForm(own, team));
  const [pending, setPending] = createSignal(target.type === 'bulk' ? target.rows : []);
  const [keepSettings, setKeepSettings] = createSignal(true);
  const [apply, setApply] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [submitted, setSubmitted] = createSignal(false);
  const [failure, setFailure] = createSignal('');

  const accountName = () => form.account || team?.account || '';
  const account = createMemo(() => store.account(accountName()));
  const acp = () => isACP(account());

  const [catalog] = createResource(() => accountName() || undefined, (name) =>
    store
      .client()
      .listModels(name)
      .then((r) => ({ name, models: r.models, error: '' }))
      .catch((err: unknown) => ({ name, models: [], error: errorText(err) })),
  );
  const discovered = () => {
    const c = catalog();
    return c && c.name === accountName() ? c.models : [];
  };
  const choices = createMemo(() =>
    modelChoices(account(), store.state.presets, discovered(), store.modelsInUse(accountName())),
  );

  // A model rarely exists on two accounts. After a switch, keep the model only
  // if the new account is known to have it; otherwise ask again.
  createEffect(
    on(
      () => catalog.latest?.name === accountName() && catalog.latest.name,
      (ready, before) => {
        if (!ready || before === undefined || ready === before) return;
        const model = form.model === CUSTOM_MODEL ? form.customModel.trim() : form.model || team?.model || '';
        if (form.model === '' && accountName() === team?.account) return;
        setForm(hasModel(choices(), model) ? { model, customModel: '' } : { model: NO_MODEL, customModel: '' });
      },
    ),
  );

  const modelID = () => {
    if (form.model === CUSTOM_MODEL) return form.customModel.trim();
    if (form.model === NO_MODEL) return '';
    return form.model || team?.model || '';
  };

  const autoPreset = createMemo(() => {
    const a = account();
    return a && modelID() ? matchPreset(store.state.presets, a.provider, modelID()) : undefined;
  });
  const inherited = createMemo((): Settings => {
    const named = form.preset || team?.preset;
    const preset = named ? store.state.presets.find((p) => p.name === named) : autoPreset();
    const model = discovered().find((m) => m.id === modelID());
    const window = model?.context_window;
    return mergeSettings(
      model?.default_settings,
      window ? { context_window: window } : undefined,
      preset?.settings,
      team?.settings,
    );
  });

  const result = createMemo(() => formToInput(form, { team, account: account(), applyImmediately: apply() }));
  const errors = (): Errors => (submitted() ? result().errors : {});

  const save = async () => {
    setSubmitted(true);
    setFailure('');
    if (!isEmpty(result().errors)) return;
    setBusy(true);
    try {
      if (target.type === 'bulk') {
        if (!(await saveBulk())) return;
      } else if (target.type === 'agent') {
        const saved = await store.client().putAgentProfile(target.row.agent.ID, result().input);
        store.applyAgentProfile(saved);
        toast({
          color: 'success',
          title: `${target.row.agent.Name} uses ${saved.effective?.model ?? 'the new profile'}`,
          description: apply() ? 'A restart was requested.' : 'It switches at the next turn.',
        });
      } else {
        await store.client().putTeamProfile(target.row.team.ID, result().input);
        toast({
          color: 'success',
          title: `${target.row.team.Name} default saved`,
          description: 'Agents without their own profile follow it.',
        });
        void store.load();
      }
      props.onClose(true);
    } catch (err) {
      setFailure(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  /** Saves each agent on its own; failed ones stay selected for another try. */
  const saveBulk = async (): Promise<boolean> => {
    const to = account()!;
    const rows = pending();
    const outcomes = await mapLimit(rows, 4, async (row) => {
      try {
        store.applyAgentProfile(
          await store.client().putAgentProfile(
            row.agent.ID,
            bulkInput(row.profile?.profile, {
              account: to,
              model: modelID(),
              preset: form.preset,
              keepSettings: keepSettings(),
              applyImmediately: apply(),
            }),
          ),
        );
        return undefined;
      } catch (err) {
        return { row, message: `${row.agent.Name}: ${errorText(err)}` };
      }
    });
    const failed = outcomes.filter((o) => o !== undefined);
    const done = rows.length - failed.length;
    if (done > 0) {
      toast({
        color: 'success',
        title: `${plural(done, 'agent')} switched to ${to.name}`,
        description: apply() ? 'Restarts were requested.' : 'They switch at their next turn.',
      });
    }
    if (failed.length === 0) return true;
    setPending(failed.map((f) => f.row));
    setFailure(failed.map((f) => f.message).join('; '));
    return false;
  };

  const title = () =>
    target.type === 'agent'
      ? target.row.agent.Name
      : target.type === 'team'
        ? `${target.row.team.Name} default`
        : `Switch ${plural(pending().length, 'agent')}`;

  const description = () => {
    if (target.type === 'team') return 'Used by every agent in the team, except where the agent sets its own value.';
    if (target.type === 'bulk') return pending().map((r) => r.agent.Name).join(', ');
    return target.row.category === 'project'
      ? `${CATEGORY_LABEL.project}: workers for this project use this profile.`
      : 'Values set here override the team default.';
  };

  return (
    <FormDrawer
      title={title()}
      description={description()}
      busy={busy()}
      submitLabel={bulk ? `Switch ${plural(pending().length, 'agent')}` : 'Save'}
      onSubmit={() => void save()}
      onClose={() => props.onClose(false)}
      footer={<ApplyImmediately checked={apply()} onChange={setApply} />}
    >
      <ErrorAlert title={bulk ? 'Some agents were not switched' : 'Not saved'} message={failure()} />
      <Choice
        label="Account"
        required
        value={form.account}
        error={errors().account}
        helper={account() ? `${account()!.kind}, runs on ${account()!.runtime} with ${account()!.harness}.` : undefined}
        groups={[
          { options: [{ value: '', label: team?.account ? `Team default (${team.account})` : 'Choose an account' }] },
          {
            label: 'Provider accounts',
            options: store.state.accounts.map((a) => ({ value: a.name, label: `${a.name} (${a.kind})` })),
          },
        ]}
        onChange={(v) => setForm('account', v)}
      />
      <ModelPicker
        form={form}
        set={setForm}
        error={errors().model}
        inheritedModel={team?.model}
        choices={choices()}
        loading={catalog.loading}
        catalogError={catalog.latest?.error}
      />
      <Choice
        label="Preset"
        value={form.preset}
        helper="Curated settings for the model."
        groups={[
          {
            options: [
              {
                value: '',
                label: team?.preset
                  ? `Team default (${team.preset})`
                  : `Match automatically (${autoPreset()?.name ?? 'no match'})`,
              },
              ...store.state.presets.map((p) => ({ value: p.name, label: p.name })),
            ],
          },
        ]}
        onChange={(v) => setForm('preset', v)}
      />
      <Show
        when={!bulk}
        fallback={
          <void-field helper="Uncheck if they were tuned for the previous model. Settings the new account does not support are dropped.">
            <void-checkbox checked={keepSettings()} on:void-change={(ev) => setKeepSettings(ev.detail.checked)}>
              Keep each agent's setting overrides
            </void-checkbox>
          </void-field>
        }
      >
        <SettingsFields
          form={form.settings}
          set={((...args: unknown[]) =>
            (setForm as (...a: unknown[]) => void)('settings', ...args)) as SetStoreFunction<SettingsForm>}
          errors={errors()}
          acp={acp()}
          inherited={inherited()}
        />
        <Show when={!acp() && account()?.base_url}>
          <p data-void-type="caption">Endpoint: {account()!.base_url}</p>
        </Show>
      </Show>
    </FormDrawer>
  );
}

function ModelPicker(props: {
  form: ProfileForm;
  set: SetStoreFunction<ProfileForm>;
  error?: string;
  inheritedModel?: string;
  choices: ReturnType<typeof modelChoices>;
  loading: boolean;
  catalogError?: string;
}) {
  const custom = () => props.form.model === CUSTOM_MODEL;
  const listed = () =>
    [CUSTOM_MODEL, NO_MODEL, ''].includes(props.form.model) || hasModel(props.choices, props.form.model);
  const ids = (list: string[]) => list.map((id) => ({ value: id, label: id }));

  return (
    <void-stack gap="inside">
      <Choice
        label="Model"
        required
        value={props.form.model}
        error={custom() ? undefined : props.error}
        helper={
          props.loading
            ? 'Loading models...'
            : props.catalogError
              ? `Discovered models are unavailable: ${props.catalogError}`
              : undefined
        }
        groups={[
          {
            options: [
              props.inheritedModel
                ? { value: '', label: `Team default (${props.inheritedModel})` }
                : { value: NO_MODEL, label: 'Choose a model' },
              ...(props.inheritedModel && props.form.model === NO_MODEL
                ? [{ value: NO_MODEL, label: 'Choose a model for this account' }]
                : []),
              ...(listed() ? [] : ids([props.form.model])),
            ],
          },
          { label: 'Curated', options: ids(props.choices.curated) },
          {
            label: 'Discovered on this account',
            options: props.choices.discovered.map((m) => ({
              value: m.id,
              label: m.display_name && m.display_name !== m.id ? `${m.display_name} (${m.id})` : m.id,
            })),
          },
          { label: 'Used by other agents', options: ids(props.choices.inUse) },
          { label: 'Other', options: [{ value: CUSTOM_MODEL, label: 'Custom...' }] },
        ]}
        onChange={(v) => props.set('model', v)}
      />
      <Show when={custom()}>
        <Text
          label="Custom model ID"
          required
          value={props.form.customModel}
          error={props.error}
          helper="Exactly as the provider names it."
          placeholder="vendor/model-name"
          onChange={(v) => props.set('customModel', v)}
        />
      </Show>
    </void-stack>
  );
}
