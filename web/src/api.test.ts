import { afterEach, describe, expect, it, vi } from 'vitest';
import { HiveClient } from './api';

const respond = (status: number, body?: unknown) => {
  const fetch = vi.fn(async (_url: string, _init: RequestInit) => new Response(body === undefined ? null : JSON.stringify(body), { status }));
  vi.stubGlobal('fetch', fetch);
  return fetch;
};

afterEach(() => vi.unstubAllGlobals());

describe('HiveClient', () => {
  it('writes through the host base with the host session', async () => {
    const fetch = respond(200, {});
    const input = { model: 'm', settings: {}, apply_immediately: true };
    await new HiveClient('/api/hive/').putAgentProfile('a/b', input);
    const [url, init] = fetch.mock.calls[0];
    expect(url).toBe('/api/hive/v1/agents/a%2Fb/profile');
    expect(init).toMatchObject({ method: 'PUT', credentials: 'include', body: JSON.stringify(input) });
  });

  it('passes apply_immediately as a query on delete and accepts 204', async () => {
    const fetch = respond(200, {});
    await new HiveClient('').deleteTeamProfile('t', true);
    expect(fetch.mock.calls[0][0]).toBe('/v1/teams/t/profile?apply_immediately=true');
    respond(204);
    await expect(new HiveClient('').deleteAccount('a')).resolves.toBeUndefined();
  });

  it('reports the server detail and its causes', async () => {
    respond(422, { title: 'Unprocessable', detail: 'validation failed', errors: [{ location: 'body.name', message: 'too long' }] });
    await expect(new HiveClient('').listAccounts()).rejects.toMatchObject({
      status: 422,
      message: 'validation failed (body.name: too long)',
    });
  });

  it('lists no credentials when the server has none or lacks the endpoint', async () => {
    const credentials = [{ source: 'secret', ref: 'a', last_seen_at: '' }];
    respond(200, { credentials });
    expect(await new HiveClient('').listCredentials()).toEqual(credentials);
    respond(200, { credentials: null });
    expect(await new HiveClient('').listCredentials()).toEqual([]);
    respond(404, {});
    expect(await new HiveClient('').listCredentials()).toEqual([]);
    respond(500, {});
    await expect(new HiveClient('').listCredentials()).rejects.toMatchObject({ status: 500 });
  });

  it('treats only a refusal as missing permission', async () => {
    respond(403, {});
    expect(await new HiveClient('').canManageCatalog()).toBe(false);
    respond(500, {});
    expect(await new HiveClient('').canManageCatalog()).toBe(true);
    respond(200, []);
    expect(await new HiveClient('').canManageAgent('a')).toBe(true);
  });
  it('reads no active rollout as undefined and posts rollout changes', async () => {
    respond(404, { detail: 'no active account rollout' });
    await expect(new HiveClient('').getRollout('active')).resolves.toBeUndefined();
    respond(403, { detail: 'denied' });
    await expect(new HiveClient('').getRollout('active')).rejects.toMatchObject({ status: 403 });
    const fetch = respond(200, { id: 'r1' });
    await new HiveClient('').skipRolloutAgent('r1', 'a/b');
    expect(fetch.mock.calls[0][0]).toBe('/v1/account-rollouts/r1/skip/a%2Fb');
    expect(fetch.mock.calls[0][1]).toMatchObject({ method: 'POST', body: undefined });
  });
});
