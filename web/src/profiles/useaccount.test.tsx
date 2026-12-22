// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { render } from '@solidjs/web';
import { mount, unmount } from '../index';
import { HiveClient, type ProviderAccount } from '../api';
import { type Call, button, choose, click, fakeHive, fieldAttr, menu, modals, type as typeIn } from '../testing';
import { createProfilesStore } from './store';
import { MODELS_POLL_MS, MODELS_WAIT_MS, UseAccountDrawer } from './UseAccount';

const account = (name: string): ProviderAccount => ({
  name, kind: 'claude-acp', credential_ref: name, runtime: 'adjutant-acp', harness: 'claude', provider: 'anthropic',
  base_url: '', description: '', created_at: '', updated_at: '',
}) as ProviderAccount;

const team = (ID: string, Name: string) => ({ ID, Name, CreatedAt: '', UpdatedAt: '' });
const model = (id: string) => ({ id, settings: {}, discovered_at: '', last_seen_at: '' });

type Spec = Record<string, unknown>;

describe('choosing a model and the teams of an account', () => {
  let el: HTMLElement;
  let accounts: ProviderAccount[];
  let teams: ReturnType<typeof team>[];
  let defaults: Record<string, Spec | undefined>;
  let models: ReturnType<typeof model>[];
  /** Teams whose default cannot be saved. */
  let refuse: Set<string>;
  let hive: ReturnType<typeof fakeHive>;
  let dispose: (() => void) | undefined;

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] });
    accounts = [];
    teams = [team('tm_local', 'local-workers'), team('tm_a', 'Alpha'), team('tm_b', 'Beta')];
    defaults = {};
    models = [model('claude-haiku-5-5'), model('claude-opus-5-5')];
    refuse = new Set();
    el = document.createElement('div');
    document.body.append(el);
  });

  afterEach(() => {
    if (dispose) dispose();
    else unmount(el);
    dispose = undefined;
    el.remove();
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  function stub(routes: Record<string, unknown> = {}) {
    const profile = (id: string) => ({ team_id: id, profile: defaults[id] });
    hive = fakeHive({
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/catalog/credentials': { credentials: [] },
      '/v1/catalog/sign-in-settings': { default_keeper: '', local_worker_team_id: 'tm_local' },
      '/v1/catalog/accounts': () => accounts,
      'POST /v1/catalog/accounts': ({ body }: Call) => {
        const created = account((body as ProviderAccount).name);
        accounts = [...accounts, created];
        return created;
      },
      '/v1/catalog/accounts/work/models': () => ({ account: 'work', added: 0, models }),
      '/v1/teams': () => teams,
      ...Object.fromEntries(
        teams.flatMap(({ ID }) => [
          [`/v1/teams/${ID}/profile`, () => profile(ID)],
          [`PUT /v1/teams/${ID}/profile`, ({ body }: Call) => {
            if (refuse.has(ID)) return { $status: 403, detail: 'not your team' };
            defaults[ID] = body as Spec;
            return profile(ID);
          }],
        ]),
      ),
      ...routes,
    });
  }

  async function open(routes?: Record<string, unknown>) {
    accounts = [account('work')];
    stub(routes);
    mount(el, { apiBase: '', route: '/hive/accounts' });
    await vi.waitFor(() => button('Edit work', el));
    menu(el, 'More actions for work', 'use');
    await vi.waitFor(() => expect(boxes().length).toBeGreaterThan(0));
  }

  const drawer = () => modals(el)[0];
  type Box = HTMLElement & { checked: boolean; disabled: boolean };
  const boxes = () => [...(drawer()?.querySelectorAll<Box>('void-checkbox') ?? [])];
  const box = (id: string) => boxes().find((b) => b.getAttribute('value') === id)!;
  const checked = () => boxes().filter((b) => b.checked).map((b) => b.getAttribute('value'));
  const check = (id: string, on = true) => box(id).dispatchEvent(new CustomEvent('void-change', { detail: { value: id, checked: on } }));
  const chosenModel = () => (drawer().querySelector('void-combobox') as HTMLElement & { value: string }).value;
  const puts = () => hive.writes().filter((c) => c.method === 'PUT');
  const modelsState = () => drawer().querySelector('[data-models-state]')?.getAttribute('data-models-state');

  it('finishes the first account in single-host mode with one confirmation', async () => {
    stub();
    mount(el, { apiBase: '', route: '/hive/accounts' });
    await vi.waitFor(() => button('Add account', el));
    click(button('Add account', el));
    choose(drawer(), 'Kind', 'claude-acp');
    typeIn(drawer(), 'Name', 'work');
    await vi.waitFor(() => expect(drawer().querySelector('void-select')).toBeTruthy());
    const custom = [...drawer().querySelectorAll('void-field')].some((f) => f.getAttribute('label') === 'Credential name');
    if (!custom) choose(drawer(), 'Credential', ' custom');
    typeIn(drawer(), custom ? 'Credential name' : 'Custom credential name', 'work');
    click(button('Add account', drawer()));

    await vi.waitFor(() => expect(checked()).toEqual(['tm_local']));
    await vi.waitFor(() => expect(chosenModel()).toBe('claude-opus-5-5'));
    click(button('Save', drawer()));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    expect(puts()).toEqual([
      {
        method: 'PUT', url: '/v1/teams/tm_local/profile',
        body: { account: 'work', model: 'claude-opus-5-5', settings: {}, apply_immediately: false },
      },
    ]);
  });

  it('never preselects a team that has a default, and shows what it uses', async () => {
    defaults.tm_local = { account: 'old', model: 'gpt-5', canonical_model: 'gpt-5', settings: { context_window: 9, reasoning_effort: 'high' } };
    await open();
    await vi.waitFor(() => expect(chosenModel()).toBe('claude-opus-5-5'));
    expect(checked()).toEqual([]);
    expect(box('tm_local').textContent).toContain('Uses old with gpt-5');

    click(button('Save', drawer()));
    expect(drawer().querySelector('void-field[error="Choose at least one team."]')).toBeTruthy();
    expect(puts()).toEqual([]);

    check('tm_local');
    await vi.waitFor(() => expect(box('tm_local').textContent).toContain('This replaces it and removes its routing rules'));
    click(button('Save', drawer()));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    expect(puts()[0].body).toMatchObject({ account: 'work', settings: { reasoning_effort: 'high' } });
    expect(puts()[0].body).not.toHaveProperty('settings.context_window');
  });

  it('never offers or preselects a model that is no longer offered', async () => {
    models = [model('claude-haiku-5-5'), { ...model('claude-opus-5-5'), unavailable_since: '2026-12-20T09:00:00Z' } as ReturnType<typeof model>];
    await open();
    await vi.waitFor(() => expect(chosenModel()).toBe('claude-haiku-5-5'));
    const options = [...drawer().querySelectorAll('void-combobox void-option')].map((o) => o.getAttribute('value'));
    expect(options).toEqual(['claude-haiku-5-5']);
  });

  it('does not preselect a team outside local mode', async () => {
    await open({ '/v1/catalog/sign-in-settings': { default_keeper: '', local_worker_team_id: '' } });
    await vi.waitFor(() => expect(chosenModel()).toBe('claude-opus-5-5'));
    expect(checked()).toEqual([]);
  });

  it('does not offer a team whose default could not be read', async () => {
    await open({ '/v1/teams/tm_local/profile': { $status: 500, detail: 'database is down' } });
    expect(box('tm_local').disabled).toBe(true);
    expect(box('tm_local').textContent).toContain('database is down');
    expect(checked()).toEqual([]);
  });

  it('waits for models that are not listed yet, then offers to look again', async () => {
    models = [];
    await open();
    expect(modelsState()).toBe('loading');
    click(button('Save', drawer()));
    expect(fieldAttr(drawer(), 'Model', 'error')).toBe('Choose a model.');
    expect(puts()).toEqual([]);

    vi.advanceTimersByTime(MODELS_WAIT_MS + MODELS_POLL_MS);
    await vi.waitFor(() => expect(modelsState()).toBe('none'));
    click(button('Look again', drawer()));
    await vi.waitFor(() => expect(modelsState()).toBe('loading'));

    // They arrive while the drawer is open.
    models = [model('claude-opus-5-5')];
    await vi.waitFor(() => {
      vi.advanceTimersByTime(MODELS_POLL_MS);
      expect(chosenModel()).toBe('claude-opus-5-5');
    });
    expect(modelsState()).toBeUndefined();
  });

  it('suggests a model for an Antigravity account without a list, until one arrives', async () => {
    models = [];
    await open({ '/v1/catalog/accounts': () => [{ ...account('work'), kind: 'agy-acp', harness: 'agy', provider: 'google' }] });
    await vi.waitFor(() => expect(modelsState()).toBe('suggested'));
    expect(chosenModel()).toBe('gemini-helium-medium');
    expect(drawer().querySelector('[data-models-state]')!.textContent).toContain('gemini-helium-medium is suggested');

    models = [model('gemini-3-flash')];
    await vi.waitFor(() => {
      vi.advanceTimersByTime(MODELS_POLL_MS);
      expect(chosenModel()).toBe('gemini-3-flash');
    });
    expect(modelsState()).toBeUndefined();
  });

  it('saves the suggested Antigravity model', async () => {
    models = [];
    await open({ '/v1/catalog/accounts': () => [{ ...account('work'), kind: 'agy-acp', harness: 'agy', provider: 'google' }] });
    await vi.waitFor(() => expect(chosenModel()).toBe('gemini-helium-medium'));
    await vi.waitFor(() => expect(checked()).toEqual(['tm_local']));
    click(button('Save', drawer()));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    expect(puts()[0].body).toMatchObject({ account: 'work', model: 'gemini-helium-medium' });
  });

  it('suggests nothing when the Antigravity list could not be read', async () => {
    await open({
      '/v1/catalog/accounts': () => [{ ...account('work'), kind: 'agy-acp', harness: 'agy', provider: 'google' }],
      '/v1/catalog/accounts/work/models': { $status: 500, detail: 'database is down' },
    });
    await vi.waitFor(() => expect(modelsState()).toBe('failed'));
    expect(chosenModel()).not.toBe('gemini-helium-medium');
  });

  it('can be finished later from the accounts list until a team uses the account', async () => {
    models = [];
    await open();
    click(button('Finish later', drawer()));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    expect(hive.writes()).toEqual([]);

    models = [model('claude-opus-5-5')];
    await vi.waitFor(() => click(button('Choose a model for work', el)));
    await vi.waitFor(() => expect(checked()).toEqual(['tm_local']));
    await vi.waitFor(() => expect(chosenModel()).toBe('claude-opus-5-5'));
    click(button('Save', drawer()));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    await vi.waitFor(() => expect(() => button('Choose a model for work', el)).toThrow());
  });

  it('says which teams were set and retries only the others', async () => {
    refuse.add('tm_b');
    await open();
    await vi.waitFor(() => expect(checked()).toEqual(['tm_local']));
    check('tm_b');
    await vi.waitFor(() => expect(checked()).toEqual(['tm_local', 'tm_b']));
    click(button('Save', drawer()));
    const alert = () => drawer().querySelector('[data-teams-failed]')?.textContent ?? '';
    await vi.waitFor(() => expect(alert()).toContain('Set: local-workers.'));
    expect(alert()).toContain('Not set: Beta: Permission denied: not your team');
    await vi.waitFor(() => expect(checked()).toEqual(['tm_b']));

    refuse.clear();
    click(button('Try again', drawer()));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    expect(puts().map((c) => c.url)).toEqual(['/v1/teams/tm_local/profile', '/v1/teams/tm_b/profile', '/v1/teams/tm_b/profile']);
  });

  it('offers only the teams whose default the user may change', async () => {
    const agent = (ID: string, TeamID: string) => ({ ID, Name: ID, TeamID });
    stub({
      '/v1/api-keys': { $status: 403, detail: 'no' },
      '/v1/agents': [agent('one', 'tm_a'), agent('two', 'tm_b')],
      '/v1/agents/one/permissions': {},
      '/v1/agents/two/permissions': { $status: 403, detail: 'no' },
    });
    const store = createProfilesStore(() => new HiveClient(''));
    dispose = render(() => <UseAccountDrawer store={store} account={account('work')} onClose={() => {}} />, el);
    await vi.waitFor(() => expect(boxes().map((b) => b.getAttribute('value'))).toEqual(['tm_a']));
    expect(checked()).toEqual([]);
    expect(drawer().querySelector('[data-teams-refused]')?.textContent).toContain('local-workers, Beta');
  });
});
