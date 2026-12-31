/**
 * Test data: answers of a Hive with entries in every view, for an admin who
 * may do everything. Keys are those of fakeHive in testing.ts.
 */
const at = '2026-01-01T00:00:00Z';
const TEAMS = [
  { ID: 't1', Name: 'Platform' },
  { ID: 't2', Name: 'Studio' },
];
const ACCOUNTS = [
  { name: 'claude-main', kind: 'claude-acp', runtime: 'adjutant-acp', harness: 'claude-agent-acp', provider: 'anthropic', credential_ref: 'claude-main-key', created_at: at, updated_at: at },
  { name: 'gemini', kind: 'gemini', runtime: 'adjutant-native', harness: 'native', provider: 'google', credential_ref: 'gemini-key', created_at: at, updated_at: at },
  { name: 'chatgpt-new', kind: 'openai-chatgpt', runtime: 'adjutant-native', harness: 'native', provider: 'openai', keeper: 'keeper', created_at: at, updated_at: at },
  { name: 'spare', kind: 'kimi', runtime: 'adjutant-native', harness: 'native', provider: 'moonshot', credential_ref: 'spare-key', created_at: at, updated_at: at },
];
const AGENTS = Array.from({ length: 60 }, (_, i) => ({
  ID: `agent-${i}`,
  Name: i % 6 === 0 ? `lead-${i}` : `worker-${i}`,
  TeamID: TEAMS[i % 2].ID,
  ...(i % 6 === 0 ? { NexusVMID: `vm-${i}`, Project: 'hive' } : { LeadID: 'agent-0' }),
  CreatedAt: at,
  UpdatedAt: at,
}));
const PROFILES = AGENTS.map((a, i) => {
  const account = ACCOUNTS[i % 2];
  return {
    agent_id: a.ID,
    team_id: a.TeamID,
    team_default: { account: account.name, model: 'model-a', settings: {} },
    ...(i % 6 === 0 ? { profile: { account: account.name, model: 'model-b', settings: {}, auto_switch: { enabled: true, accounts: [{ account: account.name }] } } } : {}),
    effective: {
      account: account.name, account_kind: account.kind, runtime: account.runtime, harness: account.harness, provider: account.provider,
      model: i % 6 === 0 ? 'model-b' : 'model-a', credential_ref: account.credential_ref, settings: {},
      profile_revision: 1, restart_requested_revision: 0,
    },
  };
});
const doc = (ID: string, Kind: string, Title: string) => ({
  ID, Kind, Title, Content: `# ${Title}\n\nSome text.`, RoleID: '', AgentID: '', AuthorID: 'lead-0', CreatedAt: at, UpdatedAt: at,
});
const level = (name: string, owners: string[]) => ({
  level: name, access: 'all', always: 1, reference: 1, owners: owners.map((id) => ({ id, always: 1, reference: 1 })),
});

export const FULL_HIVE: Record<string, unknown> = {
  '/v1/health': { status: 'healthy', checks: [] },
  '/v1/teams': TEAMS,
  '/v1/agents': AGENTS,
  '/v1/agent-profiles': PROFILES,
  '/v1/api-keys': [],
  '/v1/teams/t1/profile': { team_id: 't1', profile: { account: 'claude-main', model: 'model-a', settings: {} } },
  '/v1/teams/t2/profile': { team_id: 't2' },
  '/v1/model-issues': { issues: [] },
  '/v1/catalog/accounts': ACCOUNTS,
  '/v1/catalog/accounts/chatgpt-new/sign-in': { state: 'sign_in_required', connected: false, reason: '', updated_at: null, request: null },
  '/v1/catalog/presets': [
    { name: 'careful', provider_pattern: 'anthropic', model_pattern: '*', priority: 1, settings: {}, created_at: at, updated_at: at },
  ],
  '/v1/runtime-images': { images: [{ runtime: 'adjutant-acp', tool_set: 'default', image: 'registry.example/agent:1' }] },
  '/v1/tool-sets': [
    { name: 'media', description: 'Video tools', packages: [{ name: 'ffmpeg' }], revision: 2, images: [{ runtime: 'adjutant-acp', node_id: 'n1', image: 'registry.example/media:2', set_revision: 2 }] },
  ],
  '/v1/runtime-env': { runtimes: [{ runtime: 'adjutant-acp', env: { MODE: 'fast' } }] },
  '/v1/settings/keepers': { default_keeper: 'keeper' },
  '/v1/projects': [{ ID: 'pr1', Name: 'hive', TeamID: 't1', CreatedAt: at, UpdatedAt: at }],
  '/v1/roles': [{ ID: 'r1', Name: 'lead', ParentID: '', owner_team_id: 't1', lock: 'inherit', CreatedAt: at, UpdatedAt: at }],
  '/v1/roles/r1/documents': [{ ...doc('doc_00000000000000c1', 'role', 'Lead duties'), RoleID: 'r1' }],
  '/v1/base-prompts': [
    { id: 'bp_1', name: 'bounded', provider_pattern: '', runtime_pattern: '', model_pattern: '', priority: 1, enabled: true, content: 'Be **bounded**.', created_at: at, updated_at: at },
  ],
  '/v1/memory/counts': { levels: [level('org', []), level('team', ['t1', 't2']), level('project', ['pr1']), level('agent', ['agent-0'])] },
  '/v1/org/memory': [doc('doc_00000000000000a1', 'org', 'Conventions')],
  '/v1/teams/t1/memory': [doc('doc_00000000000000a2', 'team', 'Team notes')],
  '/v1/projects/pr1/memory': [doc('doc_00000000000000a3', 'project', 'Project notes')],
  '/v1/agents/agent-0/memory': [doc('doc_00000000000000a4', 'agent', 'Agent notes')],
  '/v1/me/devices/grants': { devices: [{ owner: 'me', kind: 'android', serial: 'R1', grants: [{ kind: 'agent', id: 'agent-0' }] }] },
  '/v1/policy/setup-grants/rules': {
    rules: [
      { service_principal: 'service-flow', operation: 'provisioning:delegate_preview', state: 'SETUP_GRANT_RULE_STATE_ENABLED', cutoff: { opt_in_after_seq: '4' }, revision: '7', active_grant_count: 1 },
    ],
    operations: ['provisioning:delegate_preview', 'provisioning:delegate_project_create'],
    revision: '7',
  },
  '/v1/policy/setup-grants/grants': {
    grants: [
      { service_principal: 'service-flow', operation: 'provisioning:delegate_preview', team_id: 't1', state: 'SETUP_GRANT_STATE_ACTIVE', rule_revision: '7', issued_at: at },
    ],
  },
  'POST /v1/authz/check': { allowed: true },
};
for (const a of AGENTS) {
  if ('NexusVMID' in a) FULL_HIVE[`/v1/agents/${a.ID}/replacements?limit=1`] = { available: true, replacements: [] };
}
