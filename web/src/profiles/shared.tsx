import { For, Show, StoreSetter, createSignal } from 'solid-js';
import type { JSX } from '@solidjs/web';
import { on } from '../events';
import { APIError, type Settings } from '../api';
import { useBusy } from '../busy';
import { formatMoment } from '../time';
import {
  AccountRef,
  DEFAULT_COMPACT_THRESHOLD,
  EFFORT_SETTINGS,
  Errors,
  NumberKnob,
  SettingsForm,
  Toggle,
  compactionTrigger,
  formatSetting,
  hasEffort,
  unsupportedSettings,
} from './model';
import { errorText } from './store';

export interface ChoiceOption {
  value: string;
  label: string;
  /** Shown but not selectable. */
  disabled?: boolean;
}

export interface ChoiceGroup {
  label?: string;
  options: ChoiceOption[];
}

/** The helper text of a void-field, when it has any. */
export function FieldHelper(props: { text?: string }) {
  return (
    <Show when={props.text}>
      <void-field-helper>{props.text}</void-field-helper>
    </Show>
  );
}

/** A labelled native select. */
export function Choice(props: {
  label: string;
  value: string;
  groups: ChoiceGroup[];
  onChange: (value: string) => void;
  helper?: string;
  error?: string;
  required?: boolean;
  disabled?: boolean;
}) {
  return (
    <void-field label={props.label} error={props.error ?? ''} required={!!props.required}>
      <void-select value={props.value} ref={on('void-select', { 'void-change': (ev) => props.onChange(ev.detail.value) })}>
        <select disabled={!!props.disabled}>
          <For each={props.groups.filter((g) => g.options.length > 0)}>
            {(g) => (
              <Show when={g.label} fallback={<Options options={g.options} />}>
                <optgroup label={g.label}>
                  <Options options={g.options} />
                </optgroup>
              </Show>
            )}
          </For>
        </select>
      </void-select>
      <FieldHelper text={props.helper} />
    </void-field>
  );
}

function Options(props: { options: ChoiceOption[] }) {
  return <For each={props.options}>{(o) => <option value={o.value} disabled={!!o.disabled}>{o.label}</option>}</For>;
}

/** A labelled text input. */
export function Text(props: {
  label: string;
  value: string;
  onChange: (value: string) => void;
  helper?: string;
  error?: string;
  placeholder?: string;
  required?: boolean;
  disabled?: boolean;
}) {
  return (
    <void-field label={props.label} error={props.error ?? ''} required={!!props.required}>
      <void-input
        disabled={!!props.disabled}
        value={props.value}
        placeholder={props.placeholder ?? ''}
        autocomplete="off"
        ref={on('void-input', { 'void-input': (ev) => props.onChange(ev.detail.value) })}
      />
      <FieldHelper text={props.helper} />
    </void-field>
  );
}

/** A labelled multi-line input, such as for Markdown. */
export function TextArea(props: {
  label: string;
  value: string;
  onChange: (value: string) => void;
  helper?: string;
  error?: string;
  rows?: number;
  required?: boolean;
}) {
  return (
    <void-field label={props.label} error={props.error ?? ''} required={!!props.required}>
      <void-textarea
        value={props.value}
        rows={props.rows ?? 12}
        spellcheck="false"
        ref={on('void-textarea', { 'void-input': (ev) => props.onChange(ev.detail.value) })}
      />
      <FieldHelper text={props.helper} />
    </void-field>
  );
}

/** A timestamp in the reader's locale and the host's time zone; the raw text when it does not parse. */
export function formatTime(value?: string | null): string {
  return value ? formatMoment(value) || value : '';
}

export const APPLY_HELP =
  'Unchecked, the change is staged: running agents pick up compatible same-runtime model, settings and mounted-credential changes at their next turn. ' +
  'A different runtime or ACP harness, or a credential their VM does not mount, needs Apply immediately or Replace. ' +
  'Checked, they finish their current turn and are then replaced.';

export function ApplyImmediately(props: { checked: boolean; onChange: (checked: boolean) => void }) {
  return (
    <void-field>
      <void-checkbox checked={props.checked} ref={on('void-checkbox', { 'void-change': (ev) => props.onChange(ev.detail.checked) })}>
        Apply immediately
      </void-checkbox>
      <void-field-helper>{APPLY_HELP}</void-field-helper>
    </void-field>
  );
}

