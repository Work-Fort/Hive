// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import { mount, unmount } from './index';
import { documentIDFromRoute } from './App';
import { domain, fakeHive } from './testing';
import type { Document } from './api';

const ID = {
  org: 'doc_00000000000000a1',
  team: 'doc_00000000000000b2',
  project: 'doc_00000000000000c3',
  agent: 'doc_00000000000000d4',
  role: 'doc_00000000000000e5',
  gone: 'doc_00000000000000f6',
  secret: 'doc_0000000000000a07',
  slow: 'doc_0000000000000b08',
};

const doc = (id: string, kind: string, title: string, extra: Partial<Document> = {}): Document => ({
  ID: id, Kind: kind, Title: title, Content: `body of ${title}`, RoleID: '', AgentID: '',
  CreatedAt: '2026-01-01T00:00:00Z', UpdatedAt: '2026-01-01T00:00:00Z', ...extra,
});

const docs: Record<string, Document> = {
  [ID.org]: doc(ID.org, 'org_memory', 'Org doc'),
  [ID.team]: doc(ID.team, 'team_memory', 'Team two doc', { TeamID: 't2' }),
  [ID.project]: doc(ID.project, 'project_memory', 'Project two doc', { ProjectID: 'pr2' }),
  [ID.agent]: doc(ID.agent, 'memory', 'Agent two doc', { AgentID: 'a2' }),
  [ID.role]: doc(ID.role, 'role', 'Reviewer guide', { RoleID: 'r2' }),
};

describe('documentIDFromRoute', () => {
  it.each([
    [`/hive/documents/${ID.org}`, ID.org],
    [`hive/documents/${ID.org}/`, ID.org],
    [`/forts/kaz/hive/documents/${ID.org}`, ID.org],
    [`/hive/memory/${ID.org}`, ID.org],
    [`/forts/kaz/hive/memory/${ID.org}?x=1#y`, ID.org],
    ['/hive/documents/doc_XYZ', undefined],
    ['/hive/documents/doc_00000000000000A1', undefined],
    ['/hive/memory', undefined],
    ['/hive/roles', undefined],
    [undefined, undefined],
  ])('%s -> %s', (route, want) => {
    expect(documentIDFromRoute(route)).toBe(want);
  });
});

