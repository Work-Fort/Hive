import { For, Show, createSignal } from 'solid-js';
import { toast } from '@voidable/ui';
import { on } from '../events';
import type { DirectoryPrincipal, HiveClient, Role, RoleHolderKind, Team } from '../api';
import { Picker, principalOption } from '../picker';
import { Choice, ConfirmDialog, ErrorAlert } from '../profiles/shared';
import { errorText } from '../profiles/store';
import { createReload } from '../reactive';
import { Can, mayWriteRole, teamName } from './access';

interface Holder {
  kind: RoleHolderKind;
  id: string;
}

/** The roles granted to a person or to the people of a team, with grant and revoke for those who may. */
export function RoleGrants(props: { client: HiveClient; teams: Team[]; roles: Role[]; can: Can; refresh: number }) {
  const nobody: Holder = { kind: 'team', id: '' };
  const [holder, setHolder] = createSignal<Holder>(nobody);
  const [role, setRole] = createSignal('');
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');
  const [revoking, setRevoking] = createSignal<{ holder: Holder; role: Role }>();
  const people = createReload(
    () => [props.client, props.refresh],
    // Only suggestions: an ID can always be typed.
    () => props.client.listDirectoryUsers().catch(() => [] as DirectoryPrincipal[]),
    [] as DirectoryPrincipal[],
  );
  const grants = createReload(
    () => [props.client, holder(), props.refresh],
    async () => {
      const of = holder();
      return { of, roles: of.id ? ((await props.client.listRoleGrants(of.kind, of.id)) ?? []) : [] };
    },
    { of: nobody, roles: [] as Role[] },
  );
  /** The grants of the chosen holder, never those of the one chosen before. */
  const shown = () => (grants.value().of === holder() ? grants.value().roles : []);
  const holderName = (h: Holder) =>
    h.kind === 'team' ? teamName(props.teams, h.id) : people.value().find((p) => p.principal === h.id)?.display_name || h.id;
  /** The rights to change the role, and for a team also those to manage it. */
  const mayChange = (r: Role, h: Holder) => mayWriteRole(r, props.can) && (h.kind === 'user' || props.can('team:manage', h.id));
  const grantable = () => props.roles.filter((r) => mayChange(r, holder()) && !shown().some((g) => g.ID === r.ID));
  const choose = (h: Holder) => {
    setHolder(h);
    setRole('');
    setError('');
  };

  const grant = async () => {
    const h = holder();
    const r = grantable().find((x) => x.ID === role());
    if (!r) return;
    setBusy(true);
    setError('');
    try {
      await props.client.grantRole(h.kind, h.id, r.ID);
      toast({ color: 'success', description: `${r.Name}: ${holderName(h)}` });
      setRole('');
      void grants.reload();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };
  const revoke = async (g: { holder: Holder; role: Role }) => {
    await props.client.revokeRole(g.holder.kind, g.holder.id, g.role.ID);
    toast({ color: 'success', description: `${g.role.Name}: ${holderName(g.holder)}` });
    void grants.reload();
  };

  return (
    <void-section aria-label="Role grants">
      <void-section-head>
        <h2>Role grants</h2>
        <p>Agents never get roles from this, and it gives no rights in Teams: other services read the roles from the team directory.</p>
      </void-section-head>
      <void-toolbar aria-label="Role holder">
        <Choice
          label="Kind"
          value={holder().kind}
          groups={[{ options: [{ value: 'team', label: 'Team' }, { value: 'user', label: 'User' }] }]}
          onChange={(v) => choose({ kind: v as RoleHolderKind, id: '' })}
        />
        <Show
          when={holder().kind === 'team'}
          fallback={
            <Picker
              label="User"
              value={holder().id}
              options={people.value().map(principalOption)}
              helper="The user's OIDC sub"
              onChange={(id) => choose({ kind: 'user', id })}
            />
          }
        >
          <Choice
            label="Team"
            value={holder().id}
            groups={[{ options: [{ value: '', label: '—' }, ...props.teams.map((t) => ({ value: t.ID, label: t.Name }))] }]}
            onChange={(id) => choose({ kind: 'team', id })}
          />
        </Show>
      </void-toolbar>
      <Show when={holder().id}>
        <ErrorAlert title="Role grants could not be loaded" message={grants.error() ? errorText(grants.error()) : ''} />
        <ErrorAlert title="Nothing was changed" message={error()} />
        <Show when={grantable().length > 0 && !grants.error()}>
          <void-toolbar aria-label="Grant role">
            <Choice
              label="Role"
              value={role()}
              helper={
                holder().kind === 'team' ? 'Granting a role to a team lets anyone who can add members to that team hand out the role.' : undefined
              }
              groups={[{ options: [{ value: '', label: '—' }, ...grantable().map((r) => ({ value: r.ID, label: r.Name }))] }]}
              onChange={setRole}
            />
            <void-button variant="filled" disabled={busy() || !role()} ref={on('void-button', { 'void-click': () => void grant() })}>
              Grant role
            </void-button>
          </void-toolbar>
        </Show>
        <Show
          when={shown().length > 0}
          fallback={
            <Show when={!grants.error()}>
              <p data-void-type="caption">{grants.loading() ? 'Loading role grants...' : 'No role grants.'}</p>
            </Show>
          }
        >
          <void-rows>
            <For each={shown()}>
              {(r) => (
                <void-row data-grant={r.ID}>
                  <void-row-text>
                    <span>{r.Name}</span>
                    <span data-void-type="caption">{r.ID}</span>
                  </void-row-text>
                  <Show when={mayChange(r, holder())}>
                    <void-button
                      size="sm"
                      variant="outline"
                      aria-label={`Revoke grant ${r.Name}`}
                      ref={on('void-button', { 'void-click': () => setRevoking({ holder: holder(), role: r }) })}
                    >
                      Revoke grant
                    </void-button>
                  </Show>
                </void-row>
              )}
            </For>
          </void-rows>
        </Show>
      </Show>
      <Show when={revoking()} keyed>
        {(g) => (
          <ConfirmDialog
            title="Revoke grant"
            description={`${g.role.Name}: ${holderName(g.holder)}`}
            action="Revoke grant"
            onConfirm={() => revoke(g)}
            onClose={() => setRevoking(undefined)}
          />
        )}
      </Show>
    </void-section>
  );
}