export function ErrorAlert(props: { title: string; message: string }) {
  return (
    <Show when={props.message}>
      <void-alert color="error">
        <void-alert-title>{props.title}</void-alert-title>
        <void-alert-description>{props.message}</void-alert-description>
      </void-alert>
    </Show>
  );
}

/** Whether err is Hive refusing the caller (403). */
export const isDenied = (err: unknown): err is APIError => err instanceof APIError && err.status === 403;

/**
 * Says that something is hidden because the caller lacks a capability, rather
 * than showing an empty list as if there were nothing.
 */
export function PermissionNotice(props: {
  /** What could not be read, such as "the team list". */
  what: string;
  /** The capability that grants it, such as "team:read". */
  capability: string;
  /** Where it must be held or what else grants it, such as "on the team". */
  scope?: string;
  /** What is shown instead, if anything. */
  instead?: string;
  /** The reason Hive gave. */
  detail?: string;
}) {
  return (
    <void-alert color="warning" aria-label="Permission denied" data-capability={props.capability}>
      <void-alert-title>Permission denied</void-alert-title>
      <void-alert-description>
        You may not read {props.what}: it needs <span data-void-type="code">{props.capability}</span>
        {props.scope ? ` ${props.scope}` : ''}.
        {props.instead ? ` ${props.instead}` : ''}
        <Show when={props.detail}>
          <span data-void-type="caption"> Teams said: {props.detail}</span>
        </Show>
      </void-alert-description>
    </void-alert>
  );
}

/** Why a list could not be read: refused (403) or failed otherwise. */
export interface ListProblem {
  denied: boolean;
  /** The reason Hive gave, or the error. */
  message: string;
}

/** The problem with a failed read; `undefined` reads as no problem. */
export const listProblem = (err: unknown): ListProblem =>
  isDenied(err)
    ? { denied: true, message: err.message }
    : { denied: false, message: err instanceof Error ? err.message : 'Request failed' };

/**
 * Says that a list could not be loaded, and which permission is missing when
 * it was refused, so that its page never shows an empty state instead.
 */
export function ListProblemNotice(props: {
  problem?: ListProblem;
  /** What could not be read, such as "the role list". */
  what: string;
  capability: string;
  instead?: string;
}) {
  return (
    <Show when={props.problem}>
      {(p) => (
        <Show
          when={p().denied}
          fallback={
            <void-alert color="error" aria-label="Not loaded">
              <void-alert-title>{`${props.what[0].toUpperCase()}${props.what.slice(1)} could not be loaded`}</void-alert-title>
              <void-alert-description>
                {p().message}
                {props.instead ? ` ${props.instead}` : ''}
              </void-alert-description>
            </void-alert>
          }
        >
          <PermissionNotice what={props.what} capability={props.capability} instead={props.instead} detail={p().message} />
        </Show>
      )}
    </Show>
  );
}

/** Asks before a destructive change; stays open and shows the error if it fails. */
export function ConfirmDialog(props: {
  title: string;
  description: string;
  action: string;
  /** Offer "Apply immediately" and pass the choice to onConfirm. */
  offerApply?: boolean;
  /** Title of the alert shown when it fails. */
  failure?: string;
  /** The action destroys nothing, so its button is not red. */
  harmless?: boolean;
  /** Fields shown under the description. */
  children?: JSX.Element;
  onConfirm: (applyImmediately: boolean) => Promise<void>;
  onClose: () => void;
}) {
  useBusy();
  const [apply, setApply] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');

  const confirm = async () => {
    setBusy(true);
    setError('');
    try {
      await props.onConfirm(apply());
    } catch (err) {
      setError(errorText(err));
      setBusy(false);
      return;
    }
    props.onClose();
  };

  return (
    <void-dialog open size="sm" ref={on('void-dialog', { 'void-close': (ev) => (busy() ? ev.preventDefault() : props.onClose()) })}>
      <void-dialog-title>{props.title}</void-dialog-title>
      <void-dialog-description>{props.description}</void-dialog-description>
      <void-dialog-body>
        <void-stack gap="inside">
          <ErrorAlert title={props.failure ?? 'Nothing was changed'} message={error()} />
          <Show when={props.offerApply}>
            <ApplyImmediately checked={apply()} onChange={setApply} />
          </Show>
          {props.children}
        </void-stack>
      </void-dialog-body>
      <void-dialog-actions>
        <void-button disabled={busy()} ref={on('void-button', { 'void-click': () => props.onClose() })}>
          Cancel
        </void-button>
        <void-button variant="filled" color={props.harmless ? undefined : 'error'} disabled={busy()} ref={on('void-button', { 'void-click': () => void confirm() })}>
          {props.action}
        </void-button>
      </void-dialog-actions>
    </void-dialog>
  );
}

