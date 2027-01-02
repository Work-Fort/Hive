import { createSignal } from 'solid-js';
import { formatHostDate, isSameHostDay, subscribeTimeSettings, type HostDateOptions, type TimeInput } from '@workfort/ui/time';

// Scope can change the time zone or the hour format while the UI is open. The
// functions below read this signal, so whatever shows their result follows.
const [settings, setSettings] = createSignal(0);
subscribeTimeSettings(() => setSettings((n) => n + 1));

/**
 * A moment in the time zone and hour format of Scope's host, or of the browser
 * without Scope. Empty when it does not parse. Takes the place of the
 * `toLocaleString` of a `Date`, whose time zone rules can be out of date, and
 * like it has a plain space before AM and PM, not the narrow one of Intl's parts.
 */
export function formatMoment(at: TimeInput, options?: HostDateOptions, locale?: string): string {
  settings();
  return formatHostDate(at, options, locale).replaceAll('\u202f', ' ');
}

/** Whether both moments are on one day in that time zone. */
export function isSameDay(a: TimeInput, b: TimeInput): boolean {
  settings();
  return isSameHostDay(a, b);
}
