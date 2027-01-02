import { describe, expect, it } from 'vitest';
import type { Agent, AgentProfile, AutoSwitch, Credential, ModelPreset, ProviderAccount, ProviderAccountInput, Settings } from '../api';
import {
  ACCOUNT_KINDS,
  API_ONLY_SETTINGS,
  AgentFilters,
  AgentRow,
  NO_FILTERS,
  INHERIT_OPTION,
  NO_MODEL,
  autoSwitchState,
  bulkAccountInput,
  bulkAutoSwitchForm,
  bulkAutoSwitchInput,
  offListAccounts,
  bulkCompatibility,
  bulkInput,
  bulkModelInput,
  sharedModels,
  agentState,
  categorize,
  isOnDemand,
  isPersistent,
  paginate,
  popoverFilterCount,
  roleOf,
  compactionTrigger,
  credentialChoices,
  filterChoices,
  filterRows,
  formToInput,
  formToSettings,
  hasEffort,
  hasFilters,
  isACP,
  keptKey,
  mapLimit,
  matchPattern,
  matchPreset,
  mergeSettings,
  modelFromText,
  modelOptionGroups,
  modelChoices,
  modelFilterChoices,
  rowModel,
  profileState,
  rowCredential,
  rowProvider,
  settingsToForm,
  specToForm,
  startsSignIn,
  suggestModel,
  teamInput,
  suggestName,
  unsupportedSettings,
  usesSharedLogin,
  validateAccount,
  validateBaseURL,
  validateModelID,
} from './model';

const agent = (ID: string, LeadID = ''): Agent => ({ ID, Name: ID, TeamID: 't', LeadID, CreatedAt: '', UpdatedAt: '' });
const account = (name: string, kind: string, provider: string, runtime = 'adjutant-native'): ProviderAccount => ({
  name, kind, provider, runtime, harness: 'h', created_at: '', updated_at: '',
});
const preset = (name: string, provider_pattern: string, model_pattern: string, priority = 100): ModelPreset => ({
  name, provider_pattern, model_pattern, priority, settings: {}, created_at: '', updated_at: '',
});
const claude = account('claude-work', 'claude-acp', 'anthropic', 'adjutant-acp');
const local = account('local', 'openai-compatible', 'openai-compatible');
const chatgpt = account('chatgpt', 'openai-chatgpt', 'openai-chatgpt');
const everySetting = {
  context_window: 1000,
  temperature: 0.5,
  top_p: 0.9,
  compact_threshold: 0.6,
  echo_reasoning_content: false,
  extra_body: { top_k: 4 },
  custom: 'kept',
};

describe('agents', () => {
  it('groups project defaults, leads and others', () => {
    const leads = new Set(['boss']);
    expect(categorize(agent('hive-dev'), leads)).toBe('project');
    expect(categorize(agent('hive-lead'), leads)).toBe('lead');
    expect(categorize(agent('boss'), leads)).toBe('lead');
    expect(categorize(agent('editor'), leads)).toBe('other');
  });

  it('tells own, partial, inherited and broken profiles apart', () => {
    const team_default = { account: 'a', model: 'm', settings: {} };
    const effective = {} as AgentProfile['effective'];
    const base = { agent_id: 'x', team_id: 't' };
    expect(profileState({ ...base })).toBe('none');
    expect(profileState({ ...base, team_default, effective })).toBe('inherited');
    expect(profileState({ ...base, team_default, effective, profile: { model: 'n', settings: {} } })).toBe('partial');
    expect(profileState({ ...base, effective, profile: team_default })).toBe('own');
    expect(profileState({ ...base, profile: team_default })).toBe('unresolved');
  });

  it('limits concurrency and keeps order', async () => {
    let active = 0;
    let peak = 0;
    const out = await mapLimit([1, 2, 3, 4, 5], 2, async (n) => {
      peak = Math.max(peak, ++active);
      await Promise.resolve();
      active--;
      return n * 2;
    });
    expect(out).toEqual([2, 4, 6, 8, 10]);
    expect(peak).toBe(2);
  });
});

