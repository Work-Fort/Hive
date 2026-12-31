// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import type { Rollout, RolloutAgent, RolloutPreview, RolloutRequest } from '../api';
import { mount, unmount } from '../index';
import { menu } from '../testing';

const acct = (name: string) => ({ name, kind: 'k', runtime: 'r', harness: 'h', provider: 'p' });
const AGENTS = [
  { ID: 'a1', Name: 'One', TeamID: 't1' },
  { ID: 'a2', Name: 'Two', TeamID: 't1' },
  { ID: 'a3', Name: 'Helper', TeamID: 't2' },
];
const at = (n: number) => `2026-01-01T00:00:0${n}Z`;

type Button = HTMLElement & { disabled: boolean };

function preview(exclude: string[] = []): RolloutPreview {
  const agents = AGENTS.filter((a) => !exclude.includes(a.ID)).map((a) => ({
    agent_id: a.ID,
    agent_name: a.Name,
    team_id: a.TeamID,
    action: 'switch' as const,
    from_account: 'old',
    from_model: 'm',
    to_model: 'm',
  }));
  const all = exclude.length === 0;
  return {
    account: 'new', account_kind: 'k', runtime: 'r', harness: 'h', agents, switch: agents.length, update: 0, skip: 0,
    warnings: ['Model m is not in the catalog of new'],
    ...(all && { danger: 'No agent would be left on another account.', fallback_candidates: ['a3'] }),
    requires_confirmation: all,
  };
}

function rollout(state: Rollout['state'], statuses: RolloutAgent['status'][], n: number, extra: Partial<Rollout> = {}): Rollout {
  return {
    id: 'r1', state, account: 'new', scope: 'agents', switched: statuses.filter((s) => s === 'switched').length, total: 3,
    created_at: at(0), updated_at: at(n),
    agents: AGENTS.map((a, i) => ({
      agent_id: a.ID, agent_name: a.Name, team_id: a.TeamID, action: 'switch', status: statuses[i], to_model: 'm', updated_at: at(n),
      ...(statuses[i] === 'failed' && { reason: 'It did not come back within 5m.' }),
    })),
    ...extra,
  };
}

