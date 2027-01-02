import { For, Show, createEffect, createSignal, untrack } from 'solid-js';
import { on } from './events';
import { renderMarkdown } from './markdown';

/**
 * Rules the theme has no attribute for, written only with its tokens so that
 * Hive follows the host's skin and colour scheme. Nothing here overrides a
 * root token.
 */
export const HIVE_CSS = `
[data-hive-app] void-table tbody tr[aria-current="true"] { background: var(--void-table-item-surface-selected, var(--void-item-surface-selected)); }
[data-hive-app] void-table tbody tr[aria-current="true"] > :first-child { box-shadow: inset var(--void-item-border-width-selected) 0 0 var(--void-item-border-selected); }
[data-hive-app] void-table tbody tr[data-inspectable] { cursor: pointer; }
/* The open section keeps the text colour of a selected item; only its icon takes the accent. */
[data-hive-app] void-sidebar void-nav-links > a[aria-current="page"] > svg { color: var(--void-item-icon-ink-selected, var(--void-color-accent)); }
/* Browsers read align="end" of the popover as text alignment too. */
[data-hive-app] void-popover-content { text-align: start; }
/* The bar of a pause or emergency stop: icon, text, and Resume at the end. */
[data-hive-app] void-alert[data-fleet-pause] { display: grid; grid-template-columns: minmax(0, 1fr) auto; align-items: center; column-gap: var(--void-space-4); padding-inline-start: calc(var(--void-container-padding) + 1.5rem + var(--void-space-4)); }
[data-hive-app] void-alert[data-fleet-pause] > void-alert-title > svg { position: absolute; inset-block: 0; inset-inline-start: var(--void-container-padding); margin-block: auto; }
[data-hive-app] void-alert[data-fleet-pause="stop"] > void-alert-title > svg { color: var(--void-color-error); }
[data-hive-app] void-alert[data-fleet-pause] > :is(void-alert-title, void-alert-description) { grid-column: 1; }
[data-hive-app] void-alert[data-fleet-pause] void-alert-description { color: var(--void-color-text-secondary); }
[data-hive-app] void-alert[data-fleet-pause] > void-alert-actions { grid-area: 1 / 2 / span 2; margin-top: 0; }
/* The description of the Agents page uses the width beside the buttons. */
[data-hive-app] void-page-head[data-agents-head] > p { max-width: none; }
[data-hive-app] void-page-head > void-actions[data-fleet-actions] { align-self: center; }
/* Starts under the word of the void-state above it, not under its dot. */
[data-hive-app] [data-state-caption] { padding-inline-start: calc(.5rem + var(--void-gap-tight)); }
[data-hive-app] [data-pause-caption="stop"] { color: var(--void-color-error); }
[data-hive-app] [data-stop-warning] { display: flex; align-items: flex-start; gap: var(--void-space-3); }
[data-hive-app] [data-stop-warning] > svg { flex: none; color: var(--void-color-warning); }
[data-hive-app] [data-stop-warning] > p { margin: 0; }
/* The window for a document that changed while someone was writing. Its text scrolls behind the buttons. */
[data-hive-app] void-dialog[data-conflict="changed"] > void-dialog-actions { border-top: var(--void-rule-head); padding-top: var(--void-space-4); }
[data-hive-app] [data-conflict-others] { display: flex; align-items: center; justify-content: space-between; gap: var(--void-space-4); }
[data-hive-app] [data-conflict-others] > p { margin: 0; }
[data-hive-app] :is([data-conflict-choice] .void-radio-group-options, [data-conflict-texts]) { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: var(--void-space-4); }
[data-hive-app] [data-conflict-choice] + void-stack { border-top: 1px solid var(--void-color-border); padding-top: var(--void-space-4); }
[data-hive-app] [data-conflict-side] void-radio { font-weight: 600; }
[data-hive-app] [data-conflict-side] { display: flex; flex-direction: column; border: 1px solid var(--void-color-border); border-radius: var(--void-radius-lg); padding: var(--void-space-4); }
[data-hive-app] [data-conflict-choice] [data-conflict-side] { cursor: pointer; }
[data-hive-app] [data-conflict-side][data-picked] { border-color: var(--void-color-accent); box-shadow: inset 0 0 0 1px var(--void-color-accent); }
[data-hive-app] [data-conflict-text] { margin: var(--void-space-2) 0 0; white-space: pre-wrap; overflow-wrap: anywhere; max-height: 16rem; overflow-y: auto; }
[data-hive-app] [data-conflict-text] mark { background: color-mix(in srgb, var(--void-color-accent) 24%, transparent); color: inherit; border-radius: var(--void-radius-sm); }
/* The eight avatar colours of Voidable 0.95, for a theme that does not have them yet. */
[data-hive-app] void-avatar[data-void-color] { color: var(--void-color-text-on-avatar, var(--void-white)); }
[data-hive-app] void-avatar[data-void-color="1"] { background: var(--void-color-avatar-1, #aa1c1c); }
[data-hive-app] void-avatar[data-void-color="2"] { background: var(--void-color-avatar-2, var(--void-orange-700)); }
[data-hive-app] void-avatar[data-void-color="3"] { background: var(--void-color-avatar-3, #a16207); }
[data-hive-app] void-avatar[data-void-color="4"] { background: var(--void-color-avatar-4, var(--void-green-700)); }
[data-hive-app] void-avatar[data-void-color="5"] { background: var(--void-color-avatar-5, #0f766e); }
[data-hive-app] void-avatar[data-void-color="6"] { background: var(--void-color-avatar-6, var(--void-blue-700)); }
[data-hive-app] void-avatar[data-void-color="7"] { background: var(--void-color-avatar-7, var(--void-purple-700)); }
[data-hive-app] void-avatar[data-void-color="8"] { background: var(--void-color-avatar-8, var(--void-pink-600)); }
@media (max-width: 48rem) {
  [data-hive-app] :is([data-conflict-choice] .void-radio-group-options, [data-conflict-texts]) { grid-template-columns: minmax(0, 1fr); }
  [data-hive-app] void-dialog[data-conflict] > void-dialog-actions { display: flex; flex-direction: column-reverse; align-items: stretch; }
  [data-hive-app] :is(void-dialog[data-conflict] > void-dialog-actions, [data-conflict-others]) > void-button { --void-button-height: 2.75rem; }
  /* 44px to touch; the margin keeps the x where it was. */
  [data-hive-app] void-dialog[data-conflict]::part(close) { width: 2.75rem; height: 2.75rem; margin-block-start: -.625rem; margin-inline-end: -.625rem; }
  [data-hive-app] void-actions[data-fleet-actions] { display: flex; flex-wrap: nowrap; grid-column: 1 / -1; grid-row: auto; margin-top: var(--void-gap-inside); }
  [data-hive-app] void-actions[data-fleet-actions] > void-button { flex: 1 1 0; --void-button-height: 2.75rem; --void-button-padding: var(--void-space-2); }
  [data-hive-app] void-alert[data-fleet-pause] { grid-template-columns: minmax(0, 1fr); padding-inline-start: var(--void-container-padding); }
  [data-hive-app] void-alert[data-fleet-pause] > void-alert-title { display: flex; align-items: center; gap: var(--void-space-2); }
  [data-hive-app] void-alert[data-fleet-pause] > void-alert-title > svg { position: static; flex: none; margin: 0; }
  [data-hive-app] void-alert[data-fleet-pause] > void-alert-actions { grid-area: auto; margin-top: var(--void-space-3); }
  [data-hive-app] void-alert[data-fleet-pause] > void-alert-actions > void-button { flex: 1 1 100%; --void-button-height: 2.75rem; }
}
`;