describe('agent filters', () => {
  const row = (id: string, acct: ProviderAccount, model: string, teamName = 'Core'): AgentRow => ({
    agent: agent(id),
    teamName,
    category: categorize(agent(id), new Set()),
    editable: true,
    profile: {
      agent_id: id,
      team_id: 't',
      effective: {
        account: acct.name, account_kind: acct.kind, runtime: acct.runtime, harness: acct.harness,
        provider: acct.provider, model, settings: {}, profile_revision: 1, restart_requested_revision: 0,
      },
    },
  });
  const work = { ...claude, credential_ref: 'shared-key' };
  const api = { ...account('claude-api', 'anthropic-api', 'anthropic'), credential_ref: 'api-key' };
  const gateway = { ...local, credential_ref: 'shared-key' };
  const idle = { ...account('gemini', 'google-api', 'google'), credential_ref: 'unused-key' };
  const keyless = account('agy', 'agy-acp', 'google', 'adjutant-acp');
  const accounts = [work, api, gateway, idle, keyless];
  const redacted = accounts.map(({ credential_ref: _, ...a }: ProviderAccount) => a);
  const rows: AgentRow[] = [
    row('hive-lead', work, 'opus'),
    row('hive-dev', api, 'opus'),
    row('flow-dev', gateway, 'kimi', 'Flow'),
    row('agy-dev', keyless, 'gemini-pro'),
    { agent: agent('bare'), teamName: 'Core', category: 'other', editable: false },
  ];
  const ids = (f: Partial<AgentFilters>, accts = accounts) =>
    filterRows(rows, accts, { ...NO_FILTERS, ...f }).map((r) => r.agent.ID);

  it('filters by provider', () => {
    expect(ids({})).toHaveLength(rows.length);
    expect(ids({ provider: 'anthropic' })).toEqual(['hive-lead', 'hive-dev']);
    expect(ids({ provider: 'google' })).toEqual(['agy-dev']);
  });

  it('falls back to the account kind for the provider', () => {
    expect(rowProvider(row('x', { ...claude, provider: '' }, 'm'))).toBe('anthropic');
    expect(rowProvider(row('x', account('a', 'custom', ''), 'm'))).toBeUndefined();
    expect(rowProvider(rows[4])).toBeUndefined();
  });

  it('filters by credential across the accounts that share it', () => {
    expect(ids({ credential: 'shared-key' })).toEqual(['hive-lead', 'flow-dev']);
    expect(ids({ credential: 'api-key' })).toEqual(['hive-dev']);
    expect(ids({ credential: 'unused-key' })).toEqual([]);
  });

  it('combines filters', () => {
    expect(ids({ credential: 'shared-key', provider: 'anthropic' })).toEqual(['hive-lead']);
    expect(ids({ credential: 'shared-key', category: 'project' })).toEqual(['flow-dev']);
    expect(ids({ credential: 'shared-key', account: 'local', search: 'flow kimi' })).toEqual(['flow-dev']);
    expect(ids({ provider: 'anthropic', search: 'kimi' })).toEqual([]);
    expect(ids({ search: 'api-key' })).toEqual(['hive-dev']);
  });

  it('knows when a filter is set', () => {
    expect(hasFilters(NO_FILTERS)).toBe(false);
    expect(hasFilters({ ...NO_FILTERS, search: ' ' })).toBe(false);
    for (const f of [{ search: 'a' }, { category: 'lead' }, { account: 'a' }, { provider: 'a' }, { credential: 'a' }] as const) {
      expect(hasFilters({ ...NO_FILTERS, ...f })).toBe(true);
    }
  });

  it('offers each provider and credential once, including unused ones', () => {
    expect(filterChoices(rows, accounts)).toEqual({
      providers: ['anthropic', 'google', 'openai-compatible'],
      credentials: ['api-key', 'shared-key', 'unused-key'],
    });
  });

  it('reads the effective model, else the reported one', () => {
    expect(rowModel(rows[0])).toBe('opus');
    expect(rowModel(rows[4])).toBe('');
    expect(rowModel({ ...rows[4], agent: { ...agent('bare'), Model: 'haiku' } })).toBe('haiku');
    expect(rowModel({ ...rows[0], agent: { ...agent('hive-lead'), Model: 'haiku' } })).toBe('opus');
  });

  it('filters by model, alone and with other filters', () => {
    expect(ids({ model: 'opus' })).toEqual(['hive-lead', 'hive-dev']);
    expect(ids({ model: 'opus', account: 'claude-api' })).toEqual(['hive-dev']);
    expect(ids({ model: 'kimi', team: 't' })).toEqual(['flow-dev']);
    expect(ids({ model: 'kimi', team: 'other' })).toEqual([]);
    expect(ids({ model: 'opus', search: 'lead' })).toEqual(['hive-lead']);
    expect(ids({ model: 'gone' })).toEqual([]);
    expect(hasFilters({ ...NO_FILTERS, model: 'opus' })).toBe(true);
    expect(popoverFilterCount({ ...NO_FILTERS, model: 'opus' })).toBe(1);
  });

  it('narrows model and account choices by each other', () => {
    const all = { model: '', account: '' };
    expect(modelFilterChoices(rows, accounts, all)).toEqual({
      models: ['gemini-pro', 'kimi', 'opus'],
      accounts: ['claude-work', 'claude-api', 'local', 'gemini', 'agy'],
    });
    expect(modelFilterChoices(rows, accounts, { ...all, model: 'opus' }).accounts).toEqual(['claude-api', 'claude-work']);
    expect(modelFilterChoices(rows, accounts, { ...all, account: 'local' }).models).toEqual(['kimi']);
    expect(modelFilterChoices(rows, accounts, { ...all, account: 'gemini' }).models).toEqual([]);
    expect(modelFilterChoices(rows, [], all).accounts).toEqual([]);
  });

  it('offers no credentials when they are redacted, and still filters by provider', () => {
    expect(filterChoices(rows, redacted).credentials).toEqual([]);
    expect(rows.map((r) => rowCredential(r, redacted))).toEqual(rows.map(() => undefined));
    expect(ids({ search: 'shared-key' }, redacted)).toEqual([]);
    expect(ids({ provider: 'anthropic' }, redacted)).toEqual(['hive-lead', 'hive-dev']);
    // Without catalog access the account list is empty.
    expect(filterChoices(rows, [])).toEqual({
      providers: ['anthropic', 'google', 'openai-compatible'],
      credentials: [],
    });
  });
});

