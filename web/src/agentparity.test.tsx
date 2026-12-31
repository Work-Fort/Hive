// @vitest-environment happy-dom
// What the hive CLI does with agents, tool sets and memory marks, the web UI does too.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import { mount, unmount } from './index';
import { button, choose, click, domain, fakeHive, fieldAttr, fieldHelper, menu, modals, type } from './testing';

const at = '2026-01-01T00:00:00Z';
const teams = [
  { ID: 't1', Name: 'Alpha' },
  { ID: 't2', Name: 'Beta' },
];
const agents = [
  { ID: 'a1', Name: 'One', TeamID: 't1', access_state: 'AGENT_ACCESS_STATE_ACTIVE', CreatedAt: at, UpdatedAt: at },
  { ID: 'b1', Name: 'Two', TeamID: 't2', access_state: 'AGENT_ACCESS_STATE_ACTIVE', CreatedAt: at, UpdatedAt: at },
];
const roles = [
  { ID: 'r1', Name: 'dev', ParentID: '', lock: 'inherit' },
  { ID: 'r2', Name: 'lead', ParentID: '', lock: 'inherit' },
  { ID: 'r3', Name: 'ops', ParentID: '', lock: 'inherit' },
];
const spec = {
  agent_id: 'a1', cores: 2, memory_gib: 4, node_id: 'n1', state_drive: 'state', drives: [{ id: 'cache', read_only: true }],
  env: { MODE: 'a=b' }, secrets_drive_read_only: true, updated_at: at,
};
const media = {
  name: 'media', description: 'Video', packages: [{ name: 'ffmpeg', source: 'extra' }], env: { MODE: 'fast' },
  checks: [{ name: 'runs', script: 'ffmpeg -version' }], revision: 2, images: [],
};
const source = { level: 'team', owner_id: 't1', document_id: 'd9' };
const note = {
  ID: 'd1', Kind: 'org_memory', Title: 'Rule', Content: 'Text', RoleID: '', AgentID: '', AuthorID: 'a1',
  GivenBy: 'Ann', PromotedFrom: [source], CreatedAt: at, UpdatedAt: at,
};
const ADMIN = ['agent:manage', 'team:manage', 'agent:wake'];

const BARS = 'void-toolbar, void-actions, void-drawer-actions, void-dialog-actions';
const CONTROLS = 'void-button, void-input, void-select, void-combobox, void-checkbox, void-switch, void-segmented-control-item';

