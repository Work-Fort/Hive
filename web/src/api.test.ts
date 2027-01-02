import { afterEach, describe, expect, it, vi } from 'vitest';
import { HiveClient } from './api';

const respond = (status: number, body?: unknown) => {
  const fetch = vi.fn(async (_url: string, _init: RequestInit) => new Response(body === undefined ? null : JSON.stringify(body), { status }));
  vi.stubGlobal('fetch', fetch);
  return fetch;
};

afterEach(() => vi.unstubAllGlobals());

const body = { title: 'T', content: '# c' };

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

  it('reads and writes document attachments', async () => {
    const hive = new HiveClient('/api/hive/');
    let fetch = respond(200, {});
    expect(await hive.listDocumentAttachments('d/1')).toEqual([]);
    expect(fetch.mock.calls[0][0]).toBe('/api/hive/v1/documents/d%2F1/attachments');
    // Without an object storage, the file goes to Hive.
    fetch = respond(201, { id: 'a' });
    fetch.mockImplementationOnce(async () => new Response('{}', { status: 405 }));
    await hive.uploadDocumentAttachment('d', new File(['x'], 'x.txt'));
    expect(fetch.mock.calls.map((c) => c[0])).toEqual(['/uploads', ''].map((p) => `/api/hive/v1/documents/d/attachments${p}`));
    expect(fetch.mock.calls[1][1]).toMatchObject({ method: 'POST', credentials: 'include' });
    // The browser adds the type, with the boundary.
    expect(fetch.mock.calls[1][1].headers).toEqual({ Accept: 'application/json' });
    expect(fetch.mock.calls[1][1].body).toBeInstanceOf(FormData);
    fetch = respond(204);
    await hive.deleteDocumentAttachment('d', 'a/b');
    expect(fetch.mock.calls[0]).toMatchObject(['/api/hive/v1/documents/d/attachments/a%2Fb', { method: 'DELETE' }]);
    expect(hive.documentAttachmentUrl('d', 'a/b')).toBe('/api/hive/v1/documents/d/attachments/a%2Fb');
    expect(hive.documentAttachmentUrl('d', 'a', { inline: true })).toBe('/api/hive/v1/documents/d/attachments/a?inline=1');
  });

  describe('direct attachment uploads', () => {
    const target = {
      upload_id: 'upl_1', upload_url: 'https://storage.example.com/k?X-Amz-Signature=s', method: 'PUT',
      headers: { 'Content-Length': '1', 'Content-Type': 'application/octet-stream', 'If-None-Match': '*' },
    };
    /** Answers the calls in turn; an Error is a lost answer. */
    const answers = (...list: (Response | Error)[]) => {
      const fetch = vi.fn(async (_url: string, _init: RequestInit = {}) => {
        const next = list.shift()!;
        if (next instanceof Error) throw next;
        return next;
      });
      vi.stubGlobal('fetch', fetch);
      return fetch;
    };
    const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });
    const file = new File(['x'], 'x.png', { type: 'image/png' });
    const base = '/v1/documents/d/attachments/uploads';

    it('sends the file to the storage without credentials, then commits', async () => {
      const fetch = answers(json(target, 201), new Response(), json({ id: 'a' }));
      expect(await new HiveClient('').uploadDocumentAttachment('d', file)).toEqual({ id: 'a' });
      expect(fetch.mock.calls.map((c) => c[0])).toEqual([base, target.upload_url, `${base}/upl_1/commit`]);
      expect(JSON.parse(fetch.mock.calls[0][1]!.body as string)).toEqual({ filename: 'x.png', content_type: 'image/png', size_bytes: '1' });
      const put = fetch.mock.calls[1][1]!;
      expect(put).toMatchObject({ method: 'PUT', credentials: 'omit', referrerPolicy: 'no-referrer', body: file });
      // Scripts can't set Content-Length, and nothing else of the page goes along.
      expect(put.headers).toEqual({ 'Content-Type': 'application/octet-stream', 'If-None-Match': '*' });
    });

    it('sends the commit again after a lost answer', async () => {
      const fetch = answers(json(target), new Response(), new TypeError('network'), json({ id: 'a' }));
      expect(await new HiveClient('').uploadDocumentAttachment('d', file)).toEqual({ id: 'a' });
      expect(fetch.mock.calls[3][0]).toBe(fetch.mock.calls[2][0]);
    });

    it('does not fall back or commit after a refusal', async () => {
      for (const [list, status, calls] of [
        [[json({ detail: 'no room' }, 409)], 409, 1],
        [[json(target), new Response('', { status: 403 })], 403, 2],
        [[json(target), new Response(), json({ detail: 'expired' }, 410)], 410, 3],
      ] as const) {
        const fetch = answers(...list);
        await expect(new HiveClient('').uploadDocumentAttachment('d', file)).rejects.toMatchObject({ status });
        expect(fetch).toHaveBeenCalledTimes(calls);
      }
    });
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

  it.each<[string, (c: HiveClient) => Promise<unknown>, string, string, unknown?]>([
    ['listProjects', (c) => c.listProjects(), 'GET', '/v1/projects'],
    ['listProjects by team', (c) => c.listProjects('t 1'), 'GET', '/v1/projects?team_id=t%201'],
    ['createProject', (c) => c.createProject({ name: 'p', team_id: 't' }), 'POST', '/v1/projects', { name: 'p', team_id: 't' }],
    ['deleteProject', (c) => c.deleteProject('pr/1'), 'DELETE', '/v1/projects/pr%2F1'],
    ['listBasePrompts', (c) => c.listBasePrompts(), 'GET', '/v1/base-prompts'],
    ['listBasePrompts by team', (c) => c.listBasePrompts('t'), 'GET', '/v1/base-prompts?team_id=t'],
    ['createBasePrompt', (c) => c.createBasePrompt({ name: 'n', content: 'c' }), 'POST', '/v1/base-prompts', { name: 'n', content: 'c' }],
    ['getBasePrompt', (c) => c.getBasePrompt('bp_1'), 'GET', '/v1/base-prompts/bp_1'],
    ['updateBasePrompt', (c) => c.updateBasePrompt('bp_1', { enabled: false }), 'PATCH', '/v1/base-prompts/bp_1', { enabled: false }],
    ['deleteBasePrompt', (c) => c.deleteBasePrompt('bp_1'), 'DELETE', '/v1/base-prompts/bp_1'],
    ['listOrgMemory', (c) => c.listOrgMemory(), 'GET', '/v1/org/memory'],
    ['createOrgMemory', (c) => c.createOrgMemory(body), 'POST', '/v1/org/memory', body],
    ['updateOrgMemory', (c) => c.updateOrgMemory('d', body), 'PUT', '/v1/org/memory/d', body],
    ['deleteOrgMemory', (c) => c.deleteOrgMemory('d'), 'DELETE', '/v1/org/memory/d'],
    ['listTeamMemory', (c) => c.listTeamMemory('t'), 'GET', '/v1/teams/t/memory'],
    ['createTeamMemory', (c) => c.createTeamMemory('t', body), 'POST', '/v1/teams/t/memory', body],
    ['updateTeamMemory', (c) => c.updateTeamMemory('t', 'd', body), 'PUT', '/v1/teams/t/memory/d', body],
    ['deleteTeamMemory', (c) => c.deleteTeamMemory('t', 'd'), 'DELETE', '/v1/teams/t/memory/d'],
    ['listProjectMemory', (c) => c.listProjectMemory('p'), 'GET', '/v1/projects/p/memory'],
    ['createProjectMemory', (c) => c.createProjectMemory('p', body), 'POST', '/v1/projects/p/memory', body],
    ['updateProjectMemory', (c) => c.updateProjectMemory('p', 'd', body), 'PUT', '/v1/projects/p/memory/d', body],
    ['deleteProjectMemory', (c) => c.deleteProjectMemory('p', 'd'), 'DELETE', '/v1/projects/p/memory/d'],
    ['createAgentMemory', (c) => c.createAgentMemory('a', body), 'POST', '/v1/agents/a/memory', body],
    ['countMemory', (c) => c.countMemory(), 'GET', '/v1/memory/counts'],
    ['searchMemory', (c) => c.searchMemory('a b', { level: 'project', owner: 'hive', limit: 5 }), 'GET', '/v1/memory/search?q=a+b&level=project&owner=hive&limit=5'],
    ['updateDocument', (c) => c.updateDocument('d', body), 'PUT', '/v1/documents/d', body],
    ['deleteDocument', (c) => c.deleteDocument('d'), 'DELETE', '/v1/documents/d'],
    [
      'updateAgent',
      (c) => c.updateAgent('a', { name: 'A', team_id: 't', model: 'm', runtime: 'r', project: '' }),
      'PUT',
      '/v1/agents/a',
      { name: 'A', team_id: 't', model: 'm', runtime: 'r', project: '' },
    ],
  ])('%s', async (_name, call, method, url, sent) => {
    const fetch = respond(200, {});
    await call(new HiveClient(''));
    const [gotURL, init] = fetch.mock.calls[0];
    expect(gotURL).toBe(url);
    expect(init.method).toBe(method);
    expect(init.body).toBe(sent === undefined ? undefined : JSON.stringify(sent));
  });
});

