import type { HiveClient, Role, RoleLock, Team } from '../api';

export const LOCK_HELP =
  'Locked: only people or agents with the permission to lock roles can edit it.';
export const EXEMPT_HELP =
  "An unlocked role is exempt from its team's lock. A role with an owner can only be the parent of roles with the same owner.";

export const LOCK_LABELS: Record<RoleLock, string> = {
  inherit: 'Follow the team',
  locked: 'Locked',
  unlocked: 'Unlocked',
};

export const lockOf = (r: Role): RoleLock => r.lock ?? 'inherit';

export const teamName = (teams: Team[], id?: string) =>
  id ? (teams.find((t) => t.ID === id)?.Name ?? id) : '';

/** What the user may do with a role. A check that fails counts as not allowed. */
export interface RoleAccess {
  write: boolean;
  lock: boolean;
}

export async function roleAccess(client: HiveClient, role: Role): Promise<RoleAccess> {
  const team = role.owner_team_id || undefined;
  const ask = (cap: string) => client.can(cap, team).catch(() => false);
  const [write, lock] = await Promise.all([ask('role:write'), ask('role:lock')]);
  return { write, lock };
}

/** Why the user cannot edit the role, or '' when they can. */
export function whyReadOnly(role: Role, access: RoleAccess | undefined, teams: Team[]): string {
  if (!access) return '';
  if (role.builtin) return 'This role ships inside Teams. Create a child role to change it.';
  const where = role.owner_team_id ? ` for ${teamName(teams, role.owner_team_id)}` : '';
  if (!access.write) return `You don't have permission to edit roles${where} (role:write).`;
  if (role.locked && !access.lock) return `This role is locked (${role.locked_reason || 'by its settings'}), and you don't have permission to edit locked roles${where} (role:lock).`;
  return '';
}

export const lockSummary = (r: Role) =>
  r.locked ? 'Locked' : lockOf(r) === 'inherit' ? 'Open' : LOCK_LABELS[lockOf(r)];

/** A role and its ancestors, root first. A cycle or unknown parent ends the chain. */
export function roleChain(roles: Role[], id: string): Role[] {
  const byID = new Map(roles.map((r) => [r.ID, r]));
  const chain: Role[] = [];
  const seen = new Set<string>();
  for (let r = byID.get(id); r && !seen.has(r.ID); r = r.ParentID ? byID.get(r.ParentID) : undefined) {
    seen.add(r.ID);
    chain.unshift(r);
  }
  return chain;
}

/** Whether the user holds a capability on a team, or on all teams without one. */
export type Can = (capability: string, teamID?: string) => boolean;

/** The rights that changing, granting and revoking the role all take. */
export const mayWriteRole = (r: Role, can: Can) =>
  can('role:write', r.owner_team_id ?? '') && (!r.locked || can('role:lock', r.owner_team_id ?? ''));