describe('TestAgentsToolSetsMemoryReviewMFEParity', () => {
  let el: HTMLElement;
  let hive: ReturnType<typeof fakeHive>;

  /** Opens a page for a user with these capabilities, each "cap" (all teams) or "cap@team". */
  async function open(route: string, rights: string[], loaded: string, routes: Record<string, unknown> = {}) {
    const refused = { $status: 403, detail: 'forbidden' };
    const mayManage = (team: string) => rights.includes('agent:manage') || rights.includes(`agent:manage@${team}`);
    hive = fakeHive({
      // The reads by which the UI asks for agent:manage, on all teams and on the team of an agent.
      '/v1/api-keys': rights.includes('agent:manage') ? [] : refused,
      '/v1/agents/a1/permissions': mayManage('t1') ? {} : refused,
      '/v1/agents/b1/permissions': mayManage('t2') ? {} : refused,
      '/v1/agents/me': { ID: 'someone' },
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/model-issues': { issues: [] },
      '/v1/teams': teams,
      '/v1/agents': agents,
      '/v1/roles': roles,
      '/v1/projects': [{ ID: 'p1', Name: 'flow', TeamID: 't1', CreatedAt: at, UpdatedAt: at }],
      '/v1/agents/a1': { ...agents[0], roles: [{ RoleID: 'r2', Priority: 5 }, { RoleID: 'r1', Priority: 1 }] },
      '/v1/agents/a1/wake-spec': spec,
      '/v1/tool-sets': [media],
      '/v1/org/memory': [note],
      'POST /v1/authz/check': (c: { body: { capability: string; resource?: { team: string } } }) => {
        const { capability, resource } = c.body;
        return { allowed: rights.includes(capability) || (!!resource && rights.includes(`${capability}@${resource.team}`)) };
      },
      ...routes,
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route });
    await vi.waitFor(() => button(loaded, el), { timeout: 3000 });
    // Every permission question is answered.
    await new Promise((resolve) => setTimeout(resolve, 20));
    flush();
    checkBars();
  }

  afterEach(() => {
    unmount(el);
    el.remove();
    vi.unstubAllGlobals();
  });

  const items = (label: string, root: ParentNode = el) =>
    [...button(label, root).closest('void-dropdown-menu')!.querySelectorAll('void-dropdown-menu-item')].map((i) => i.textContent?.trim());
  const has = (name: string, root: ParentNode = el) =>
    [...root.querySelectorAll('void-button')].some((b) => (b.getAttribute('aria-label') ?? b.textContent?.trim()) === name);
  const top = () => modals(el).at(-1)!;
  const left = (n = 0) => vi.waitFor(() => expect(modals(el)).toHaveLength(n));
  const wrote = (n = 1) => vi.waitFor(() => expect(hive.writes()).toHaveLength(n));
  const agentsMenu = () => domain(el, 'agents').querySelector('void-toolbar[aria-label="Agent filters"]')!;
  const row = (attr: string) => top().querySelector(`void-row[${attr}]`);
  function checkBars() {
    const wide = [...el.querySelectorAll(BARS)].filter(
      (bar) => [...bar.querySelectorAll(CONTROLS)].filter((c) => c.closest(BARS) === bar && !c.closest('void-popover-content, void-dropdown-menu-content')).length > 4,
    );
    expect(wide.map((b) => b.outerHTML)).toEqual([]);
  }
  const openRoles = () => {
    top().querySelector<HTMLElement>('void-tabs-trigger[value="roles"]')!.click();
    flush();
  };
  /** Opens the inspector of agent One. */
  const inspect = async () => {
    click(button(has('Edit One') ? 'Edit One' : 'Inspect One', el));
    await vi.waitFor(() => expect(row('data-wake')?.textContent).toContain('CPU cores: 2'));
    checkBars();
  };

  describe('agents', () => {
    it('creates an agent', async () => {
      await open('/hive/agents', ADMIN, 'More actions for One');
      menu(agentsMenu(), 'More actions', 'create');
      expect(top().textContent).toContain('New agent');
      click(button('Create agent', top()));
      expect(fieldAttr(top(), 'Agent ID', 'error')).toBe('Required.');
      expect(fieldAttr(top(), 'Team', 'error')).toBe('Required.');
      expect(hive.writes()).toHaveLength(0);
      type(top(), 'Agent ID', ' new-1 ');
      type(top(), 'Name', 'New');
      choose(top(), 'Team', 't1');
      type(top(), 'Model', 'model-a');
      checkBars();
      click(button('Create agent', top()));
      await left();
      expect(hive.writes()).toEqual([{ method: 'POST', url: '/v1/agents', body: { id: 'new-1', name: 'New', team_id: 't1', model: 'model-a' } }]);
    });

    it('deletes an agent after confirmation and shows why Hive refuses', async () => {
      let refuse = true;
      await open('/hive/agents', ADMIN, 'More actions for One', {
        'DELETE /v1/agents/a1': () => (refuse ? { $status: 409, detail: 'agent holds a lease' } : undefined),
      });
      expect(items('More actions for One').at(-1)).toBe('Delete agent');
      menu(el, 'More actions for One', 'delete');
      expect(hive.writes()).toHaveLength(0);
      click(button('Delete agent', top()));
      await vi.waitFor(() => expect(top().textContent).toContain('agent holds a lease'));
      refuse = false;
      click(button('Delete agent', top()));
      await left();
      expect(hive.writes().at(-1)).toMatchObject({ method: 'DELETE', url: '/v1/agents/a1' });
    });

    it('offers to force the deletion only when Nexus is unreachable', async () => {
      await open('/hive/agents', ADMIN, 'More actions for One', {
        'DELETE /v1/agents/a1': () => ({ $status: 502, code: 'nexus_unreachable', detail: 'no route to host' }),
        'DELETE /v1/agents/a1?force=true': () => undefined,
      });
      menu(el, 'More actions for One', 'delete');
      expect(has('Force delete')).toBe(false);
      click(button('Delete agent', top()));
      await vi.waitFor(() => expect(has('Force delete', top())).toBe(true));
      await left(1);
      expect(top().textContent).toContain(
        "Nexus is unreachable. The VM may still exist on that host. Force-deleting revokes this agent's Hive credentials and removes its Hive record anyway.",
      );
      expect(hive.writes().map((w) => w.url)).toEqual(['/v1/agents/a1']);
      checkBars();
      click(button('Force delete', top()));
      await left();
      expect(hive.writes().map((w) => w.url)).toEqual(['/v1/agents/a1', '/v1/agents/a1?force=true']);
    });

    it('does not offer to force to who manages only the team', async () => {
      await open('/hive/agents', ['agent:manage@t1'], 'More actions for One', {
        'DELETE /v1/agents/a1': { $status: 502, code: 'nexus_unreachable', detail: 'no route to host' },
      });
      menu(el, 'More actions for One', 'delete');
      click(button('Delete agent', top()));
      await vi.waitFor(() => expect(top().textContent).toContain('no route to host'));
      expect(has('Force delete')).toBe(false);
    });

    it('assigns, orders and removes roles', async () => {
      await open('/hive/agents', ADMIN, 'More actions for One', { 'PUT /v1/agents/a1/roles': (c: { body: { roles: { role_id: string; priority: number }[] } }) => c.body.roles.map((r) => ({ RoleID: r.role_id, Priority: r.priority })) });
      await inspect();
      openRoles();
      const section = () => top().querySelector('void-section[aria-label="Agent roles"]')!;
      const shown = () => [...section().querySelectorAll('void-row')].map((r) => r.getAttribute('data-role'));
      await vi.waitFor(() => expect(shown()).toEqual(['r1', 'r2']));
      checkBars();
      section().querySelector('void-combobox')!.dispatchEvent(new CustomEvent('void-change', { detail: { value: 'r3' } }));
      flush();
      click(button('Add role', section()));
      await vi.waitFor(() => expect(shown()).toEqual(['r1', 'r2', 'r3']));
      click(button('Move up lead', section()));
      await vi.waitFor(() => expect(shown()).toEqual(['r2', 'r1', 'r3']));
      click(button('Remove dev', section()));
      await vi.waitFor(() => expect(shown()).toEqual(['r2', 'r3']));
      expect(hive.writes().map((w) => [w.method, w.url, w.body])).toEqual([
        ['PUT', '/v1/agents/a1/roles', { roles: [{ role_id: 'r1', priority: 1 }, { role_id: 'r2', priority: 5 }, { role_id: 'r3', priority: 6 }] }],
        ['PUT', '/v1/agents/a1/roles', { roles: [{ role_id: 'r2', priority: 1 }, { role_id: 'r1', priority: 2 }, { role_id: 'r3', priority: 3 }] }],
        ['PUT', '/v1/agents/a1/roles', { roles: [{ role_id: 'r2', priority: 1 }, { role_id: 'r3', priority: 3 }] }],
      ]);
    });

    it('offers the access states Hive has, and changes one after confirmation', async () => {
      await open('/hive/agents', ADMIN, 'More actions for One');
      await inspect();
      const select = () => row('data-access')!.querySelector('void-select')!;
      expect([...select().querySelectorAll('option')].map((o) => o.textContent)).toEqual(['Enabled', 'Disabled']);
      const set = (value: string) => {
        select().dispatchEvent(new CustomEvent('void-change', { detail: { value } }));
        flush();
      };
      set('AGENT_ACCESS_STATE_DISABLED');
      expect(hive.writes()).toHaveLength(0);
      type(top(), 'Reason', 'lost key');
      click(button('Disable', top()));
      await left(1);
      set('AGENT_ACCESS_STATE_ACTIVE');
      click(button('Enable', top()));
      await left(1);
      expect(hive.writes().map((w) => [w.method, w.url, w.body])).toEqual([
        ['PUT', '/v1/agents/a1/access', { access_state: 'AGENT_ACCESS_STATE_DISABLED', reason: 'lost key' }],
        ['PUT', '/v1/agents/a1/access', { access_state: 'AGENT_ACCESS_STATE_ACTIVE' }],
      ]);
    });

    it('edits the wake settings and keeps what was not changed', async () => {
      await open('/hive/agents', ADMIN, 'More actions for One');
      await inspect();
      click(button('Edit wake settings', top()));
      checkBars();
      type(top(), 'Environment', 'broken');
      click(button('Save wake settings', top()));
      expect(fieldAttr(top(), 'Environment', 'error')).toBe('Use KEY=VALUE on each line.');
      expect(hive.writes()).toHaveLength(0);
      type(top(), 'Environment', 'MODE=a=b\nX=1');
      click(button('Save wake settings', top()));
      await left(1);
      expect(hive.writes()).toHaveLength(1);
      expect(hive.writes()[0]).toMatchObject({
        method: 'PUT',
        url: '/v1/agents/a1/wake-spec',
        body: { cores: 2, memory_gib: 4, node_id: 'n1', state_drive: 'state', drives: [{ id: 'cache', read_only: true }], env: { MODE: 'a=b', X: '1' }, secrets_drive_read_only: true },
      });
    });

    it('clears the wake settings after confirmation', async () => {
      await open('/hive/agents', ADMIN, 'More actions for One');
      await inspect();
      click(button('Edit wake settings', top()));
      click(button('Clear wake settings', top()));
      expect(hive.writes()).toHaveLength(0);
      click(button('Clear wake settings', top()));
      await left(1);
      expect(hive.writes()).toMatchObject([{ method: 'DELETE', url: '/v1/agents/a1/wake-spec' }]);
    });

    it('wakes and recovers an agent from the row and from the inspector', async () => {
      await open('/hive/agents', ADMIN, 'More actions for One', {
        'POST /v1/agents/a1/wake': { status: 'starting' },
        'POST /v1/agents/a1/recover': { action: 'noop', reason: 'healthy' },
      });
      expect(items('More actions for One')).toEqual(expect.arrayContaining(['Wake agent', 'Recover agent']));
      menu(el, 'More actions for One', 'wake');
      await wrote();
      await inspect();
      expect(items('More actions for One', top())).toEqual(['Wake agent', 'Recover agent', 'Delete agent']);
      menu(top(), 'More actions for One', 'recover');
      expect(hive.writes()).toHaveLength(1);
      click(button('Recover agent', top()));
      await left(1);
      expect(hive.writes().map((w) => [w.method, w.url])).toEqual([
        ['POST', '/v1/agents/a1/wake'],
        ['POST', '/v1/agents/a1/recover'],
      ]);
    });

    it('offers only what the user may do', async () => {
      await open('/hive/agents', ['agent:wake@t1'], 'More actions for One');
      expect(items('More actions', agentsMenu())).not.toContain('New agent');
      expect(items('More actions for One')).toEqual(['Wake agent']);
      expect(has('More actions for Two')).toBe(false);
      await inspect();
      expect(row('data-access')!.textContent).toContain('Enabled');
      expect(row('data-access')!.querySelector('void-select')).toBeNull();
      expect(has('Edit wake settings', top())).toBe(false);
      openRoles();
      await vi.waitFor(() => expect(top().querySelector('[data-role="r1"]')).not.toBeNull());
      expect(has('Add role', top())).toBe(false);
      expect(has('Remove dev', top())).toBe(false);
    });

    it('offers a team manager only the own team', async () => {
      await open('/hive/agents', ['agent:manage@t1', 'team:manage@t1'], 'More actions for One');
      expect(items('More actions for One')).toContain('Delete agent');
      expect(has('More actions for Two')).toBe(false);
      menu(agentsMenu(), 'More actions', 'create');
      const field = top().querySelector('void-field[label="Team"]')!;
      expect([...field.querySelectorAll('option')].map((o) => o.textContent)).toEqual(['—', 'Alpha']);
      // Both need agent:manage on all teams.
      expect(top().querySelector('void-field[label="Tool set"], void-field[label="Nexus VM"]')).toBeNull();
    });
  });

  describe('tool sets', () => {
    it('creates a tool set with items', async () => {
      await open('/hive/tool-sets', ADMIN, 'More actions for media');
      click(button('New tool set', el));
      type(top(), 'Name', 'media');
      click(button('Save', top()));
      // A PUT would replace the listed one.
      expect(top().textContent).toContain('media already exists.');
      type(top(), 'Name', 'build');
      click(button('Add item', top()));
      choose(top(), 'Kind', 'binary');
      type(top(), 'Name', 'jq');
      type(top(), 'Version', '1.8');
      type(top(), 'URL (amd64)', 'https://example.com/jq');
      click(button('Add item', top()));
      expect(fieldAttr(top(), 'SHA-256 (amd64)', 'error')).toBe('Required.');
      type(top(), 'SHA-256 (amd64)', 'abc');
      click(button('Add item', top()));
      await left(1);
      checkBars();
      click(button('Save', top()));
      await left();
      expect(hive.writes()).toEqual([
        {
          method: 'PUT',
          url: '/v1/tool-sets/build',
          body: {
            description: '', packages: [], env: {}, checks: [],
            binaries: [{ name: 'jq', version: '1.8', arch: { amd64: { url: 'https://example.com/jq', sha256: 'abc' } } }],
          },
        },
      ]);
    });

    it('edits a tool set and keeps its other items', async () => {
      await open('/hive/tool-sets', ADMIN, 'More actions for media');
      click(button('Edit media', el));
      expect(top().textContent).toContain('Edit tool set');
      click(button('Remove runs', top()));
      type(top(), 'Description', 'Video tools');
      click(button('Save', top()));
      await left();
      expect(hive.writes()).toEqual([
        {
          method: 'PUT',
          url: '/v1/tool-sets/media',
          body: { description: 'Video tools', packages: [{ name: 'ffmpeg', source: 'extra' }], binaries: [], env: { MODE: 'fast' }, checks: [] },
        },
      ]);
    });

    it('deletes a tool set after confirmation and shows why Hive refuses', async () => {
      await open('/hive/tool-sets', ADMIN, 'More actions for media', { 'DELETE /v1/tool-sets/media': { $status: 409, detail: 'in use by a1' } });
      menu(el, 'More actions for media', 'delete');
      expect(hive.writes()).toHaveLength(0);
      click(button('Delete tool set', top()));
      await vi.waitFor(() => expect(top().textContent).toContain('in use by a1'));
      expect(hive.writes()).toMatchObject([{ method: 'DELETE', url: '/v1/tool-sets/media' }]);
    });

    it('hides tool sets from those who may not manage them', async () => {
      await open('/hive/tool-sets', ['agent:manage@t1'], 'More actions for One');
      expect(has('New tool set')).toBe(false);
      expect(hive.calls.some((c) => c.url === '/v1/tool-sets')).toBe(false);
    });
  });

  describe('memory marks', () => {
    const openMemory = (doc: unknown = note) => open('/hive/memory/org', [...ADMIN, 'org:memory', 'memory:write'], 'More actions for Rule', { '/v1/org/memory': [doc] });

    it('shows the marks a document has, and no review status', async () => {
      await openMemory();
      click(button('View Rule', el));
      const page = domain(el, 'memory').textContent;
      expect(page).toContain('Given by Ann');
      expect(page).toContain('Promoted from team:t1:d9');
      expect(page).not.toMatch(/Needs review|Reviewed/);
      checkBars();
    });

    it('changes the marks', async () => {
      await openMemory();
      menu(el, 'More actions for Rule', 'marks');
      expect(fieldHelper(top(), 'Given by')).toBe('Person who gave this rule. Memory reviews will not delete it.');
      type(top(), 'Promoted from', 'org:x');
      click(button('Save marks', top()));
      expect(fieldAttr(top(), 'Promoted from', 'error')).toContain('Use <level>:<owner-id>:<doc-id>.');
      expect(hive.writes()).toHaveLength(0);
      type(top(), 'Promoted from', 'agent:a1:d5');
      click(button('Add', top()));
      click(button('Remove team:t1:d9', top()));
      checkBars();
      click(button('Save marks', top()));
      await left();
      // Given by was not changed, so it is not sent.
      expect(hive.writes()).toEqual([
        { method: 'PATCH', url: '/v1/memory/d1/marks', body: { promoted_from: [{ level: 'agent', owner_id: 'a1', document_id: 'd5' }] } },
      ]);
    });

    it('clears the marks', async () => {
      await openMemory();
      menu(el, 'More actions for Rule', 'marks');
      type(top(), 'Given by', '');
      click(button('Remove team:t1:d9', top()));
      click(button('Save marks', top()));
      await left();
      expect(hive.writes()).toEqual([{ method: 'PATCH', url: '/v1/memory/d1/marks', body: { given_by: '', promoted_from: [] } }]);
    });

    it('writes nothing when nothing changed', async () => {
      await openMemory();
      menu(el, 'More actions for Rule', 'marks');
      click(button('Save marks', top()));
      await left();
      expect(hive.writes()).toHaveLength(0);
    });
  });
});
