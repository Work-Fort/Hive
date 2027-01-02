// @vitest-environment happy-dom
// Pause, emergency stop and resume of the Fort, teams and selected agents.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import { toast } from '@voidable/ui';
import type { FleetPause, PauseMode } from '../api';
import { FULL_HIVE } from '../fullhive';
import { mount, unmount } from '../index';
import { type Call, button, click, domain, fakeHive, menu } from '../testing';
import { nameList, pauseCaption, summarize } from './model';

vi.mock('@voidable/ui', async (load) => ({ ...(await load<typeof import('@voidable/ui')>()), toast: vi.fn() }));

const AFTER_TURN = 'AGENT_PAUSE_MODE_AFTER_TURN';
const IMMEDIATE = 'AGENT_PAUSE_MODE_IMMEDIATE';
const PAUSE = '/v1/fleet/pause';
const RESUME = '/v1/fleet/resume';

type Body = { all?: boolean; team_ids?: string[]; agent_ids?: string[]; mode?: PauseMode; expected_revision?: string };

/** The pauses of a Hive, changed as the API does. */
function pausingHive() {
  let revision = 4;
  let fort: object | undefined;
  const scopes = { team_ids: new Map<string, object>(), agent_ids: new Map<string, object>() };
  const list = (m: Map<string, object>) => [...m].map(([target_id, state]) => ({ target_id, state }));
  // As ProtoJSON writes it: what is false or empty is left out.
  const snapshot = () => ({
    revision: String(revision),
    fort: fort ?? {},
    ...(scopes.team_ids.size ? { teams: list(scopes.team_ids) } : {}),
    ...(scopes.agent_ids.size ? { agents: list(scopes.agent_ids) } : {}),
  });
  const pause = (b: Body, by = 'Kaz') => {
    revision++;
    const state = { paused: true, mode: b.mode, revision: String(revision), paused_at: new Date().toISOString(), updated_by: by };
    if (b.all) fort = state;
    for (const k of ['team_ids', 'agent_ids'] as const) for (const id of b[k] ?? []) scopes[k].set(id, state);
    return snapshot();
  };
  const resume = (b: Body) => {
    if (b.expected_revision !== String(revision)) return { $status: 409, detail: 'stale revision' };
    revision++;
    if (b.all) fort = undefined;
    for (const k of ['team_ids', 'agent_ids'] as const) for (const id of b[k] ?? []) scopes[k].delete(id);
    return snapshot();
  };
  return {
    pause,
    routes: { [PAUSE]: snapshot, [`POST ${PAUSE}`]: (c: Call) => pause(c.body as Body), [`POST ${RESUME}`]: (c: Call) => resume(c.body as Body) },
  };
}

