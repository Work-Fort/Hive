import { For, Show, createSignal, createStore } from 'solid-js';
import { on } from '../events';
import { fieldSetter } from '../reactive';
import { toast } from '@voidable/ui';
import type { ModelPreset, ModelPresetInput } from '../api';
import { Errors, formToSettings, isEmpty, settingsToForm, validatePreset } from './model';
import { ConfirmDialog, ErrorAlert, FormDrawer, SettingsFields, Text } from './shared';
import { SettingsSummary } from './TeamsView';
import { ProfilesStore, errorText } from './store';
import { RowMenu } from '../ui';

export function PresetsView(props: { store: ProfilesStore }) {
  const { store } = props;
  const [editing, setEditing] = createSignal<{ preset?: ModelPreset }>();
  const [removing, setRemoving] = createSignal<ModelPreset>();

  const remove = async (name: string) => {
    await store.client().deletePreset(name);
    toast({ color: 'success', description: `Preset ${name} deleted.` });
    void store.load();
  };

  return (
    <void-section aria-label="Model presets">
      <void-section-head>
        <h2>Model presets</h2>
        <p>Curated settings for matching models. The lowest priority number wins.</p>
        <void-actions>
          <void-button size="sm" variant="filled" ref={on('void-button', { 'void-click': () => setEditing({}) })}>
            Add preset
          </void-button>
        </void-actions>
      </void-section-head>
      <Show
        when={store.state.presets.length > 0}
        fallback={
          <void-empty size="sm">
            <h3>No presets</h3>
            <p>Models run with their provider's default settings.</p>
          </void-empty>
        }
      >
        <void-table stack="48rem" hoverable aria-label="Model presets">
          <table>
            <thead>
              <tr>
                <th data-stack="title">Preset</th>
                <th>Provider</th>
                <th>Model</th>
                <th data-align="end">Priority</th>
                <th>Settings</th>
                <th data-stack="actions">Actions</th>
              </tr>
            </thead>
            <tbody>
              <For each={store.state.presets}>
                {(p) => (
                  <tr>
                    <td>
                      <strong>{p.name}</strong>
                      <Show when={p.hidden}>
                        {' '}
                        <void-badge size="sm" variant="outline" color="warning" data-preset-hidden="">
                          hidden
                        </void-badge>
                      </Show>
                      <div data-void-type="caption">{p.description}</div>
                    </td>
                    <td>{p.provider_pattern || 'Any'}</td>
                    <td>
                      <span data-void-type="code">{p.model_pattern || 'Any'}</span>
                    </td>
                    <td data-align="end">{p.priority}</td>
                    <td>
                      <SettingsSummary settings={p.settings} />
                    </td>
                    <td>
                      <void-actions>
                        <void-button variant="outline" size="sm" aria-label={`Edit ${p.name}`} ref={on('void-button', { 'void-click': () => setEditing({ preset: p }) })}>
                          Edit
                        </void-button>
                        <RowMenu
                          label={`More actions for ${p.name}`}
                          items={[{ value: 'delete', label: 'Delete', destructive: true }]}
                          onSelect={() => setRemoving(p)}
                        />
                      </void-actions>
                    </td>
                  </tr>
                )}
              </For>
            </tbody>
          </table>
        </void-table>
      </Show>
      <Show when={editing()} keyed>
        {(e) => <PresetEditor store={store} preset={e.preset} onClose={() => setEditing(undefined)} />}
      </Show>
      <Show when={removing()} keyed>
        {(p) => (
          <ConfirmDialog
            title={`Delete ${p.name}?`}
            description="Agents that matched it lose its settings. Teams refuses while a profile selects the preset by name."
            action="Delete preset"
            onConfirm={() => remove(p.name)}
            onClose={() => setRemoving(undefined)}
          />
        )}
      </Show>
    </void-section>
  );
}

function PresetEditor(props: { store: ProfilesStore; preset?: ModelPreset; onClose: () => void }) {
  const { store, preset } = props;
  const [name, setName] = createSignal(preset?.name ?? '');
  const [form, setForm] = createStore({
    provider_pattern: preset?.provider_pattern ?? '',
    model_pattern: preset?.model_pattern ?? '',
    priority: (preset?.priority ?? 100) as number | null,
    description: preset?.description ?? '',
    hidden: preset?.hidden ?? false,
  });
  const setField = fieldSetter(setForm);
  const [settings, setSettings] = createStore(settingsToForm(preset?.settings));
  const [submitted, setSubmitted] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal('');

  const input = (): ModelPresetInput => ({
    ...form,
    priority: form.priority ?? 100,
    settings: formToSettings(settings).settings,
  });
  const errors = (): Errors =>
    submitted() ? { ...validatePreset(name(), input()), ...formToSettings(settings).errors } : {};

  const save = async () => {
    setSubmitted(true);
    setFailure('');
    if (!isEmpty(errors())) return;
    setBusy(true);
    try {
      if (preset) await store.client().updatePreset(preset.name, input());
      else await store.client().createPreset(name(), input());
      toast({ color: 'success', description: `Preset ${name()} saved.` });
      void store.load();
      props.onClose();
    } catch (err) {
      setFailure(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <FormDrawer
      title={preset ? `Edit ${preset.name}` : 'Add model preset'}
      description="Applies to every model that matches both patterns. Separate alternatives with |."
      busy={busy()}
      submitLabel={preset ? 'Save' : 'Add preset'}
      onSubmit={() => void save()}
      onClose={props.onClose}
    >
      <ErrorAlert title="Not saved" message={failure()} />
      <Show when={!preset}>
        <Text label="Name" required value={name()} error={errors().name} helper="Cannot be changed later." placeholder="kimi" onChange={setName} />
      </Show>
      <Text
        label="Provider pattern"
        value={form.provider_pattern}
        error={errors().provider_pattern}
        helper="Empty matches any provider."
        placeholder="openai-compatible"
        onChange={(v) => setField('provider_pattern', v)}
      />
      <Text
        label="Model pattern"
        value={form.model_pattern}
        error={errors().model_pattern}
        helper="Use * for any text. An exact model ID is also offered in the model picker."
        placeholder="*kimi*"
        onChange={(v) => setField('model_pattern', v)}
      />
      <void-field label="Priority">
        <void-number-input
          value={form.priority}
          precision={0}
          controls="right"
          ref={on('void-number-input', {
            'void-input': (ev) => setField('priority', ev.detail.value),
            'void-change': (ev) => setField('priority', ev.detail.value),
          })}
        />
        <void-field-helper>Lower numbers are matched first.</void-field-helper>
      </void-field>
      <SettingsFields form={settings} set={setSettings} errors={errors()} />
      <void-field label="Hide matching models">
        <void-switch
          checked={form.hidden}
          aria-label="Hide matching models"
          ref={on('void-switch', { 'void-change': (ev) => setField('hidden', !!ev.detail.checked) })}
        />
        <void-field-helper>A hidden model is not offered in the model picker, is skipped when routing, and cannot be newly chosen. Agents that already use it keep running and are flagged. A live model report does not bring it back.</void-field-helper>
      </void-field>
      <Text label="Description" value={form.description} onChange={(v) => setField('description', v)} />
    </FormDrawer>
  );
}