describe('presets and models', () => {
  it('matches globs like the server', () => {
    expect(matchPattern('', 'anything')).toBe(true);
    expect(matchPattern('*kimi*', 'moonshot/Kimi-K3')).toBe(true);
    expect(matchPattern('gpt-? | claude-*', 'claude-opus-5-5')).toBe(true);
    expect(matchPattern('gpt-?', 'gpt-55')).toBe(false);
    expect(matchPattern('m[1-3]', 'm2')).toBe(true);
    expect(matchPattern('a.b', 'axb')).toBe(false);
    expect(matchPattern('[', '[')).toBe(false);
  });

  it('prefers the lowest priority, then the name', () => {
    const presets = [preset('b', '', '*'), preset('a', '', '*'), preset('z', '', 'x', 1)];
    expect(matchPreset(presets, 'p', 'x')?.name).toBe('z');
    expect(matchPreset(presets, 'p', 'y')?.name).toBe('a');
  });

  it('offers each model once, with globs left out', () => {
    const choices = modelChoices(
      claude,
      [preset('o', 'anthropic', 'claude-opus-5-5|claude-*'), preset('k', 'openai-compatible', 'kimi')],
      [{ id: 'claude-x', settings: {}, discovered_at: '', last_seen_at: '' }],
      ['claude-x', 'claude-opus-5-5', 'mine'],
    );
    expect(choices.curated).toEqual(['claude-opus-5-5']);
    expect(choices.inUse).toEqual(['mine']);
  });
});

describe('settings', () => {
  it('round-trips every setting, unknown keys and nulls', () => {
    expect(formToSettings(settingsToForm(everySetting))).toEqual({ settings: everySetting, errors: {} });
    const cleared = { temperature: null, echo_reasoning_content: null, extra_body: null };
    expect(formToSettings(settingsToForm(cleared)).settings).toEqual(cleared);
    expect(formToSettings(settingsToForm(undefined)).settings).toEqual({});
  });

  it('drops API-only settings for ACP accounts', () => {
    expect(isACP(claude)).toBe(true);
    expect(isACP(local)).toBe(false);
    expect(formToSettings(settingsToForm(everySetting), claude).settings).toEqual({ context_window: 1000, custom: 'kept' });
  });

  it('defaults the API kinds to adjutant-native and keeps a legacy adjutant-openai override', () => {
    const api = ['anthropic-api', 'google-api', 'xai-api', 'openai-compatible', 'openai-chatgpt'];
    expect(ACCOUNT_KINDS.filter((k) => api.includes(k.kind)).map((k) => k.runtime)).toEqual(api.map(() => 'adjutant-native'));
    const legacy = account('legacy', 'openai-compatible', 'openai-compatible', 'adjutant-openai');
    expect(isACP(legacy)).toBe(false);
    expect(unsupportedSettings(legacy)).toEqual(unsupportedSettings(local));
  });

  it('treats GitHub Copilot as an ACP account without a runtime', () => {
    const copilot = { kind: 'github-copilot' };
    expect(isACP(copilot)).toBe(true);
    expect(usesSharedLogin(copilot)).toBe(true);
    expect(unsupportedSettings(copilot)).toEqual(API_ONLY_SETTINGS);
  });

  it('keeps the Grok subscription and the xAI API key apart', () => {
    const grok = { kind: 'grok-acp', keeper: 'k' };
    const xai = { kind: 'xai-api', keeper: 'k' };
    expect([isACP(grok), usesSharedLogin(grok), startsSignIn(grok), keptKey(grok), hasEffort(grok)]).toEqual([true, true, true, false, false]);
    expect([isACP(xai), usesSharedLogin(xai), startsSignIn(xai), keptKey(xai), hasEffort(xai)]).toEqual([false, false, false, true, true]);
    for (const effort of ['low', 'medium', 'high', 'max']) {
      const settings = { reasoning_effort: effort };
      expect(formToSettings(settingsToForm(settings), xai)).toEqual({ settings, errors: {} });
    }
  });

  it('drops what a ChatGPT account does not support, valid or not', () => {
    const supported = { context_window: 1000, compact_threshold: 0.6, reasoning_effort: 'high', compact_reasoning_effort: null };
    const form = settingsToForm({ ...everySetting, ...supported, temperature: 9, max_output_tokens: 5 });
    form.extraBody = '{';
    expect(isACP(chatgpt)).toBe(false);
    expect(formToSettings(form, chatgpt)).toEqual({ settings: { ...supported, custom: 'kept' }, errors: {} });
  });

  it('checks effort values for ChatGPT accounts and leaves them alone elsewhere', () => {
    const stored = { reasoning_effort: 'Very High', compact_reasoning_effort: 'a'.repeat(33) };
    expect(Object.keys(formToSettings(settingsToForm(stored), chatgpt).errors)).toEqual(Object.keys(stored));
    for (const a of [local, claude, undefined]) {
      expect(formToSettings(settingsToForm(stored), a)).toEqual({ settings: stored, errors: {} });
    }
  });

  it('rejects what the server rejects', () => {
    const form = settingsToForm({ context_window: 1.5, temperature: 3, top_p: -1 });
    form.extraBody = '{"model":"x"}';
    expect(Object.keys(formToSettings(form).errors).sort()).toEqual([
      'context_window', 'extra_body', 'temperature', 'top_p',
    ]);
    for (const bad of ['[1]', 'null', '{']) {
      expect(formToSettings({ ...settingsToForm({}), extraBody: bad }).errors.extra_body).toBeTruthy();
    }
  });

  it('accepts a compact threshold above 0 and up to 1', () => {
    const save = (compact_threshold: unknown) => formToSettings(settingsToForm({ compact_threshold }));
    for (const ok of [0.01, 0.75, 1]) expect(save(ok)).toEqual({ settings: { compact_threshold: ok }, errors: {} });
    for (const bad of [0, -0.5, 1.01]) expect(save(bad).errors.compact_threshold).toBeTruthy();
    expect(save(undefined).settings).toEqual({});
  });

  it('computes the compaction trigger from own, inherited and default values', () => {
    const trigger = (own: Settings, inherited?: Settings) => compactionTrigger(settingsToForm(own), inherited);
    expect(trigger({ context_window: 200000, compact_threshold: 0.75 })).toBe('0.75 × 200,000 = 150,000 tokens');
    expect(trigger({ compact_threshold: 0.5 }, { context_window: 1000, compact_threshold: 0.9 })).toBe('0.5 × 1,000 = 500 tokens');
    expect(trigger({}, { context_window: 1000, compact_threshold: 0.9 })).toBe('0.9 × 1,000 = 900 tokens');
    expect(trigger({ compact_threshold: null }, { context_window: 1000, compact_threshold: 0.9 })).toBe('0.75 × 1,000 = 750 tokens');
    expect(trigger({ compact_threshold: 0.5 })).toBeUndefined();
    expect(trigger({ context_window: null }, { context_window: 1000 })).toBeUndefined();
    expect(trigger({ context_window: 1000, compact_threshold: 2 })).toBeUndefined();
  });

  it('merges layers like the server', () => {
    expect(
      mergeSettings(
        { temperature: 1, top_p: 1, extra_body: { a: 1, b: 2 } },
        undefined,
        { temperature: null, top_p: 0.5, extra_body: { a: null, c: 3 } },
      ),
    ).toEqual({ top_p: 0.5, extra_body: { b: 2, c: 3 } });
  });
});