describe('TestHiveEmergencyStopConfirmationModalAndResume', { timeout: 15_000 }, () => {
  let el: HTMLElement;
  let hive: ReturnType<typeof pausingHive>;
  let fake: ReturnType<typeof fakeHive>;

  const open = async (route = '/hive/agents', extra: Record<string, unknown> = {}) => {
    window.history.replaceState(null, '', route);
    fake = fakeHive({ ...FULL_HIVE, ...hive.routes, ...extra });
    mount(el, { apiBase: '', route });
    await vi.waitFor(() => expect(el.querySelector('p[role="status"]')?.textContent).toContain('of 60 agents'));
    await vi.waitFor(() => expect(fake.calls.some((c) => c.url === PAUSE)).toBe(true));
  };
  const admin = async (route?: string) => {
    await open(route);
    await vi.waitFor(() => button('Emergency stop', el));
  };
  const posts = () => fake.writes().map((c) => [c.url, c.body]);
  const names = (root: ParentNode = el) => [...root.querySelectorAll('void-button')].map((b) => b.getAttribute('aria-label') ?? b.textContent?.trim());
  const bar = () => [...el.querySelectorAll('[data-fleet-pause]')];
  const barText = () => bar()[0]?.textContent ?? '';
  const dialog = () => el.querySelector('void-dialog');
  const selection = () => el.querySelector('void-toolbar[aria-label="Selected agents"]')!;
  const caption = (id: string) => el.querySelector(`tr[data-value="${id}"] [data-pause-caption]`)?.textContent?.trim();
  const select = (...ids: string[]) => {
    el.querySelector('void-table[aria-label="Agent profiles"]')!.dispatchEvent(new CustomEvent('void-change', { detail: { value: ids } }));
    flush();
  };
  const settled = (check: () => void) => vi.waitFor(() => {
    flush();
    check();
  });

  beforeEach(() => {
    vi.mocked(toast).mockClear();
    hive = pausingHive();
    el = document.createElement('div');
    document.body.append(el);
  });
  afterEach(() => {
    unmount(el);
    el.remove();
  });

  it('warns about lost work, stops the whole Fort on confirm, and resumes with the observed revision', async () => {
    await admin();
    // Neither a filter nor a selection narrows the buttons at the top.
    select('agent-0', 'agent-12');
    click(button('Emergency stop', el));
    expect(dialog()!.querySelector('void-dialog-title')?.textContent).toBe('Stop all agents?');
    expect(dialog()!.textContent).toContain('All 60 agents stop right away, even in the middle of a task. They stay stopped until you press Resume.');
    expect(dialog()!.textContent).toContain(
      'This wastes resources. Unfinished work is cancelled, and the tokens already spent on it are lost. To avoid that, use Pause all: agents finish their current turn first.',
    );
    click(button('Cancel', dialog()!));
    expect(dialog()).toBeNull();
    expect(posts()).toEqual([]);
    expect(bar()).toHaveLength(0);

    click(button('Emergency stop', el));
    click(button('Stop all agents', dialog()!));
    await settled(() => expect(barText()).toContain('Emergency stop is on'));
    expect(posts()).toEqual([[PAUSE, { all: true, mode: IMMEDIATE }]]);
    expect(dialog()).toBeNull();
    expect(barText()).toMatch(/Kaz stopped all agents at \d+:\d\d [AP]M\. After you resume, cancelled work doesn't start again by itself\./);
    expect(bar()[0].getAttribute('color')).toBe('error');
    expect(names()).not.toContain('Pause all');
    expect(names()).not.toContain('Emergency stop');

    click(button('Resume', bar()[0]));
    await settled(() => expect(bar()).toHaveLength(0));
    expect(posts()[1]).toEqual([RESUME, { all: true, expected_revision: '5' }]);
    expect(names()).toEqual(expect.arrayContaining(['Pause all', 'Emergency stop']));
  });

  it('does not clear a newer stop from a stale tab', async () => {
    await admin();
    click(button('Pause all', el));
    await settled(() => expect(barText()).toContain('Pause is on'));
    hive.pause({ all: true, mode: IMMEDIATE }, 'Ada');
    click(button('Resume', bar()[0]));
    await settled(() => expect(barText()).toContain('Ada stopped all agents'));
    expect(posts()[1]).toEqual([RESUME, { all: true, expected_revision: '5' }]);
    await settled(() => expect(toast).toHaveBeenCalledWith(expect.objectContaining({ title: 'The pause or stop changed' })));
    expect(bar()[0].getAttribute('data-fleet-pause')).toBe('stop');
    // The bar has an icon of its own; the theme's warning sign would be drawn over it.
    expect(bar()[0].hasAttribute('hide-icon')).toBe(true);
  });

  it('keeps the confirmation open and says why when Hive refuses the stop', async () => {
    await open('/hive/agents', { [`POST ${PAUSE}`]: { $status: 403, detail: 'agent:manage required' } });
    await vi.waitFor(() => button('Emergency stop', el));
    click(button('Emergency stop', el));
    click(button('Stop all agents', dialog()!));
    await settled(() => expect(dialog()!.textContent).toContain('agent:manage required'));
    expect(bar()).toHaveLength(0);
  });

  it('pauses all without asking and can still escalate to an emergency stop', async () => {
    await admin();
    click(button('Pause all', el));
    expect(dialog()).toBeNull();
    await settled(() => expect(barText()).toContain('Pause is on'));
    expect(posts()).toEqual([[PAUSE, { all: true, mode: AFTER_TURN }]]);
    expect(barText()).toContain('They finish their current turn, then wait until you resume.');
    expect(names()).not.toContain('Pause all');
    click(button('Emergency stop', el));
    click(button('Stop all agents', dialog()!));
    await settled(() => expect(barText()).toContain('Emergency stop is on'));
    expect(posts()[1]).toEqual([PAUSE, { all: true, mode: IMMEDIATE }]);
  });

  it('stops, captions and resumes the selected agents', async () => {
    await admin();
    const ids = ['agent-12', 'agent-18', 'agent-24'];
    select(...ids);
    expect(names(selection())).toEqual(['Edit selected', 'Pause selected', 'Stop selected', 'More actions']);
    click(button('Stop selected', el));
    expect(dialog()!.querySelector('void-dialog-title')?.textContent).toBe('Stop 3 agents?');
    expect(dialog()!.textContent).toContain('lead-12, lead-18 and lead-24 stop right away');
    expect(dialog()!.textContent).toContain('To avoid that, use Pause instead: agents finish');
    click(button('Stop 3 agents', dialog()!));
    await settled(() => expect(barText()).toContain('Emergency stop is on for 3 agents'));
    expect(posts()).toEqual([[PAUSE, { agent_ids: ids, mode: IMMEDIATE }]]);
    expect(barText()).toMatch(/Kaz stopped lead-12, lead-18 and lead-24 at .+ All other agents keep working\./);
    expect(ids.map(caption)).toEqual(ids.map(() => 'Emergency stop'));
    expect(caption('agent-0')).toBeUndefined();
    // The state itself claims nothing about the stop.
    expect(el.querySelector('tr[data-value="agent-12"] void-state')?.textContent).toBe('Online');
    expect(names()).toEqual(expect.arrayContaining(['Pause all', 'Emergency stop', 'Resume 3 agents']));

    select(...ids);
    expect(names(selection())).toEqual(['Edit selected', 'Resume selected', 'More actions']);
    // With one running agent in the selection, only that one is paused; the stops stay as they are.
    select(...ids, 'agent-0');
    expect(names(selection())).toEqual(['Edit selected', 'Pause selected', 'Stop selected', 'More actions']);
    click(button('Pause selected', el));
    await settled(() => expect(caption('agent-0')).toBe('Paused'));
    expect(dialog()).toBeNull();
    expect(posts()[1]).toEqual([PAUSE, { agent_ids: ['agent-0'], mode: AFTER_TURN }]);
    expect(caption('agent-12')).toBe('Emergency stop');

    select(...ids);
    click(button('Resume selected', el));
    await settled(() => expect(caption('agent-12')).toBeUndefined());
    expect(posts()[2]).toEqual([RESUME, { agent_ids: ids, expected_revision: '6' }]);
    expect(caption('agent-0')).toBe('Paused');
  });

  it('pauses, stops and resumes a team from its menu', async () => {
    await admin('/hive/teams');
    const teams = domain(el, 'teams');
    const MENU = 'More actions for Platform';
    await vi.waitFor(() => button(MENU, teams));
    menu(teams, MENU, 'pause');
    await settled(() => expect(domain(el, 'teams').querySelector('[data-fleet-pause]')?.textContent).toContain('Pause is on for team Platform'));
    expect(caption('agent-0')).toBe('Paused with team Platform');
    expect(caption('agent-1')).toBeUndefined();
    menu(teams, MENU, 'stop');
    expect(dialog()!.querySelector('void-dialog-title')?.textContent).toBe('Stop team Platform?');
    expect(dialog()!.textContent).toContain('use Pause instead');
    click(button('Stop team Platform', dialog()!));
    await settled(() => expect(caption('agent-0')).toBe('Stopped with team Platform'));
    expect(() => menu(teams, MENU, 'stop')).toThrow('no item');
    menu(teams, MENU, 'resume');
    await settled(() => expect(bar()).toHaveLength(0));
    expect(posts()).toEqual([
      [PAUSE, { team_ids: ['t1'], mode: AFTER_TURN }],
      [PAUSE, { team_ids: ['t1'], mode: IMMEDIATE }],
      [RESUME, { team_ids: ['t1'], expected_revision: '6' }],
    ]);
  });

  it('says "Not set" where a team has no default to follow', async () => {
    await admin('/hive/teams');
    const cells = (team: string) => {
      const row = button(`More actions for ${team}`, domain(el, 'teams')).closest('tr')!;
      return [...row.querySelectorAll('td')].map((td) => td.textContent?.trim());
    };
    await settled(() => expect(cells('Platform')[4]).toMatch(/^\d+ of 30$/));
    expect(cells('Studio')[4]).toBe('Not set');
  });

  it('sums several pauses up in one bar and resumes them all, the Fort last', async () => {
    hive.pause({ agent_ids: ['agent-1', 'agent-2'], mode: IMMEDIATE });
    hive.pause({ team_ids: ['t2'], mode: AFTER_TURN }, 'Ada');
    hive.pause({ all: true, mode: AFTER_TURN });
    await admin();
    await settled(() => expect(bar()).toHaveLength(1));
    expect(barText()).toContain('Emergency stop and Pause are on');
    expect(barText()).toContain('Stopped: 2 agents. Paused: all agents and 1 team.');
    click(button('Resume all', bar()[0]));
    await settled(() => expect(bar()).toHaveLength(0));
    expect(posts()).toEqual([
      [RESUME, { team_ids: ['t2'], agent_ids: ['agent-1', 'agent-2'], expected_revision: '7' }],
      [RESUME, { all: true, expected_revision: '8' }],
    ]);
  });

  it.each(['agents', 'teams', 'roles', 'memory', 'devices', 'policy', 'accounts', 'model-issues'])('shows the bar on the %s page', async (page) => {
    hive.pause({ all: true, mode: IMMEDIATE });
    await open(`/hive/${page}`);
    await settled(() => expect(domain(el, page).querySelector('[data-fleet-pause]')).not.toBeNull());
    expect(domain(el, page).hidden).toBe(false);
  });

  it.each(['agent:manage', 'policy:manage', 'policy:admin'])('lets holders of %s alone resume the Fort', async (held) => {
    hive.pause({ all: true, mode: AFTER_TURN });
    await open('/hive/agents', { 'POST /v1/authz/check': ({ body }: { body?: unknown }) => ({ allowed: (body as { capability: string }).capability === held }) });
    await settled(() => expect(bar()[0].querySelector('void-button')).not.toBeNull());
    expect(names()).toContain('Emergency stop');
  });

  it('shows others the bar without any button', async () => {
    hive.pause({ all: true, mode: AFTER_TURN });
    await open('/hive/agents', { 'POST /v1/authz/check': { allowed: false } });
    await settled(() => expect(barText()).toContain('wait until an admin resumes.'));
    expect(barText()).not.toContain('you resume');
    expect(bar()[0].querySelector('void-button')).toBeNull();
    expect(names()).not.toContain('Pause all');
    expect(names()).not.toContain('Emergency stop');
    select('agent-0');
    expect(names(selection())).toEqual(['Edit selected', 'Move or roll out', 'More actions']);
  });

  it('keeps every bar to four controls and draws no ghost button', async () => {
    await admin();
    hive.pause({ agent_ids: ['agent-0'], mode: AFTER_TURN });
    click(button('Refresh', el));
    await settled(() => expect(caption('agent-0')).toBe('Paused'));
    for (const ids of [['agent-0'], ['agent-12'], ['agent-0', 'agent-12']]) {
      select(...ids);
      expect(names(selection()).length).toBeLessThanOrEqual(4);
      expect(names(selection())).toContain('Stop selected');
    }
    expect(el.querySelectorAll('void-button[variant="ghost"]')).toHaveLength(0);
  });
});

describe('the text of the pauses', () => {
  const at = new Date('2026-12-31T05:12:00').toISOString();
  const state = (mode: PauseMode, revision = '1') => ({ paused: true, mode, revision, paused_at: at, updated_by: 'Kaz' });
  const names = { team: (id: string) => id, agent: (id: string) => id };
  const pauses = (p: Partial<FleetPause>): FleetPause => ({ revision: '9', fort: { paused: false }, teams: [], agents: [], ...p });

  it('shortens long lists of names', () => {
    expect(nameList(['a', 'b', 'c'])).toBe('a, b and c');
    expect(nameList(Array.from({ length: 1002 }, (_, i) => `a${i}`))).toBe('a0, a1 and 1,000 others');
  });

  it('gives the date of a pause that is not from today', () => {
    const p = pauses({ fort: state(AFTER_TURN) });
    expect(summarize(p, names, true, new Date('2026-12-31T09:00:00'))!.text).toContain('at 5:12 AM.');
    expect(summarize(p, names, true, new Date('2027-01-02T09:00:00'))!.text).toContain('on Dec 31 at 5:12 AM.');
  });

  it('speaks of one agent in the singular and tells others who can resume it', () => {
    const p = pauses({ agents: [{ target_id: 'a', state: state(IMMEDIATE) }] });
    expect(summarize(p, names, false, new Date(at))).toEqual({
      stop: true,
      title: 'Emergency stop is on for 1 agent',
      text: 'Kaz stopped a at 5:12 AM. It stays stopped until an admin resumes. All other agents keep working.',
      resume: 'Resume 1 agent',
    });
  });

  it('captions the strictest pause of an agent and its team', () => {
    const p = pauses({ agents: [{ target_id: 'a', state: state(AFTER_TURN) }], teams: [{ target_id: 't', state: state(IMMEDIATE) }] });
    expect(pauseCaption(p, { ID: 'a', TeamID: 't' }, 'Platform')).toEqual({ text: 'Stopped with team Platform', stop: true });
    expect(pauseCaption(pauses({ fort: state(IMMEDIATE) }), { ID: 'a', TeamID: 't' }, 'Platform')).toBeUndefined();
  });
});