/** Drawer holding a form, with its buttons always in view; cannot close while saving. */
export function FormDrawer(props: {
  title: string;
  description?: string;
  busy: boolean;
  submitLabel: string;
  submitDisabled?: boolean;
  closeLabel?: string;
  onSubmit: () => void;
  onClose: () => void;
  /** Shown beside the buttons. */
  footer?: JSX.Element;
  children: JSX.Element;
}) {
  useBusy();
  const submit = () => {
    if (!props.busy && !props.submitDisabled) props.onSubmit();
  };
  return (
    <void-drawer open size="lg" ref={on('void-drawer', { 'void-close': (ev) => (props.busy ? ev.preventDefault() : props.onClose()) })}>
      <void-drawer-title>{props.title}</void-drawer-title>
      <Show when={props.description}>
        <void-drawer-description>{props.description}</void-drawer-description>
      </Show>
      <void-drawer-body>
        <form
          novalidate
          onSubmit={(ev) => {
            ev.preventDefault();
            submit();
          }}
        >
          <void-stack gap="stack">{props.children}</void-stack>
          {/* Lets Enter submit: the visible button is outside the form. */}
          <button type="submit" hidden />
        </form>
      </void-drawer-body>
      <void-drawer-actions>
        {props.footer}
        <void-button disabled={props.busy} ref={on('void-button', { 'void-click': () => props.onClose() })}>
          {props.closeLabel ?? 'Cancel'}
        </void-button>
        <void-button variant="filled" disabled={props.busy || !!props.submitDisabled} ref={on('void-button', { 'void-click': submit })}>
          {props.busy ? 'Saving...' : props.submitLabel}
        </void-button>
      </void-drawer-actions>
    </void-drawer>
  );
}

