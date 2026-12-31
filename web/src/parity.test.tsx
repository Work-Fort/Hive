// @vitest-environment happy-dom
// What the hive CLI does with teams, projects, roles and role grants, the web UI does too.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import { mount, unmount } from './index';
import { searchOptions } from './picker';
import { button, choose, click, domain, fakeHive, fieldAttr, menu, modals, type } from './testing';

const at = '2026-01-01T00:00:00Z';
const teams = [
  { ID: 't1', Name: 'Alpha', Slug: 'alpha', CreatedAt: at, UpdatedAt: at },
  { ID: 't2', Name: 'Beta', Slug: 'beta', roles_locked: true, CreatedAt: at, UpdatedAt: at },
];
const agents = [
  { ID: 'a1', Name: 'Agent One', TeamID: 't1' },
  { ID: 'a2', Name: 'Agent Two', TeamID: 't1' },
  { ID: 'b1', Name: 'Agent Three', TeamID: 't2' },
];
const projects = [
  { ID: 'prj_1', Name: 'flow', TeamID: 't1', CreatedAt: at, UpdatedAt: at },
  { ID: 'prj_2', Name: 'scope', TeamID: 't2', CreatedAt: at, UpdatedAt: at },
];
const roles = [
  { ID: 'r1', Name: 'dev', ParentID: '', owner_team_id: 't1', lock: 'inherit' },
  { ID: 'r2', Name: 'go-dev', ParentID: 'r1', owner_team_id: 't1', lock: 'inherit' },
  { ID: 'r3', Name: 'free', ParentID: '', lock: 'inherit' },
  { ID: 'r4', Name: 'shut', ParentID: '', owner_team_id: 't2', lock: 'inherit', locked: true, locked_reason: 'team' },
  { ID: 'r5', Name: 'shipped', ParentID: '', builtin: true, lock: 'inherit' },
];
const members = [
  { kind: 'agent', principal: 'a1', username: 'a1', can_hold_handle: false, explicit: false },
  { kind: 'user', principal: 'auth0|kim/1', username: 'kim', can_hold_handle: true, explicit: true },
];
const users = [{ kind: 'user', principal: 'sub-9', username: 'sam', display_name: 'Sam' }];

const BARS = 'void-toolbar, void-actions, void-drawer-actions, void-dialog-actions';
const CONTROLS = 'void-button, void-input, void-select, void-combobox, void-checkbox, void-switch, void-segmented-control-item';

