// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { mount, unmount } from '../index';
import { type Call, busy, button, choose, click, closeModal, domain, fakeHive, menu, modals, segment, type } from '../testing';
import { sortDocuments } from './MemoryList';
import type { Document } from '../api';

const doc = (id: string, title: string, updated: string, extra: Partial<Document> = {}): Document => ({
  ID: id, Kind: 'org_memory', Title: title, Content: `# ${title}\n\nbody of ${title}`, RoleID: '', AgentID: '',
  CreatedAt: '2026-01-01T00:00:00Z', UpdatedAt: updated, ...extra,
});

describe('sortDocuments', () => {
  it('puts the most recently updated first', () => {
    const docs = [doc('d1', 'old', '2026-01-01T00:00:00Z'), doc('d2', 'new', '2026-03-01T00:00:00Z')];
    expect(sortDocuments(docs).map((d) => d.ID)).toEqual(['d2', 'd1']);
  });
});

describe('memory panel', () => {
  let el: HTMLElement;
  let hive: ReturnType<typeof fakeHive>;
  let routes: Record<string, unknown>;

  beforeEach(async () => {
    routes = {
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': [{ ID: 't1', Name: 'Team One' }, { ID: 't2', Name: 'Team Two' }],
      '/v1/agents': [{ ID: 'a1', Name: 'Agent One', TeamID: 't1', Project: 'hive' }],
      '/v1/projects': [{ ID: 'pr1', Name: 'hive', TeamID: 't2' }],
      '/v1/org/memory': [
        doc('d1', 'Old note', '2026-01-02T00:00:00Z', { AuthorID: 'kaz', UpdatedBy: 'kaz' }),
        doc('d2', 'Fresh note', '2026-02-02T00:00:00Z', { AuthorID: 'hive-lead', UpdatedBy: 'flow-bot' }),
      ],
      '/v1/teams/t1/memory': [doc('td1', 'Team one doc', '2026-01-01T00:00:00Z')],
      '/v1/teams/t2/memory': [doc('td2', 'Team two doc', '2026-01-01T00:00:00Z')],
      '/v1/projects/pr1/memory': [doc('pd1', 'Project doc', '2026-01-01T00:00:00Z')],
      '/v1/agents/a1/memory': [doc('ad1', 'Agent doc', '2026-01-01T00:00:00Z')],
    };
    hive = fakeHive(routes);
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/memory' });
    await vi.waitFor(() => expect(titles()).toEqual(['Fresh note', 'Old note']));
  });

  afterEach(() => {
    unmount(el);
    el.remove();
  });

  const panel = () => domain(el, 'memory');
  const table = () => panel().querySelector('void-table[aria-label="Memory documents"]');
  const titles = () => [...(table()?.querySelectorAll('tbody strong') ?? [])].map((n) => n.textContent);
  const level = (value: string) => segment(panel(), 'Memory level', value);
  const notice = () => panel().querySelector('void-alert[aria-label="Permission denied"]');
  /** A row action: View is a button, the others are in the row's menu. */
  const act = (name: string) => {
    const m = /^(Edit|Delete) (.*)$/.exec(name);
    if (m) menu(panel(), `More actions for ${m[2]}`, m[1].toLowerCase());
    else click(button(name, panel()));
  };

  it('shows attribution and the full content', () => {
    const first = table()!.querySelector('tbody tr')!.textContent;
    expect(first).toContain('d2');
    expect(first).toContain('hive-lead');
    expect(first).toContain('flow-bot');
    click(button('View Fresh note', panel()));
    const view = panel().querySelector('void-drawer[aria-label="Document content"]')!;
    // Rendered Markdown, never raw: the heading is an element.
    expect(view.querySelector('void-prose h1')?.textContent).toBe('Fresh note');
    expect(view.querySelector('void-prose')?.textContent).toContain('body of Fresh note');
  });

  it.each(['Add document', 'Edit Fresh note', 'Delete Fresh note'])('is busy while "%s" is open', (name) => {
    expect(busy(el)).toBeNull();
    act(name);
    expect(modals(el)).toHaveLength(1);
    expect(busy(el)).toBe('true');
    closeModal(modals(el)[0]);
    expect(busy(el)).toBeNull();
  });

  /** Adds, edits and deletes a document of the level shown. */
  async function crud(title: string) {
    click(button('Add document', panel()));
    type(modals(el)[0], 'Title', 'New doc');
    type(modals(el)[0], 'Content', '# New');
    click(button('Add document', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));

    act(`Edit ${title}`);
    type(modals(el)[0], 'Content', 'changed');
    click(button('Save', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));

    act(`Delete ${title}`);
    click(button('Delete document', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    expect(busy(el)).toBeNull();
    return hive.writes().map((w) => [w.method, w.url, w.body]);
  }

  it('writes organization memory', async () => {
    expect(await crud('Old note')).toEqual([
      ['POST', '/v1/org/memory', { title: 'New doc', content: '# New' }],
      ['PUT', '/v1/org/memory/d1', { title: 'Old note', content: 'changed' }],
      ['DELETE', '/v1/org/memory/d1', undefined],
    ]);
  });

  it('writes the memory of the chosen team', async () => {
    level('team');
    await vi.waitFor(() => expect(titles()).toEqual(['Team one doc']));
    choose(panel(), 'Team', 't2');
    await vi.waitFor(() => expect(titles()).toEqual(['Team two doc']));
    expect(await crud('Team two doc')).toEqual([
      ['POST', '/v1/teams/t2/memory', { title: 'New doc', content: '# New' }],
      ['PUT', '/v1/teams/t2/memory/td2', { title: 'Team two doc', content: 'changed' }],
      ['DELETE', '/v1/teams/t2/memory/td2', undefined],
    ]);
  });

  it('writes project memory and shows the project team', async () => {
    level('project');
    await vi.waitFor(() => expect(titles()).toEqual(['Project doc']));
    expect(panel().querySelector('void-section[aria-label^="Project memory"]')?.getAttribute('aria-label')).toBe('Project memory: hive (Team Two)');
    expect(await crud('Project doc')).toEqual([
      ['POST', '/v1/projects/pr1/memory', { title: 'New doc', content: '# New' }],
      ['PUT', '/v1/projects/pr1/memory/pd1', { title: 'Project doc', content: 'changed' }],
      ['DELETE', '/v1/projects/pr1/memory/pd1', undefined],
    ]);
  });

  it('writes agent memory', async () => {
    level('agent');
    await vi.waitFor(() => expect(titles()).toEqual(['Agent doc']));
    expect(await crud('Agent doc')).toEqual([
      ['POST', '/v1/agents/a1/memory', { title: 'New doc', content: '# New' }],
      ['PUT', '/v1/documents/ad1', { title: 'Agent doc', content: 'changed' }],
      ['DELETE', '/v1/documents/ad1', undefined],
    ]);
  });

  it('badges and filters reference documents, and sets the load', async () => {
    routes['/v1/org/memory'] = [
      doc('d1', 'Old note', '2026-01-02T00:00:00Z', { Load: 'always' }),
      doc('d2', 'Series bible', '2026-02-02T00:00:00Z', { Load: 'reference' }),
    ];
    click(button('Refresh', el));
    await vi.waitFor(() => expect(titles()).toEqual(['Series bible', 'Old note']));
    const rows = [...table()!.querySelectorAll('tbody tr')];
    expect(rows[0].querySelector('void-badge')?.textContent).toBe('Reference');
    expect(rows[1].querySelector('void-badge')).toBeNull();

    segment(panel(), 'Load filter', 'reference');
    expect(titles()).toEqual(['Series bible']);
    segment(panel(), 'Load filter', 'always');
    expect(titles()).toEqual(['Old note']);
    segment(panel(), 'Load filter', 'all');
    expect(titles()).toEqual(['Series bible', 'Old note']);

    // New reference document; an edit that keeps the load does not send it.
    click(button('Add document', panel()));
    type(modals(el)[0], 'Title', 'Research');
    choose(modals(el)[0], 'Load', 'reference');
    click(button('Add document', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    act('Edit Series bible');
    type(modals(el)[0], 'Content', 'v2');
    click(button('Save', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    act('Edit Old note');
    choose(modals(el)[0], 'Load', 'reference');
    click(button('Save', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)).toHaveLength(0));
    expect(hive.writes().map((w) => [w.method, w.url, w.body])).toEqual([
      ['POST', '/v1/org/memory', { title: 'Research', content: '', load: 'reference' }],
      ['PUT', '/v1/org/memory/d2', { title: 'Series bible', content: 'v2' }],
      ['PUT', '/v1/org/memory/d1', { title: 'Old note', content: '# Old note\n\nbody of Old note', load: 'reference' }],
    ]);
  });

  it('keeps a failed level to itself and keeps the editor open on refusal', async () => {
    routes['/v1/teams/t1/memory'] = { $status: 403, detail: 'lacks team:read' };
    routes['POST /v1/org/memory'] = { $status: 422, detail: 'invalid markdown' };
    level('team');
    await vi.waitFor(() => expect(notice()?.textContent).toContain('Teams said: lacks team:read'));
    expect(panel().textContent).not.toContain('No documents');
    level('org');
    await vi.waitFor(() => expect(titles()).toEqual(['Fresh note', 'Old note']));
    click(button('Add document', panel()));
    type(modals(el)[0], 'Title', 'x');
    click(button('Add document', modals(el)[0]));
    await vi.waitFor(() => expect(modals(el)[0].textContent).toContain('invalid markdown'));
    expect(busy(el)).toBe('true');
  });

  it.each([
    ['org', '/v1/org/memory', 'memory:read', 'this organization memory: it needs memory:read across all teams, or being a registered agent.'],
    ['team', '/v1/teams/t1/memory', 'team:read', 'this team memory: it needs team:read on the team, or being a member of it.'],
    [
      'project',
      '/v1/projects/pr1/memory',
      'team:read',
      "this project memory: it needs team:read on the project's team, being a member of that team, or being one of the project's agents.",
    ],
    ['agent', '/v1/agents/a1/memory', 'memory:read', "this agent memory: it needs memory:read on the agent's team."],
  ])('names what grants reading %s memory when it is refused', async (name, url, capability, text) => {
    routes[url] = { $status: 403, detail: 'denied' };
    click(button('Refresh', el));
    level(name);
    await vi.waitFor(() => expect(notice()?.textContent?.replace(/\s+/g, ' ')).toContain(`You may not read ${text}`));
    expect(notice()?.getAttribute('data-capability')).toBe(capability);
  });

  it('says the team list was refused and offers the teams of the agents shown', async () => {
    routes['/v1/teams'] = { $status: 403, detail: 'team:read required' };
    click(button('Refresh', el));
    level('team');
    await vi.waitFor(() => expect(notice()?.getAttribute('data-capability')).toBe('team:read'));
    expect(notice()?.textContent).toContain('Teams said: team:read required');
    expect(panel().textContent).not.toContain('No teams found');
    // A Team Lead still reads the memory of its own team.
    await vi.waitFor(() => expect(titles()).toEqual(['Team one doc']));
  });
});

describe('teams page when the team list is refused', () => {
  let el: HTMLElement;
  afterEach(() => {
    unmount(el);
    el.remove();
  });

  it('names team:read and keeps the teams of the agents shown', async () => {
    fakeHive({
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': { $status: 403, detail: 'team:read required' },
      '/v1/agents': [{ ID: 'a1', Name: 'Agent One', TeamID: 't1', Project: 'hive' }],
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/teams' });
    const page = () => domain(el, 'teams');
    await vi.waitFor(() =>
      expect(page().querySelector('void-alert[aria-label="Permission denied"]')?.getAttribute('data-capability')).toBe('team:read'),
    );
    await vi.waitFor(() => expect(page().querySelector('void-table[aria-label="Team defaults"]')?.textContent).toContain('t1'));
  });
});

// The same Web UI runs on its own, in Connected mode, and inside an embedding
// page with a path before the API. Both must keep a text that cannot be saved.
describe.each([
  ['Connected', ''],
  ['Embedded', '/apps/hive'],
])('saving a document that changed while writing (%s)', (_, apiBase) => {
  const START = '# Guide\n\n## Deploy\n\nDeploy by hand.\n\n## Review\n\nAsk anyone.\n\n## End\n\nbye';
  const DRAFT = START.replace('Deploy by hand.', 'Deploy with the script.');
  const PUT = `${apiBase}/v1/org/memory/d1`;
  let el: HTMLElement;
  let hive: ReturnType<typeof fakeHive>;
  let routes: Record<string, unknown>;
  let current: Document | undefined;
  let revisions: { Number: number; Action: string; Actor: string; CreatedAt: string }[];
  let allowed: boolean;

  const made = (Action: string, Actor: string) => {
    const CreatedAt = new Date(Date.now() - 4 * 60_000).toISOString();
    revisions.unshift({ Number: (revisions[0]?.Number ?? 0) + 1, Action, Actor, CreatedAt });
    return { Revision: revisions[0].Number, UpdatedBy: Actor, UpdatedAt: CreatedAt };
  };
  /** Another worker writes the document. */
  const edit = (Content: string, by = 'hive-dev') => {
    current = { ...current!, Content, ...made('update', by) };
  };
  const remove = (by = 'hive-dev') => {
    made('delete', by);
    current = undefined;
  };
  const gone = { $status: 404, detail: 'document not found' };
  /** Refuses a write as Hive does; undefined when it may go on. */
  const refusal = (ifMatch?: string) =>
    ifMatch !== undefined && ifMatch !== `"${revisions[0].Number}"`
      ? { $status: 409, detail: 'changed', code: 'revision_conflict', current_revision: revisions[0].Number, updated_by: revisions[0].Actor, updated_at: revisions[0].CreatedAt }
      : undefined;

  beforeEach(async () => {
    revisions = [];
    allowed = true;
    current = doc('d1', 'Guide', '2026-01-02T00:00:00Z', { Content: START, ...made('create', 'kaz') });
    const write = (body: { title: string; content: string }, action: string) => {
      current = { ...doc('d1', body.title, ''), Content: body.content, ...made(action, 'kaz') };
      return current;
    };
    const api: Record<string, unknown> = {
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/org/memory': () => (current ? [current] : []),
      '/v1/documents/d1': () => current ?? gone,
      '/v1/documents/d1/revisions': () => ({ Revisions: revisions }),
      '/v1/documents/d1/revisions?limit=1': () => ({ Revisions: revisions.slice(0, 1) }),
      'POST /v1/authz/check': () => ({ allowed }),
      'PUT /v1/org/memory/d1': (c: Call) => (current ? (refusal(c.ifMatch) ?? write(c.body as never, 'update')) : gone),
      'POST /v1/documents/d1/revisions/2/restore': (c: Call) => refusal(c.ifMatch) ?? write({ title: 'Guide', content: START }, 'restore'),
      'POST /v1/documents/d1/revisions/3/restore': (c: Call) =>
        refusal(c.ifMatch) ?? write({ title: 'Guide', content: START.replace('bye', 'see you') }, 'restore'),
    };
    routes = Object.fromEntries(
      Object.entries(api).map(([k, a]) => [k.replace('/v1/', `${apiBase}/v1/`), a]),
    );
    hive = fakeHive(routes);
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase, route: '/hive/memory' });
    await vi.waitFor(() => expect(domain(el, 'memory').textContent).toContain('Guide'));
  });

  afterEach(() => {
    unmount(el);
    el.remove();
  });

  const puts = () => hive.calls.filter((c) => c.method === 'PUT').map((c) => [c.ifMatch, (c.body as { content: string }).content]);
  const posts = () => hive.calls.filter((c) => c.method === 'POST' && !c.url.endsWith('/authz/check'));
  const dialog = (kind: string) => {
    const d = el.querySelector(`void-dialog[data-conflict="${kind}"]`);
    if (!d) throw new Error(`no ${kind} window`);
    return d;
  };
  const buttons = (kind: string) => [...dialog(kind).querySelectorAll('void-dialog-actions void-button')].map((b) => b.textContent?.trim());
  const draft = () => (el.querySelector('void-drawer void-textarea') as HTMLElement & { value?: string }).value ?? el.querySelector('void-drawer void-textarea')!.getAttribute('value');
  /** Opens the document and writes a draft; `between` happens before the save. */
  const saveAfter = async (between: () => void, kind: string) => {
    menu(domain(el, 'memory'), 'More actions for Guide', 'edit');
    type(el.querySelector('void-drawer')!, 'Content', DRAFT);
    between();
    click(button('Save', el.querySelector('void-drawer')!));
    await vi.waitFor(() => dialog(kind));
  };
  const closed = () => vi.waitFor(() => expect(modals(el)).toHaveLength(0));
  const press = (kind: string, name: string) => click(button(name, dialog(kind)));

  it('sends the revision it was opened at', async () => {
    menu(domain(el, 'memory'), 'More actions for Guide', 'edit');
    type(el.querySelector('void-drawer')!, 'Content', DRAFT);
    click(button('Save', el.querySelector('void-drawer')!));
    await closed();
    expect(puts()).toEqual([['"1"', DRAFT]]);
  });

  it('asks about a part that both changed and saves both together', async () => {
    const theirs = START.replace('Deploy by hand.', 'Deploy on Mondays.').replace('bye', 'see you');
    await saveAfter(() => edit(theirs), 'changed');
    const text = dialog('changed').textContent!;
    expect(text).toContain('This document changed while you were writing');
    expect(text).toContain('Nothing is lost. Your text is still here, and the other version stays in History.');
    expect(text).toContain('hive-dev changed it');
    expect(text).toContain('4 minutes ago, 2 changes');
    expect(dialog('changed').querySelector('void-radio-group')!.getAttribute('label')).toBe('You both changed "Deploy". Which one do you want?');
    expect(text).toContain('The other change fits together with yours.');
    expect(buttons('changed')).toEqual(['Back to writing', 'Save only mine', 'Save combined']);
    expect(current!.Content).toBe(theirs);

    press('changed', 'Save combined');
    await closed();
    expect(puts()[1]).toEqual(['"2"', DRAFT.replace('bye', 'see you')]);
  });

  it('saves the other side of a part when it is picked', async () => {
    await saveAfter(() => edit(START.replace('Deploy by hand.', 'Deploy on Mondays.')), 'changed');
    const group = dialog('changed').querySelector('void-radio-group')!;
    group.dispatchEvent(new CustomEvent('void-change', { detail: { value: 'theirs' } }));
    await vi.waitFor(() => expect(group.querySelector('[data-conflict-side="theirs"]')!.hasAttribute('data-picked')).toBe(true));
    press('changed', 'Save combined');
    await closed();
    expect(puts()[1]).toEqual(['"2"', START.replace('Deploy by hand.', 'Deploy on Mondays.')]);
  });

  it('asks nothing when the changes fit together', async () => {
    await saveAfter(() => edit(START.replace('bye', 'see you')), 'changed');
    expect(dialog('changed').querySelector('void-radio-group')).toBeNull();
    expect(buttons('changed')).toEqual(['Back to writing', 'Save only mine', 'Save combined']);
    click(button('Show it', dialog('changed')));
    button('Hide it', dialog('changed'));
    expect(dialog('changed').textContent).toContain('+ see you');
    press('changed', 'Save combined');
    await closed();
    expect(current!.Content).toBe(DRAFT.replace('bye', 'see you'));
  });

  it('checks again when another change arrives while the window is open', async () => {
    await saveAfter(() => edit(START.replace('bye', 'see you')), 'changed');
    const newest = START.replace('Deploy by hand.', 'Never deploy.');
    edit(newest, 'flow-bot');
    press('changed', 'Save only mine');
    await vi.waitFor(() => expect(dialog('changed').textContent).toContain('flow-bot changed it'));
    expect(current!.Content).toBe(newest);
    expect(dialog('changed').textContent).toContain('Never deploy.');
    press('changed', 'Save only mine');
    await closed();
    expect(puts()).toEqual([['"1"', DRAFT], ['"2"', DRAFT], ['"3"', DRAFT]]);
  });

  it('names who made a change that arrives between the refusal and the read', async () => {
    const read = routes[`${apiBase}/v1/documents/d1`] as () => unknown;
    routes[`${apiBase}/v1/documents/d1`] = () => {
      if (revisions.length === 2) edit(START.replace('bye', 'later'), 'flow-bot');
      return read();
    };
    await saveAfter(() => edit(START.replace('bye', 'see you')), 'changed');
    expect(dialog('changed').textContent).toContain('flow-bot changed it');
    press('changed', 'Save combined');
    await closed();
    expect(puts()[1]).toEqual(['"3"', DRAFT.replace('bye', 'later')]);
  });

  it('goes back to writing with the text, and never saves over the other version', async () => {
    await saveAfter(() => edit('other'), 'changed');
    press('changed', 'Back to writing');
    await vi.waitFor(() => expect(modals(el)).toHaveLength(1));
    expect(draft()).toBe(DRAFT);
    click(button('Save', el.querySelector('void-drawer')!));
    await vi.waitFor(() => dialog('changed'));
    expect(puts().map(([m]) => m)).toEqual(['"1"', '"1"']);
    expect(current!.Content).toBe('other');
  });

  it('keeps the window and the text when a retry fails', async () => {
    await saveAfter(() => edit(START.replace('bye', 'see you')), 'changed');
    routes[`PUT ${PUT}`] = { $status: 500, detail: 'disk full' };
    press('changed', 'Save combined');
    await vi.waitFor(() => expect(dialog('changed').textContent).toContain('disk full'));
    expect(draft()).toBe(DRAFT);
  });

  it('brings a deleted document back with the draft', async () => {
    await saveAfter(remove, 'deleted');
    const text = dialog('deleted').textContent!;
    expect(text).toContain('This document was deleted while you were writing');
    expect(text).toContain('Nothing is lost. Your text is still here.');
    expect(text).toContain('hive-dev deleted it');
    expect(buttons('deleted')).toEqual(['Back to writing', 'Restore with my changes', 'Save as new document']);
    press('deleted', 'Restore with my changes');
    await closed();
    expect(posts().map((c) => [c.url, c.ifMatch])).toEqual([[`${apiBase}/v1/documents/d1/revisions/2/restore`, '"2"']]);
    expect(puts()[1]).toEqual(['"3"', DRAFT]);
  });

  it('asks first when the deleted document had also been changed', async () => {
    await saveAfter(() => {
      edit(START.replace('bye', 'see you'));
      remove();
    }, 'deleted');
    press('deleted', 'Restore with my changes');
    await vi.waitFor(() => dialog('changed'));
    expect(puts()).toHaveLength(1);
    press('changed', 'Save combined');
    await closed();
    expect(puts()[1]).toEqual(['"4"', DRAFT.replace('bye', 'see you')]);
  });

  it('does not overwrite a document that someone else restored first', async () => {
    await saveAfter(remove, 'deleted');
    current = { ...doc('d1', 'Guide', ''), Content: START.replace('bye', 'back again'), ...made('restore', 'flow-bot') };
    press('deleted', 'Restore with my changes');
    await vi.waitFor(() => dialog('changed'));
    expect(puts()).toHaveLength(1);
    expect(dialog('changed').textContent).toContain('flow-bot changed it');
  });

  it('offers no restore to a caller who may not, and saves the draft as a new document', async () => {
    allowed = false;
    await saveAfter(remove, 'deleted');
    expect(buttons('deleted')).toEqual(['Back to writing', 'Save as new document']);
    press('deleted', 'Save as new document');
    await closed();
    expect(posts().map((c) => [c.url, c.body, c.ifMatch])).toEqual([[`${apiBase}/v1/org/memory`, { title: 'Guide', content: DRAFT }, undefined]]);
  });

  it('does not say who deleted a document that it may no longer see', async () => {
    routes[`${apiBase}/v1/documents/d1/revisions`] = gone;
    await saveAfter(remove, 'unavailable');
    const text = dialog('unavailable').textContent!;
    expect(text).toContain('This document is no longer available');
    expect(text).toContain('It was deleted, or you can no longer open it. Your text is still here.');
    expect(text).not.toContain('hive-dev');
    expect(buttons('unavailable')).toEqual(['Back to writing', 'Save as new document']);
    expect(dialog('unavailable').querySelector('void-dialog-body')).toBeNull();

    // The draft stays when the new document is refused too.
    routes[`POST ${apiBase}/v1/org/memory`] = { $status: 404, detail: 'no such owner' };
    press('unavailable', 'Save as new document');
    await vi.waitFor(() => expect(dialog('unavailable').textContent).toContain('no such owner'));
    press('unavailable', 'Back to writing');
    expect(draft()).toBe(DRAFT);
  });
});
