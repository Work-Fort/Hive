import { For } from 'solid-js';
import { on } from '../events';

/** Rows in grey while a list is read for the first time. */
export function LoadingRows() {
  return (
    <void-stack gap="inside" aria-busy="true">
      <void-skeleton />
      <void-skeleton />
      <void-skeleton />
    </void-stack>
  );
}

/** Picks one or more operations. */
export function OperationChecks(props: { operations: string[]; value: string[]; onChange: (value: string[]) => void }) {
  return (
    <void-checkbox-group label="Operation">
      <For each={props.operations}>
        {(op) => (
          <void-checkbox
            value={op}
            checked={props.value.includes(op)}
            ref={on('void-checkbox', {
              'void-change': (ev) => props.onChange(ev.detail.checked ? [...props.value, op] : props.value.filter((o) => o !== op)),
            })}
          >
            <span data-void-type="code">{op}</span>
          </void-checkbox>
        )}
      </For>
    </void-checkbox-group>
  );
}