describe('account rollout', () => {
  let el: HTMLElement;
  let server: {
    active?: Rollout;
    /** What the next action answers with, by action name. */
    next: Record<string, Rollout>;
    posts: { url: string; body?: RolloutRequest }[];
    agentReads: number;
    rolloutReads: number;
  };

  async function open(active?: Rollout, denied = false) {
    server = { active, next: {}, posts: [], agentReads: 0, rolloutReads: 0 };
    vi.stubGlobal('fetch', async (url: string, init?: RequestInit) => {
      const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });
      if (init?.method === 'POST') {
        const body = init.body ? (JSON.parse(init.body as string) as RolloutRequest) : undefined;
        // The authorization check is a POST that only reads.
        if (url !== '/v1/authz/check') server.posts.push({ url, body });
        if (url === '/v1/account-rollouts') {
          const p = preview(body!.exclude);
          if (body!.dry_run) return json({ preview: p });
          if (p.requires_confirmation && !body!.confirm_all_agents) return json({ detail: 'confirm' }, 422);
          server.active = rollout('running', ['waiting', 'waiting', 'waiting'], 1);
          return json({ preview: p, rollout: server.active }, 201);
        }
        const action = /\/(pause|resume|cancel|skip)/.exec(url)![1];
        server.active = server.next[action];
        return json(server.active);
      }
      if (url === '/v1/agents') server.agentReads++;
      if (url.startsWith('/v1/account-rollouts/')) {
        server.rolloutReads++;
        if (denied) return json({ detail: 'agent:manage required' }, 403);
        return server.active ? json(server.active) : json({ detail: 'no active rollout' }, 404);
      }
      const responses: Record<string, unknown> = {
        '/v1/health': { status: 'healthy', checks: [] },
        '/v1/teams': [{ ID: 't1', Name: 'Alpha' }, { ID: 't2', Name: 'Infra' }],
        '/v1/agents': AGENTS,
        '/v1/catalog/accounts': [acct('old'), acct('new')],
      };
      for (const a of AGENTS) responses[`/v1/agents/${a.ID}/profile`] = { agent_id: a.ID, team_id: a.TeamID };
      return json(responses[url] ?? []);
    });
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: '/hive/profiles' });
    await vi.waitFor(() => expect(el.querySelectorAll('tr[data-value]').length).toBeGreaterThanOrEqual(3));
  }

  afterEach(() => {
    unmount(el);
    el.remove();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  const buttons = (label: string, root: ParentNode = document) =>
    [...root.querySelectorAll<Button>('void-button')].filter(
      (b) => b.textContent?.trim() === label || b.ariaLabel === label || b.getAttribute('aria-label') === label,
    );
  const button = (label: string, root?: ParentNode) => buttons(label, root)[0];
  const click = (label: string, root?: ParentNode) => {
    button(label, root)!.dispatchEvent(new CustomEvent('void-click'));
    flush();
  };
  const dialog = () => document.querySelector('void-dialog')!;
  const danger = () => dialog().querySelector('void-alert[data-rollout-danger]');
  const progress = () => el.querySelector('void-section[aria-label="Account rollout"]');
  /** The last request, with the agents in a stable order. */
  const lastPost = () => {
    const post = server.posts[server.posts.length - 1];
    return post.body?.agents ? { ...post, body: { ...post.body, agents: [...post.body.agents].sort() } } : post;
  };

  async function openDialog() {
    el.querySelector('void-table[aria-label="Agent profiles"]')!.dispatchEvent(
      new CustomEvent('void-change', { detail: { value: ['a1', 'a2', 'a3'] } }),
    );
    flush();
    click('Move or roll out');
    await vi.waitFor(() => expect(dialog()).toBeTruthy());
    dialog().querySelector('void-select')!.dispatchEvent(new CustomEvent('void-change', { detail: { value: 'new' } }));
    flush();
    click('Preview', dialog());
    await vi.waitFor(() => expect(dialog().querySelector('void-table[aria-label="Rollout preview"]')).toBeTruthy());
  }

  it('warns when no agent is left on another account and keeps a fallback in one click', async () => {
    await open();
    await openDialog();
    expect(lastPost().body).toEqual({ agents: ['a1', 'a2', 'a3'], account: 'new', dry_run: true });
    expect(danger()!.textContent).toContain('No agent would be left on another account.');
    expect(dialog().textContent).toContain('Model m is not in the catalog of new');
    expect(dialog().textContent).toContain('3 agents switched and restarted');
    expect(button('Start rollout', dialog())!.disabled).toBe(true);

    click('Keep Helper on its current account', dialog());
    await vi.waitFor(() => expect(danger()).toBeNull());
    expect(lastPost().body).toEqual({ agents: ['a1', 'a2', 'a3'], account: 'new', exclude: ['a3'], dry_run: true });
    expect(dialog().textContent).toContain('Kept on their current account: Helper');
    expect(dialog().querySelectorAll('void-table[aria-label="Rollout preview"] tbody tr')).toHaveLength(2);
    expect(button('Start rollout', dialog())!.disabled).toBe(false);

    click('Start rollout', dialog());
    await vi.waitFor(() => expect(progress()).toBeTruthy());
    expect(lastPost().body).toEqual({ agents: ['a1', 'a2', 'a3'], account: 'new', exclude: ['a3'] });
    expect(progress()!.textContent).toContain('0 of 3 agents switched');
  });

  it('starts on all agents only after the danger is confirmed', async () => {
    await open();
    await openDialog();
    const checkbox = dialog().querySelector('void-checkbox')!;
    expect(checkbox.textContent).toContain('I understand that all agents may stop answering');
    checkbox.dispatchEvent(new CustomEvent('void-change', { detail: { checked: true, value: 'on' } }));
    flush();
    await vi.waitFor(() => expect(button('Start rollout', dialog())!.disabled).toBe(false));
    click('Start rollout', dialog());
    await vi.waitFor(() => expect(progress()).toBeTruthy());
    expect(lastPost().body).toEqual({ agents: ['a1', 'a2', 'a3'], account: 'new', confirm_all_agents: true });
    expect(document.querySelector('void-dialog')).toBeNull();
  });

  it('follows the active rollout, pauses, skips a failed agent and cancels', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    await open(rollout('running', ['switched', 'draining', 'waiting'], 1));
    await vi.waitFor(() => expect(progress()?.textContent).toContain('1 of 3 agents switched'));
    expect(progress()!.textContent).toContain('Finishing its turn');
    expect(button('Resume', progress()!)).toBeUndefined();

    server.next.pause = rollout('paused', ['switched', 'failed', 'waiting'], 2, { message: 'Two failed; the rollout paused.' });
    click('Pause', progress()!);
    await vi.waitFor(() => expect(progress()!.textContent).toContain('Two failed; the rollout paused.'));
    expect(progress()!.textContent).toContain('It did not come back within 5m.');
    expect(button('Pause', progress()!)).toBeUndefined();
    expect(button('Resume', progress()!)).toBeDefined();

    // A skip leaves the rollout paused, so it is resumed after.
    server.next.skip = rollout('paused', ['switched', 'skipped', 'waiting'], 3);
    server.next.resume = rollout('running', ['switched', 'skipped', 'draining'], 4);
    click('Skip Two and continue', progress()!);
    await vi.waitFor(() => expect(progress()!.textContent).toContain('Running'));
    expect(server.posts.map((p) => p.url)).toEqual([
      '/v1/account-rollouts/r1/pause',
      '/v1/account-rollouts/r1/skip/a2',
      '/v1/account-rollouts/r1/resume',
    ]);

    // Polling follows it while it is active.
    server.active = rollout('running', ['switched', 'skipped', 'restarting'], 5);
    vi.advanceTimersByTime(5_000);
    await vi.waitFor(() => expect(progress()!.textContent).toContain('Restarting'));

    click('Cancel rollout', progress()!);
    await vi.waitFor(() => expect(dialog()?.textContent).toContain('Agents already switched stay switched'));
    expect(server.posts).toHaveLength(3);
    const loads = server.agentReads;
    server.next.cancel = rollout('cancelled', ['switched', 'skipped', 'cancelled'], 6);
    click('Cancel rollout', dialog());
    await vi.waitFor(() => expect(progress()!.textContent).toContain('1 of 3 agents switched, 1 skipped, 1 left unchanged'));
    expect(lastPost().url).toBe('/v1/account-rollouts/r1/cancel');
    // The profiles changed, so the agents are read again.
    await vi.waitFor(() => expect(server.agentReads).toBe(loads + 1));

    // A finished rollout stays until dismissed; polling only looks for a new one.
    server.active = undefined;
    const reads = server.rolloutReads;
    vi.advanceTimersByTime(20_000);
    await vi.waitFor(() => expect(server.rolloutReads).toBeGreaterThan(reads));
    expect(progress()!.textContent).toContain('1 left unchanged');
    // One started elsewhere (the CLI) replaces it.
    server.active = rollout('running', ['draining', 'waiting', 'waiting'], 7, { id: 'r2' });
    vi.advanceTimersByTime(5_000);
    await vi.waitFor(() => expect(progress()!.textContent).toContain('0 of 3 agents switched'));
    expect(button('Dismiss', progress()!)).toBeUndefined();
  });

  it('shows a rollout started elsewhere without a reload', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    await open();
    await vi.waitFor(() => expect(server.rolloutReads).toBe(1));
    expect(progress()).toBeNull();
    server.active = rollout('running', ['switched', 'draining', 'waiting'], 1);
    vi.advanceTimersByTime(5_000);
    await vi.waitFor(() => expect(progress()?.textContent).toContain('1 of 3 agents switched'));
  });

  it('hides the progress when rollouts may not be read', async () => {
    await open(rollout('running', ['switched', 'draining', 'waiting'], 1), true);
    await vi.waitFor(() => expect(server.rolloutReads).toBe(1));
    expect(progress()).toBeNull();
    expect(el.textContent).not.toContain('Permission denied');
  });

  it('selects every agent of a team that the filters match', async () => {
    await open();
    const team = [...el.querySelectorAll('void-select')].find((s) => s.querySelector('option')?.textContent === 'All teams')!;
    team.dispatchEvent(new CustomEvent('void-change', { detail: { value: 't1' } }));
    flush();
    el.querySelector('void-table[aria-label="Agent profiles"]')!.dispatchEvent(
      new CustomEvent('void-change', { detail: { value: ['a1'] } }),
    );
    flush();
    const bar = el.querySelector('void-toolbar[aria-label="Selected agents"]')!;
    menu(bar, 'More actions', 'all');
    await vi.waitFor(() => expect(bar.querySelector('strong')?.textContent).toBe('2'));
    click('Move or roll out');
    await vi.waitFor(() => expect(dialog()?.textContent).toContain('Switch 2 agents to another account'));
  });
});