describe('document deep links', () => {
  let el: HTMLElement;
  let hive: ReturnType<typeof fakeHive>;

  const setup = (route?: string, extra: Record<string, unknown> = {}) => {
    const routes: Record<string, unknown> = {
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': [{ ID: 't1', Name: 'Team One' }, { ID: 't2', Name: 'Team Two' }],
      '/v1/roles': [{ ID: 'r1', Name: 'developer' }, { ID: 'r2', Name: 'reviewer' }],
      '/v1/agents': [{ ID: 'a1', Name: 'Agent One', TeamID: 't1' }, { ID: 'a2', Name: 'Agent Two', TeamID: 't1' }],
      '/v1/projects': [{ ID: 'pr1', Name: 'hive', TeamID: 't1' }, { ID: 'pr2', Name: 'flow', TeamID: 't2' }],
      '/v1/org/memory': [docs[ID.org]],
      '/v1/teams/t1/memory': [doc('doc_1111111111111111', 'team_memory', 'Team one doc')],
      '/v1/teams/t2/memory': [docs[ID.team]],
      '/v1/projects/pr1/memory': [],
      '/v1/projects/pr2/memory': [docs[ID.project]],
      '/v1/agents/a1/memory': [],
      '/v1/agents/a2/memory': [docs[ID.agent]],
      '/v1/roles/r1/documents': [doc('doc_2222222222222222', 'role', 'Dev guide', { RoleID: 'r1' })],
      '/v1/roles/r2/documents': [docs[ID.role]],
      [`/v1/documents/${ID.gone}`]: { $status: 404, detail: 'not found' },
      [`/v1/documents/${ID.secret}`]: { $status: 403, detail: 'denied' },
      ...Object.fromEntries(Object.values(docs).map((d) => [`/v1/documents/${d.ID}`, d])),
      ...extra,
    };
    hive = fakeHive(routes);
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route });
  };

  afterEach(() => {
    unmount(el);
    el.remove();
    vi.unstubAllGlobals();
  });

  const tab = (v: string) => domain(el, v);
  const activeSection = () => el.querySelector('void-page[data-domain]:not([hidden])')?.getAttribute('data-domain');
  const shownDoc = () => tab('memory').querySelector('[aria-label="Document content"]')?.textContent ?? '';
  const memoryLevel = () => {
    const c = tab('memory').querySelector('void-segmented-control[aria-label="Memory level"]') as (HTMLElement & { value?: string }) | null;
    return c?.value ?? c?.getAttribute('value');
  };
  const alert = () => el.querySelector('void-alert[aria-label="Document link"]');
  const deepLink = (detail: Record<string, string>) => {
    window.dispatchEvent(new CustomEvent('workfort:deep-link', { detail }));
    flush();
  };

  const memoryCases: [string, string, string, string][] = [
    ['org_memory', ID.org, 'org', 'body of Org doc'],
    ['team_memory', ID.team, 'team', 'body of Team two doc'],
    ['project_memory', ID.project, 'project', 'body of Project two doc'],
    ['memory', ID.agent, 'agent', 'body of Agent two doc'],
  ];

  it.each(memoryCases)('opens %s from the initial route', async (_kind, id, level, body) => {
    setup(`/forts/kaz/hive/documents/${id}`);
    await vi.waitFor(() => expect(shownDoc()).toContain(body));
    expect(activeSection()).toBe('memory');
    expect(memoryLevel()).toBe(level);
    expect(hive.calls.some((c) => c.url === `/v1/documents/${id}`)).toBe(true);
  });

  it.each(memoryCases)('opens %s from a workfort:deep-link event', async (_kind, id, level, body) => {
    setup('/hive');
    await vi.waitFor(() => expect(hive.calls.some((c) => c.url === '/v1/roles')).toBe(true));
    deepLink({ path: `/hive/memory/${id}` });
    await vi.waitFor(() => expect(shownDoc()).toContain(body));
    expect(activeSection()).toBe('memory');
    expect(memoryLevel()).toBe(level);
  });

  /** The deep-linked document, marked in its role's drawer. */
  const highlighted = () => tab('roles').querySelector('void-drawer tr[data-doc-id][aria-current="true"]');

  it('opens a role document from the initial route and highlights it', async () => {
    setup(`/hive/documents/${ID.role}`);
    await vi.waitFor(() => expect(highlighted()?.getAttribute('data-doc-id')).toBe(ID.role));
    expect(activeSection()).toBe('roles');
    // refreshAll finishing later keeps the deep-linked role.
    await new Promise((r) => setTimeout(r, 20));
    flush();
    expect(highlighted()?.textContent).toContain('Reviewer guide');
    expect(tab('roles').textContent).not.toContain('Dev guide');
  });

  it('opens a role document from a deep-link event via serviceRoute', async () => {
    setup('/hive');
    await vi.waitFor(() => expect(hive.calls.some((c) => c.url === '/v1/roles')).toBe(true));
    deepLink({ serviceRoute: `/hive/documents/${ID.role}` });
    await vi.waitFor(() => expect(highlighted()?.getAttribute('data-doc-id')).toBe(ID.role));
    expect(activeSection()).toBe('roles');
  });

  it('keeps the deep-linked role when another role loads slowly', async () => {
    let releaseR1!: () => void;
    let releaseDoc!: () => void;
    const r1Gate = new Promise<void>((r) => (releaseR1 = r));
    const docGate = new Promise<void>((r) => (releaseDoc = r));
    setup(`/hive/documents/${ID.role}`, {
      '/v1/roles/r1/documents': async () => {
        await r1Gate;
        return [doc('doc_2222222222222222', 'role', 'Dev guide', { RoleID: 'r1' })];
      },
      [`/v1/documents/${ID.role}`]: async () => {
        await docGate;
        return docs[ID.role];
      },
    });
    releaseDoc();
    await vi.waitFor(() => expect(highlighted()?.getAttribute('data-doc-id')).toBe(ID.role));
    // The role list reads another role's documents, slowly, after the drawer opened.
    expect(hive.calls.some((c) => c.url === '/v1/roles/r1/documents')).toBe(true);
    releaseR1();
    await new Promise((r) => setTimeout(r, 20));
    flush();
    expect(tab('roles').textContent).toContain('Reviewer guide');
    expect(tab('roles').textContent).not.toContain('Dev guide');
  });

  it.each([
    [ID.gone, 'Document not found'],
    [ID.secret, 'Permission denied'],
    ['doc_0000000000000c09', 'Document could not be opened'],
  ])('shows a dismissible alert for %s', async (id, title) => {
    setup(`/hive/documents/${id}`, { [`/v1/documents/doc_0000000000000c09`]: { $status: 500, detail: 'boom' } });
    await vi.waitFor(() => expect(alert()?.querySelector('void-alert-title')?.textContent).toBe(title));
    expect(alert()?.textContent).toContain(id);
    alert()!.dispatchEvent(new CustomEvent('void-close', { cancelable: true }));
    flush();
    expect(alert()).toBeNull();
  });

  it('ignores a stale answer for an older deep link', async () => {
    let release!: () => void;
    const gate = new Promise<void>((r) => (release = r));
    setup(`/hive/documents/${ID.slow}`, {
      [`/v1/documents/${ID.slow}`]: async () => {
        await gate;
        return doc(ID.slow, 'role', 'Slow', { RoleID: 'r1' });
      },
    });
    deepLink({ rawRoute: `/forts/kaz/hive/documents/${ID.team}` });
    await vi.waitFor(() => expect(shownDoc()).toContain('body of Team two doc'));
    release();
    await new Promise((r) => setTimeout(r, 20));
    flush();
    expect(activeSection()).toBe('memory');
    expect(highlighted()).toBeNull();
  });
});

