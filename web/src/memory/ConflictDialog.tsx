import { For, Show, createMemo, createSignal } from 'solid-js';
import { on } from '../events';
import { diffLines, versionLines } from '../history/diff';
import { DiffView } from '../history/shared';
import { ErrorAlert, formatTime } from '../profiles/shared';
import { plural } from '../ui';
import { type SaveProblem, timeAgo } from './conflict';
import { type Conflict, type Merge, type Side, type Version, changedWords } from './merge';

const initials = (name: string) =>
  name
    .split(/[^\p{L}\p{N}]+/u)
    .filter(Boolean)
    .slice(0, 2)
    .map((w) => w[0].toUpperCase())
    .join('') || '?';

/**
 * The number of the avatar colour for a name, 1 to 8. The same rule as
 * color="auto" of Voidable 0.95, so that a name keeps its colour there.
 */
export function avatarColor(name: string): string {
  let hash = 0x811c9dc5;
  for (const byte of new TextEncoder().encode(name.trim().normalize('NFC').toLowerCase())) hash = Math.imul(hash ^ byte, 0x01000193);
  return String(((hash >>> 0) % 8) + 1);
}

/** Who did it and when. */
function Who(props: { name: string; did: string; at: string; note?: string }) {
  return (
    <void-identity data-conflict-who="">
      <void-avatar
        initials={initials(props.name)}
        alt={props.name}
        aria-hidden="true"
        // Voidable 0.95 picks the colour itself with this, which the types of 0.82 do not know.
        {...({ color: 'auto' } as object)}
        data-void-color={avatarColor(props.name)}
      />
      <void-row-text>
        <span>
          {props.name} {props.did}
        </span>
        <span data-void-type="caption" title={formatTime(props.at)}>
          {[timeAgo(props.at) || formatTime(props.at), props.note].filter(Boolean).join(', ')}
        </span>
      </void-row-text>
    </void-identity>
  );
}

/** One side of a conflict, with the words marked that the other side does not have. */
function ConflictText(props: { text: string; other: string }) {
  return (
    <Show when={props.text} fallback={<p data-conflict-text="" data-void-type="caption">Removed</p>}>
      <p data-conflict-text="">
        <For each={changedWords(props.text, props.other)}>{(w) => (w.changed ? <mark>{w.text}</mark> : w.text)}</For>
      </p>
    </Show>
  );
}

function ConflictChoice(props: { conflict: Conflict; by: string; picked: Side; disabled: boolean; onPick: (side: Side) => void }) {
  return (
    <void-radio-group
      label={`You both changed "${props.conflict.name}". Which one do you want?`}
      value={props.picked}
      disabled={props.disabled}
      data-conflict-choice=""
      ref={on('void-radio-group', { 'void-change': (ev) => props.onPick(ev.detail.value as Side) })}
    >
      <For each={['mine', 'theirs'] as Side[]}>
        {(side) => (
          <div data-conflict-side={side} data-picked={props.picked === side ? '' : undefined} onClick={() => !props.disabled && props.onPick(side)}>
            <void-radio value={side}>{side === 'mine' ? 'Yours' : props.by}</void-radio>
            <ConflictText
              text={side === 'mine' ? props.conflict.mine : props.conflict.theirs}
              other={side === 'mine' ? props.conflict.theirs : props.conflict.mine}
            />
          </div>
        )}
      </For>
    </void-radio-group>
  );
}

/** Their changes that do not touch ours, as they change our text. */
function OtherChanges(props: { merge: Merge; mine: Version }) {
  const [shown, setShown] = createSignal(false);
  const lines = () => {
    const put = props.merge.combine([]);
    const all = (v: Version) =>
      v.fields
        ? [...v.fields.map((f) => `${f.name}: ${f.text ?? f.value}`), ...v.content.split('\n')]
        : [...(put.load === props.mine.load ? [] : [`Load: ${v.load}`]), ...versionLines(v.title, v.content)];
    return diffLines(all(props.mine), all(put));
  };
  const text = () => {
    const n = props.merge.others;
    const other = props.merge.conflicts.length > 0 ? 'other ' : '';
    return n === 1 ? `The ${other}change fits together with yours.` : `The ${n} ${other}changes fit together with yours.`;
  };
  return (
    <void-stack gap="inside">
      <div data-conflict-others="">
        <p>{text()}</p>
        <void-button size="sm" variant="outline" aria-expanded={shown() ? 'true' : 'false'} ref={on('void-button', { 'void-click': () => setShown((v) => !v) })}>
          {`${shown() ? 'Hide' : 'Show'} ${props.merge.others === 1 ? 'it' : 'them'}`}
        </void-button>
      </div>
      <Show when={shown()}>
        <DiffView lines={lines()} label="Changes that fit together with yours" />
      </Show>
    </void-stack>
  );
}

const TITLES: Record<SaveProblem['kind'], string> = {
  changed: 'changed while you were writing',
  deleted: 'was deleted while you were writing',
  unavailable: 'is no longer available',
};

