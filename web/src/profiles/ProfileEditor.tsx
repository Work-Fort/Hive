import { For, Show, createEffect, createMemo, createSignal, createStore, flush } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import type { AgentProfile, DiscoveredModel, ProfileSpec, Settings } from '../api';
import {
  AgentRow,
  BULK_MODES,
  BulkMode,
  CATEGORY_LABEL,
  Errors,
  ModelOption,
  ModelOptionGroup,
  NO_MODEL,
  ProfileForm,
  bulkAccountInput,
  bulkAutoSwitchForm,
  bulkAutoSwitchInput,
  bulkCompatibility,
  bulkInput,
  bulkModelInput,
  formToInput,
  hasModel,
  isACP,
  isEmpty,
  isPersistent,
  mapLimit,
  matchPreset,
  mergeSettings,
  modelChoices,
  modelFromText,
  modelOptionGroups,
  needsReplacement,
  runtimesEquivalent,
  sharedModels,
  specToForm,
  validateModelID,
} from './model';
import { ApplyImmediately, Choice, ErrorAlert, FormDrawer, SettingsFields } from './shared';
import { AutoSwitchSection } from './AutoSwitch';
import { AutoSwitchForm, autoSwitchInput, autoSwitchToForm, routingOf, sameAutoSwitch } from './autoswitchform';
import { ProfilesStore, TeamRow, errorText } from './store';

export type EditorTarget =
  | { type: 'agent'; row: AgentRow }
  | { type: 'team'; row: TeamRow }
  | { type: 'bulk'; rows: AgentRow[] };

/** How many agents a bulk edit names before it counts the rest. */
const NAMES_SHOWN = 20;

const plural = (n: number, noun: string) => `${n} ${noun}${n === 1 ? '' : 's'}`;

/** What the inspector drawer needs to drive an inline editor from its own footer. */
export interface InlineEditor {
  save: () => Promise<boolean>;
  busy: () => boolean;
  dirty: () => boolean;
}

/**
 * Edits the profile of one agent, one team, or the account, model or auto
 * switch setting of many agents: in a drawer of its own, or inline (inside the
 * agent inspector, whose footer saves it through `bind`).
 */
