// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { createSignal, flush } from 'solid-js';
import { render } from '@solidjs/web';
import '@voidable/ui';
import { Text } from './shared';

describe('field helper', () => {
  let dispose: (() => void) | undefined;
  afterEach(() => {
    dispose?.();
    document.body.innerHTML = '';
  });

  it('describes the control, follows its text, and gives way to an error', async () => {
    const [helper, setHelper] = createSignal<string | undefined>(undefined);
    const [error, setError] = createSignal('');
    const el = document.body.appendChild(document.createElement('div'));
    dispose = render(() => <Text label="Name" value="" helper={helper()} error={error()} onChange={() => {}} />, el);
    const parts = () => [...el.querySelectorAll('void-field-helper')];
    const described = () => (el.querySelector('input')?.getAttribute('aria-describedby') ?? '').split(' ');

    await vi.waitFor(() => expect(el.querySelector('input')).not.toBeNull());
    expect(parts()).toHaveLength(0);

    setHelper('First.');
    flush();
    await vi.waitFor(() => expect(described()).toContain(parts()[0]?.id));
    expect(parts().map((p) => p.textContent)).toEqual(['First.']);
    // After the control, not inside it.
    expect(el.querySelector('.void-field-control void-field-helper')).toBeNull();

    setHelper('Second.');
    flush();
    expect(parts().map((p) => p.textContent)).toEqual(['Second.']);

    setError('Required.');
    flush();
    await vi.waitFor(() => expect(parts()[0].hasAttribute('hidden')).toBe(true));
    setError('');
    flush();
    await vi.waitFor(() => expect(parts()[0].hasAttribute('hidden')).toBe(false));

    setHelper(undefined);
    flush();
    expect(parts()).toHaveLength(0);
  });
});