const TEXTS: Record<SaveProblem['kind'], string> = {
  changed: 'Nothing is lost. Your text is still here, and the other version stays in History.',
  deleted: 'Nothing is lost. Your text is still here.',
  unavailable: 'It was deleted, or you can no longer open it. Your text is still here.',
};

/**
 * Asks what to do with a text that could not be saved, because the document
 * was changed or deleted since it was opened. Closing it saves nothing.
 */
export function ConflictDialog(props: {
  /** What the window calls the thing that was not saved. */
  noun?: 'document' | 'prompt';
  problem: SaveProblem<{ Title: string; Content: string }>;
  mine: Version;
  /** Both changes put together; undefined when the text the person started from is unknown. */
  merge?: Merge;
  busy: boolean;
  /** Why the last try failed. */
  failure: string;
  /** Offers to bring a deleted document back. */
  mayRestore: boolean;
  /** Nothing keeps the version that a save replaces. */
  noHistory?: boolean;
  onSaveMine: () => void;
  onSaveCombined: (combined: Version) => void;
  onRestore: () => void;
  /** Left out when it cannot be saved as a new one. */
  onSaveAsNew?: () => void;
  onBack: () => void;
}) {
  const noun = () => props.noun ?? 'document';
  const changed = createMemo(() => (props.problem.kind === 'changed' ? props.problem : undefined));
  const deleted = createMemo(() => (props.problem.kind === 'deleted' ? props.problem : undefined));
  // A new merge starts over with ours: what was picked may be another text now.
  const [picks, setPicks] = createSignal<Side[]>((): Side[] => (props.merge?.conflicts ?? []).map(() => 'mine'));
  const pick = (i: number, side: Side) => setPicks((all) => all.map((s, j) => (j === i ? side : s)));
  const action = (label: string, run: () => void, filled = false) => (
    <void-button variant={filled ? 'filled' : 'outline'} disabled={props.busy} ref={on('void-button', { 'void-click': run })}>
      {label}
    </void-button>
  );

  return (
    <void-dialog
      open
      size="lg"
      data-conflict={props.problem.kind}
      ref={on('void-dialog', { 'void-close': (ev) => (props.busy ? ev.preventDefault() : props.onBack()) })}
    >
      <void-dialog-title>{`This ${noun()} ${TITLES[props.problem.kind]}`}</void-dialog-title>
      <void-dialog-description>{props.noHistory && changed() ? 'Your text is still here. The other version is not kept.' : TEXTS[props.problem.kind]}</void-dialog-description>
      <Show when={props.problem.kind !== 'unavailable' || props.failure}>
        <void-dialog-body>
          <void-stack gap="stack">
            <ErrorAlert title="Not saved" message={props.failure} />
            <Show when={deleted()}>{(d) => <Who name={d().by} did="deleted it" at={d().at} />}</Show>
            <Show when={changed()}>
              {(c) => (
                <>
                  <Who name={c().by} did="changed it" at={c().at} note={props.merge?.changes ? plural(props.merge.changes, 'change') : undefined} />
                  <Show
                    when={props.merge}
                    fallback={
                      <div data-conflict-texts="">
                        <div data-conflict-side="mine">
                          <strong>Yours</strong>
                          <p data-conflict-text="">{versionText(props.mine.title, props.mine.content)}</p>
                        </div>
                        <div data-conflict-side="theirs">
                          <strong>{c().by}</strong>
                          <p data-conflict-text="">{versionText(c().theirs.Title, c().theirs.Content)}</p>
                        </div>
                      </div>
                    }
                  >
                    {(merge) => (
                      <>
                        <For each={merge().conflicts}>
                          {(conflict, i) => (
                            <ConflictChoice conflict={conflict} by={c().by} picked={picks()[i()] ?? 'mine'} disabled={props.busy} onPick={(side) => pick(i(), side)} />
                          )}
                        </For>
                        <Show when={merge().others > 0}>
                          <OtherChanges merge={merge()} mine={props.mine} />
                        </Show>
                      </>
                    )}
                  </Show>
                </>
              )}
            </Show>
          </void-stack>
        </void-dialog-body>
      </Show>
      <void-dialog-actions>
        {action('Back to writing', () => props.onBack())}
        <Show when={changed()}>{action('Save only mine', () => props.onSaveMine(), !props.merge)}</Show>
        <Show when={changed() && props.merge}>{(merge) => action('Save combined', () => props.onSaveCombined(merge().combine(picks())), true)}</Show>
        <Show when={deleted() && props.mayRestore}>{action('Restore with my changes', () => props.onRestore())}</Show>
        <Show when={!changed() && props.onSaveAsNew}>{action(`Save as new ${noun()}`, () => props.onSaveAsNew?.(), true)}</Show>
      </void-dialog-actions>
    </void-dialog>
  );
}

const versionText = (title: string, content: string) => versionLines(title, content).join('\n');