describe('profile form', () => {
  const team = { account: 'claude-work', model: 'claude-opus-5-5', settings: {} };

  it('leaves inherited fields out of the saved profile', () => {
    const { input, errors } = formToInput(specToForm(undefined, team), { team, account: claude, applyImmediately: true });
    expect(errors).toEqual({});
    expect(input).toEqual({ settings: {}, apply_immediately: true });
  });

  it('requires an account and a model without a team default', () => {
    const form = specToForm(undefined, undefined);
    expect(form.model).toBe(NO_MODEL);
    expect(Object.keys(formToInput(form, { applyImmediately: false }).errors).sort()).toEqual(['account', 'model']);
  });

  it('groups model options and leaves out empty groups', () => {
    const groups = (c: object, inherited?: string) =>
      modelOptionGroups({ curated: [], discovered: [], inUse: [], retired: [], ...c }, inherited).map((g) => [
        g.label,
        ...g.options.map((o) => o.label),
      ]);
    expect(
      groups({ curated: ['cur'], discovered: [{ id: 'd/1', display_name: 'Dee One' }], inUse: ['used'] }, 'team/m'),
    ).toEqual([
      [undefined, 'Team default (team/m)'],
      ['Curated', 'cur'],
      ['Discovered on this account', 'Dee One (d/1)'],
      ['Used by other agents', 'used'],
    ]);
    expect(groups({ inUse: ['used'] })).toEqual([['Used by other agents', 'used']]);
    expect(groups({})).toEqual([]);
  });

  it('keeps the case of a typed model ID', () => {
    const discovered = [{ id: 'GPT-5' }, { id: 'v/Big', display_name: 'Big' }];
    const options = modelOptionGroups({ curated: [], discovered, inUse: [] } as never).flatMap((g) => g.options);
    expect(modelFromText('gpt-5', options, '')).toBe('gpt-5');
    expect(modelFromText('GPT-5', options, '')).toBe('GPT-5');
    expect(modelFromText('v/big', options, '')).toBe('v/big');
    expect(modelFromText('big (v/big)', options, '')).toBe('v/Big');
  });

  it('turns option values, labels and typed text into a model', () => {
    const choices = { curated: ['cur'], discovered: [{ id: 'd/1', display_name: 'Dee One' }], inUse: ['used'] };
    const options = modelOptionGroups(choices as never, 'team/m').flatMap((g) => g.options);
    expect(modelFromText(' v/m ', options, '')).toBe('v/m');
    expect(modelFromText('dee one (d/1)', options, '')).toBe('d/1');
    expect(modelFromText(INHERIT_OPTION, options, NO_MODEL)).toBe('');
    expect(modelFromText('team default (team/m)', options, 'x')).toBe('');
    expect(modelFromText(' ', options, 'x')).toBe('');
    // Typing and deleting does not turn "must choose" into "inherit".
    expect(modelFromText('', options, NO_MODEL)).toBe(NO_MODEL);
    expect(modelFromText('', modelOptionGroups(choices as never).flatMap((g) => g.options), 'x')).toBe(NO_MODEL);
  });

  it('validates the model ID', () => {
    const form = { ...specToForm(undefined, undefined), account: 'local', model: 'a b' };
    expect(formToInput(form, { account: local, applyImmediately: false }).errors.model).toMatch(/spaces/);
    expect(validateModelID('a b')).toBeTruthy();
    expect(validateModelID('')).toBeTruthy();
  });

  it('carries supported overrides through a bulk switch', () => {
    const current = { account: 'local', model: 'kimi', preset: 'k', settings: everySetting };
    const target = { account: claude, model: 'claude-opus-5-5', preset: '', keepSettings: true, applyImmediately: true };
    expect(bulkInput(current, target)).toEqual({
      account: 'claude-work',
      model: 'claude-opus-5-5',
      settings: { context_window: 1000, custom: 'kept' },
      apply_immediately: true,
    });
    expect(bulkInput(current, { ...target, keepSettings: false }).settings).toEqual({});
    expect(current.settings).toEqual(everySetting);
    const own = { ...current, settings: { ...everySetting, max_output_tokens: 5, reasoning_effort: 'low' } };
    expect(bulkInput(own, { ...target, account: chatgpt }).settings).toEqual({
      context_window: 1000, compact_threshold: 0.6, custom: 'kept', reasoning_effort: 'low',
    });
  });
});

