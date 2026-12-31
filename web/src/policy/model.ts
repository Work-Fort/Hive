import type { SetupGrant, SetupGrantRule, Team } from '../api';

export interface Status {
  label: string;
  color: 'success' | 'warning' | 'default';
}

/** Like Hive, takes a state it doesn't know as one that issues nothing. */
export function ruleStatus(rule: SetupGrantRule): Status {
  switch (rule.state) {
    case 'SETUP_GRANT_RULE_STATE_ENABLED':
      return { label: 'Active', color: 'success' };
    case 'SETUP_GRANT_RULE_STATE_SUSPENDED':
      return { label: 'Suspended', color: 'warning' };
    default:
      return { label: 'Disabled', color: 'default' };
  }
}

/** Why Hive suspended a rule. Undefined for other rules, and for a reason it doesn't know. */
export function suspensionText(rule: SetupGrantRule): string | undefined {
  if (rule.state !== 'SETUP_GRANT_RULE_STATE_SUSPENDED') return undefined;
  switch (rule.suspension_reason) {
    case 'SETUP_GRANT_SUSPENSION_REASON_EPOCH_CHANGED':
      return 'Paused after directory epoch change';
    case 'SETUP_GRANT_SUSPENSION_REASON_HISTORY_REGRESSED':
    case 'SETUP_GRANT_SUSPENSION_REASON_HISTORY_MISMATCH':
      return 'Paused after history check failed';
    default:
      return undefined;
  }
}

export const ruleIsOn = (rule: SetupGrantRule) => rule.state === 'SETUP_GRANT_RULE_STATE_ENABLED';

export const grantIsActive = (grant: SetupGrant) => grant.state === 'SETUP_GRANT_STATE_ACTIVE';

/** The services with a rule. Rules are never deleted, so every grant's service is one of them. */
export const servicesOf = (rules: SetupGrantRule[]) => [...new Set(rules.map((r) => r.service_principal))].sort();

export const teamName = (teams: Team[], id: string) => teams.find((t) => t.ID === id)?.Name || id;

/** A key for one attempt. crypto.randomUUID exists only on HTTPS pages. */
export const newKey = () => Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join('');
