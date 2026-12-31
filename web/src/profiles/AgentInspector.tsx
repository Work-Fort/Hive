import { For, Show, createMemo, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import { useBusy } from '../busy';
import type { EffectiveProfile, Project, Provisioning, Role } from '../api';
import { APIError } from '../api';
import { createReload } from '../reactive';
import { MemoryList } from '../memory/MemoryList';
import { DocumentBody, Markdown, MenuItem, RowMenu, SourceCode, plural } from '../ui';
import { AccessStateRow } from './AgentAccess';
import { AgentRoles } from './AgentRoles';
import { AgentSwitchCell } from './AgentSwitch';
import { AutoSwitchSection } from './AutoSwitch';
import { autoSwitchToForm } from './autoswitchform';
import { InlineEditor, ProfileEditor } from './ProfileEditor';
import { AgentRow, REPLACEMENT_VIEW, agentState, driftView, isReplacing, isSwitching, profileDrift, profileState, roleOf } from './model';
import { ErrorAlert } from './shared';
import { ProfilesStore, errorText } from './store';
import { WakeSettingsRow } from './WakeSettings';

export type InspectorTab = 'profile' | 'roles' | 'memory';

/** Where an agent's model comes from, in a few words. */
export function modelSource(row: AgentRow): string {
  switch (row.error ? 'unresolved' : profileState(row.profile)) {
    case 'own':
      return 'agent override';
    case 'partial':
      return 'partly overridden';
    case 'inherited':
      return `${row.teamName} team default`;
    case 'unresolved':
      return 'does not resolve';
    default:
      return row.agent.Model ? 'from the agent record' : 'not configured';
  }
}

export interface Layers {
  base: number;
  roleDocs: number;
  /** Root first, such as "kazatronics-agent → team-lead". */
  chain: string;
  memory: { org: number; team: number; project: number; agent: number; total: number };
}

/** Counts what Hive hands the agent at the start of a turn. */
export function layersOf(p: Provisioning): Layers {
  const groups = p.roles ?? [];
  const roleDocs = groups.reduce((n, g) => n + g.chain.reduce((m, c) => m + (c.documents?.length ?? 0), 0), 0);
  const chain = groups
    .map((g) => [...g.chain].reverse().map((c) => c.role).join(' → '))
    .filter(Boolean)
    .join(', ');
  const memory = {
    org: p.org_memory?.length ?? 0,
    team: p.team_memory?.length ?? 0,
    project: p.project_memory?.length ?? 0,
    agent: p.memory?.length ?? 0,
  };
  return {
    base: p.base_prompts?.length ?? 0,
    roleDocs,
    chain,
    memory: { ...memory, total: memory.org + memory.team + memory.project + memory.agent },
  };
}

/** The wide slide-over that shows, and edits, one agent. */
export function AgentInspector(props: {
  store: ProfilesStore;
  row: AgentRow;
  tab: InspectorTab;
  onTab: (tab: InspectorTab) => void;
  refresh: number;
  /** Offered when assigning roles. */
  roles: Role[];
  /** Waking, recovering and deleting the agent, as far as the user may. */
  menu: MenuItem[];
  onMenu: (value: string) => void;
  onReset: () => void;
  onReplace: () => void;
  onDisable: () => void;
  onClose: () => void;
}) {
  const { store } = props;
  const agent = () => props.row.agent;
  const eff = () => props.row.profile?.effective;
  const state = () => agentState(props.row);
  const revision = () => eff()?.profile_revision ?? 0;

  const provisioning = createReload(
    () => [store.client(), agent().ID, revision(), agent().Project, props.refresh],
    () => store.client().getProvisioning(agent().ID),
    undefined as Provisioning | undefined,
  );
  // The fleet list only has the stored applied revision. For an agent with a
  // VM whose report is missing or stale, ask Hive once for this agent: it
  // checks the running VM (older Adjutant releases do not report).
  const observed = createReload(
    () => [store.client(), agent().ID, revision(), props.refresh],
    async (): Promise<EffectiveProfile | undefined> => {
      const e = eff();
      if (!agent().NexusVMID || !e) return undefined;
      if (e.applied_profile_revision != null && e.applied_profile_revision >= e.profile_revision) return undefined;
      return (await store.client().getAgentProfile(agent().ID, { observeApplied: true }))?.effective;
    },
    undefined as EffectiveProfile | undefined,
  );
  const running = (): EffectiveProfile | undefined => {
    const o = observed.error() ? undefined : observed.value();
    const e = eff();
    return o && e && o.profile_revision === e.profile_revision && o.applied_profile_revision != null ? o : e;
  };
  const drift = () => {
    const p = props.row.profile;
    const e = running();
    return p && e ? profileDrift({ ...props.row, profile: { ...p, effective: e } }) : undefined;
  };

  const denied = () => {
    const err = provisioning.error();
    return err instanceof APIError && (err.status === 401 || err.status === 403);
  };
  const layers = createMemo(() => {
    const p = provisioning.value();
    return p && !provisioning.error() ? layersOf(p) : undefined;
  });

  const projects = createReload(
    () => [store.client(), props.refresh],
    async () => ((await store.client().listProjects()) ?? []).sort((a, b) => a.Name.localeCompare(b.Name)),
    [] as Project[],
  );
  const [project, setProject] = createSignal(agent().Project ?? '');
  const projectChanged = () => project() !== (agent().Project ?? '');
  const projectOptions = () => {
    const known = projects
      .value()
      .filter((p) => p.TeamID === agent().TeamID || p.Name === agent().Project)
      .map((p) => ({ value: p.Name, label: p.Name }));
    const current = agent().Project;
    if (current && !known.some((o) => o.value === current)) known.unshift({ value: current, label: current });
    return [{ value: '', label: 'No project' }, ...known];
  };

  // Set by the editor while it renders.
  const [editor, setEditor] = createSignal<InlineEditor | undefined>(undefined, { ownedWrite: true });
  const [saving, setSaving] = createSignal(false);
  const [failure, setFailure] = createSignal('');
  const canEdit = () => props.row.editable && !!props.row.profile;
  const dirty = () => projectChanged() || !!editor()?.dirty();

  const save = async () => {
    setSaving(true);
    setFailure('');
    try {
      if (projectChanged()) {
        const a = agent();
        const updated = await store.client().updateAgent(a.ID, {
          name: a.Name,
          team_id: a.TeamID,
          // Replaced on every update: keep them as they are.
          model: a.Model ?? '',
          runtime: a.Runtime ?? '',
          project: project(),
        });
        store.patchAgent(updated ?? { ...a, Project: project() || undefined });
        toast({ color: 'success', description: project() ? `${a.Name} now works on ${project()}.` : `${a.Name} has no project now.` });
      }
      const e = editor();
      if (e?.dirty()) await e.save();
    } catch (err) {
      setFailure(errorText(err));
    } finally {
      setSaving(false);
    }
  };

  // The dedicated override: an agent with its own profile no longer follows
  // the team default. Switching it on pins the team default's account and model.
  const overriding = () => ['own', 'partial'].includes(profileState(props.row.profile));
  const teamDefault = () => props.row.profile?.team_default;
  const [pinning, setPinning] = createSignal(false);
  const pin = async () => {
    const t = teamDefault();
    if (!t?.account || !t.model) return;
    setPinning(true);
    try {
      store.applyAgentProfile(
        await store.client().putAgentProfile(agent().ID, {
          account: t.account,
          model: t.model,
          ...(t.preset ? { preset: t.preset } : {}),
          settings: {},
          apply_immediately: false,
        }),
      );
      toast({ color: 'success', title: `${agent().Name} has its own profile`, description: 'It no longer follows the team default.' });
    } catch (err) {
      toast({ color: 'error', title: `${agent().Name} was not changed`, description: errorText(err) });
    } finally {
      setPinning(false);
    }
  };

  let overrideToggle: HTMLElementTagNameMap['void-switch'] | undefined;
  let advanced: HTMLElementTagNameMap['void-collapsible'] | undefined;

  const payload = () => JSON.stringify(provisioning.value() ?? { agent: agent(), profile: props.row.profile }, null, 2);
  const showPayload = () => {
    props.onTab('profile');
    if (advanced) advanced.open = true;
    void navigator.clipboard?.writeText(payload()).then(
      () => toast({ color: 'success', description: 'Provisioning JSON copied.' }),
      () => undefined,
    );
  };

  const latestReplacement = () => props.row.replacements?.replacements[0];

  return (
    <void-drawer
      open
      size="lg"
      side="right"
      aria-label={`Agent ${agent().Name}`}
      ref={on('void-drawer', { 'void-close': (ev) => (saving() ? ev.preventDefault() : props.onClose()) })}
    >
      <Show when={dirty()}>
        <BusyWhileOpen />
      </Show>
      <void-drawer-title>{agent().Name}</void-drawer-title>
      <void-drawer-description>
        <void-state color={state().color}>{state().label}</void-state> ·{' '}
        <Show when={agent().ID !== agent().Name}>
          <span data-void-type="code">{agent().ID}</span> ·{' '}
        </Show>
        {props.row.teamName}
        {agent().Project ? ` / ${agent().Project}` : ''} · {roleOf(props.row)}
      </void-drawer-description>
      <void-drawer-body>
        <void-stack gap="stack">
          <void-figures columns="3" aria-label="Agent summary">
            <void-figure>
              <span data-void-type="label">Effective model</span>
              <span data-void-type="value">{eff()?.model ?? agent().Model ?? '—'}</span>
              <span data-void-type="caption">{modelSource(props.row)}</span>
            </void-figure>
            <void-figure>
              <span data-void-type="label">Prompt layers</span>
              <Show
                when={layers()}
                fallback={
                  <>
                    <span data-void-type="value">—</span>
                    <span data-void-type="caption">{denied() ? 'Needs role:read and memory:read' : provisioning.loading() ? 'Loading…' : 'Unavailable'}</span>
                  </>
                }
              >
                {(l) => (
                  <>
                    <span data-void-type="value">
                      {l().base} <span data-void-type="unit">base</span> + {l().roleDocs} <span data-void-type="unit">role</span>
                    </span>
                    <span data-void-type="caption">{l().chain || 'No role assigned'}</span>
                  </>
                )}
              </Show>
            </void-figure>
            <void-figure>
              <span data-void-type="label">Hydrated memory</span>
              <Show
                when={layers()}
                fallback={
                  <>
                    <span data-void-type="value">—</span>
                    <span data-void-type="caption">{denied() ? 'Not permitted' : provisioning.loading() ? 'Loading…' : 'Unavailable'}</span>
                  </>
                }
              >
                {(l) => (
                  <>
                    <span data-void-type="value">
                      {l().memory.total} <span data-void-type="unit">docs</span>
                    </span>
                    <span data-void-type="caption">
                      {l().memory.org} org · {l().memory.team} team · {l().memory.project} proj · {l().memory.agent} agent
                    </span>
                  </>
                )}
              </Show>
            </void-figure>
          </void-figures>

          <ErrorAlert title="Not saved" message={failure()} />
          <ErrorAlert title="Profile could not be read" message={props.row.error ?? ''} />

          <void-tabs
            variant="underline"
            value={props.tab}
            ref={on('void-tabs', {
              'void-change': (ev) => {
                if (ev.target === ev.currentTarget) props.onTab(ev.detail.value as InspectorTab);
              },
            })}
          >
            <void-tabs-list>
              <void-tabs-trigger value="profile">Profile & Model</void-tabs-trigger>
              <void-tabs-trigger value="roles">
                Roles & Prompts
                <TabCount value={layers() && layers()!.base + layers()!.roleDocs} />
              </void-tabs-trigger>
              <void-tabs-trigger value="memory">
                Agent Memory
                <TabCount value={layers()?.memory.agent} />
              </void-tabs-trigger>
            </void-tabs-list>

            <void-tabs-content value="profile">
              <void-stack gap="stack">
                <Show
                  when={canEdit()}
                  fallback={
                    <void-rows aria-label="Profile">
                      <ReadOnlyRow label="Provider account" value={eff()?.account ?? '—'} caption={eff()?.account_kind} />
                      <ReadOnlyRow label="Model" value={eff()?.model ?? agent().Model ?? '—'} caption={eff()?.preset ? `Preset ${eff()!.preset}` : undefined} />
                      <ReadOnlyRow label="Runtime" value={eff()?.runtime ?? agent().Runtime ?? '—'} caption={eff()?.harness} />
                      <Show when={!props.row.editable}>
                        <p data-void-type="caption">Read only: changing this agent needs agent:manage on its team, or being its lead.</p>
                      </Show>
                    </void-rows>
                  }
                >
                  {/* Keyed by revision and auto switch setting: a save starts the form again from the saved profile. */}
                  <Show when={`${revision()}:${JSON.stringify(props.row.profile?.profile?.auto_switch ?? null)}`} keyed>
                    {(_rev) => (
                      <ProfileEditor
                        inline
                        store={store}
                        target={{ type: 'agent', row: props.row }}
                        bind={(e) => setEditor(() => e)}
                        onClose={() => undefined}
                      />
                    )}
                  </Show>
                </Show>
                <Show when={!canEdit() && props.row.profile}>
                  <AutoSwitchSection
                    store={store}
                    row={props.row}
                    form={autoSwitchToForm(props.row.profile?.profile?.auto_switch)}
                    refresh={props.refresh}
                  />
                </Show>

                <void-rows aria-label="Assignment">
                  <void-row>
                    <void-row-text>
                      <span>Project assignment</span>
                      <span data-void-type="caption">
                        {props.row.teamName}
                        {project() ? ` / ${project()}` : ''} · scopes hydrated project memory
                      </span>
                    </void-row-text>
                    <Show when={props.row.editable} fallback={<span data-void-type="value">{agent().Project || 'No project'}</span>}>
                      <void-select
                        aria-label="Project assignment"
                        value={project()}
                        ref={on('void-select', { 'void-change': (ev) => setProject(ev.detail.value) })}
                      >
                        <select>
                          <For each={projectOptions()}>{(o) => <option value={o.value}>{o.label}</option>}</For>
                        </select>
                      </void-select>
                    </Show>
                  </void-row>
                  <void-row>
                    <void-row-text>
                      <span>Dedicated agent override</span>
                      <span data-void-type="caption">
                        {overriding()
                          ? 'Detached from the team default. Switch off to follow it again.'
                          : teamDefault()?.model
                            ? `Detaches from the ${props.row.teamName} team default when enabled`
                            : 'The team has no default: choose an account and model above'}
                      </span>
                    </void-row-text>
                    <void-switch
                      aria-label="Dedicated agent override"
                      checked={overriding()}
                      disabled={!props.row.editable || pinning() || (!overriding() && !teamDefault()?.model)}
                      ref={[
                        (el) => (overrideToggle = el),
                        on('void-switch', {
                          'void-change': () => {
                            // It shows the stored state until the change is confirmed.
                            if (overrideToggle) overrideToggle.checked = overriding();
                            if (overriding()) props.onReset();
                            else void pin();
                          },
                        }),
                      ]}
                    />
                  </void-row>
                  <Show when={agent().Switch}>
                    <void-row>
                      <void-row-text>
                        <span>Enabled</span>
                        <span data-void-type="caption">Takes the agent offline and back; its files, memory and profile are kept.</span>
                      </void-row-text>
                      <AgentSwitchCell store={store} row={props.row} onDisable={props.onDisable} />
                    </void-row>
                  </Show>
                  <AccessStateRow store={store} row={props.row} />
                  <WakeSettingsRow client={store.client()} row={props.row} refresh={props.refresh} />
                  <Show when={drift()}>
                    {(d) => (
                      <void-row data-drift={d().kind}>
                        <void-row-text>
                          <span>Running profile</span>
                          <span data-void-type="caption">
                            rev {d().applied} → rev {d().target} · {driftView(d()).caption}
                          </span>
                        </void-row-text>
                        <void-badge size="sm" variant="outline" color={driftView(d()).color}>
                          {driftView(d()).badge}
                        </void-badge>
                      </void-row>
                    )}
                  </Show>
                  <Show when={props.row.replacements?.available || latestReplacement()}>
                    <void-row>
                      <void-row-text>
                        <span>Replacement</span>
                        <span data-void-type="caption">
                          <Show when={latestReplacement()} fallback="Restarts its VM with the current profile and image.">
                            {(r) => (
                              <>
                                {REPLACEMENT_VIEW[r().state].label} · {new Date(r().updated_at).toLocaleString()}
                                {r().error ? ` · ${r().error}` : ''}
                              </>
                            )}
                          </Show>
                        </span>
                      </void-row-text>
                      <Show when={props.row.editable && props.row.replacements?.available}>
                        <void-button
                          size="sm"
                          aria-label={`Replace ${agent().Name}`}
                          disabled={isReplacing(props.row) || isSwitching(props.row) || agent().Switch?.enabled === false}
                          ref={on('void-button', { 'void-click': () => props.onReplace() })}
                        >
                          Replace
                        </void-button>
                      </Show>
                    </void-row>
                  </Show>
                </void-rows>

                <void-collapsible ref={(el) => (advanced = el)}>
                  <void-collapsible-trigger>Advanced · Compiled provisioning & lease payload</void-collapsible-trigger>
                  <void-collapsible-content>
                    <void-stack gap="inside">
                      <Show when={denied()}>
                        <p data-void-type="caption">
                          Hive did not return the composed payload (it needs role:read, memory:read and agent:manage); shown is the profile Hive resolved.
                        </p>
                      </Show>
                      <SourceCode
                        title={`effective-provisioning · rev ${revision()}${eff() ? ` · ${eff()!.runtime}` : ''}`}
                        source={payload()}
                      />
                    </void-stack>
                  </void-collapsible-content>
                </void-collapsible>
              </void-stack>
            </void-tabs-content>

            <void-tabs-content value="roles">
              <Show when={props.tab === 'roles'}>
                <AgentRoles client={store.client()} row={props.row} roles={props.roles} refresh={props.refresh} onSaved={() => void provisioning.reload()} />
              </Show>
              <RolesAndPrompts provisioning={provisioning.value()} error={provisioning.error()} loading={provisioning.loading()} />
            </void-tabs-content>

            <void-tabs-content value="memory">
              <Show when={props.tab === 'memory'}>
                <MemoryList
                  client={store.client()}
                  scope={{ level: 'agent', id: agent().ID, label: agent().Name || agent().ID }}
                  refresh={props.refresh}
                  viewIn="pane"
                />
              </Show>
            </void-tabs-content>
          </void-tabs>
        </void-stack>
      </void-drawer-body>
      <void-drawer-actions>
        <RowMenu label={`More actions for ${agent().Name}`} items={props.menu} onSelect={props.onMenu} />
        <Show when={props.row.editable && props.row.profile?.profile}>
          <void-button variant="outline" disabled={saving()} ref={on('void-button', { 'void-click': () => props.onReset() })}>
            Reset to default
          </void-button>
        </Show>
        <void-button variant="outline" ref={on('void-button', { 'void-click': showPayload })}>
          Provisioning JSON
        </void-button>
        <void-button
          variant="filled"
          disabled={!props.row.editable || !dirty() || saving()}
          ref={on('void-button', { 'void-click': () => void save() })}
        >
          {saving() ? 'Saving...' : 'Save changes'}
        </void-button>
      </void-drawer-actions>
    </void-drawer>
  );
}

/** The total of a tab, after its name; nothing until it is known. */
function TabCount(props: { value: number | undefined }) {
  return (
    <Show when={props.value !== undefined}>
      {' '}
      <span data-void-type="caption" data-tab-count="">
        {String(props.value)}
      </span>
    </Show>
  );
}

/** Keeps the host from reloading the remote while there are unsaved changes. */
function BusyWhileOpen() {
  useBusy();
  return null;
}

function ReadOnlyRow(props: { label: string; value: string; caption?: string }) {
  return (
    <void-row>
      <void-row-text>
        <span>{props.label}</span>
        <Show when={props.caption}>
          <span data-void-type="caption">{props.caption}</span>
        </Show>
      </void-row-text>
      <span data-void-type="code">{props.value}</span>
    </void-row>
  );
}

/** The agent's role chains and base prompts, as Hive composes them. */
function RolesAndPrompts(props: { provisioning?: Provisioning; error: unknown; loading: boolean }) {
  const groups = () => props.provisioning?.roles ?? [];
  const prompts = () => props.provisioning?.base_prompts ?? [];
  return (
    <Show
      when={props.provisioning && !props.error}
      fallback={
        <Show when={props.error} fallback={<p data-void-type="caption">{props.loading ? 'Loading…' : ''}</p>}>
          <ErrorAlert title="Roles and prompts could not be read" message={errorText(props.error)} />
        </Show>
      }
    >
      <void-stack gap="stack">
        <void-section aria-label="Role chain">
          <void-section-head>
            <h3>Role chain</h3>
            <p>Documents of each assigned role and the roles it inherits from, root first.</p>
          </void-section-head>
          <Show when={groups().length > 0} fallback={<p data-void-type="caption">No role is assigned to this agent.</p>}>
            <For each={groups()}>
              {(g) => {
                const chain = () => [...g.chain].reverse();
                return (
                  <void-stack gap="inside">
                    <void-breadcrumbs landmark="none" separator="→" aria-label="Role inheritance">
                      <void-breadcrumbs-list>
                        <For each={chain()}>
                          {(c, i) => (
                            <void-breadcrumbs-item aria-current={i() === chain().length - 1 ? 'page' : undefined}>
                              {c.role} ({plural(c.documents?.length ?? 0, 'doc')})
                            </void-breadcrumbs-item>
                          )}
                        </For>
                      </void-breadcrumbs-list>
                    </void-breadcrumbs>
                    <For each={chain().flatMap((c) => (c.documents ?? []).map((d) => ({ role: c.role, doc: d })))}>
                      {(entry) => (
                        <void-collapsible>
                          <void-collapsible-trigger>
                            {entry.doc.Title} · {entry.role}
                          </void-collapsible-trigger>
                          <void-collapsible-content>
                            <DocumentBody source={entry.doc.Content} label={entry.doc.Title} />
                          </void-collapsible-content>
                        </void-collapsible>
                      )}
                    </For>
                  </void-stack>
                );
              }}
            </For>
          </Show>
        </void-section>
        <void-section aria-label="Matching base prompts">
          <void-section-head>
            <h3>Base prompts</h3>
            <p>Enabled base prompts that match the agent's provider, runtime and model, in the order it reads them.</p>
          </void-section-head>
          <Show when={prompts().length > 0} fallback={<p data-void-type="caption">No base prompt matches this agent.</p>}>
            <For each={prompts()}>
              {(p) => (
                <void-collapsible>
                  <void-collapsible-trigger>
                    {p.name} · priority {p.priority}
                  </void-collapsible-trigger>
                  <void-collapsible-content>
                    <Markdown source={p.content} />
                  </void-collapsible-content>
                </void-collapsible>
              )}
            </For>
          </Show>
        </void-section>
      </void-stack>
    </Show>
  );
}