/** Markdown rendered safely (escaped first) inside <void-prose>. */
export function Markdown(props: { source: string; compact?: boolean }) {
  let el: HTMLElement | undefined;
  createEffect(
    () => renderMarkdown(props.source),
    (html) => {
      if (el) el.innerHTML = html;
    },
  );
  return (
    <void-prose
      width="full"
      compact={!!props.compact}
      ref={(e: HTMLElement) => {
        el = e;
        e.innerHTML = untrack(() => renderMarkdown(props.source));
      }}
    />
  );
}

/** Raw Markdown in a copyable code block. */
export function SourceCode(props: { source: string; title?: string }) {
  return (
    <void-code wrap>
      <Show when={props.title}>
        <void-code-title>{props.title}</void-code-title>
      </Show>
      <void-code-copy>
        <button type="button" />
      </void-code-copy>
      <pre>
        <code>{props.source}</code>
      </pre>
    </void-code>
  );
}

/** A document's Markdown, rendered or as source. */
export function DocumentBody(props: { source: string; label: string }) {
  const [mode, setMode] = createSignal<'rendered' | 'source'>('rendered');
  return (
    <void-stack gap="inside">
      <void-segmented-control
        size="sm"
        aria-label={`Show ${props.label} as`}
        value={mode()}
        ref={on('void-segmented-control', { 'void-change': (ev) => setMode(ev.detail.value as 'rendered' | 'source') })}
      >
        <void-segmented-control-item value="rendered">Rendered</void-segmented-control-item>
        <void-segmented-control-item value="source">Source</void-segmented-control-item>
      </void-segmented-control>
      <Show when={mode() === 'rendered'} fallback={<SourceCode source={props.source} title="Markdown" />}>
        <Show when={props.source.trim()} fallback={<p data-void-type="caption">Empty document.</p>}>
          <Markdown source={props.source} />
        </Show>
      </Show>
    </void-stack>
  );
}

export interface MenuItem {
  value: string;
  label: string;
  disabled?: boolean;
  destructive?: boolean;
  /** Drawn after a separator. */
  separated?: boolean;
}

/** The three horizontal dots every WorkFort app puts on its overflow menus. */
function DotsIcon() {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
      <circle cx="5" cy="12" r="2" />
      <circle cx="12" cy="12" r="2" />
      <circle cx="19" cy="12" r="2" />
    </svg>
  );
}

/** Secondary row actions behind one button. */
export function RowMenu(props: { label: string; items: MenuItem[]; onSelect: (value: string) => void }) {
  return (
    <Show when={props.items.length > 0}>
      <void-dropdown-menu align="end" ref={on('void-dropdown-menu', { 'void-select': (ev) => props.onSelect(ev.detail.value) })}>
        <void-dropdown-menu-trigger>
          <void-button variant="outline" size="sm" aria-label={props.label}>
            <DotsIcon />
          </void-button>
        </void-dropdown-menu-trigger>
        <void-dropdown-menu-content>
          <For each={props.items}>
            {(item) => (
              <>
                <Show when={item.separated}>
                  <void-dropdown-menu-separator />
                </Show>
                <void-dropdown-menu-item value={item.value} disabled={!!item.disabled} destructive={!!item.destructive}>
                  {item.label}
                </void-dropdown-menu-item>
              </>
            )}
          </For>
        </void-dropdown-menu-content>
      </void-dropdown-menu>
    </Show>
  );
}

/** "1 agent", "3 agents". */
export const plural = (n: number, noun: string, many = `${noun}s`) => `${n.toLocaleString('en-US')} ${n === 1 ? noun : many}`;
