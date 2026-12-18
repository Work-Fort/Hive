import { StoreSetter, createEffect, createSignal, onCleanup, onSettled, untrack } from 'solid-js';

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

export interface Reload<T> {
  value: () => T;
  /** The error of the last read, empty when it succeeded. */
  error: () => unknown;
  loading: () => boolean;
  /** Reads again; answers to older reads are dropped. */
  reload: () => Promise<void>;
  /** Replaces the value, such as with the answer to a write. */
  mutate: (update: (value: T) => T) => void;
}

/**
 * Reads whenever `deps` changes and on `reload()`. Errors stay in the
 * returned `error`, so one failing read never breaks its neighbours.
 */
export function createReload<T>(deps: () => unknown, read: () => Promise<T>, initial: T): Reload<T> {
  const [value, setValue] = createSignal<T>(initial as Exclude<T, Function>);
  const [error, setError] = createSignal<unknown>();
  const [loading, setLoading] = createSignal(false);
  let generation = 0;
  let alive = true;
  const reload = async () => {
    const gen = ++generation;
    setLoading(true);
    try {
      // deps already tracks what the read depends on; reading the same
      // props again here must not count as an untracked reactive read.
      const v = await untrack(read);
      if (alive && gen === generation) {
        setValue(() => v);
        setError(undefined);
      }
    } catch (err) {
      if (alive && gen === generation) setError(() => err);
    } finally {
      if (alive && gen === generation) setLoading(false);
    }
  };
  createEffect(deps, () => void reload());
  onCleanup(() => {
    alive = false;
  });
  return { value, error, loading, reload, mutate: (update) => setValue((v) => update(v as T)) };
}
