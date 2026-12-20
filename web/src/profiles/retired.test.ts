import { describe, expect, it } from 'vitest';
import type { DiscoveredModel, ModelPreset, ProviderAccount } from '../api';
import { modelChoices, modelOptionGroups, suggestModel } from './model';

const m = (id: string, extra: Partial<DiscoveredModel> = {}): DiscoveredModel =>
  ({ id, settings: {}, discovered_at: '', last_seen_at: '2026-12-20T10:00:00Z', ...extra }) as DiscoveredModel;
const gone = { unavailable_since: '2026-12-20T09:00:00Z' };
const account = { name: 'work', provider: 'anthropic' } as ProviderAccount;
const preset = { provider_pattern: 'anthropic', model_pattern: 'claude-opus-4-6' } as ModelPreset;
const hide = (model: string) => ({ provider_pattern: 'anthropic', model_pattern: model, hidden: true }) as ModelPreset;

describe('models no longer offered', () => {
  const list = [m('claude-opus-4-6', gone), m('claude-opus-5-5'), m('claude-sonnet-4-6'), m('claude-sonnet-5-5'), m('gpt-x')];

  it('are never offered, also not as Curated or Used by other agents', () => {
    const c = modelChoices(account, [preset], list, ['claude-opus-4-6', 'other']);
    expect(c.retired).toEqual(['claude-opus-4-6']);
    expect(c.curated).toEqual([]);
    expect(c.inUse).toEqual(['other']);
    const ids = modelOptionGroups(c).flatMap((g) => g.options.map((o) => o.value));
    expect(ids).not.toContain('claude-opus-4-6');
    expect(c.refreshedAt).toBe('2026-12-20T10:00:00Z');
  });

  it('are not preselected, even when agents use them', () => {
    expect(suggestModel([m('claude-opus-5-5', gone), m('claude-sonnet-5-5')], ['claude-opus-5-5'])).toBe('claude-sonnet-5-5');
    expect(suggestModel([m('a', gone)])).toBeUndefined();
  });

  it('leave the newest of each Claude family first and older ones in their own group', () => {
    const groups = modelOptionGroups(modelChoices(account, [], list, [])).map((g) => [g.label, g.options.map((o) => o.value)]);
    expect(groups).toEqual([
      ['Newest of each family', ['claude-opus-5-5', 'claude-sonnet-5-5']],
      ['Discovered on this account', ['gpt-x']],
      ['Older versions', ['claude-sonnet-4-6']],
    ]);
  });

  it('include hidden models, also through Curated and Used by other agents', () => {
    const l = [m('claude-haiku-4-5', { hidden: true }), m('claude-opus-5-5'), m('claude-sonnet-5-5')];
    const c = modelChoices(account, [hide('claude-haiku-4-5'), hide('claude-opus-4-5'), hide('claude-fable-*')], l, ['claude-opus-4-5', 'other']);
    expect(c.retired.sort()).toEqual(['claude-haiku-4-5', 'claude-opus-4-5']);
    expect(c.curated).toEqual([]);
    expect(c.inUse).toEqual(['other']);
    const ids = modelOptionGroups(c).flatMap((g) => g.options.map((o) => o.value));
    expect(ids).toEqual(['claude-opus-5-5', 'claude-sonnet-5-5', 'other']);
    expect(suggestModel([m('claude-haiku-4-5', { hidden: true })])).toBeUndefined();
  });
});
