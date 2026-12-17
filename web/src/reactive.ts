import { StoreSetter, createSignal, onSettled } from 'solid-js';

/**
 * Sets one top-level field of a store, the 1.x `setStore(key, value)` form
 * that Solid 2 replaced with draft setters.
 */
export function fieldSetter<T extends object>(set: StoreSetter<T>) {
  return <K extends keyof T>(key: K, value: T[K]) =>
    set((draft) => {
      draft[key] = value;
    });
}

export interface Load<T> {
  /** The last value read, undefined until the first read. */
  value: () => T | undefined;
  /** The error of the read, if it failed. */
  error: () => unknown;
  loading: () => boolean;
  /** Replaces the value, such as with the answer to a write. */
  mutate: (value: T) => void;
}

/**
 * Reads once, after the component settles, and forgets the answer if the
 * component goes away first. Takes the place of a 1.x `createResource`
 * without a source, outside any `<Loading>` boundary.
 */
export function createLoad<T>(read: () => Promise<T>): Load<T> {
  const [value, setValue] = createSignal<T>();
  const [error, setError] = createSignal<unknown>();
  const [loading, setLoading] = createSignal(true);
  onSettled(() => {
    let current = true;
    read().then(
      (v) => {
        if (current) setValue(() => v);
      },
      (err: unknown) => {
        if (current) setError(() => err);
      },
    ).finally(() => {
      if (current) setLoading(false);
    });
    return () => {
      current = false;
    };
  });
  return { value, error, loading, mutate: (v) => setValue(() => v) };
}