describe('TestTeamsProjectsRolesMFEParity', () => {
  let el: HTMLElement;
  let hive: ReturnType<typeof fakeHive>;

  /** Opens a page for a user with these capabilities, each "cap" (all teams) or "cap@team". */
  async function open(route: string, rights: string[], routes: Record<string, unknown> = {}) {
    hive = fakeHive({
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/model-issues': { issues: [] },
      '/v1/teams': teams,
      '/v1/agents': agents,
      '/v1/projects': projects,
      '/v1/roles': roles,
      '/v1/teams/t1/members': members,
      '/v1/directory/principals?kind=user': { principals: users },
      '/v1/directory/principals?kind=agent': { principals: [{ kind: 'agent', principal: 'a2', display_name: 'Agent Two' }] },
      '/v1/projects/prj_1/leads': { project_id: 'prj_1', lead_agent_ids: ['a1'], revision: '3' },
      'POST /v1/authz/check': (c: { body: { capability: string; resource?: { team: string } } }) => {
        const { capability, resource } = c.body;
        return { allowed: rights.includes(capability) || (!!resource && rights.includes(`${capability}@${resource.team}`)) };
      },
      ...routes,
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route });
    const page = route.split('/')[2];
    const names = () => [...domain(el, page).querySelectorAll('tbody strong')].map((n) => n.textContent);
    await vi.waitFor(() => expect(names()).toEqual(expect.arrayContaining(page === 'teams' ? ['Alpha', 'flow'] : ['dev'])));
    // Every permission question is answered.
    await new Promise((resolve) => setTimeout(resolve, 20));
    flush();
  }

  afterEach(() => {
    unmount(el);
    el.remove();
    vi.unstubAllGlobals();
  });

  const items = (label: string) =>
    [...button(label, el).closest('void-dropdown-menu')!.querySelectorAll('void-dropdown-menu-item')].map((i) => i.textContent?.trim());
  const has = (name: string, root: ParentNode = el) =>
    [...root.querySelectorAll('void-button')].some((b) => (b.getAttribute('aria-label') ?? b.textContent?.trim()) === name);
  const top = () => modals(el).at(-1)!;
  const closed = () => vi.waitFor(() => expect(modals(el)).toHaveLength(0));
  const wrote = (n = 1) => vi.waitFor(() => expect(hive.writes()).toHaveLength(n));
  const pick = (root: ParentNode, label: string, value: string) => {
    root.querySelector(`void-field[label="${label}"] void-combobox`)!.dispatchEvent(new CustomEvent('void-change', { detail: { value } }));
    flush();
  };
  const options = (root: ParentNode, label: string) =>
    [...root.querySelectorAll(`void-field[label="${label}"] option`)].map((o) => o.textContent);
  const reads = (url: string) => hive.calls.filter((c) => c.method === 'GET' && c.url === url).length;
  const checkBars = () => {
    const wide = [...el.querySelectorAll(BARS)].filter(
      (bar) => [...bar.querySelectorAll(CONTROLS)].filter((c) => c.closest(BARS) === bar && !c.closest('void-popover-content, void-dropdown-menu-content')).length > 4,
    );
    expect(wide.map((b) => b.outerHTML)).toEqual([]);
  };

  describe('teams', () => {
    it('creates a team', async () => {
      await open('/hive/teams', ['team:manage']);
      const before = reads('/v1/teams');
      click(button('New team', el));
      click(button('Create team', top()));
      expect(fieldAttr(top(), 'Team name', 'error')).toBe('Enter a name.');
      expect(hive.writes()).toHaveLength(0);
      type(top(), 'Team name', ' Gamma ');
      type(top(), 'Sharkfin handle', '@gamma');
      click(button('Create team', top()));
      await closed();
      expect(hive.writes()).toEqual([{ method: 'POST', url: '/v1/teams', body: { name: 'Gamma', sharkfin_handle: 'gamma' } }]);
      await vi.waitFor(() => expect(reads('/v1/teams')).toBeGreaterThan(before));
    });

    it('edits a team', async () => {
      await open('/hive/teams', ['team:manage@t1']);
      menu(el, 'More actions for Alpha', 'details');
      type(top(), 'Name', 'Alpha 2');
      click(button('Save', top()));
      await closed();
      expect(hive.writes()).toEqual([{ method: 'PATCH', url: '/v1/teams/t1', body: { name: 'Alpha 2' } }]);
    });

    it('deletes a team after confirmation and shows why Hive refuses', async () => {
      let refuse = true;
      await open('/hive/teams', ['team:manage'], {
        'DELETE /v1/teams/t1': () => (refuse ? { $status: 409, detail: 'team has 2 agents' } : undefined),
      });
      expect(items('More actions for Alpha').at(-1)).toBe('Delete team');
      menu(el, 'More actions for Alpha', 'delete');
      expect(top().textContent).toContain('Delete this team? This hides the team from the directory.');
      expect(hive.writes()).toHaveLength(0);
      click(button('Delete team', top()));
      await vi.waitFor(() => expect(top().textContent).toContain('team has 2 agents'));
      refuse = false;
      click(button('Delete team', top()));
      await closed();
      expect(hive.writes().at(-1)).toMatchObject({ method: 'DELETE', url: '/v1/teams/t1' });
    });

    it('lists, adds and removes members', async () => {
      await open('/hive/teams', ['team:manage@t1'], { 'PUT /v1/teams/t1/members': (c: { body: object }) => ({ ...c.body, explicit: true }) });
      menu(el, 'More actions for Alpha', 'details');
      await vi.waitFor(() => expect(top().querySelectorAll('[data-member]')).toHaveLength(2));
      // An agent cannot be removed from its primary team.
      expect(top().querySelector('[data-member="agent:a1"] void-button')).toBeNull();

      click(button('Add member', top()));
      expect(fieldAttr(top(), 'Agent', 'error')).toBe('Required.');
      pick(top(), 'Agent', 'a2');
      click(button('Add member', top()));
      await wrote(1);
      await vi.waitFor(() => expect(reads('/v1/teams/t1/members')).toBe(2));

      choose(top(), 'Kind', 'user');
      pick(top(), 'User', 'sub-9');
      top().querySelector('void-checkbox')!.dispatchEvent(new CustomEvent('void-change', { detail: { checked: true } }));
      flush();
      click(button('Add member', top()));
      await wrote(2);
      expect(hive.writes()).toEqual([
        { method: 'PUT', url: '/v1/teams/t1/members', body: { kind: 'agent', principal: 'a2', can_hold_handle: false } },
        { method: 'PUT', url: '/v1/teams/t1/members', body: { kind: 'user', principal: 'sub-9', username: 'sam', can_hold_handle: true } },
      ]);

      click(button('Remove member kim', top()));
      expect(modals(el)).toHaveLength(2);
      click(button('Remove member', top()));
      await wrote(3);
      expect(hive.writes()[2]).toMatchObject({ method: 'DELETE', url: '/v1/teams/t1/members/user/auth0%7Ckim%2F1' });
      checkBars();
    });

    it('only shows the members to those who may not manage the team', async () => {
      await open('/hive/teams', ['team:manage@t2']);
      expect(has('New team')).toBe(false);
      expect(items('More actions for Alpha')).toEqual(['View agents', 'Members']);
      expect(items('More actions for Beta')).toEqual(['View agents', 'Edit team details', 'Delete team']);
      menu(el, 'More actions for Alpha', 'members');
      await vi.waitFor(() => expect(top().querySelectorAll('[data-member]')).toHaveLength(2));
      expect([...top().querySelectorAll('void-button')].map((b) => b.textContent?.trim())).toEqual(['Close']);
      expect(top().querySelector('void-field')).toBeNull();
    });
  });

  describe('projects', () => {
    it('renames a project and moves it to another team', async () => {
      await open('/hive/teams', ['agent:manage']);
      menu(el, 'More actions for flow', 'edit');
      expect(button('Save', top()).hasAttribute('disabled')).toBe(true);
      type(top(), 'Name', 'Bad Name');
      click(button('Save', top()));
      expect(fieldAttr(top(), 'Name', 'error')).toContain('Lowercase');
      type(top(), 'Name', 'flow2');
      click(button('Save', top()));
      await closed();
      menu(el, 'More actions for flow', 'edit');
      choose(top(), 'Move to team', 't2');
      click(button('Save', top()));
      await closed();
      expect(hive.writes()).toEqual([
        { method: 'PATCH', url: '/v1/projects/prj_1', body: { name: 'flow2' } },
        { method: 'PATCH', url: '/v1/projects/prj_1', body: { team_id: 't2' } },
      ]);
    });

    it('adds and removes project leads based on the revision it read', async () => {
      let leads = { project_id: 'prj_1', lead_agent_ids: ['a1'] as string[] | undefined, revision: '3' };
      await open('/hive/teams', ['project:lead:manage@t1'], {
        '/v1/projects/prj_1/leads': () => leads,
        'PUT /v1/projects/prj_1/leads': (c: { body: { lead_agent_ids?: string[] } }) =>
          (leads = { ...leads, lead_agent_ids: c.body.lead_agent_ids, revision: String(Number(leads.revision) + 1) }),
      });
      menu(el, 'More actions for flow', 'leads');
      await vi.waitFor(() => expect(top().querySelector('[data-lead="a1"]')?.textContent).toContain('Agent One'));
      pick(top(), 'Agent', 'a2');
      click(button('Add lead', top()));
      await vi.waitFor(() => expect(top().querySelectorAll('[data-lead]')).toHaveLength(2));
      click(button('Remove lead Agent One', top()));
      await vi.waitFor(() => expect(top().querySelectorAll('[data-lead]')).toHaveLength(1));
      click(button('Remove lead Agent Two', top()));
      await vi.waitFor(() => expect(top().querySelectorAll('[data-lead]')).toHaveLength(0));
      expect(hive.writes().map((w) => w.body)).toEqual([
        { expected_revision: '3', lead_agent_ids: ['a1', 'a2'] },
        { expected_revision: '4', lead_agent_ids: ['a2'] },
        { expected_revision: '5', clear_all: true },
      ]);
      checkBars();
    });

    it('reads the leads again when they changed elsewhere', async () => {
      await open('/hive/teams', ['project:lead:manage'], { 'PUT /v1/projects/prj_1/leads': { $status: 409, detail: 'the Leads changed' } });
      menu(el, 'More actions for flow', 'leads');
      await vi.waitFor(() => expect(has('Remove lead Agent One', top())).toBe(true));
      click(button('Remove lead Agent One', top()));
      await vi.waitFor(() => expect(top().textContent).toContain('the Leads changed'));
      await vi.waitFor(() => expect(reads('/v1/projects/prj_1/leads')).toBe(2));
    });

    it('hides what the user may not do, per team', async () => {
      // As in Hive, team:manage does not include choosing Leads.
      await open('/hive/teams', ['agent:manage@t2', 'team:manage']);
      expect(items('More actions for flow')).toEqual(['Project leads']);
      expect(items('More actions for scope')).toEqual(['Edit project', 'Project leads', 'Delete project']);
      menu(el, 'More actions for flow', 'leads');
      await vi.waitFor(() => expect(top().querySelector('[data-lead="a1"]')).not.toBeNull());
      expect([...top().querySelectorAll('void-button')].map((b) => b.textContent?.trim())).toEqual(['Close']);
      click(button('Close', top()));
      menu(el, 'More actions for scope', 'edit');
      expect(options(top(), 'Move to team')).toEqual(['Beta']);
    });

    it('disables adding a project without a team to add it to', async () => {
      await open('/hive/teams', []);
      expect(button('Add project', el).hasAttribute('disabled')).toBe(true);
    });
  });

  describe('roles', () => {
    it('creates a role', async () => {
      await open('/hive/roles', ['role:write', 'role:lock']);
      click(button('New role', el));
      click(button('Create role', top()));
      expect(fieldAttr(top(), 'Name', 'error')).toBe('Enter a name.');
      type(top(), 'Name', 'qa');
      choose(top(), 'Team', 't1');
      // A role with an owner is only a parent of roles with that owner.
      expect(options(top(), 'Inherits from')).toEqual(['—', 'dev', 'free', 'go-dev', 'shipped']);
      choose(top(), 'Inherits from', 'r1');
      choose(top(), 'Lock', 'locked');
      click(button('Create role', top()));
      await closed();
      expect(hive.writes()).toEqual([{ method: 'POST', url: '/v1/roles', body: { name: 'qa', parent_id: 'r1', owner_team_id: 't1', lock: 'locked' } }]);
    });

    it('edits the name and the parent of a role', async () => {
      await open('/hive/roles', ['role:write']);
      menu(el, 'More actions for go-dev', 'edit');
      type(top(), 'Name', 'golang');
      choose(top(), 'Inherits from', '');
      click(button('Save', top()));
      await closed();
      expect(hive.writes()).toEqual([{ method: 'PUT', url: '/v1/roles/r2', body: { name: 'golang', parent_id: '' } }]);
      // Neither the role nor its descendants can be its parent.
      menu(el, 'More actions for dev', 'edit');
      expect(options(top(), 'Inherits from')).toEqual(['—', 'free', 'shipped']);
    });

    it('deletes a role after confirmation', async () => {
      await open('/hive/roles', ['role:write'], { 'DELETE /v1/roles/r1': { $status: 409, detail: 'role has 1 child roles' } });
      menu(el, 'More actions for dev', 'delete');
      expect(hive.writes()).toHaveLength(0);
      click(button('Delete role', top()));
      await vi.waitFor(() => expect(top().textContent).toContain('role has 1 child roles'));
      click(button('Cancel', top()));
      menu(el, 'More actions for go-dev', 'delete');
      click(button('Delete role', top()));
      await closed();
      expect(hive.writes().at(-1)).toMatchObject({ method: 'DELETE', url: '/v1/roles/r2' });
    });

    it('offers changes only of the roles the user may change', async () => {
      await open('/hive/roles', ['role:write@t1', 'role:write@t2']);
      expect(items('More actions for dev')).toEqual(['Edit role', 'Delete role']);
      // No owner needs the right on all teams, a locked role needs role:lock, and a built-in one never changes.
      for (const name of ['free', 'shut', 'shipped']) expect(has(`More actions for ${name}`)).toBe(false);
      click(button('New role', el));
      expect(options(top(), 'Team')).toEqual(['Alpha']);
      expect(top().querySelector('void-field[label="Lock"] select')!.hasAttribute('disabled')).toBe(true);
    });

    it('offers no changes without role:write', async () => {
      await open('/hive/roles', ['role:lock', 'team:manage']);
      expect(has('New role')).toBe(false);
      expect(el.querySelectorAll('void-table[aria-label="Roles"] void-dropdown-menu')).toHaveLength(0);
    });
  });

  describe('role grants', () => {
    const section = () => el.querySelector('void-section[aria-label="Role grants"]')!;
    const granted = () => [...section().querySelectorAll('[data-grant]')].map((g) => g.getAttribute('data-grant'));

    it('grants roles to a team and revokes them', async () => {
      let held = [roles[2]];
      await open('/hive/roles', ['role:write', 'team:manage'], {
        '/v1/teams/t1/roles': () => held,
        'PUT /v1/teams/t1/roles/r1': () => ((held = [...held, roles[0]]), {}),
        'DELETE /v1/teams/t1/roles/r3': () => void (held = held.filter((r) => r.ID !== 'r3')),
      });
      choose(section(), 'Team', 't1');
      await vi.waitFor(() => expect(granted()).toEqual(['r3']));
      expect(section().textContent).toContain('lets anyone who can add members to that team hand out the role');
      // Neither the role it has nor the locked one.
      expect(options(section(), 'Role')).toEqual(['—', 'dev', 'go-dev', 'shipped']);
      choose(section(), 'Role', 'r1');
      click(button('Grant role', section()));
      await vi.waitFor(() => expect(granted()).toEqual(['r3', 'r1']));
      click(button('Revoke grant free', section()));
      click(button('Revoke grant', top()));
      await vi.waitFor(() => expect(granted()).toEqual(['r1']));
      expect(hive.writes().map((w) => `${w.method} ${w.url}`)).toEqual(['PUT /v1/teams/t1/roles/r1', 'DELETE /v1/teams/t1/roles/r3']);
      checkBars();
    });

    it('grants and revokes roles of a person by their OIDC sub', async () => {
      await open('/hive/roles', ['role:write@t1'], { '/v1/users/auth0%7Ckim/roles': [roles[0], roles[2]] });
      choose(section(), 'Kind', 'user');
      pick(section(), 'User', 'auth0|kim');
      await vi.waitFor(() => expect(granted()).toEqual(['r1', 'r3']));
      // A role without an owner takes role:write on all teams.
      expect(has('Revoke grant free', section())).toBe(false);
      choose(section(), 'Role', 'r2');
      click(button('Grant role', section()));
      await wrote();
      click(button('Revoke grant dev', section()));
      click(button('Revoke grant', top()));
      await wrote(2);
      expect(hive.writes().map((w) => `${w.method} ${w.url}`)).toEqual([
        'PUT /v1/users/auth0%7Ckim/roles/r2',
        'DELETE /v1/users/auth0%7Ckim/roles/r1',
      ]);
    });

    it('shows a team its grants but no changes without team:manage', async () => {
      await open('/hive/roles', ['role:write'], { '/v1/teams/t1/roles': [roles[0]] });
      choose(section(), 'Team', 't1');
      await vi.waitFor(() => expect(granted()).toEqual(['r1']));
      expect(has('Grant role', section())).toBe(false);
      expect(has('Revoke grant dev', section())).toBe(false);
    });

    it('never shows the grants of the holder chosen before', async () => {
      await open('/hive/roles', ['role:write', 'team:manage'], {
        '/v1/teams/t1/roles': [roles[0]],
        '/v1/teams/t2/roles': { $status: 403, detail: 'team:read required' },
      });
      choose(section(), 'Team', 't1');
      await vi.waitFor(() => expect(granted()).toEqual(['r1']));
      choose(section(), 'Team', 't2');
      expect(granted()).toEqual([]);
      await vi.waitFor(() => expect(section().textContent).toContain('team:read required'));
      expect(granted()).toEqual([]);
    });
  });

  it.each(['/hive/teams', '/hive/roles'])('keeps every bar of %s to four controls for someone who may do everything', async (route) => {
    await open(route, ['team:manage', 'agent:manage', 'project:lead:manage', 'role:write', 'role:lock']);
    expect(el.querySelectorAll(BARS).length).toBeGreaterThan(0);
    checkBars();
  });

  it('finds an entry of a long list by name or ID, exact matches first', () => {
    const many = Array.from({ length: 1500 }, (_, i) => ({ value: `id-${i}`, label: `Agent ${i}` }));
    expect(searchOptions(many, 'agent 1')[0].value).toBe('id-1');
    expect(searchOptions(many, 'agent')).toHaveLength(20);
    expect(searchOptions(many, 'ID-1499')).toEqual([many[1499]]);
    expect(searchOptions(many, ' ')).toEqual([]);
  });
});