describe('provider accounts', () => {
  const input = (over: Partial<ProviderAccountInput>): ProviderAccountInput => ({
    kind: 'claude-acp', base_url: '', credential_ref: '', runtime: '', harness: '', provider: '', description: '', ...over,
  });

  it('applies the rules of each kind', () => {
    expect(validateAccount('a', input({})).credential_ref).toBeTruthy();
    expect(validateAccount('a', input({ kind: 'agy-acp' }))).toEqual({});
    expect(validateAccount('a', input({ kind: 'openai-compatible' })).base_url).toBeTruthy();
    expect(validateAccount('a', input({ kind: 'openai-compatible', base_url: 'http://10.0.0.5:8000' }))).toEqual({});
    expect(Object.keys(validateAccount('a', input({ kind: 'mistral-api' }))).sort()).toEqual(['harness', 'provider', 'runtime']);
    expect(validateAccount('a', input({ kind: 'github-copilot' }))).toEqual({});
    expect(validateAccount('a', input({ kind: 'github-copilot', credential_ref: 'copilot-token' }))).toEqual({});
    expect(validateAccount('a', input({ kind: 'grok-acp' }))).toEqual({});
    expect(validateAccount('a', input({ kind: 'xai-api' })).credential_ref).toBeTruthy();
    expect(validateAccount('a', input({ kind: 'xai-api', credential_ref: 'xai-api-key' }))).toEqual({});
    expect(validateAccount('a', input({ kind: 'xai-api', credential_ref: `xai-${'a1B2'.repeat(20)}` })).credential_ref).toContain('raw key');
    // Hive names the credential when an account becomes a ChatGPT account, not later.
    expect(validateAccount('a', input({ kind: 'openai-chatgpt' }))).toEqual({});
    expect(validateAccount('a', input({ kind: 'openai-chatgpt' }), claude)).toEqual({});
    expect(validateAccount('a', input({ kind: 'openai-chatgpt' }), chatgpt).credential_ref).toBeTruthy();
    expect(validateAccount('Bad Name', input({ kind: 'agy-acp' })).name).toBeTruthy();
  });

  it('suggests a name that no account or credential uses', () => {
    expect(suggestName('chatgpt', [])).toBe('chatgpt');
    expect(suggestName('chatgpt', [{ name: 'chatgpt' }, { name: 'own', credential_ref: 'chatgpt-2' }])).toBe('chatgpt-3');
    const listed: Credential[] = [{ source: 'auth_share', ref: 'chatgpt' }, { source: 'secret', ref: 'chatgpt-2' }];
    expect(suggestName('chatgpt', [], listed)).toBe('chatgpt-2');
  });

  it('offers shared logins first for ACP and secrets first for API accounts', () => {
    const cred = (source: Credential['source'], ref: string): Credential => ({ source, ref });
    const all = [cred('secret', 'z'), cred('secret', 'both'), cred('auth_share', 'both'), cred('auth_share', 'a')];
    const refs = (acp: boolean) => {
      const c = credentialChoices(all, acp);
      return [c.preferred, c.other].map((l) => l.map((x) => `${x.source}:${x.ref}`));
    };
    expect(refs(true)).toEqual([['auth_share:a', 'auth_share:both'], ['secret:z']]);
    expect(refs(false)).toEqual([['secret:both', 'secret:z'], ['auth_share:a']]);
  });

  it('rejects keys and URLs that embed credentials', () => {
    expect(validateAccount('a', input({ credential_ref: 'sk-ant-123' })).credential_ref).toMatch(/raw key/);
    expect(validateBaseURL('https://u:p@host')).toBeTruthy();
    expect(validateBaseURL('ftp://host')).toBeTruthy();
    expect(validateBaseURL('host:8000')).toBeTruthy();
  });
});