describe('agent deep links', () => {
  let el: HTMLElement;
  let hive: ReturnType<typeof fakeHive>;
  let releaseAgents: () => void = () => {};

  const agents = [
    { ID: 'a1', Name: 'Agent One', TeamID: 't1' },
    { ID: 'agent two', Name: 'Agent Two', TeamID: 't1' },
  ];

  const setup = (route?: string, opts: { slow?: boolean } = {}) => {
    const gate = new Promise<void>((r) => (releaseAgents = r));
    hive = fakeHive({
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': [{ ID: 't1', Name: 'Team One' }],
      '/v1/agents': opts.slow
        ? async () => {
            await gate;
            return agents;
          }
        : agents,
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route });
  };

  afterEach(() => {
    releaseAgents();
    unmount(el);
    el.remove();
    vi.unstubAllGlobals();
  });

  const activeSection = () => el.querySelector('void-page[data-domain]:not([hidden])')?.getAttribute('data-domain');
  const inspector = () => el.querySelector('void-drawer[aria-label^="Agent "]');
  const alert = () => el.querySelector('void-alert[aria-label="Agent link"]');
  const deepLink = (detail: Record<string, string>) => {
    window.dispatchEvent(new CustomEvent('workfort:deep-link', { detail }));
    flush();
  };
  const settle = async () => {
    await new Promise((r) => setTimeout(r, 20));
    flush();
  };

  it('opens the inspector from the initial route', async () => {
    setup('/forts/kaz/hive/agents/a1');
    await vi.waitFor(() => expect(inspector()?.getAttribute('aria-label')).toBe('Agent Agent One'));
    expect(activeSection()).toBe('agents');
    expect(alert()).toBeNull();
  });

  it('waits for the roster before resolving the initial route', async () => {
    setup('/hive/agents/agent%20two', { slow: true });
    await settle();
    expect(inspector()).toBeNull();
    expect(alert()).toBeNull();
    releaseAgents();
    await vi.waitFor(() => expect(inspector()?.getAttribute('aria-label')).toBe('Agent Agent Two'));
  });

  it('opens the inspector from a workfort:deep-link event', async () => {
    setup('/hive/teams');
    await vi.waitFor(() => expect(hive.calls.some((c) => c.url === '/v1/agents')).toBe(true));
    expect(activeSection()).toBe('teams');
    deepLink({ serviceRoute: '/hive/agents/a1' });
    await vi.waitFor(() => expect(inspector()?.getAttribute('aria-label')).toBe('Agent Agent One'));
    expect(activeSection()).toBe('agents');
  });

  it('shows a dismissible alert for an agent missing from the roster', async () => {
    setup('/hive/memory');
    await settle();
    deepLink({ path: '/hive/agents/ghost' });
    await vi.waitFor(() => expect(alert()?.querySelector('void-alert-title')?.textContent).toBe('Agent not found'));
    expect(alert()?.textContent).toContain('ghost');
    expect(activeSection()).toBe('agents');
    expect(inspector()).toBeNull();
    alert()!.dispatchEvent(new CustomEvent('void-close', { cancelable: true }));
    flush();
    expect(alert()).toBeNull();
  });

  it('drops a pending link on a newer deep link', async () => {
    setup('/hive/agents/a1', { slow: true });
    await settle();
    deepLink({ rawRoute: '/forts/kaz/hive/teams' });
    releaseAgents();
    await settle();
    await settle();
    expect(activeSection()).toBe('teams');
    expect(inspector()).toBeNull();
    expect(alert()).toBeNull();
  });

  it('lets the newest of two agent links win', async () => {
    setup('/hive/agents/a1', { slow: true });
    await settle();
    deepLink({ path: '/hive/agents/agent%20two' });
    releaseAgents();
    await vi.waitFor(() => expect(inspector()?.getAttribute('aria-label')).toBe('Agent Agent Two'));
  });

  it('drops a pending link on sidebar navigation', async () => {
    setup('/hive/agents/ghost', { slow: true });
    await settle();
    const teamsLink = [...el.querySelectorAll('void-nav-links a')].find((a) => a.textContent === 'Teams') as HTMLElement;
    teamsLink.click();
    flush();
    releaseAgents();
    await settle();
    await settle();
    expect(activeSection()).toBe('teams');
    expect(alert()).toBeNull();
  });

  it('closes the inspector and opens it again on the same link', async () => {
    setup('/hive/agents/a1');
    await vi.waitFor(() => expect(inspector()).not.toBeNull());
    inspector()!.dispatchEvent(new CustomEvent('void-close', { cancelable: true }));
    flush();
    expect(inspector()).toBeNull();
    deepLink({ path: '/hive/agents/a1' });
    await vi.waitFor(() => expect(inspector()?.getAttribute('aria-label')).toBe('Agent Agent One'));
  });
});
