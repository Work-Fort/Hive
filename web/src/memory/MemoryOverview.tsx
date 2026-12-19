import { For, Show } from 'solid-js';
import { on } from '../events';
import type { MemoryCounts, MemoryLevelCount, MemoryLevelName } from '../api';
import { ErrorAlert } from '../profiles/shared';
import { plural } from '../ui';
import { LEVEL_NAMES } from './MemoryList';
import { MEMORY_LEVELS, levelCount, total } from './counts';

/** What grants reading every owner of a level (see internal/daemon/authz.go); members also read their own team. */
const READS_ALL: Record<MemoryLevelName, string> = {
  org: 'memory:read',
  team: 'team:read',
  project: 'team:read',
  agent: 'memory:read',
};

interface OwnerRow {
  level: MemoryLevelName;
  id: string;
  name: string;
  always: number;
  reference: number;
}

/** How many memory documents each level and each owner holds. */
export function MemoryOverview(props: {
  counts?: MemoryCounts;
  error: string;
  /** The name of a team, project or agent. */
  ownerName: (level: MemoryLevelName, id: string) => string;
  onOpen: (level: MemoryLevelName, ownerID: string) => void;
  /** Where the role documents are. */
  rolesHref: string;
  onShowRoles: () => void;
}) {
  /** Owners with documents: by level, most documents first. */
  const owners = (): OwnerRow[] =>
    MEMORY_LEVELS.flatMap((level) =>
      (levelCount(props.counts, level)?.owners ?? [])
        .filter((o) => total(o) > 0)
        .map((o) => ({ ...o, level, name: props.ownerName(level, o.id) }))
        .sort((a, b) => total(b) - total(a) || a.name.localeCompare(b.name)),
    );

  const figure = (level: MemoryLevelName) => {
    const count = () => levelCount(props.counts, level);
    const holders = (l: MemoryLevelCount) => l.owners.filter((o) => total(o) > 0).length;
    const needs = () => <span data-void-type="code">{READS_ALL[level]}</span>;
    return (
      <void-figure data-level={level} data-access={count()?.access}>
        <span data-void-type="label">{LEVEL_NAMES[level]}</span>
        <Show
          when={count() && count()!.access !== 'none'}
          fallback={
            <>
              <span data-void-type="value">—</span>
              <span data-void-type="caption">
                <Show when={count()} fallback={props.error ? 'Unavailable' : 'Loading...'}>
                  Not permitted: needs {needs()}
                </Show>
              </span>
            </>
          }
        >
          <span data-void-type="value">
            {total(count())} <span data-void-type="unit">{total(count()) === 1 ? 'doc' : 'docs'}</span>
          </span>
          <span data-void-type="caption">
            {count()!.always} always · {count()!.reference} reference
            {level !== 'org' && holders(count()!) > 0 ? ` · in ${plural(holders(count()!), level)}` : ''}
            <Show when={count()!.access === 'some'}>
              <br />
              Only what you may read: all needs {needs()}
            </Show>
          </span>
        </Show>
      </void-figure>
    );
  };

  return (
    <void-section aria-label="Memory overview">
      <void-section-head>
        <h2>Overview</h2>
        <p>
          Always documents are in every agent start; reference documents are fetched on demand. Rules for a role are not
          memory: they live in the role's documents, under{' '}
          <a
            href={props.rolesHref}
            onClick={(ev) => {
              ev.preventDefault();
              props.onShowRoles();
            }}
          >
            Roles & Prompts
          </a>
          .
        </p>
      </void-section-head>
      <ErrorAlert title="Counts could not be loaded" message={props.error} />
      <void-figures columns="4" aria-label="Documents per level">
        <For each={MEMORY_LEVELS}>{figure}</For>
      </void-figures>
      <Show when={owners().length > 0}>
        <void-collapsible>
          <void-collapsible-trigger>Documents per owner ({owners().length})</void-collapsible-trigger>
          <void-collapsible-content>
            <void-table stack="40rem" hoverable aria-label="Documents per owner">
              <table>
                <thead>
                  <tr>
                    <th data-stack="title">Owner</th>
                    <th>Level</th>
                    <th data-align="end">Always</th>
                    <th data-align="end">Reference</th>
                    <th data-align="end">Total</th>
                    <th data-stack="actions">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  <For each={owners()}>
                    {(o) => (
                      <tr
                        data-owner-id={o.id}
                        data-inspectable=""
                        onClick={(ev) => {
                          if ((ev.target as Element).closest('void-button')) return;
                          props.onOpen(o.level, o.id);
                        }}
                      >
                        <td>
                          <strong>{o.name}</strong>
                        </td>
                        <td>{LEVEL_NAMES[o.level]}</td>
                        <td data-align="end">{String(o.always)}</td>
                        <td data-align="end">{String(o.reference)}</td>
                        <td data-align="end">{String(total(o))}</td>
                        <td>
                          <void-button
                            variant="ghost"
                            size="sm"
                            aria-label={`Open memory of ${o.name}`}
                            ref={on('void-button', { 'void-click': () => props.onOpen(o.level, o.id) })}
                          >
                            Open
                          </void-button>
                        </td>
                      </tr>
                    )}
                  </For>
                </tbody>
              </table>
            </void-table>
          </void-collapsible-content>
        </void-collapsible>
      </Show>
    </void-section>
  );
}