describe('fleet lifecycle, filters and pages', () => {
  const base = (id: string, extra: Partial<Agent> = {}): AgentRow => {
    const a = { ...agent(id), TeamID: 't1', ...extra };
    return { agent: a, teamName: 'Core', category: categorize(a, new Set()), editable: true };
  };
  const rows: AgentRow[] = [
    base('hive-lead', { NexusVMID: 'vm1' }),
    base('hive-dev', { NexusVMID: 'vm2' }),
    base('worker-1', { CurrentWorkflowID: 'wf_1', AssignedRole: 'reviewer' }),
    base('worker-2', { TeamID: 't2' }),
    base('pinned', { NexusVMID: 'vm3', Switch: { enabled: false, step: 'off' } }),
  ];
  const ids = (f: Partial<AgentFilters>) => filterRows(rows, [], { ...NO_FILTERS, ...f }).map((r) => r.agent.ID);

  it('tells persistent agents from on-demand workers', () => {
    expect(rows.filter(isOnDemand).map((r) => r.agent.ID)).toEqual(['worker-1', 'worker-2']);
    expect(rows.filter(isPersistent).map((r) => r.agent.ID)).toEqual(['hive-lead', 'hive-dev', 'pinned']);
  });

  it('filters by lifecycle, team, persistence, switch state and search', () => {
    expect(ids({ category: 'active' })).toEqual(['worker-1']);
    expect(ids({ category: 'lead' })).toEqual(['hive-lead']);
    expect(ids({ category: 'project' })).toEqual(['hive-dev']);
    expect(ids({ category: 'ondemand' })).toEqual(['worker-1', 'worker-2']);
    expect(ids({ team: 't2' })).toEqual(['worker-2']);
    expect(ids({ persistence: 'persistent' })).toEqual(['hive-lead', 'hive-dev', 'pinned']);
    expect(ids({ persistence: 'ondemand', team: 't1' })).toEqual(['worker-1']);
    expect(ids({ switchState: 'off' })).toEqual(['pinned']);
    expect(ids({ search: 'reviewer' })).toEqual(['worker-1']);
    expect(ids({ source: 'none' })).toHaveLength(rows.length);
    expect(popoverFilterCount({ ...NO_FILTERS, provider: 'x', persistence: 'ondemand', team: 't1' })).toBe(2);
    expect(popoverFilterCount({ ...NO_FILTERS, account: 'a', autoSwitch: 'on', category: 'lead' })).toBe(3);
    expect(hasFilters({ ...NO_FILTERS, team: 't1' })).toBe(true);
  });

  it('says what each agent is doing, most pressing first', () => {
    expect(rows.map((r) => agentState(r).label)).toEqual(['Online', 'Online', 'Leased', 'Idle', 'Disabled']);
    expect(agentState({ ...rows[0], error: 'denied' }).label).toBe('Profile unreadable');
    expect(roleOf(rows[2])).toBe('reviewer');
    expect(roleOf(rows[3])).toBe('Worker');
    expect(roleOf(rows[0])).toBe('Lead');
  });

  it('pages a long list and clamps the page', () => {
    const items = Array.from({ length: 120 }, (_, i) => i);
    expect(paginate(items, 1, 50)).toMatchObject({ page: 1, pages: 3, first: 1, last: 50, total: 120 });
    expect(paginate(items, 3, 50)).toMatchObject({ page: 3, first: 101, last: 120 });
    expect(paginate(items, 9, 50).page).toBe(3);
    expect(paginate([], 4, 25)).toMatchObject({ items: [], page: 1, pages: 1, first: 0, last: 0, total: 0 });
  });
});

describe('suggestModel', () => {
  const models = (...ids: string[]) => ids.map((id) => ({ id, settings: {}, discovered_at: '', last_seen_at: '' }));

  it.each([
    [['gpt-5', 'gpt-5-mini', 'gpt-5.5', 'gpt-5.5-codex', 'gpt-5.5-mini'], 'gpt-5.5'],
    [['claude-haiku-5-5', 'claude-opus-4-1-20250805', 'claude-opus-5-5'], 'claude-opus-5-5'],
    [['text-embedding-3-large', 'qwen3-32b'], 'qwen3-32b'],
    [['gemini-3-flash'], 'gemini-3-flash'],
    [[], undefined],
  ])('of %j is %s', (ids, want) => {
    expect(suggestModel(models(...ids))).toBe(want);
  });

  it('prefers a model in use that the account still has', () => {
    expect(suggestModel(models('gpt-5', 'gpt-5.5'), ['gone', 'gpt-5'])).toBe('gpt-5');
  });
});

describe('teamInput', () => {
  const account = { name: 'gpt', kind: 'openai-chatgpt' } as ProviderAccount;

  it('keeps supported settings, and the preset and limits only with their model', () => {
    const current = { account: 'gpt', model: 'a', preset: 'p', canonical_model: 'a', settings: { temperature: 1, context_window: 5, reasoning_effort: 'high' } };
    const same = { account: 'gpt', model: 'a', preset: 'p', settings: { context_window: 5, reasoning_effort: 'high' }, apply_immediately: false };
    expect(teamInput(current, account, 'a')).toEqual(same);
    expect(teamInput(current, account, 'b')).toEqual({
      account: 'gpt', model: 'b', settings: { reasoning_effort: 'high' }, apply_immediately: false,
    });
    // Another account's model of the same name may have other limits.
    expect(teamInput({ ...current, account: 'old', settings: { context_window: 5, max_output_tokens: 6 } }, { ...account, kind: 'openai-compatible' }, 'a').settings).toEqual({});
    expect(teamInput(undefined, account, 'b')).toEqual({ account: 'gpt', model: 'b', settings: {}, apply_immediately: false });
  });
});

