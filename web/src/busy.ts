import { createContext, onCleanup, useContext } from 'solid-js';

/** Set on the mount root while a reload would lose the user's work. */
export const BUSY_ATTRIBUTE = 'data-wf-busy';

/** Marks one source busy until the returned function is called. */
export type AcquireBusy = () => () => void;

/**
 * Counts the busy sources under `el`, so that the attribute stays until the
 * last one is released. The host reads it before it reloads a remote.
 */
export function createBusyTracker(el: HTMLElement): AcquireBusy {
  let count = 0;
  return () => {
    let held = true;
    if (++count === 1) el.setAttribute(BUSY_ATTRIBUTE, 'true');
    return () => {
      if (!held) return;
      held = false;
      if (--count === 0) el.removeAttribute(BUSY_ATTRIBUTE);
    };
  };
}

/** Optional: components rendered without a mount root (tests) are never busy. */
export const BusyContext = createContext<AcquireBusy | null>(null);

/** Keeps the mount root busy for as long as the calling component exists. */
export function useBusy(): void {
  const acquire = useContext(BusyContext);
  if (acquire) onCleanup(acquire());
}
