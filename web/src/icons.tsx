import { For } from 'solid-js';

/** Line icons of the sidebar, drawn in the colour of the text around them. */
const PATHS = {
  // A robot head.
  agents: ['M7 8h10a3 3 0 0 1 3 3v5a3 3 0 0 1-3 3H7a3 3 0 0 1-3-3v-5a3 3 0 0 1 3-3z', 'M12 8V4', 'M9 12.5v2M15 12.5v2'],
  // Two people.
  teams: ['M9 11a3.5 3.5 0 1 0 0-7 3.5 3.5 0 0 0 0 7z', 'M2.5 20a6.5 6.5 0 0 1 13 0', 'M16 4.3a3.5 3.5 0 0 1 0 6.4', 'M18.5 14.5a6.5 6.5 0 0 1 3 5.5'],
  // A written page.
  roles: ['M6 3h8l4 4v14H6z', 'M9 12h6M9 16h6'],
  // A book.
  memory: ['M5 18.5V5.5A2.5 2.5 0 0 1 7.5 3H19v18H7.5a2.5 2.5 0 0 1 0-5H19'],
  // A laptop behind a phone.
  devices: ['M12 17H2.5M4 17V6a1 1 0 0 1 1-1h13a1 1 0 0 1 1 1v1', 'M15 10h6v10h-6z'],
  // A shield with a tick.
  policy: ['M12 3l7.5 2.8v5.7c0 4.4-3 7.8-7.5 9.5-4.5-1.7-7.5-5.1-7.5-9.5V5.8z', 'M8.8 12l2.3 2.3 4.2-4.4'],
  // A key.
  accounts: ['M8 20a4.5 4.5 0 1 0 0-9 4.5 4.5 0 0 0 0 9z', 'M11.2 12.3L20 3.5M16 7.5l3 3'],
} as const;

export type NavIconName = keyof typeof PATHS;

export function NavIcon(props: { name: NavIconName }) {
  return (
    <svg
      width="16"
      height="16"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      stroke-width="1.8"
      stroke-linecap="round"
      stroke-linejoin="round"
      aria-hidden="true"
      data-nav-icon={props.name}
    >
      <For each={PATHS[props.name]}>{(d) => <path d={d} />}</For>
    </svg>
  );
}

/** Line icons of the pause, emergency stop and resume controls. */
const FLEET_PATHS = {
  pause: ['M8 4v16', 'M16 4v16'],
  stop: ['M8 2.5h8L21.5 8v8L16 21.5H8L2.5 16V8z'],
  resume: ['M7 4.5v15L19 12z'],
  warning: ['M12 3.5L22 20.5H2z', 'M12 10v4.5M12 17.4v.1'],
} as const;

export function FleetIcon(props: { name: keyof typeof FLEET_PATHS; size?: number }) {
  return (
    <svg
      width={props.size ?? 16}
      height={props.size ?? 16}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      stroke-width="1.8"
      stroke-linecap="round"
      stroke-linejoin="round"
      aria-hidden="true"
      data-fleet-icon={props.name}
    >
      <For each={FLEET_PATHS[props.name]}>{(d) => <path d={d} />}</For>
      {props.name === 'stop' ? <rect x="8.5" y="8.5" width="7" height="7" fill="currentColor" stroke="none" /> : null}
    </svg>
  );
}