describe('bulk edit modes', () => {
  const max1 = account('claude-max-1', 'claude-acp', 'anthropic', 'adjutant-acp');
  const max2 = account('claude-max-2', 'claude-acp', 'anthropic', 'adjutant-acp');
  const gemini = account('gemini', 'google-api', 'google');
  const accounts = [claude, max1, max2, gemini, chatgpt];
  const row = (id: string, acct?: string, model = 'claude-opus-5-5'): AgentRow => ({
    agent: agent(id),
    teamName: 'Core',
    category: 'other',
    editable: true,
    profile: {
      agent_id: id,
      team_id: 't',
      ...(acct
        ? { effective: { account: acct, account_kind: '', runtime: '', harness: '', provider: '', model, settings: {}, profile_revision: 1, restart_requested_revision: 0 } }
        : {}),
    },
  });

  it('allows model or account alone on one provider and kind across accounts', () => {
    const c = bulkCompatibility([row('a', 'claude-work'), row('b', 'claude-max-1'), row('c', 'claude-work', 'claude-sonnet-5-5')], accounts);
    expect(c).toMatchObject({ compatible: true, kind: 'claude-acp', provider: 'anthropic', reason: '' });
    expect(c.accounts).toEqual(['claude-work', 'claude-max-1']);
    expect(c.models).toEqual(['claude-opus-5-5', 'claude-sonnet-5-5']);
  });

  it('refuses mixed providers and names them', () => {
    const c = bulkCompatibility([row('a', 'claude-work'), row('b', 'gemini', 'gemini-3')], accounts);
    expect(c.compatible).toBe(false);
    expect(c.reason).toMatch(/multiple providers \(anthropic, google\)/);
    expect(c.reason).toMatch(/Account & model/);
  });

  it('refuses mixed kinds of one provider', () => {
    const api = account('claude-api', 'anthropic-api', 'anthropic');
    const c = bulkCompatibility([row('a', 'claude-work'), row('b', 'claude-api')], [...accounts, api]);
    expect(c.compatible).toBe(false);
    expect(c.reason).toMatch(/account kinds \(claude-acp, anthropic-api\)/);
  });

  it('refuses agents without a resolved account or model', () => {
    const none = bulkCompatibility([row('a', 'claude-work'), row('lost')], accounts);
    expect(none.compatible).toBe(false);
    expect(none.reason).toMatch(/No account is resolved for lost/);
    expect(bulkCompatibility([row('a', 'claude-work'), row('gone', 'deleted')], accounts).compatible).toBe(false);
    const noModel = bulkCompatibility([row('a', 'claude-work'), row('b', 'claude-work', '')], accounts);
    expect(noModel.compatible).toBe(false);
    expect(noModel.reason).toMatch(/No model is resolved for b/);
  });

  it('offers the models all accounts with a catalog share', () => {
    const m = (...ids: string[]) => ids.map((id) => ({ id, settings: {}, discovered_at: '', last_seen_at: '' }));
    expect(sharedModels([m('a', 'b', 'c'), m('b', 'c', 'd'), []]).map((x) => x.id)).toEqual(['b', 'c']);
    expect(sharedModels([[], []])).toEqual([]);
  });

  const routing = { canonical_model: 'claude-opus-5-5', strategy: 'cheapest', allowed_accounts: ['claude-work'] };
  const target = { keepSettings: true, applyImmediately: false };

  it('changes the model alone, keeping an explicit or inherited account and the routing', () => {
    const own = { account: 'claude-work', model: 'claude-opus-5-5', settings: { temperature: 1, context_window: 9 }, ...routing, auto_switch: { enabled: true } };
    expect(bulkModelInput(own, { ...target, account: claude, model: 'claude-opus-5-6', preset: '' })).toEqual({
      ...routing,
      account: 'claude-work',
      model: 'claude-opus-5-6',
      settings: { context_window: 9 },
      apply_immediately: false,
    });
    const inherited = bulkModelInput(undefined, { ...target, account: claude, model: 'claude-opus-5-6', preset: 'opus', applyImmediately: true });
    expect(inherited).toEqual({ model: 'claude-opus-5-6', preset: 'opus', settings: {}, apply_immediately: true });
    expect('account' in inherited).toBe(false);
  });

  it('changes the account alone, keeping an explicit or inherited model and preset', () => {
    const own = { account: 'claude-work', model: 'claude-opus-5-5', preset: 'opus', settings: { context_window: 9 }, ...routing };
    expect(bulkAccountInput(own, { ...target, account: max2 })).toEqual({
      ...routing,
      account: 'claude-max-2',
      model: 'claude-opus-5-5',
      preset: 'opus',
      settings: { context_window: 9 },
      apply_immediately: false,
    });
    const inherited = bulkAccountInput({ settings: { context_window: 9 } }, { account: max2, keepSettings: false, applyImmediately: false });
    expect(inherited).toEqual({ account: 'claude-max-2', settings: {}, apply_immediately: false });
  });

  it('keeps the routing when changing both', () => {
    const own = { account: 'claude-work', model: 'claude-opus-5-5', settings: {}, ...routing };
    expect(bulkInput(own, { ...target, account: max2, model: 'claude-opus-5-6', preset: '' })).toEqual({
      ...routing,
      account: 'claude-max-2',
      model: 'claude-opus-5-6',
      settings: {},
      apply_immediately: false,
    });
    expect(bulkInput(undefined, { ...target, account: max2, model: 'x', preset: '' })).toEqual({
      account: 'claude-max-2', model: 'x', settings: {}, apply_immediately: false,
    });
  });
});

