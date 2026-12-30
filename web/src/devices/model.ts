import type { DeviceGrant, DirectoryPrincipal, DirectoryTeam } from '../api';

/** Someone a device can be shared with: an agent or a team. */
export interface Grantee {
  kind: 'agent' | 'team';
  id: string;
  name: string;
  /** The slug of a team, which may differ from its name. */
  slug?: string;
}

/** The most matches a search shows; a longer search text narrows them. */
export const MAX_MATCHES = 20;

export const granteeKey = (g: { kind: string; id: string }) => `${g.kind}:${g.id}`;

/** Every agent, then every team, of the two directories. */
export function granteesOf(principals: DirectoryPrincipal[], teams: DirectoryTeam[]): Grantee[] {
  return [
    ...principals
      .filter((p) => p.kind === 'agent')
      .map((p): Grantee => ({ kind: 'agent', id: p.principal, name: p.display_name || p.principal })),
    ...teams.map((t): Grantee => ({ kind: 'team', id: t.id, name: t.display_name || t.slug || t.id, slug: t.slug })),
  ];
}

/** The grantee of a saved grant; its ID stands in for a name that may not be read. */
export function granteeOf(grant: Pick<DeviceGrant, 'kind' | 'id'>, known: Map<string, Grantee>): Grantee {
  return known.get(granteeKey(grant)) ?? { kind: grant.kind, id: grant.id, name: grant.id };
}

/**
 * The grantees whose name, ID or slug contains `query`, without the `chosen` ones:
 * exact matches first, then those that start with it, at most MAX_MATCHES.
 */
export function searchGrantees(all: Grantee[], query: string, chosen: Grantee[]): Grantee[] {
  const q = query.trim().toLowerCase();
  if (!q) return [];
  const taken = new Set(chosen.map(granteeKey));
  const ranks: Grantee[][] = [[], [], []];
  for (const g of all) {
    if (taken.has(granteeKey(g))) continue;
    const texts = [g.name, g.id, g.slug ?? ''].map((t) => t.toLowerCase());
    if (texts.includes(q)) ranks[0].push(g);
    else if (texts.some((t) => t.startsWith(q))) ranks[1].push(g);
    else if (texts.some((t) => t.includes(q))) ranks[2].push(g);
  }
  return ranks.flat().slice(0, MAX_MATCHES);
}

/** `saved` with the grantees of `added` that it does not hold yet. */
export function mergeGrants(saved: Pick<DeviceGrant, 'kind' | 'id'>[], added: Grantee[]): Pick<DeviceGrant, 'kind' | 'id'>[] {
  const held = new Set(saved.map(granteeKey));
  return [...saved, ...added.filter((g) => !held.has(granteeKey(g)))].map(({ kind, id }) => ({ kind, id }));
}
