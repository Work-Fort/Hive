import { For, createMemo, createSignal } from 'solid-js';
import type { DirectoryPrincipal } from './api';
import { on } from './events';
import { FieldHelper } from './profiles/shared';

export interface PickerOption {
  value: string;
  label: string;
}

/** The most options listed at once; a longer search text narrows them. */
export const MAX_OPTIONS = 20;

/** The options whose label or value contains the text: exact matches first, then those that start with it. */
export function searchOptions(options: PickerOption[], text: string): PickerOption[] {
  const q = text.trim().toLowerCase();
  if (!q) return [];
  const ranks: PickerOption[][] = [[], [], []];
  for (const o of options) {
    const texts = [o.label.toLowerCase(), o.value.toLowerCase()];
    if (texts.includes(q)) ranks[0].push(o);
    else if (texts.some((t) => t.startsWith(q))) ranks[1].push(o);
    else if (texts.some((t) => t.includes(q))) ranks[2].push(o);
  }
  return ranks.flat().slice(0, MAX_OPTIONS);
}

/** Name and ID of a directory entry, so that people of the same name can be told apart. */
export const principalOption = (p: DirectoryPrincipal): PickerOption => {
  const name = p.display_name || p.username;
  return { value: p.principal, label: name && name !== p.principal ? `${name} (${p.principal})` : p.principal };
};

/**
 * Searches a long list of agents or people. An ID that is not listed can be
 * typed, since the directory shows only those the user may see.
 */
export function Picker(props: {
  label: string;
  value: string;
  options: PickerOption[];
  onChange: (value: string) => void;
  helper?: string;
  error?: string;
  required?: boolean;
}) {
  const [text, setText] = createSignal('');
  const matches = createMemo(() => searchOptions(props.options, text()));
  return (
    <void-field label={props.label} error={props.error ?? ''} required={!!props.required}>
      <void-combobox
        manual
        allow-custom
        value={props.value}
        ref={on('void-combobox', {
          'void-input': (ev) => setText(ev.detail.value),
          'void-change': (ev) => props.onChange(ev.detail.value.trim()),
        })}
      >
        <void-combobox-content>
          <For each={matches()}>{(o) => <void-option value={o.value}>{o.label}</void-option>}</For>
        </void-combobox-content>
      </void-combobox>
      <FieldHelper text={props.helper} />
    </void-field>
  );
}
