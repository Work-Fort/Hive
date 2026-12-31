import { createSignal, untrack } from 'solid-js';
import { toast } from '@voidable/ui';
import type { HiveClient, Role, RoleLock, Team } from '../api';
import { Choice, ErrorAlert, FormDrawer, Text } from '../profiles/shared';
import { errorText } from '../profiles/store';
import { LOCK_LABELS, Can, roleChain } from './access';

/** Creates a role, or changes the name and parent of one. The drawer of a role changes its team and lock. */
export function RoleEditor(props: {
  client: HiveClient;
  roles: Role[];
  teams: Team[];
  can: Can;
  /** The role to edit; without one, a role is created. */
  role?: Role;
  onSaved: () => void;
  onClose: () => void;
}) {
  const editing = props.role;
  /** A role of a team with locked roles starts locked, so creating one there needs role:lock too. */
  const owners = () => [
    ...(props.can('role:write') ? [{ value: '', label: 'No owner' }] : []),
    ...props.teams
      .filter((t) => props.can('role:write', t.ID) && (!t.roles_locked || props.can('role:lock', t.ID)))
      .map((t) => ({ value: t.ID, label: t.Name })),
  ];
  const [name, setName] = createSignal(editing?.Name ?? '');
  const [parent, setParent] = createSignal(editing?.ParentID ?? '');
  const [owner, setOwner] = createSignal(editing ? (editing.owner_team_id ?? '') : untrack(() => owners()[0]?.value ?? ''));
  const [lock, setLock] = createSignal<RoleLock>('inherit');
  const [submitted, setSubmitted] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal('');

  /** Not the role itself or its descendants; a role with an owner only passes on to roles of that owner. */
  const mayBeParent = (r: Role, ownerID: string) =>
    (!r.owner_team_id || r.owner_team_id === ownerID) && !(editing && roleChain(props.roles, r.ID).some((x) => x.ID === editing.ID));
  const parents = () =>
    props.roles
      .filter((r) => r.ID === editing?.ParentID || mayBeParent(r, owner()))
      .sort((a, b) => a.Name.localeCompare(b.Name))
      .map((r) => ({ value: r.ID, label: r.Name }));
  const unchanged = () => !!editing && name().trim() === editing.Name && parent() === (editing.ParentID ?? '');

  const save = async () => {
    setSubmitted(true);
    setFailure('');
    const n = name().trim();
    if (!n) return;
    setBusy(true);
    try {
      if (editing) await props.client.updateRole(editing.ID, { name: n, parent_id: parent() });
      else
        await props.client.createRole({
          name: n,
          ...(parent() ? { parent_id: parent() } : {}),
          ...(owner() ? { owner_team_id: owner() } : {}),
          ...(lock() !== 'inherit' ? { lock: lock() } : {}),
        });
      toast({ color: 'success', description: `${n} saved.` });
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
      title={editing ? 'Edit role' : 'New role'}
      busy={busy()}
      submitLabel={editing ? 'Save' : 'Create role'}
      submitDisabled={unchanged()}
      onSubmit={() => void save()}
      onClose={props.onClose}
    >
      <ErrorAlert title="Not saved" message={failure()} />
      <Text label="Name" required value={name()} error={submitted() && !name().trim() ? 'Enter a name.' : ''} onChange={setName} />
      {editing ? null : (
        <Choice
          label="Team"
          value={owner()}
          groups={[{ options: owners() }]}
          onChange={(v) => {
            setOwner(v);
            const p = props.roles.find((r) => r.ID === parent());
            if (p && !mayBeParent(p, v)) setParent('');
            if (!props.can('role:lock', v)) setLock('inherit');
          }}
        />
      )}
      <Choice
        label="Inherits from"
        value={parent()}
        groups={[{ options: [{ value: '', label: '—' }, ...parents()] }]}
        onChange={setParent}
      />
      {editing ? null : (
        <Choice
          label="Lock"
          value={lock()}
          disabled={!props.can('role:lock', owner())}
          groups={[{ options: (Object.keys(LOCK_LABELS) as RoleLock[]).map((k) => ({ value: k, label: LOCK_LABELS[k] })) }]}
          onChange={(v) => setLock(v as RoleLock)}
        />
      )}
    </FormDrawer>
  );
}
