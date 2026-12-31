import { For, Show, createSignal, createStore } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import type { HiveClient, WakeSpec, WakeSpecInput } from '../api';
import { createReload, fieldSetter } from '../reactive';
import type { AgentRow } from './model';
import { Choice, ConfirmDialog, ErrorAlert, FormDrawer, Text, TextArea } from './shared';
import { errorText } from './store';

const TEXTS = [
  ['node_url', 'Node URL'],
  ['node_id', 'Node ID'],
  ['vm_name', 'VM name'],
  ['state_drive', 'State drive'],
  ['secrets_drive', 'Secrets drive'],
  ['network_id', 'Network'],
  ['root_size', 'Root size'],
  ['runs_as', 'Runs as'],
] as const;
const NUMBERS = [
  ['cores', 'CPU cores'],
  ['memory_gib', 'Memory (GiB)'],
  ['max_idle_minutes', 'Max idle minutes'],
  ['max_duration_minutes', 'Max duration minutes'],
  ['stopped_ttl_sec', 'Stopped TTL (seconds)'],
] as const;

const lines = (text: string) => text.split('\n').map((l) => l.trim()).filter(Boolean);

/** Reads KEY=VALUE lines; undefined when a line is none. */
export function parseEnv(text: string): Record<string, string> | undefined {
  const env: Record<string, string> = {};
  for (const line of text.split('\n')) {
    if (!line.trim()) continue;
    const at = line.indexOf('=');
    const key = line.slice(0, Math.max(at, 0)).trim();
    if (!key) return undefined;
    env[key] = line.slice(at + 1);
  }
  return env;
}

/** How Hive recreates the agent's VM, in short, with an editor for those who manage the agent. */
export function WakeSettingsRow(props: { client: HiveClient; row: AgentRow; refresh: number }) {
  const agent = () => props.row.agent;
  const [editing, setEditing] = createSignal(false);
  const spec = createReload(
    () => [props.client, agent().ID, props.refresh],
    async () => {
      const s = await props.client.getWakeSpec(agent().ID);
      return { read: true, spec: s?.cores ? s : undefined };
    },
    { read: false } as { read: boolean; spec?: WakeSpec },
  );
  const summary = () => {
    if (spec.error()) return errorText(spec.error());
    const s = spec.value().spec;
    if (!s) return spec.value().read ? '—' : '';
    return [`CPU cores: ${s.cores}`, `Memory (GiB): ${s.memory_gib}`, s.node_id && `Node ID: ${s.node_id}`, s.state_drive && `State drive: ${s.state_drive}`]
      .filter(Boolean)
      .join(' · ');
  };
  return (
    <void-row data-wake="">
      <void-row-text>
        <span>Wake settings</span>
        <span data-void-type="caption">{summary()}</span>
      </void-row-text>
      {/* A save replaces the whole spec, so it takes the current one. */}
      <Show when={props.row.manageable && spec.value().read && !spec.error()}>
        <void-button size="sm" variant="outline" aria-label="Edit wake settings" ref={on('void-button', { 'void-click': () => setEditing(true) })}>
          Edit
        </void-button>
      </Show>
      <Show when={editing()}>
        <WakeSettingsDrawer
          client={props.client}
          agentID={agent().ID}
          name={agent().Name}
          spec={spec.value().spec}
          onSaved={() => void spec.reload()}
          onClose={() => setEditing(false)}
        />
      </Show>
    </void-row>
  );
}

