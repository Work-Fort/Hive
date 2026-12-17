import { onCleanup } from 'solid-js';
import type { VoidElementEvents, VoidElementTagNameMap } from '@voidable/ui/types/elements';

type VoidTag = keyof VoidElementTagNameMap;

/** The handlers of the void-* events that an element of `T` dispatches. */
export type VoidHandlers<T extends VoidTag> = {
  [K in keyof VoidElementEvents[T] & string]?: (ev: VoidElementEvents[T][K]) => void;
};

/**
 * A ref that listens to the void-* events of one element, until the owning
 * component or list item goes away. Solid 2 has no `on:` namespace:
 *
 *   <void-button ref={on('void-button', { 'void-click': () => save() })}>
 *
 * Handlers run on each event, so they may read props and signals.
 */
export function on<T extends VoidTag>(_tag: T, handlers: VoidHandlers<T>): (el: VoidElementTagNameMap[T]) => void {
  const listeners = Object.entries(handlers).map(
    ([type, handler]) => [type, (ev: Event) => (handler as (ev: Event) => void)(ev)] as const,
  );
  let target: Element | undefined;
  onCleanup(() => {
    for (const [type, listener] of listeners) target?.removeEventListener(type, listener);
    target = undefined;
  });
  return (el) => {
    target = el;
    for (const [type, listener] of listeners) el.addEventListener(type, listener);
  };
}
