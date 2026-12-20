// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { mount, unmount } from '../index';
import { button, choose, click, fakeHive, modals, type as typeIn } from '../testing';

const account = (name: string, kind: string, keeper: string) => ({
  name, kind, credential_ref: name, keeper, runtime: 'r', harness: 'h', provider: 'p', description: '',
  created_at: '', updated_at: '',
});

describe('editing an account', () => {
  let el: HTMLElement;
  afterEach(() => {
    unmount(el);
    el.remove();
    vi.unstubAllGlobals();
  });

  async function edit(a: ReturnType<typeof account>, change: (drawer: Element) => void) {
    const hive = fakeHive({
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/catalog/credentials': { credentials: [{ ref: a.credential_ref }] },
      '/v1/catalog/sign-in-settings': { default_keeper: 'keeper-1' },
      '/v1/catalog/accounts': [a],
      [`PATCH /v1/catalog/accounts/${a.name}`]: a,
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/accounts' });
    await vi.waitFor(() => button(`Edit ${a.name}`, el));
    click(button(`Edit ${a.name}`, el));
    change(modals(el)[0]);
    click(button('Save', modals(el)[0]));
    await vi.waitFor(() => expect(hive.writes().length).toBe(1));
    return hive.writes()[0].body as Record<string, unknown>;
  }

  it.each(['claude-acp', 'anthropic-api'])('keeps the keeper of a %s account when only the description changes', async (kind) => {
    const body = await edit(account('main', kind, 'keeper-9'), (d) => typeIn(d, 'Description', 'new'));
    expect(body).toMatchObject({ description: 'new' });
    expect(body).not.toHaveProperty('keeper');
  });

  it('clears the keeper when the kind changes to one without a sign-in', async () => {
    const body = await edit(account('main', 'openai-chatgpt', 'keeper-9'), (d) => choose(d, 'Kind', 'claude-acp'));
    expect(body).toMatchObject({ kind: 'claude-acp', keeper: '' });
  });

  it('sends the keeper of a ChatGPT account as before', async () => {
    const body = await edit(account('main', 'openai-chatgpt', 'keeper-9'), (d) => typeIn(d, 'Description', 'new'));
    expect(body).toMatchObject({ kind: 'openai-chatgpt', keeper: 'keeper-9' });
  });
});
