import { formatSetting } from './model';

/** A profile's settings in one line. */
export function SettingsSummary(props: { settings?: Record<string, unknown> }) {
  const text = () =>
    Object.entries(props.settings ?? {})
      .map(([k, v]) => `${k}: ${formatSetting(v)}`)
      .join(', ');
  return <span data-void-type="caption">{text() || '-'}</span>;
}
