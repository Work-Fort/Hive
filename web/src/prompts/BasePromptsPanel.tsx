import { For, Show, createMemo, createSignal, createStore } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import { APIError, type BasePrompt, type CreateBasePromptInput, type HiveClient, type Team } from '../api';
import { createReload, fieldSetter } from '../reactive';
import { Choice, ConfirmDialog, ErrorAlert, FormDrawer, Text, TextArea } from '../profiles/shared';
import { errorText } from '../profiles/store';
import { DocumentBody, RowMenu } from '../ui';
import { ConflictDialog } from '../memory/ConflictDialog';
import { type Version, merge3 } from '../memory/merge';
import { type PromptProblem, promptProblem, promptValues, promptVersion, valuesOf } from './conflict';

/** Delivered to every agent, so it cannot belong to a team. */
export const SHUTDOWN_HANDOFF_PROMPT_ID = 'bp_shutdown_handoff';

/** 'all', 'global' or a team ID. */
export type PromptScopeFilter = string;

/** Ordered as Hive emits them: by priority, then name. */
export function sortPrompts(prompts: BasePrompt[]): BasePrompt[] {
  return [...prompts].sort((a, b) => a.priority - b.priority || a.name.localeCompare(b.name));
}

export function filterPrompts(prompts: BasePrompt[], scope: PromptScopeFilter, search: string): BasePrompt[] {
  const q = search.trim().toLowerCase();
  return prompts.filter((p) => {
    if (scope === 'global' && p.team_id) return false;
    if (scope !== 'all' && scope !== 'global' && p.team_id !== scope) return false;
    if (!q) return true;
    return [p.name, p.provider_pattern, p.runtime_pattern, p.model_pattern, p.content].some((f) =>
      (f ?? '').toLowerCase().includes(q),
    );
  });
}

