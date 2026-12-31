import type { HiveClient } from './api';
import { mapLimit } from './profiles/model';
import { createReload } from './reactive';

/**
 * What the signed-in user may do: `has(capability, teamID)`, where an empty
 * team asks for the capability on all teams. A check that failed, or has not
 * answered yet, counts as not allowed. Hive checks every write again.
 */
export function createRights(deps: () => { client: HiveClient; teams: string[]; refresh: number }, capabilities: string[]) {
  const rights = createReload(
    deps,
    async () => {
      const { client, teams } = deps();
      const out = new Set<string>();
      const ask = async (cap: string, team: string) => {
        if (await client.can(cap, team || undefined).catch(() => false)) out.add(`${cap} ${team}`);
      };
      await Promise.all(capabilities.map((cap) => ask(cap, '')));
      // A capability held on all teams needs no question per team.
      const open = [...new Set(teams)].flatMap((t) => (t ? capabilities.filter((cap) => !out.has(`${cap} `)).map((cap) => [cap, t] as const) : []));
      await mapLimit(open, 6, ([cap, t]) => ask(cap, t));
      return out;
    },
    new Set<string>(),
  );
  return (capability: string, teamID = '') => rights.value().has(`${capability} `) || rights.value().has(`${capability} ${teamID}`);
}