function WakeSettingsDrawer(props: {
  client: HiveClient;
  agentID: string;
  name: string;
  spec?: WakeSpec;
  onSaved: () => void;
  onClose: () => void;
}) {
  const { client, agentID, name, spec } = props;
  const [form, setForm] = createStore({
    ...(Object.fromEntries(TEXTS.map(([k]) => [k, spec?.[k] ?? ''])) as Record<(typeof TEXTS)[number][0], string>),
    ...(Object.fromEntries(NUMBERS.map(([k]) => [k, spec?.[k] ?? null])) as Record<(typeof NUMBERS)[number][0], number | null>),
    secrets_drive_read_only: spec?.secrets_drive_read_only ?? true,
    drives: (spec?.drives ?? []).map((d) => (d.read_only ? `${d.id}:ro` : d.id)).join('\n'),
    shares: (spec?.shares ?? []).join('\n'),
    tags: (spec?.tags ?? []).join('\n'),
    env: Object.entries(spec?.env ?? {}).map(([k, v]) => `${k}=${v}`).join('\n'),
    restart_policy: spec?.restart_policy ?? '',
    allow_root: spec?.allow_root ?? false,
    allow_root_reason: spec?.allow_root_reason ?? '',
  });
  const setField = fieldSetter(setForm);
  const [submitted, setSubmitted] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal('');
  const [clearing, setClearing] = createSignal(false);

  const numberError = (key: string, value: number | null) =>
    submitted() && (key === 'cores' || key === 'memory_gib') && !(value && value > 0) ? 'Required.' : '';
  const envError = () => (submitted() && !parseEnv(form.env) ? 'Use KEY=VALUE on each line.' : '');
  const reasonError = () => (submitted() && form.allow_root && !form.allow_root_reason.trim() ? 'Required.' : '');

  /** Everything the form holds; an empty field is left out, which clears it. */
  const input = (env: Record<string, string>): WakeSpecInput => ({
    ...Object.fromEntries(TEXTS.map(([k]) => [k, form[k].trim()] as const).filter(([, v]) => v)),
    ...Object.fromEntries(NUMBERS.map(([k]) => [k, form[k]] as const).filter(([, v]) => v !== null)),
    cores: form.cores ?? 0,
    memory_gib: form.memory_gib ?? 0,
    secrets_drive_read_only: form.secrets_drive_read_only,
    drives: lines(form.drives).map((l) => (l.endsWith(':ro') ? { id: l.slice(0, -3), read_only: true } : { id: l })),
    shares: lines(form.shares),
    tags: lines(form.tags),
    env,
    ...(form.restart_policy ? { restart_policy: form.restart_policy } : {}),
    ...(form.allow_root ? { allow_root: true, allow_root_reason: form.allow_root_reason.trim() } : {}),
  });

  const save = async () => {
    setSubmitted(true);
    setFailure('');
    const env = parseEnv(form.env);
    if (!env || envError() || reasonError() || NUMBERS.some(([k]) => numberError(k, form[k]))) return;
    setBusy(true);
    try {
      await client.putWakeSpec(agentID, input(env));
      toast({ color: 'success', description: `${name} saved.` });
      props.onSaved();
      props.onClose();
    } catch (err) {
      setFailure(errorText(err));
    } finally {
      setBusy(false);
    }
  };
  const clear = async () => {
    await client.deleteWakeSpec(agentID);
    toast({ color: 'success', description: `${name} saved.` });
    props.onSaved();
    props.onClose();
  };

  return (
    <>
      <FormDrawer
        title="Wake settings"
        description={name}
        busy={busy()}
        submitLabel="Save wake settings"
        onSubmit={() => void save()}
        onClose={props.onClose}
        footer={
          <Show when={spec}>
            <void-button variant="outline" color="error" disabled={busy()} ref={on('void-button', { 'void-click': () => setClearing(true) })}>
              Clear wake settings
            </void-button>
          </Show>
        }
      >
        <ErrorAlert title="Not saved" message={failure()} />
        <For each={NUMBERS}>
          {([key, label]) => (
            <void-field label={label} error={numberError(key, form[key])} required={key === 'cores' || key === 'memory_gib'}>
              <void-number-input
                value={form[key]}
                min={0}
                precision={0}
                ref={on('void-number-input', {
                  'void-input': (ev) => setField(key, ev.detail.value),
                  'void-change': (ev) => setField(key, ev.detail.value),
                })}
              />
            </void-field>
          )}
        </For>
        <For each={TEXTS}>{([key, label]) => <Text label={label} value={form[key]} onChange={(v) => setField(key, v)} />}</For>
        <void-checkbox checked={form.secrets_drive_read_only} ref={on('void-checkbox', { 'void-change': (ev) => setField('secrets_drive_read_only', ev.detail.checked) })}>
          Secrets drive read-only
        </void-checkbox>
        <TextArea label="Drives" rows={3} value={form.drives} helper="One per line. Add :ro for read-only." onChange={(v) => setField('drives', v)} />
        <TextArea label="Shares" rows={3} value={form.shares} helper="One per line." onChange={(v) => setField('shares', v)} />
        <TextArea label="Tags" rows={3} value={form.tags} helper="One per line." onChange={(v) => setField('tags', v)} />
        <TextArea label="Environment" rows={4} value={form.env} error={envError()} helper="KEY=VALUE, one per line. Never secrets." onChange={(v) => setField('env', v)} />
        <Choice
          label="Restart policy"
          value={form.restart_policy}
          groups={[{ options: [{ value: '', label: '—' }, ...['none', 'on-boot', 'always'].map((v) => ({ value: v, label: v }))] }]}
          onChange={(v) => setField('restart_policy', v)}
        />
        <void-checkbox checked={form.allow_root} ref={on('void-checkbox', { 'void-change': (ev) => setField('allow_root', ev.detail.checked) })}>
          Allow root
        </void-checkbox>
        <Show when={form.allow_root}>
          <Text label="Reason" required value={form.allow_root_reason} error={reasonError()} onChange={(v) => setField('allow_root_reason', v)} />
        </Show>
      </FormDrawer>
      <Show when={clearing()}>
        <ConfirmDialog
          title="Clear wake settings"
          description={`${name}: a reaped VM of the agent cannot be woken afterwards.`}
          action="Clear wake settings"
          onConfirm={clear}
          onClose={() => setClearing(false)}
        />
      </Show>
    </>
  );
}
