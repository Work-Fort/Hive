import { APIError, type BasePrompt, type HiveClient, type Team } from '../api';
import type { SaveProblem } from '../memory/conflict';
import type { Version } from '../memory/merge';

/** The parts of a base prompt that its editor changes. */
export type PromptValues = Pick<
  BasePrompt,
  'name' | 'provider_pattern' | 'runtime_pattern' | 'model_pattern' | 'priority' | 'enabled' | 'content'
> & { team_id: string };

export const valuesOf = (p: BasePrompt): PromptValues => ({
  name: p.name,
  provider_pattern: p.provider_pattern ?? '',
  runtime_pattern: p.runtime_pattern ?? '',
  model_pattern: p.model_pattern ?? '',
  priority: p.priority,
  enabled: p.enabled,
  content: p.content,
  team_id: p.team_id ?? '',
});

/** A base prompt for the merge, its fields named as in the editor. */
export function promptVersion(p: PromptValues, teams: Team[]): Version {
  const scope = p.team_id ? (teams.find((t) => t.ID === p.team_id)?.Name ?? p.team_id) : 'Global';
  return {
    title: p.name,
    content: p.content,
    load: 'always',
    fields: [
      { name: 'Name', value: p.name },
      { name: 'Scope', value: p.team_id, text: scope },
      { name: 'Provider pattern', value: p.provider_pattern },
      { name: 'Runtime pattern', value: p.runtime_pattern },
      { name: 'Model pattern', value: p.model_pattern },
      { name: 'Priority', value: String(p.priority) },
      { name: 'Enabled', value: p.enabled ? 'yes' : 'no' },
    ],
  };
}

/** The reverse of promptVersion. */
export function promptValues(v: Version): PromptValues {
  const field = (name: string) => v.fields?.find((f) => f.name === name)?.value ?? '';
  return {
    name: field('Name'),
    provider_pattern: field('Provider pattern'),
    runtime_pattern: field('Runtime pattern'),
    model_pattern: field('Model pattern'),
    priority: Number(field('Priority')),
    enabled: field('Enabled') === 'yes',
    content: v.content,
    team_id: field('Scope'),
  };
}

export type PromptProblem = SaveProblem<{ Title: string; Content: string; prompt: BasePrompt }>;

/** Hive answers 403 for a missing prompt when the caller only manages a team. */
const isHidden = (err: unknown) => err instanceof APIError && (err.status === 404 || err.status === 403);

/**
 * What a refused write of base prompt `id` means; undefined for any other
 * error, which is shown as it is. Base prompts have no history, so a deleted
 * one looks like one that may no longer be read.
 */
export async function promptProblem(client: HiveClient, id: string, err: unknown): Promise<PromptProblem | undefined> {
  const conflict = err instanceof APIError ? err.conflict : undefined;
  if (!conflict && !isHidden(err)) return undefined;
  try {
    const prompt = await client.getBasePrompt(id);
    // It is still there, so the refusal is about something else, such as the chosen team.
    if (!conflict) return undefined;
    return {
      kind: 'changed',
      theirs: { Title: prompt.name, Content: prompt.content, prompt },
      by: prompt.updated_by || conflict.updatedBy,
      at: prompt.updated_at,
    };
  } catch (e) {
    if (isHidden(e)) return { kind: 'unavailable' };
    throw e;
  }
}