export function ProfileEditor(props: {
  store: ProfilesStore;
  target: EditorTarget;
  onClose: (saved: boolean) => void;
  inline?: boolean;
  bind?: (editor: InlineEditor) => void;
}) {
  const { store } = props;
  const target = props.target;
  const bulk = target.type === 'bulk';

  // Only a single agent has a layer beneath it to inherit from.
  const team: ProfileSpec | undefined =
    target.type === 'agent' ? target.row.profile?.team_default : undefined;
  const own: ProfileSpec | undefined = target.type === 'bulk' ? undefined : target.row.profile?.profile;

  const initial = specToForm(own, team);
  const [form, setForm] = createStore<ProfileForm>(specToForm(own, team));
  const [pending, setPending] = createSignal(target.type === 'bulk' ? target.rows : []);
  const [keepSettings, setKeepSettings] = createSignal(true);
  const [apply, setApply] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [submitted, setSubmitted] = createSignal(false);
  const [failure, setFailure] = createSignal('');

  // The auto switch setting: one agent's own, changed only with agent:manage,
  // or the one a bulk edit gives every selected agent.
  const autoTarget = target.type === 'agent' ? target.row : undefined;
  const autoEditable = !!autoTarget?.manageable;
  const autoInitial =
    target.type === 'bulk' ? bulkAutoSwitchForm(target.rows, store.state.accounts) : autoSwitchToForm(own?.auto_switch);
  const [autoForm, setAutoForm] = createSignal<AutoSwitchForm>(autoInitial);
  const autoChanged = () => autoEditable && !sameAutoSwitch(autoForm(), autoInitial);
  const autoResult = createMemo(() => autoSwitchInput(autoForm()));

  // A bulk edit changes the model alone, the account alone, or both. Alone
  // works only when every agent runs on an account of one kind and provider.
  // The auto switch setting can change on any selection.
  const compat = createMemo(() => bulkCompatibility(pending(), store.state.accounts));
  const [chosenMode, setChosenMode] = createSignal<BulkMode>(
    target.type === 'bulk' && bulkCompatibility(target.rows, store.state.accounts).compatible ? 'model' : 'both',
  );
  const mode = (): BulkMode =>
    bulk && (compat().compatible || chosenMode() === 'auto_switch') ? chosenMode() : 'both';
  const autoMode = () => mode() === 'auto_switch';

  // In Model and Auto switch mode each agent keeps its account: there is no account to pick.
  const accountName = () => (mode() === 'model' || autoMode() ? '' : form.account || team?.account || '');
  /** The account the form is about; in Model mode one of the agents' accounts (all of one provider). */
  const account = createMemo(() =>
    mode() === 'model' ? store.account(compat().accounts[0]) : store.account(accountName()),
  );

  /** The accounts the Account field offers: in Account mode only those of the agents' kind and provider. */
  const accountOptions = createMemo(() => {
    if (mode() !== 'account') return store.state.accounts;
    const c = compat();
    return store.state.accounts.filter((a) => a.kind === c.kind && a.provider === c.provider);
  });

  // The models discovered on the account; the last answer stays while the
  // next account's models load.
  const [catalog, setCatalog] = createSignal<{ name: string; models: DiscoveredModel[]; error: string }>();
  const [catalogLoading, setCatalogLoading] = createSignal(false);
  createEffect(
    () => accountName(),
    (name) => {
      if (!name) {
        setCatalogLoading(false);
        return;
      }
      let current = true;
      setCatalogLoading(true);
      void store
        .client()
        .listModels(name)
        .then((r) => ({ name, models: r?.models ?? [], error: '' }))
        .catch((err: unknown) => ({ name, models: [] as DiscoveredModel[], error: errorText(err) }))
        .then((c) => {
          if (!current) return;
          setCatalog(c);
          setCatalogLoading(false);
        });
      return () => {
        current = false;
      };
    },
  );
  // Model mode: the models discovered on each of the agents' accounts.
  const [catalogs, setCatalogs] = createSignal<{ key: string; models: DiscoveredModel[][]; error: string }>();
  const catalogsKey = () => (mode() === 'model' ? compat().accounts.join('\n') : '');
  createEffect(
    () => catalogsKey(),
    (key) => {
      if (!key) return;
      let current = true;
      void Promise.all(
        key.split('\n').map((name) =>
          store
            .client()
            .listModels(name)
            .then((r) => ({ models: r?.models ?? [], error: '' }))
            .catch((err: unknown) => ({ models: [] as DiscoveredModel[], error: `${name}: ${errorText(err)}` })),
        ),
      ).then((all) => {
        if (!current) return;
        setCatalogs({ key, models: all.map((a) => a.models), error: all.map((a) => a.error).filter(Boolean).join('; ') });
      });
      return () => {
        current = false;
      };
    },
  );
  const currentCatalogs = () => {
    const c = catalogs();
    return c && c.key === catalogsKey() ? c : undefined;
  };

  const discovered = () => {
    if (mode() === 'model') return sharedModels(currentCatalogs()?.models ?? []);
    const c = catalog();
    return c && c.name === accountName() ? c.models : [];
  };
  const inUse = () =>
    mode() === 'model'
      ? [...new Set(compat().accounts.flatMap((name) => store.modelsInUse(name)))]
      : store.modelsInUse(accountName());
  const choices = createMemo(() => modelChoices(account(), store.state.presets, discovered(), inUse()));

  const optionGroups = createMemo(() => modelOptionGroups(choices(), team?.model));
  const options = () => optionGroups().flatMap((g) => g.options);

  // Text in the model field that is not committed yet. It counts for a save.
  const [draft, setDraft] = createSignal<string>();
  const model = () => {
    const text = draft();
    return text === undefined ? form.model : modelFromText(text, options(), form.model);
  };
  /** The account the model was chosen for. */
  let modelAccount = accountName();
  const commitModel = (text: string) => {
    modelAccount = accountName();
    const next = modelFromText(text, options(), form.model);
    setForm((f) => {
      f.model = next;
    });
    setDraft(undefined);
  };

  // A model rarely exists on two accounts. After a switch, keep the model only
  // if the new account is known to have it; otherwise ask again. A model chosen
  // since the switch, or before any account, stays.
  createEffect(
    () => {
      const c = catalog();
      return c?.name === accountName() && c.name;
    },
    (ready) => {
      if (!ready || ready === modelAccount) return;
      const switched = modelAccount !== '';
      modelAccount = ready;
      if (!switched || (form.model === '' && ready === team?.account)) return;
      const kept = form.model || team?.model || '';
      const next = hasModel(choices(), kept) ? kept : NO_MODEL;
      setForm((f) => {
        f.model = next;
      });
    },
  );

  const modelID = () => (model() === NO_MODEL ? '' : model() || team?.model || '');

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

  // Staged without Apply immediately, a different runtime or ACP harness does
  // not reach the running agent at its next turn: it needs a new image. Hive
  // replaces a persistent agent by itself; say so before saving.
  const stagingWarning = createMemo((): { title: string; message: string } | undefined => {
    if (apply() || target.type !== 'agent') return undefined;
    const e = target.row.profile?.effective;
    const a = account();
    if (!e || !a?.runtime) return undefined;
    const next = { runtime: a.runtime, harness: a.harness ?? '' };
    const fromEffective = needsReplacement({ ...e, applied_runtime: e.runtime, applied_harness: e.harness }, next);
    if (!fromEffective && !needsReplacement(e, next)) return undefined;
    const name = target.row.agent.Name;
    const runs = e.applied_runtime || e.runtime;
    const harness = e.applied_runtime ? e.applied_harness : e.harness;
    const what = `This changes the runtime from ${runs}${harness ? ` with ${harness}` : ''} to ${a.runtime}${a.harness ? ` with ${a.harness}` : ''}`;
    const agent = target.row.agent;
    if (!isPersistent(target.row)) {
      return { title: 'Applies at the next start', message: `${what}. ${name} has no VM of its own: its next worker starts on the new image.` };
    }
    if (agent.Switch?.enabled === false) {
      return { title: 'Applies when switched on', message: `${what}. ${name} is switched off: it starts on the new image when it is switched on.` };
    }
    if (target.row.replacements?.available === false) {
      const rev = e.applied_profile_revision ?? e.profile_revision;
      return {
        title: 'Needs a replacement',
        message: `${what}. Teams cannot replace ${name} here: the running VM stays on rev ${rev} until it is replaced.`,
      };
    }
    return {
      title: 'Restarts on the new image',
      message:
        `${what}; ${name} restarts on the new image after its current turn. ` +
        'A sleeping agent is switched without waking and starts on it at its next wake.',
    };
  });

  const result = createMemo(() => {
    const r = formToInput({ ...form, model: model() }, { team, account: account(), applyImmediately: apply() });
    // A save keeps the stored routing fields, and sends auto switch only when it changed.
    const input = { ...routingOf(own), ...r.input, ...(autoChanged() ? { auto_switch: autoResult().value } : {}) };
    return { input, errors: r.errors };
  });
  /** The errors of a bulk edit that leaves the account, the model or both alone. */
  const bulkErrors = createMemo((): Errors | undefined => {
    if (autoMode()) {
      const message = autoResult().error;
      return message ? { auto_switch: message } : {};
    }
    if (mode() === 'model') {
      const message = modelID() ? validateModelID(modelID()) : 'Choose a model.';
      return message ? { model: message } : {};
    }
    if (mode() === 'account') {
      return accountOptions().some((a) => a.name === form.account) ? {} : { account: 'Choose an account.' };
    }
    return undefined;
  });
  const allErrors = (): Errors => bulkErrors() ?? result().errors;
  const errors = (): Errors => (submitted() ? allErrors() : {});

  const save = async (): Promise<boolean> => {
    setSubmitted(true);
    setFailure('');
    if (!isEmpty(allErrors()) || (autoChanged() && autoResult().error)) return false;
    const onlyAutoSwitch = autoChanged() && !profileDirty();
    setBusy(true);
    try {
      if (target.type === 'bulk') {
        if (!(await saveBulk())) return false;
      } else if (target.type === 'agent') {
        const saved = await store.client().putAgentProfile(target.row.agent.ID, result().input);
        store.applyAgentProfile(saved);
        if (saved.replacement_queued) {
          toast({
            color: 'success',
            title: `${target.row.agent.Name} restarts on the new image`,
            description: 'After its current turn; a sleeping agent switches at its next wake.',
          });
        } else if (onlyAutoSwitch && !saved.warnings?.length) {
          toast({
            color: 'success',
            title: `${target.row.agent.Name}: automatic switching ${autoForm().enabled ? 'on' : 'off'}`,
            description: 'Saved. The agent was not restarted.',
          });
        } else if (saved.auto_switch_off_list) {
          toast({
            color: 'warning',
            title: `${target.row.agent.Name} saved; automatic switching would move it back`,
            description: (saved.warnings ?? []).join(' '),
          });
        } else if (saved.warnings?.length) {
          toast({
            color: 'warning',
            title: saved.pending_reason ? `${target.row.agent.Name} saved; the change is pending` : `${target.row.agent.Name} saved, but it needs a replacement`,
            description: saved.warnings.join(' '),
          });
        } else {
          toast({
            color: 'success',
            title: `${target.row.agent.Name} uses ${saved.effective?.model ?? 'the new profile'}`,
            description: apply() ? 'A restart was requested.' : 'It switches at the next turn.',
          });
        }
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
      return true;
    } catch (err) {
      setFailure(errorText(err));
      return false;
    } finally {
      setBusy(false);
    }
  };

  const profileDirty = () =>
    draft() !== undefined || apply() || JSON.stringify({ ...form, settings: { ...form.settings } }) !== JSON.stringify(initial);
  const dirty = () => profileDirty() || autoChanged();
  props.bind?.({ save, busy, dirty });

  /** Saves each agent on its own; failed ones stay selected for another try. */
  const saveBulk = async (): Promise<boolean> => {
    const how = mode();
    const to = account()!;
    const id = modelID();
    const auto = autoResult().value;
    const rows = pending();
    const inputFor = (row: AgentRow) => {
      const current = row.profile?.profile;
      if (how === 'auto_switch') {
        // The save sends the agent's own profile back: without it, it would be cleared.
        if (!row.profile) throw new Error('its profile could not be read; reload and try again');
        return bulkAutoSwitchInput(current, auto);
      }
      if (how === 'model') {
        return bulkModelInput(current, {
          account: store.account(row.profile?.effective?.account),
          model: id,
          preset: form.preset,
          keepSettings: keepSettings(),
          applyImmediately: apply(),
        });
      }
      if (how === 'account') {
        return bulkAccountInput(current, { account: to, keepSettings: keepSettings(), applyImmediately: apply() });
      }
      return bulkInput(current, { account: to, model: id, preset: form.preset, keepSettings: keepSettings(), applyImmediately: apply() });
    };
    // Shown together at the end: each update recomputes the whole fleet view.
    const saved: AgentProfile[] = [];
    const outcomes = await mapLimit(rows, 4, async (row) => {
      try {
        saved.push(await store.client().putAgentProfile(row.agent.ID, inputFor(row)));
        return undefined;
      } catch (err) {
        return { row, message: `${row.agent.Name}: ${errorText(err)}` };
      }
    });
    saved.forEach((p) => store.applyAgentProfile(p));
    const failed = outcomes.filter((o) => o !== undefined);
    const done = rows.length - failed.length;
    if (done > 0 && how === 'auto_switch') {
      toast({
        color: 'success',
        title: `Automatic switching ${auto.enabled ? 'on' : 'off'} for ${plural(done, 'agent')}`,
        description: `Saved. ${done === 1 ? 'The agent was' : 'The agents were'} not restarted.`,
      });
    } else if (done > 0) {
      toast({
        color: 'success',
        title:
          how === 'model'
            ? `${plural(done, 'agent')} switched to ${id}`
            : how === 'account'
              ? `${plural(done, 'agent')} moved to ${to.name}`
              : `${plural(done, 'agent')} switched to ${to.name} (${id})`,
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
        : autoMode()
          ? `Automatic switching for ${plural(pending().length, 'agent')}`
          : `Switch ${plural(pending().length, 'agent')}`;

  const description = () => {
    if (target.type === 'team') return 'Used by every agent in the team, except where the agent sets its own value.';
    if (target.type === 'bulk') {
      const names = pending().map((r) => r.agent.Name);
      const more = names.length - NAMES_SHOWN;
      return more > 0 ? `${names.slice(0, NAMES_SHOWN).join(', ')} and ${more.toLocaleString('en-US')} more` : names.join(', ');
    }
    return target.row.category === 'project'
      ? `${CATEGORY_LABEL.project}: workers for this project use this profile.`
      : 'Values set here override the team default.';
  };

  // An agent Hive cannot replace with a new image (no VM of its own) runs
  // only the runtimes its image serves: accounts on other runtimes are greyed
  // out, and the reason is shown as text (tooltips fail on touch).
  const servedRuntimes = (): string[] | undefined => {
    if (target.type !== 'agent') return undefined;
    const p = target.row.profile;
    if (!p || p.runtime_switchable !== false || !p.served_runtimes?.length) return undefined;
    return p.served_runtimes;
  };
  const runtimeBlocked = (runtime: string | undefined) => {
    const served = servedRuntimes();
    return !!served && !!runtime && !served.some((r) => runtimesEquivalent(r, runtime));
  };
  const runtimeLimit = () => {
    const served = servedRuntimes();
    if (!served || target.type !== 'agent') return undefined;
    const blocked = store.state.accounts.filter((a) => runtimeBlocked(a.runtime));
    if (blocked.length === 0) return undefined;
    return `${target.row.agent.Name} has no VM that can be replaced, and its image runs only ${served.join(', ')}. Accounts on other runtimes are unavailable: ${blocked.map((a) => `${a.name} (${a.runtime})`).join(', ')}.`;
  };

  const accountField = () => (
    <>
    <Choice
      label={props.inline ? 'Provider account' : 'Account'}
      required
      value={form.account}
      error={errors().account}
      helper={account() ? `${account()!.kind}, runs on ${account()!.runtime} with ${account()!.harness}.` : undefined}
      groups={[
        { options: [{ value: '', label: team?.account ? `Team default (${team.account})` : 'Choose an account' }] },
        {
          label: mode() === 'account' ? `${compat().provider} accounts (${compat().kind})` : 'Provider accounts',
          options: accountOptions().map((a) =>
            runtimeBlocked(a.runtime)
              ? { value: a.name, label: `${a.name} (${a.kind}, ${a.runtime}: not available on this agent)`, disabled: true }
              : { value: a.name, label: `${a.name} (${a.kind})` },
          ),
        },
      ]}
      onChange={(v) =>
        setForm((f) => {
          f.account = v;
        })
      }
    />
    <Show when={runtimeLimit()}>
      {(text) => (
        <p class="runtime-limit" role="note">
          {text()}
        </p>
      )}
    </Show>
    </>
  );
  const presetField = () => (
    <Choice
      label={props.inline ? 'Model preset' : 'Preset'}
      value={form.preset}
      helper="Curated settings for the model."
      groups={[
        {
          options: [
            {
              value: '',
              label: team?.preset ? `Team default (${team.preset})` : `Auto: ${autoPreset()?.name ?? 'no match'}`,
            },
            ...store.state.presets.map((p) => ({ value: p.name, label: p.name })),
          ],
        },
      ]}
      onChange={(v) =>
        setForm((f) => {
          f.preset = v;
        })
      }
    />
  );
  const modelField = () => (
    <ModelPicker
      model={form.model}
      groups={optionGroups()}
      error={errors().model}
      inheritedModel={team?.model}
      loading={mode() === 'model' ? !currentCatalogs() : catalogLoading()}
      catalogError={mode() === 'model' ? currentCatalogs()?.error || undefined : catalog()?.error}
      refreshedAt={choices().refreshedAt}
      retired={choices().retired.includes(modelID()) ? modelID() : undefined}
      onDraft={setDraft}
      onCommit={commitModel}
    />
  );
  const settingsFields = () => (
    <>
      <SettingsFields
        form={form.settings}
        set={(change) =>
          setForm((f) => {
            change(f.settings);
          })
        }
        errors={errors()}
        account={account()}
        inherited={inherited()}
      />
      <Show when={!isACP(account()) && account()?.base_url}>
        <p data-void-type="caption">Endpoint: {account()!.base_url}</p>
      </Show>
    </>
  );

  if (props.inline) {
    return (
      <form
        novalidate
        aria-label={`Profile of ${title()}`}
        onSubmit={(ev) => {
          ev.preventDefault();
          if (!busy()) void save();
        }}
      >
        <void-stack gap="stack">
          <ErrorAlert title="Not saved" message={failure()} />
          <void-split>
            {presetField()}
            {accountField()}
          </void-split>
          {modelField()}
          <void-collapsible>
            <void-collapsible-trigger>Setting overrides</void-collapsible-trigger>
            <void-collapsible-content>
              <void-stack gap="stack">{settingsFields()}</void-stack>
            </void-collapsible-content>
          </void-collapsible>
          <StagingWarning notice={stagingWarning()} />
          <ApplyImmediately checked={apply()} onChange={setApply} />
          <Show when={autoTarget}>
            {(row) => (
              <AutoSwitchSection
                store={store}
                row={row()}
                form={autoForm()}
                account={accountName()}
                onChange={autoEditable ? setAutoForm : undefined}
                error={submitted() && autoChanged() ? autoResult().error : undefined}
              />
            )}
          </Show>
        </void-stack>
        <button type="submit" hidden />
      </form>
    );
  }

  return (
    <FormDrawer
      title={title()}
      description={description()}
      busy={busy()}
      submitLabel={autoMode() ? `Save auto switch for ${plural(pending().length, 'agent')}` : bulk ? `Switch ${plural(pending().length, 'agent')}` : 'Save'}
      onSubmit={() => void save()}
      onClose={() => props.onClose(false)}
      footer={
        <Show when={!autoMode()}>
          <ApplyImmediately checked={apply()} onChange={setApply} />
        </Show>
      }
    >
      <ErrorAlert title={autoMode() ? 'Some agents were not saved' : bulk ? 'Some agents were not switched' : 'Not saved'} message={failure()} />
      <StagingWarning notice={stagingWarning()} />
      <Show when={bulk}>
        <void-field label="Change">
          <void-segmented-control
            aria-label="What to change"
            value={mode()}
            ref={on('void-segmented-control', { 'void-change': (ev) => setChosenMode(ev.detail.value as BulkMode) })}
          >
            <For each={BULK_MODES}>
              {(m) => (
                <void-segmented-control-item value={m.value} disabled={(m.value === 'model' || m.value === 'account') && !compat().compatible}>
                  {m.label}
                </void-segmented-control-item>
              )}
            </For>
          </void-segmented-control>
        </void-field>
        <Show when={!autoMode() && compat().reason}>
          {(reason) => (
            <p class="bulk-mode-limit" role="note" data-bulk-mode-limit="">
              {reason()}
            </p>
          )}
        </Show>
      </Show>
      <Show
        when={!autoMode()}
        fallback={
          <AutoSwitchSection
            store={store}
            rows={pending()}
            form={autoForm()}
            onChange={setAutoForm}
            error={errors().auto_switch}
          />
        }
      >
        <Show when={mode() !== 'model'}>{accountField()}</Show>
        <Show when={mode() === 'model'}>
          <p data-void-type="caption" data-bulk-keeps="">
            Keeping each agent's account: {compat().accounts.join(', ')}
          </p>
        </Show>
        <Show when={mode() !== 'account'}>
          {modelField()}
          {presetField()}
        </Show>
        <Show when={mode() === 'account'}>
          <p data-void-type="caption" data-bulk-keeps="">
            Keeping each agent's model: {compat().models.join(', ')}
          </p>
        </Show>
        <Show
          when={!bulk}
          fallback={
            <void-field>
              <void-checkbox checked={keepSettings()} ref={on('void-checkbox', { 'void-change': (ev) => setKeepSettings(ev.detail.checked) })}>
                Keep each agent's setting overrides
              </void-checkbox>
              <void-field-helper>Uncheck if they were tuned for the previous model. Settings the new account does not support are dropped.</void-field-helper>
            </void-field>
          }
        >
          {settingsFields()}
        </Show>
      </Show>
    </FormDrawer>
  );
}

/** Non-blocking: the change can still be staged. */
function StagingWarning(props: { notice?: { title: string; message: string } }) {
  return (
    <Show when={props.notice}>
      {(n) => (
        <void-alert color="warning" data-staging-warning="">
          <void-alert-title>{n().title}</void-alert-title>
          <void-alert-description>{n().message}</void-alert-description>
        </void-alert>
      )}
    </Show>
  );
}

/** One field to pick a known model or type any model ID. */
export function ModelPicker(props: {
  /** A model ID, empty to inherit, or NO_MODEL. */
  model: string;
  groups: ModelOptionGroup[];
  error?: string;
  inheritedModel?: string;
  loading: boolean;
  catalogError?: string;
  /** When the account's list was last reported (ISO time). */
  refreshedAt?: string;
  /** The model in use when the account no longer has it. */
  retired?: string;
  /** The text being typed, or undefined once it is committed or discarded. */
  onDraft: (text: string | undefined) => void;
  /** An option value or the typed text. */
  onCommit: (text: string) => void;
}) {
  const value = () => (props.model === NO_MODEL ? '' : props.model);
  const placeholder = () => {
    if (!props.inheritedModel) return 'Choose or type a model ID';
    return props.model === NO_MODEL ? 'Choose a model for this account' : `Team default (${props.inheritedModel})`;
  };

  const refreshed = () => {
    const at = props.refreshedAt ? new Date(props.refreshedAt) : undefined;
    return at && !Number.isNaN(at.getTime()) ? ` Models refreshed ${at.toLocaleString()}.` : '';
  };

  return (
    <void-field
      label="Model"
      required
      error={props.error ?? ''}
    >
      <void-stack gap="stack">
        <Show when={props.retired}>
          {(id) => (
            <void-alert color="warning" data-model-retired="">
              <void-alert-title>Model no longer offered</void-alert-title>
              <void-alert-description>
                {id()} is no longer offered on this account. Choose another model below.
              </void-alert-description>
            </void-alert>
          )}
        </Show>
        <void-combobox
          allow-custom
          value={value()}
          placeholder={placeholder()}
          ref={on('void-combobox', {
            'void-input': (ev) => props.onDraft(ev.detail.value),
            'void-change': (ev) => {
              const field = ev.currentTarget as HTMLElement & { value: string };
              props.onCommit(ev.detail.value);
              flush();
              // The field holds what was typed or the inherit option's value; show
              // the model even if the form already had it.
              field.value = value();
            },
            // Escape discards the text without a void-change.
            'void-close': () => props.onDraft(undefined),
          })}
        >
          <void-combobox-content>
            <For each={props.groups}>
              {(g) => (
                <Show when={g.label} fallback={<ModelOptions options={g.options} />}>
                  <void-option-group>
                    <void-option-group-label>{g.label}</void-option-group-label>
                    <ModelOptions options={g.options} />
                  </void-option-group>
                </Show>
              )}
            </For>
          </void-combobox-content>
        </void-combobox>
      </void-stack>
      <void-field-helper>
        {props.loading
          ? 'Loading models...'
          : props.catalogError
            ? `Discovered models are unavailable: ${props.catalogError}`
            : `Pick a model, or type an ID exactly as the provider names it.${refreshed()}`}
      </void-field-helper>
    </void-field>
  );
}

function ModelOptions(props: { options: ModelOption[] }) {
  return <For each={props.options}>{(o) => <void-option value={o.value}>{o.label}</void-option>}</For>;
}