describe('bulk auto switch', () => {
  const max1 = account('claude-max-1', 'claude-acp', 'anthropic', 'adjutant-acp');
  const gemini = account('gemini', 'google-api', 'google');
  const row = (id: string, acct: string, autoSwitch?: AutoSwitch): AgentRow => ({
    agent: agent(id), teamName: 'T', category: 'other', editable: true,
    profile: {
      agent_id: id, team_id: 't',
      ...(autoSwitch ? { profile: { settings: {}, auto_switch: autoSwitch } } : {}),
      effective: {
        account: acct, account_kind: 'k', runtime: 'r', harness: 'h', provider: 'p', model: 'm', settings: {},
        profile_revision: 1, restart_requested_revision: 0,
      },
    },
  });
  const on: AutoSwitch = { enabled: true, accounts: [{ account: 'claude-max-1' }, { account: 'gemini', model: 'gemini-3' }] };

  it('sends the own profile and routing back untouched, never applying at once', () => {
    const own = {
      account: 'claude-work', model: 'claude-opus-5-5', preset: 'opus', settings: { temperature: 1, context_window: 9 },
      canonical_model: 'claude-opus-5-5', strategy: 'balance', avoid_cold_start: false, allowed_accounts: ['claude-work'],
      denied_accounts: ['gemini'], allow_overflow: true,
    };
    const stored = { ...own, auto_switch: { enabled: false }, updated_by: 'x', updated_at: 'y' };
    expect(bulkAutoSwitchInput(stored, on)).toEqual({ ...own, auto_switch: on, apply_immediately: false });
  });

  it('keeps the team default inherited', () => {
    expect(bulkAutoSwitchInput(undefined, on)).toEqual({ settings: {}, auto_switch: on, apply_immediately: false });
    expect(bulkAutoSwitchInput({ model: 'm', settings: {} }, on)).toEqual({ model: 'm', settings: {}, auto_switch: on, apply_immediately: false });
  });

  it('turns off, keeping the list', () => {
    const off = { ...on, enabled: false };
    expect(bulkAutoSwitchInput({ account: 'a', model: 'm', settings: {}, auto_switch: on }, off)).toEqual({
      account: 'a', model: 'm', settings: {}, auto_switch: off, apply_immediately: false,
    });
  });

  it('starts from the shared setting, or else from the current accounts', () => {
    const accounts = [claude, max1, gemini];
    expect(bulkAutoSwitchForm([row('a', 'gemini', on), row('b', 'claude-work', on)], accounts)).toEqual({
      enabled: true, accounts: [{ account: 'claude-max-1', model: '' }, { account: 'gemini', model: 'gemini-3' }],
    });
    const current = { enabled: true, accounts: [{ account: 'gemini', model: '' }, { account: 'claude-work', model: '' }] };
    expect(bulkAutoSwitchForm([row('a', 'gemini', on), row('b', 'claude-work'), row('c', 'gemini')], accounts)).toEqual(current);
    expect(bulkAutoSwitchForm([row('a', 'gemini', on), row('b', 'claude-work', { ...on, enabled: false })], accounts)).toEqual(current);
    const many = Array.from({ length: 20 }, (_, i) => account(`acct-${i}`, 'k', 'p'));
    expect(bulkAutoSwitchForm(many.map((a) => row(a.name, a.name)), many).accounts).toHaveLength(16);
  });

  it('counts the agents on accounts outside the list', () => {
    const form = { enabled: true, accounts: [{ account: 'gemini', model: '' }] };
    expect(offListAccounts([row('a', 'gemini'), row('b', 'x'), row('c', 'x'), row('d', '')], form)).toEqual([{ account: 'x', agents: 2 }]);
  });

  it('filters by the setting; an unreadable profile is neither on nor off', () => {
    const rows = [row('a', 'x', on), row('b', 'x'), row('c', 'x', { ...on, enabled: false }), { ...row('d', 'x'), profile: undefined, error: 'no' }];
    const ids = (autoSwitch: 'on' | 'off' | '') => filterRows(rows, [], { ...NO_FILTERS, autoSwitch }).map((r) => r.agent.ID);
    expect(ids('')).toEqual(['a', 'b', 'c', 'd']);
    expect(ids('on')).toEqual(['a']);
    expect(ids('off')).toEqual(['b', 'c']);
    expect(autoSwitchState(rows[3])).toBeUndefined();
    expect(hasFilters({ ...NO_FILTERS, autoSwitch: 'off' })).toBe(true);
  });
});