/** The prompt as one line of plain text, without Markdown syntax. */
export function preview(content: string, max = 120): string {
  const flat = content
    .replace(/```[\s\S]*?```/g, ' ')
    .replace(/^\s{0,3}(#{1,6}|>|[-*+]|\d+[.)])\s+/gm, '')
    .replace(/(\*\*|__|\*|_|`)/g, '')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/\s+/g, ' ')
    .trim();
  return flat.length > max ? `${flat.slice(0, max - 1)}…` : flat;
}

/**
 * Reads the prompts a scope needs. A team scope asks for that team only, so
 * callers allowed to read just their own team's prompts still see them; when
 * the unscoped list is refused, `all` falls back to one read per team.
 */
export async function loadPrompts(client: HiveClient, teams: Team[], scope: PromptScopeFilter): Promise<BasePrompt[]> {
  if (scope !== 'all' && scope !== 'global') return sortPrompts((await client.listBasePrompts(scope)) ?? []);
  try {
    return sortPrompts((await client.listBasePrompts()) ?? []);
  } catch (err) {
    if (scope !== 'all' || !(err instanceof APIError) || err.status !== 403 || teams.length === 0) throw err;
    const results = await Promise.allSettled(teams.map((t) => client.listBasePrompts(t.ID)));
    const found = results.flatMap((r) => (r.status === 'fulfilled' ? [r.value ?? []] : []));
    if (found.length === 0) throw err;
    const byID = new Map<string, BasePrompt>();
    for (const p of found.flat()) byID.set(p.id, p);
    return sortPrompts([...byID.values()]);
  }
}

export function BasePromptsPanel(props: { client: HiveClient; teams: Team[]; refresh: number }) {
  const [scope, setScope] = createSignal<PromptScopeFilter>('all');
  const prompts = createReload(
    () => [props.client, props.refresh, props.teams, scope()],
    () => loadPrompts(props.client, props.teams, scope()),
    [] as BasePrompt[],
  );
  const [search, setSearch] = createSignal('');
  const [viewing, setViewing] = createSignal('');
  const [editing, setEditing] = createSignal<{ prompt?: BasePrompt }>();
  const [removing, setRemoving] = createSignal<BasePrompt>();
  const [toggling, setToggling] = createSignal<string>('');
  const shown = createMemo(() => filterPrompts(prompts.value(), scope(), search()));
  const viewed = () => prompts.value().find((p) => p.id === viewing());
  const teamName = (id?: string) => (id ? (props.teams.find((t) => t.ID === id)?.Name ?? id) : 'Global');

  const replace = (updated: BasePrompt) =>
    prompts.mutate((list) => sortPrompts(list.map((p) => (p.id === updated.id ? updated : p))));

  const toggle = async (p: BasePrompt, enabled: boolean) => {
    setToggling(p.id);
    try {
      replace(await props.client.updateBasePrompt(p.id, { enabled }));
    } catch (err) {
      toast({ color: 'error', description: `${p.name} was not changed: ${errorText(err)}` });
      // The switch already moved; put it back.
      replace({ ...p });
    } finally {
      setToggling('');
    }
  };

  const remove = async (p: BasePrompt) => {
    await props.client.deleteBasePrompt(p.id);
    toast({ color: 'success', description: `Base prompt ${p.name} deleted.` });
    if (viewing() === p.id) setViewing('');
    void prompts.reload();
  };

  return (
    <void-section aria-label="Base prompts">
      <void-section-head>
        <h2>Base prompts</h2>
        <p>
          Markdown given to every agent whose provider, runtime and model match. Global prompts reach all teams; the lowest
          priority number comes first.
        </p>
        <void-actions>
          <void-button size="sm" variant="filled" ref={on('void-button', { 'void-click': () => setEditing({}) })}>
            Add base prompt
          </void-button>
        </void-actions>
      </void-section-head>
      <ErrorAlert title="Base prompts could not be loaded" message={prompts.error() ? errorText(prompts.error()) : ''} />
      <void-toolbar>
        <Choice
          label="Scope"
          value={scope()}
          groups={[
            {
              options: [
                { value: 'all', label: 'All scopes' },
                { value: 'global', label: 'Global' },
              ],
            },
            { label: 'Teams', options: props.teams.map((t) => ({ value: t.ID, label: t.Name })) },
          ]}
          onChange={setScope}
        />
        <Text label="Search" value={search()} placeholder="Name, pattern or content" onChange={setSearch} />
      </void-toolbar>
      <p role="status" data-void-type="caption">
        Showing {shown().length} of {prompts.value().length} base prompts
      </p>
      <Show
        when={shown().length > 0}
        fallback={
          <void-empty bordered size="sm">
            <h3>{prompts.loading() ? 'Loading...' : 'No base prompts'}</h3>
          </void-empty>
        }
      >
        <void-table stack="" hoverable aria-label="Base prompts">
          <table>
            <thead>
              <tr>
                <th data-stack="title">Name</th>
                <th>Matches</th>
                <th data-align="end">Priority</th>
                <th>Enabled</th>
                <th>Content</th>
                <th data-stack="actions">Actions</th>
              </tr>
            </thead>
            <tbody>
              <For each={shown()}>
                {(p) => (
                  <tr>
                    <td>
                      <strong>{p.name}</strong>
                      <div data-void-type="caption">{teamName(p.team_id)}</div>
                    </td>
                    <td>
                      <Show when={matchers(p)} fallback={<span data-void-type="caption">Every agent</span>}>
                        <span data-void-type="code">{matchers(p)}</span>
                      </Show>
                    </td>
                    <td data-align="end">{p.priority}</td>
                    <td>
                      <void-switch
                        size="sm"
                        checked={p.enabled}
                        disabled={toggling() === p.id}
                        aria-label={`Enable ${p.name}`}
                        ref={on('void-switch', { 'void-change': (ev) => void toggle(p, ev.detail.checked) })}
                      />
                    </td>
                    <td>
                      <span data-void-type="caption">{preview(p.content)}</span>
                    </td>
                    <td>
                      <void-actions>
                        <void-button
                          variant="outline"
                          size="sm"
                          aria-label={`View ${p.name}`}
                          ref={on('void-button', { 'void-click': () => setViewing((v) => (v === p.id ? '' : p.id)) })}
                        >
                          View
                        </void-button>
                        <RowMenu
                          label={`More actions for ${p.name}`}
                          items={[
                            { value: 'edit', label: 'Edit' },
                            { value: 'delete', label: 'Delete', destructive: true, separated: true },
                          ]}
                          onSelect={(v) => (v === 'edit' ? setEditing({ prompt: p }) : setRemoving(p))}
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
      <Show when={viewed()} keyed>
        {(p) => (
          <void-drawer open size="lg" aria-label="Base prompt content" ref={on('void-drawer', { 'void-close': () => setViewing('') })}>
            <void-drawer-title>{p.name}</void-drawer-title>
            <void-drawer-description>
              <span data-void-type="code">{p.id}</span> · {teamName(p.team_id)} · priority {p.priority} · {p.enabled ? 'enabled' : 'disabled'}
              {matchers(p) ? ` · ${matchers(p)}` : ''}
            </void-drawer-description>
            <void-drawer-body>
              <DocumentBody source={p.content} label={p.name} />
            </void-drawer-body>
            <void-drawer-actions>
              <void-button variant="outline" ref={on('void-button', { 'void-click': () => setRemoving(p) })}>
                Delete
              </void-button>
              <void-button variant="filled" ref={on('void-button', { 'void-click': () => setEditing({ prompt: p }) })}>
                Edit
              </void-button>
            </void-drawer-actions>
          </void-drawer>
        )}
      </Show>
      <Show when={editing()} keyed>
        {(e) => (
          <BasePromptEditor
            client={props.client}
            teams={props.teams}
            prompt={e.prompt}
            onSaved={() => void prompts.reload()}
            onClose={() => setEditing(undefined)}
          />
        )}
      </Show>
      <Show when={removing()} keyed>
        {(p) => (
          <ConfirmDialog
            title={`Delete ${p.name}?`}
            description={
              p.id === SHUTDOWN_HANDOFF_PROMPT_ID
                ? 'Agents stop receiving the shutdown handoff instructions. Disable it instead to keep it for later.'
                : 'Agents stop receiving it from their next turn. Disable it instead to keep it for later.'
            }
            action="Delete base prompt"
            onConfirm={() => remove(p)}
            onClose={() => setRemoving(undefined)}
          />
        )}
      </Show>
    </void-section>
  );
}

/** The patterns a prompt matches on, leaving out those that match everything. */
export function matchers(p: Pick<BasePrompt, 'provider_pattern' | 'runtime_pattern' | 'model_pattern'>): string {
  return [
    ['provider', p.provider_pattern],
    ['runtime', p.runtime_pattern],
    ['model', p.model_pattern],
  ]
    .filter(([, v]) => v && v.trim() !== '' && v.trim() !== '*')
    .map(([k, v]) => `${k}=${v.trim()}`)
    .join('  ');
}

type PromptForm = Required<Omit<CreateBasePromptInput, 'priority'>> & { priority: number | null };

function BasePromptEditor(props: {
  client: HiveClient;
  teams: Team[];
  prompt?: BasePrompt;
  onSaved: () => void;
  onClose: () => void;
}) {
  const { prompt } = props;
  const system = prompt?.id === SHUTDOWN_HANDOFF_PROMPT_ID;
  const [form, setForm] = createStore<PromptForm>({
    name: prompt?.name ?? '',
    provider_pattern: prompt?.provider_pattern ?? '',
    runtime_pattern: prompt?.runtime_pattern ?? '',
    model_pattern: prompt?.model_pattern ?? '',
    priority: prompt?.priority ?? 100,
    enabled: prompt?.enabled ?? true,
    content: prompt?.content ?? '',
    team_id: prompt?.team_id ?? '',
  });
  const setField = fieldSetter(setForm);
  const [submitted, setSubmitted] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal('');
  const [problem, setProblem] = createSignal<PromptProblem>();

  const input = () => ({
    ...form,
    name: form.name.trim(),
    priority: form.priority ?? 100,
    team_id: system ? '' : form.team_id,
  });
  const mine = () => promptVersion(input(), props.teams);
  const merge = createMemo(() => {
    const p = problem();
    return p?.kind === 'changed' && prompt
      ? merge3(promptVersion(valuesOf(prompt), props.teams), mine(), promptVersion(valuesOf(p.theirs.prompt), props.teams))
      : undefined;
  });

  const errors = () => {
    if (!submitted()) return {} as Record<string, string>;
    const e: Record<string, string> = {};
    if (!form.name.trim()) e.name = 'Required.';
    if (!form.content.trim()) e.content = 'Required.';
    return e;
  };

  /** Saves over `current`, if it did not change since, or a new prompt. The text stays here when that fails. */
  const write = async (body: CreateBasePromptInput, current?: BasePrompt) => {
    setFailure('');
    setBusy(true);
    try {
      // Older servers have no revision: no condition.
      if (current) await props.client.updateBasePrompt(current.id, body, current.revision || undefined);
      else await props.client.createBasePrompt(body);
      toast({ color: 'success', description: `Base prompt ${body.name} saved.` });
      props.onSaved();
      props.onClose();
    } catch (err) {
      try {
        const found = current && (await promptProblem(props.client, current.id, err));
        if (found) setProblem(found);
        else setFailure(errorText(err));
      } catch (e) {
        setFailure(errorText(e));
      }
    } finally {
      setBusy(false);
    }
  };

  const save = () => {
    setSubmitted(true);
    setFailure('');
    if (form.name.trim() && form.content.trim()) void write(input(), prompt);
  };
  /** Saves over the version shown in the window, and no later one. */
  const saveOver = (v: Version) => {
    const p = problem();
    if (p?.kind === 'changed') void write(promptValues(v), p.theirs.prompt);
  };

  return (
    <>
      <FormDrawer
        title={prompt ? `Edit ${prompt.name}` : 'Add base prompt'}
        description="Patterns are case-insensitive globs; separate alternatives with |. Empty matches everything."
        busy={busy()}
        submitLabel={prompt ? 'Save' : 'Add base prompt'}
        onSubmit={save}
        onClose={props.onClose}
      >
        <ErrorAlert title="Not saved" message={problem() ? '' : failure()} />
        <Text label="Name" required value={form.name} error={errors().name} onChange={(v) => setField('name', v)} />
        <Choice
          label="Scope"
          value={system ? '' : form.team_id}
          helper={
            system
              ? 'The shutdown handoff prompt reaches every agent, so it stays global.'
              : 'Global prompts reach every team; a team prompt only that team\'s agents.'
          }
          groups={[
            { options: [{ value: '', label: 'Global' }] },
            { label: 'Teams', options: system ? [] : props.teams.map((t) => ({ value: t.ID, label: t.Name })) },
          ]}
          onChange={(v) => setField('team_id', v)}
        />
        <void-split>
          <Text label="Provider pattern" value={form.provider_pattern} placeholder="anthropic|google" onChange={(v) => setField('provider_pattern', v)} />
          <Text label="Runtime pattern" value={form.runtime_pattern} placeholder="claude*" onChange={(v) => setField('runtime_pattern', v)} />
        </void-split>
        <Text label="Model pattern" value={form.model_pattern} placeholder="*opus*" onChange={(v) => setField('model_pattern', v)} />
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
          <void-field-helper>Lower numbers come first.</void-field-helper>
        </void-field>
        <void-checkbox checked={form.enabled} ref={on('void-checkbox', { 'void-change': (ev) => setField('enabled', ev.detail.checked) })}>
          Enabled
        </void-checkbox>
        <TextArea label="Content" required value={form.content} error={errors().content} helper="Markdown." onChange={(v) => setField('content', v)} />
      </FormDrawer>
      <Show when={problem()}>
        {(p) => (
          <ConflictDialog
            noun="prompt"
            problem={p()}
            mine={mine()}
            merge={merge()}
            busy={busy()}
            failure={failure()}
            mayRestore={false}
            noHistory
            onSaveMine={() => saveOver(mine())}
            onSaveCombined={saveOver}
            onRestore={() => undefined}
            // A copy of the shutdown prompt would be an ordinary one, which agents get at their start.
            onSaveAsNew={system ? undefined : () => void write(input())}
            onBack={() => {
              setFailure('');
              setProblem(undefined);
            }}
          />
        )}
      </Show>
    </>
  );
}
