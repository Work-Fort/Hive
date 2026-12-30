import { For, Show, createMemo, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import { APIError, type DeviceGrants, type HiveClient } from '../api';
import { createReload } from '../reactive';
import { ConfirmDialog, ErrorAlert, FormDrawer, ListProblem, ListProblemNotice, Text, isDenied, listProblem } from '../profiles/shared';
import { errorText } from '../profiles/store';
import { RowMenu } from '../ui';
import { Grantee, granteeKey, granteeOf, granteesOf, mergeGrants, searchGrantees } from './model';

/** The most names a row shows before it counts the others. */
const ROW_NAMES = 5;

interface Directory {
  grantees: Grantee[];
  /** Why the agents or teams could not be read. */
  agentsProblem?: ListProblem;
  teamsProblem?: ListProblem;
}

/** The devices the signed-in person lets agents or teams use. */
export function MyDevices(props: { client: HiveClient; refresh: number }) {
  const devices = createReload(
    () => [props.client, props.refresh],
    () => props.client.listMyDeviceGrants(),
    undefined as DeviceGrants[] | undefined,
  );
  // Names and choices; the devices still show, by ID, when a directory cannot be read.
  const directory = createReload(
    () => [props.client, props.refresh],
    async (): Promise<Directory> => {
      const [agents, teams] = await Promise.allSettled([props.client.listDirectoryAgents(), props.client.listDirectoryTeams()]);
      return {
        grantees: granteesOf(agents.status === 'fulfilled' ? agents.value : [], teams.status === 'fulfilled' ? teams.value : []),
        agentsProblem: agents.status === 'rejected' ? listProblem(agents.reason) : undefined,
        teamsProblem: teams.status === 'rejected' ? listProblem(teams.reason) : undefined,
      };
    },
    { grantees: [] } as Directory,
  );
  const known = createMemo(() => new Map(directory.value().grantees.map((g) => [granteeKey(g), g])));

  const [editing, setEditing] = createSignal<{ device?: DeviceGrants }>();
  const [removing, setRemoving] = createSignal<DeviceGrants>();
  const denied = () => isDenied(devices.error());
  const names = (d: DeviceGrants) => {
    const all = d.grants.map((g) => granteeOf(g, known()).name);
    const more = all.length - ROW_NAMES;
    return all.slice(0, ROW_NAMES).join(', ') + (more > 0 ? ` +${more}` : '');
  };

  const removeAll = async (d: DeviceGrants) => {
    try {
      await props.client.deleteDeviceGrants(d.kind, d.serial);
    } catch (err) {
      // Already removed, such as in another window.
      if (!(err instanceof APIError && err.status === 404)) throw err;
    }
    toast({ color: 'success', description: `All access removed for ${d.kind} ${d.serial}.` });
    void devices.reload();
  };

  return (
    <void-section aria-label="My devices">
      <void-section-head>
        <h2>My devices</h2>
        <p>Devices you have allowed agents or teams to use.</p>
        <Show when={!denied()}>
          <void-actions>
            <void-button size="sm" variant="filled" ref={on('void-button', { 'void-click': () => setEditing({}) })}>
              Add device
            </void-button>
          </void-actions>
        </Show>
      </void-section-head>
      <Show
        when={!denied()}
        fallback={
          <void-alert color="info">
            <void-alert-description>Sign in with your account to manage your devices.</void-alert-description>
          </void-alert>
        }
      >
        <ErrorAlert title="My devices could not be loaded" message={devices.error() ? errorText(devices.error()) : ''} />
        <Show when={devices.value()}>
          {(list) => (
            <Show
              when={list().length > 0}
              fallback={
                <void-empty size="sm">
                  <h3>No saved device access</h3>
                  <p>Add a device kind and serial to let specific agents or teams use it.</p>
                </void-empty>
              }
            >
              <void-table stack="40rem" hoverable aria-label="My devices">
                <table>
                  <thead>
                    <tr>
                      <th>Kind</th>
                      <th data-stack="title">Serial</th>
                      <th>Allowed</th>
                      <th data-stack="actions">Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    <For each={list()}>
                      {(d) => (
                        <tr>
                          <td>{d.kind}</td>
                          <td>
                            <span data-void-type="code">{d.serial}</span>
                          </td>
                          <td>{names(d)}</td>
                          <td>
                            <void-actions>
                              <void-button
                                variant="outline"
                                size="sm"
                                aria-label={`Edit ${d.kind} ${d.serial}`}
                                ref={on('void-button', { 'void-click': () => setEditing({ device: d }) })}
                              >
                                Edit
                              </void-button>
                              <RowMenu
                                label={`More actions for ${d.kind} ${d.serial}`}
                                items={[{ value: 'remove-all', label: 'Remove all', destructive: true }]}
                                onSelect={() => setRemoving(d)}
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
          )}
        </Show>
      </Show>
      <Show when={editing()} keyed>
        {(e) => (
          <DeviceEditor
            client={props.client}
            device={e.device}
            directory={directory.value()}
            known={known()}
            onSaved={() => void devices.reload()}
            onClose={() => setEditing(undefined)}
          />
        )}
      </Show>
      <Show when={removing()} keyed>
        {(d) => (
          <ConfirmDialog
            title={`Remove all access for ${d.kind} ${d.serial}?`}
            description="No agents or teams will be allowed to use this device until you grant access again."
            action="Remove all"
            onConfirm={() => removeAll(d)}
            onClose={() => setRemoving(undefined)}
          />
        )}
      </Show>
    </void-section>
  );
}

function DeviceEditor(props: {
  client: HiveClient;
  /** The device to edit; without one, access to another device is added. */
  device?: DeviceGrants;
  directory: Directory;
  known: Map<string, Grantee>;
  onSaved: () => void;
  onClose: () => void;
}) {
  const editing = props.device;
  const [kind, setKind] = createSignal(editing?.kind ?? '');
  const [serial, setSerial] = createSignal(editing?.serial ?? '');
  const [chosen, setChosen] = createSignal<Pick<Grantee, 'kind' | 'id'>[]>((editing?.grants ?? []).map(({ kind, id }) => ({ kind, id })));
  const [query, setQuery] = createSignal('');
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal('');
  // Named late: the directories may still be loading when the drawer opens.
  const allowed = createMemo(() => chosen().map((g) => granteeOf(g, props.known)));
  const matches = createMemo(() => searchGrantees(props.directory.grantees, query(), allowed()));
  const incomplete = () => !editing && (!kind().trim() || !serial().trim() || chosen().length === 0);

  const save = async () => {
    setBusy(true);
    setFailure('');
    const k = kind().trim();
    const s = serial().trim();
    try {
      // Saving replaces the whole list: adding must keep what the device already has.
      const grants = editing ? chosen() : mergeGrants((await props.client.getDeviceGrants(k, s)).grants, allowed());
      await props.client.putDeviceGrants(k, s, grants);
      toast({ color: 'success', description: 'Device access saved.' });
      props.onSaved();
      props.onClose();
    } catch (err) {
      setFailure(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <FormDrawer
      title={editing ? 'Edit device access' : 'Add device access'}
      busy={busy()}
      submitLabel="Save"
      submitDisabled={incomplete()}
      onSubmit={() => void save()}
      onClose={props.onClose}
    >
      <ErrorAlert title="Not saved" message={failure()} />
      <Text label="Device kind" required disabled={!!editing} value={kind()} onChange={setKind} />
      <Text label="Device serial" required disabled={!!editing} value={serial()} onChange={setSerial} />
      <ListProblemNotice problem={props.directory.agentsProblem} what="the agent list" capability="agent:read" />
      <ListProblemNotice problem={props.directory.teamsProblem} what="the team list" capability="team:read" />
      <void-field label="Allowed agents and teams">
        <void-input
          type="search"
          placeholder="Search agents or teams"
          autocomplete="off"
          value={query()}
          onKeyDown={(ev: KeyboardEvent) => {
            // Enter in the search must not save the form.
            if (ev.key === 'Enter') ev.preventDefault();
          }}
          ref={on('void-input', { 'void-input': (ev) => setQuery(ev.detail.value) })}
        />
      </void-field>
      <Show when={matches().length > 0}>
        <GranteeRows
          label="Search agents or teams"
          grantees={matches()}
          action="Add"
          onAction={(g) => setChosen((c) => [...c, { kind: g.kind, id: g.id }])}
        />
      </Show>
      <Show when={allowed().length > 0}>
        <GranteeRows
          label="Allowed agents and teams"
          grantees={allowed()}
          action="Remove"
          onAction={(g) => setChosen((c) => c.filter((o) => granteeKey(o) !== granteeKey(g)))}
        />
      </Show>
    </FormDrawer>
  );
}

/** Agents and teams, each with one button. */
function GranteeRows(props: { label: string; grantees: Grantee[]; action: 'Add' | 'Remove'; onAction: (g: Grantee) => void }) {
  return (
    <void-rows role="group" aria-label={props.label}>
      <For each={props.grantees} keyed={granteeKey}>
        {(g) => (
          <void-row>
            <void-row-text>
              <span>{g().name}</span>
              <span data-void-type="caption">
                {g().kind === 'team' ? 'Team' : 'Agent'} · {g().id}
              </span>
            </void-row-text>
            <void-button
              size="sm"
              variant="outline"
              aria-label={`${props.action} ${g().name}`}
              ref={on('void-button', { 'void-click': () => props.onAction(g()) })}
            >
              {props.action}
            </void-button>
          </void-row>
        )}
      </For>
    </void-rows>
  );
}