/** Controls for the settings Hive knows, without those the account does not support. */
export function SettingsFields(props: {
  form: SettingsForm;
  set: StoreSetter<SettingsForm>;
  errors: Errors;
  /** The account the settings are for; presets have none. */
  account?: AccountRef;
  /** Values that apply where this form leaves a setting empty. */
  inherited?: Settings;
}) {
  const supports = (key: string) => !unsupportedSettings(props.account).includes(key);
  /** Settings kept without a control. */
  const others = () =>
    Object.keys(props.form.other).filter((k) => supports(k) && !(hasEffort(props.account) && EFFORT_SETTINGS.includes(k)));
  const inherits = (key: string) => props.inherited?.[key] !== undefined;
  const hint = (key: string, fallback: string) =>
    inherits(key) ? `Empty inherits ${formatSetting(props.inherited![key])}.` : fallback;

  const compaction = () => {
    const trigger = compactionTrigger(props.form, props.inherited);
    return trigger && `Compacts at ${trigger}.`;
  };

  const number = (
    label: string,
    key: string,
    field: 'contextWindow' | 'temperature' | 'topP' | 'compactThreshold',
    fallback: string,
    range: { min: number; max?: number; step: number },
    note?: () => string | undefined,
  ) => {
    const knob = (): NumberKnob => props.form[field];
    const setValue = (ev: CustomEvent<{ value: NumberKnob['value'] }>) =>
      props.set((f) => {
        f[field].value = ev.detail.value;
      });
    return (
      <void-stack gap="tight">
        <void-field label={label} error={props.errors[key] ?? ''}>
          <void-number-input
            value={knob().value}
            min={range.min}
            max={range.max ?? Number.POSITIVE_INFINITY}
            step={range.step}
            controls="right"
            disabled={knob().clear}
            ref={on('void-number-input', { 'void-input': setValue, 'void-change': setValue })}
          />
          <void-field-helper>{[hint(key, fallback), note?.()].filter(Boolean).join(' ')}</void-field-helper>
        </void-field>
        <ClearInherited
          show={inherits(key) || knob().clear}
          checked={knob().clear}
          onChange={(clear) =>
            props.set((f) => {
              f[field].clear = clear;
            })
          }
        />
      </void-stack>
    );
  };

  /** Sets a setting kept without a control; undefined removes it. */
  const setOther = (key: string, value: string | null | undefined) =>
    props.set((f) => {
      if (value === undefined) delete f.other[key];
      else f.other[key] = value;
    });

  const effort = (label: string, key: string) => {
    const value = () => props.form.other[key];
    return (
      <void-stack gap="tight">
        <Text
          label={label}
          value={typeof value() === 'string' ? (value() as string) : ''}
          helper={hint(key, 'Such as low, medium or high; the model decides which it accepts. Empty uses the default.')}
          error={props.errors[key]}
          disabled={value() === null}
          onChange={(v) => setOther(key, v.trim() || undefined)}
        />
        <ClearInherited
          show={inherits(key) || value() === null}
          checked={value() === null}
          onChange={(clear) => setOther(key, clear ? null : undefined)}
        />
      </void-stack>
    );
  };

  return (
    <void-stack gap="stack">
      {number('Context window', 'context_window', 'contextWindow', 'Tokens. Empty uses the model default.', { min: 1, step: 1000 })}
      <Show when={supports('temperature')}>
        <void-split>
          {number('Temperature', 'temperature', 'temperature', '0 to 2. Empty uses the provider default.', { min: 0, max: 2, step: 0.1 })}
          {number('Top P', 'top_p', 'topP', '0 to 1. Empty uses the provider default.', { min: 0, max: 1, step: 0.05 })}
        </void-split>
      </Show>
      <Show when={supports('compact_threshold')}>
        {number(
          'Compact threshold',
          'compact_threshold',
          'compactThreshold',
          `Share of the context window, above 0 and up to 1. Empty uses the runtime default, normally ${DEFAULT_COMPACT_THRESHOLD}.`,
          { min: 0, max: 1, step: 0.05 },
          compaction,
        )}
      </Show>
      <Show when={hasEffort(props.account)}>
        {effort('Reasoning effort', 'reasoning_effort')}
        {effort('Compaction reasoning effort', 'compact_reasoning_effort')}
      </Show>
      <Show when={supports('extra_body')}>
        <Choice
          label="Echo reasoning content"
          value={props.form.echo}
          helper="Send the model's earlier reasoning back to it. Some models require this."
          groups={[
            {
              options: [
                {
                  value: 'inherit',
                  label: inherits('echo_reasoning_content')
                    ? `Inherit (${formatSetting(props.inherited!.echo_reasoning_content)})`
                    : 'Not set',
                },
                { value: 'on', label: 'On' },
                { value: 'off', label: 'Off' },
                ...(inherits('echo_reasoning_content') || props.form.echo === 'clear'
                  ? [{ value: 'clear', label: 'Provider default' }]
                  : []),
              ],
            },
          ]}
          onChange={(v) =>
            props.set((f) => {
              f.echo = v as Toggle;
            })
          }
        />
        <void-stack gap="tight">
          <void-field
            label="Extra request body"
            error={props.errors.extra_body ?? ''}
          >
            <void-textarea
              value={props.form.extraBody}
              rows={3}
              spellcheck="false"
              disabled={props.form.extraBodyClear}
              ref={on('void-textarea', {
                'void-input': (ev) =>
                  props.set((f) => {
                    f.extraBody = ev.detail.value;
                  }),
              })}
            />
            <void-field-helper>
              {inherits('extra_body')
                ? `JSON object merged over the inherited ${formatSetting(props.inherited!.extra_body)}.`
                : 'JSON object added to every request, such as {"top_k": 40}.'}
            </void-field-helper>
          </void-field>
          <ClearInherited
            show={inherits('extra_body') || props.form.extraBodyClear}
            checked={props.form.extraBodyClear}
            onChange={(clear) =>
              props.set((f) => {
                f.extraBodyClear = clear;
              })
            }
          />
        </void-stack>
      </Show>
      <Show when={others().length > 0}>
        <p data-void-type="caption">
          Other settings kept as they are: {others().join(', ')}
        </p>
      </Show>
    </void-stack>
  );
}

function ClearInherited(props: { show: boolean; checked: boolean; onChange: (checked: boolean) => void }) {
  return (
    <Show when={props.show}>
      <void-checkbox size="sm" checked={props.checked} ref={on('void-checkbox', { 'void-change': (ev) => props.onChange(ev.detail.checked) })}>
        Ignore the inherited value
      </void-checkbox>
    </Show>
  );
}
