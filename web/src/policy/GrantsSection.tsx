import { For, Show, createMemo, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import type { HiveClient, SetupGrant, SetupGrantBulkRevocation, SetupGrantPage, SetupGrantRules, Team } from '../api';
import { on } from '../events';
import { Picker } from '../picker';
import { Choice, ConfirmDialog, ErrorAlert, FormDrawer, Text, formatTime } from '../profiles/shared';
import { errorText } from '../profiles/store';
import { createReload } from '../reactive';
import { plural } from '../ui';
import { grantIsActive, servicesOf, teamName } from './model';
import { LoadingRows, OperationChecks } from './shared';

const PERMANENT = 'Revoking is permanent and cannot be undone.';

const teamOptions = (teams: Team[]) => teams.map((t) => ({ value: t.ID, label: t.Name && t.Name !== t.ID ? `${t.Name} (${t.ID})` : t.ID }));

/** The grants issued to services on teams. */
export function GrantsSection(props: {
  client: HiveClient;
  teams: Team[];
  rules?: SetupGrantRules;
  /** Reloads whenever this changes. */
  refresh: number;
  onChanged: () => void;
}) {
  const [service, setService] = createSignal('');
  const [operation, setOperation] = createSignal('');
  const [team, setTeam] = createSignal('');
  const [revoked, setRevoked] = createSignal(false);
  const filter = createMemo(() => ({ service_principal: service(), operation: operation(), team_id: team(), include_revoked: revoked() }));

  const first = createReload(
    () => [props.client, props.refresh, filter()],
    () => props.client.listSetupGrants(filter()),
    undefined as SetupGrantPage | undefined,
  );
  /** The pages after the first one; they belong to that answer only. */
  const [rest, setRest] = createSignal<{ of?: SetupGrantPage; pages: SetupGrantPage[] }>({ pages: [] });
  const pages = () => {
    const page = first.value();
    return page ? [page, ...(rest().of === page ? rest().pages : [])] : [];
  };
  const grants = () => pages().flatMap((p) => p.grants);
  const next = () => pages().at(-1)?.next_page_token;
  const [more, setMore] = createSignal('');
  const [loadingMore, setLoadingMore] = createSignal(false);
  const loadMore = async () => {
    const of = first.value();
    const known = pages().slice(1);
    setMore('');
    setLoadingMore(true);
    try {
      const page = await props.client.listSetupGrants({ ...filter(), page_token: next() });
      setRest({ of, pages: [...known, page] });
    } catch (err) {
      setMore(errorText(err));
    } finally {
      setLoadingMore(false);
    }
  };

  const [revoking, setRevoking] = createSignal<SetupGrant>();
  const [bulk, setBulk] = createSignal(false);
  const all = { value: '', label: 'All' };
  const choices = (values: string[]) => [{ options: [all, ...values.map((v) => ({ value: v, label: v }))] }];

  return (
    <void-section aria-label="Issued grants">
      <void-section-head>
        <h2>Issued grants</h2>
        <void-actions>
          <void-button size="sm" variant="outline" disabled={!props.rules?.rules.length} ref={on('void-button', { 'void-click': () => setBulk(true) })}>
            Bulk revoke
          </void-button>
        </void-actions>
      </void-section-head>
      <void-toolbar aria-label="Issued grants">
        <Choice label="Service" value={service()} groups={choices(servicesOf(props.rules?.rules ?? []))} onChange={setService} />
        <Choice label="Operation" value={operation()} groups={choices(props.rules?.operations ?? [])} onChange={setOperation} />
        <Picker label="Team" value={team()} options={teamOptions(props.teams)} onChange={setTeam} />
        <Choice
          label="Status"
          value={revoked() ? 'all' : 'active'}
          groups={[{ options: [{ value: 'active', label: 'Active' }, { value: 'all', label: 'All' }] }]}
          onChange={(v) => setRevoked(v === 'all')}
        />
      </void-toolbar>
      <ErrorAlert title="Issued grants could not be loaded" message={first.error() ? errorText(first.error()) : ''} />
      <Show when={!first.error()}>
        <Show when={first.value()} fallback={<LoadingRows />}>
          <Show when={grants().length > 0} fallback={<p data-void-type="caption">No issued grants.</p>}>
            <void-table stack="56rem" hoverable aria-label="Issued grants">
              <table>
                <thead>
                  <tr>
                    <th data-stack="title">Team</th>
                    <th>Service</th>
                    <th>Operation</th>
                    <th>Status</th>
                    <th>Issued</th>
                    <th>Revoked</th>
                    <th data-stack="actions">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  <For each={grants()}>
                    {(g) => (
                      <tr>
                        <td>
                          <strong>{teamName(props.teams, g.team_id)}</strong>
                          <div data-void-type="caption">
                            <span data-void-type="code">{g.team_id}</span>
                          </div>
                        </td>
                        <td>{g.service_principal}</td>
                        <td>
                          <span data-void-type="code">{g.operation}</span>
                        </td>
                        <td>
                          <void-state color={grantIsActive(g) ? 'success' : 'default'}>{grantIsActive(g) ? 'Active' : 'Revoked'}</void-state>
                        </td>
                        <td>{formatTime(g.issued_at)}</td>
                        <td>{formatTime(g.revoked_at)}</td>
                        <td>
                          <Show when={grantIsActive(g)}>
                            <void-button
                              size="sm"
                              variant="outline"
                              aria-label={`Revoke grant ${g.service_principal} ${g.operation} ${teamName(props.teams, g.team_id)}`}
                              ref={on('void-button', { 'void-click': () => setRevoking(g) })}
                            >
                              Revoke grant
                            </void-button>
                          </Show>
                        </td>
                      </tr>
                    )}
                  </For>
                </tbody>
              </table>
            </void-table>
            <ErrorAlert title="More could not be loaded" message={more()} />
            <Show when={next()}>
              <void-button size="sm" variant="outline" disabled={loadingMore()} ref={on('void-button', { 'void-click': () => void loadMore() })}>
                Show more
              </void-button>
            </Show>
          </Show>
        </Show>
      </Show>
      <Show when={revoking()} keyed>
        {(g) => <RevokeDialog client={props.client} grant={g} team={teamName(props.teams, g.team_id)} onRevoked={props.onChanged} onClose={() => setRevoking(undefined)} />}
      </Show>
      <Show when={bulk()}>
        <BulkRevokeDrawer client={props.client} teams={props.teams} rules={props.rules} onRevoked={props.onChanged} onClose={() => setBulk(false)} />
      </Show>
    </void-section>
  );
}

function RevokeDialog(props: { client: HiveClient; grant: SetupGrant; team: string; onRevoked: () => void; onClose: () => void }) {
  const [note, setNote] = createSignal('');
  const revoke = async () => {
    const { service_principal, operation, team_id } = props.grant;
    await props.client.revokeSetupGrant({ service_principal, operation, team_id, ...(note().trim() ? { note: note().trim() } : {}) });
    toast({ color: 'success', description: `Revoked: ${service_principal} · ${props.team}` });
    props.onRevoked();
  };
  return (
    <ConfirmDialog
      title="Revoke grant"
      description={`${props.grant.service_principal} · ${props.grant.operation} · ${props.team}`}
      action="Revoke grant"
      onConfirm={revoke}
      onClose={props.onClose}
    >
      <p>{PERMANENT}</p>
      <Text label="Note" value={note()} onChange={setNote} />
    </ConfirmDialog>
  );
}

/** Revokes the grants of a service on chosen teams, or on all, after asking again. */
function BulkRevokeDrawer(props: { client: HiveClient; teams: Team[]; rules?: SetupGrantRules; onRevoked: () => void; onClose: () => void }) {
  const services = () => servicesOf(props.rules?.rules ?? []);
  const [picked, setPicked] = createSignal('');
  const service = () => picked() || services()[0] || '';
  const [operations, setOperations] = createSignal<string[]>([]);
  const [teams, setTeams] = createSignal<string[]>([]);
  const [typed, setTyped] = createSignal('');
  const [allTeams, setAllTeams] = createSignal(false);
  const [note, setNote] = createSignal('');
  const [confirming, setConfirming] = createSignal<SetupGrantBulkRevocation>();

  const request = (): SetupGrantBulkRevocation => ({
    service_principal: service(),
    operations: operations(),
    ...(allTeams() ? { all_teams: true } : { team_ids: teams() }),
    ...(note().trim() ? { note: note().trim() } : {}),
  });
  const revoke = async (r: SetupGrantBulkRevocation) => {
    const n = await props.client.bulkRevokeSetupGrants(r);
    toast({ color: 'success', description: `Revoked: ${plural(n, 'grant')}` });
    props.onRevoked();
    props.onClose();
  };
  const summary = (r: SetupGrantBulkRevocation) =>
    [r.service_principal, r.operations.join(', '), r.all_teams ? 'Revoke for all teams' : (r.team_ids ?? []).map((id) => teamName(props.teams, id)).join(', ')].join(' · ');

  return (
    <>
      <FormDrawer
        title="Bulk revoke"
        busy={false}
        submitLabel="Bulk revoke"
        submitDisabled={!service() || operations().length === 0 || (!allTeams() && teams().length === 0)}
        onSubmit={() => setConfirming(request())}
        onClose={props.onClose}
      >
        <Choice label="Service" required value={service()} groups={[{ options: services().map((s) => ({ value: s, label: s })) }]} onChange={setPicked} />
        <OperationChecks operations={props.rules?.operations ?? []} value={operations()} onChange={setOperations} />
        <void-checkbox checked={allTeams()} ref={on('void-checkbox', { 'void-change': (ev) => setAllTeams(ev.detail.checked) })}>
          Revoke for all teams
        </void-checkbox>
        <Show when={!allTeams()}>
          {/* Each choice joins the list, and the field is empty again for the next one. */}
          <Picker
            label="Team"
            value={typed()}
            options={teamOptions(props.teams.filter((t) => !teams().includes(t.ID)))}
            onChange={(id) => {
              if (id && !teams().includes(id)) setTeams([...teams(), id]);
              setTyped(id);
              queueMicrotask(() => setTyped(''));
            }}
          />
          <Show when={teams().length > 0}>
            <void-rows>
              <For each={teams()}>
                {(id) => (
                  <void-row data-team={id}>
                    <void-row-text>
                      <span>{teamName(props.teams, id)}</span>
                      <span data-void-type="caption">{id}</span>
                    </void-row-text>
                    <void-button
                      size="sm"
                      variant="outline"
                      aria-label={`Remove ${teamName(props.teams, id)}`}
                      ref={on('void-button', { 'void-click': () => setTeams(teams().filter((t) => t !== id)) })}
                    >
                      Remove
                    </void-button>
                  </void-row>
                )}
              </For>
            </void-rows>
          </Show>
        </Show>
        <Text label="Note" value={note()} onChange={setNote} />
      </FormDrawer>
      <Show when={confirming()} keyed>
        {(r) => (
          <ConfirmDialog title="Bulk revoke" description={summary(r)} action="Bulk revoke" onConfirm={() => revoke(r)} onClose={() => setConfirming(undefined)}>
            <p>{PERMANENT}</p>
          </ConfirmDialog>
        )}
      </Show>
    </>
  );
}
