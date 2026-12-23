// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi, type MockInstance } from 'vitest';
import { flush } from 'solid-js';
import { mount, unmount } from './index';
import { click, domain, fakeHive, menu, segment } from './testing';
import type { HiveAppProps } from './App';

const AGENT_ID = 'agent-alpha';

describe('shallow route sync with the host router', () => {
  let el: HTMLElement;
  let push: MockInstance<History['pushState']>;
  let replace: MockInstance<History['replaceState']>;
  let addSpy: MockInstance<Window['addEventListener']>;
  let removeSpy: MockInstance<Window['removeEventListener']>;

  const setup = async (location: string, props: Partial<HiveAppProps> = {}, admin = true) => {
    window.history.replaceState(null, '', location);
    fakeHive({
      '/v1/health': { status: 'healthy', checks: [] },
      '/v1/teams': [{ ID: 't1', Name: 'Team One' }],
      '/v1/roles': [{ ID: 'r1', Name: 'developer' }],
      '/v1/agents': [{ ID: AGENT_ID, Name: 'Alpha', TeamID: 't1' }],
      '/v1/catalog/accounts': [{ name: 'acct-a', provider: 'anthropic' }],
      '/v1/api-keys': admin ? [] : { $status: 403, detail: 'denied' },
    });
    push = vi.spyOn(window.history, 'pushState');
    replace = vi.spyOn(window.history, 'replaceState');
    addSpy = vi.spyOn(window, 'addEventListener');
    removeSpy = vi.spyOn(window, 'removeEventListener');
    el = document.createElement('div');
    document.body.append(el);
    mount(el, { apiBase: '', route: location, ...props });
    flush();
    await vi.waitFor(() => expect(el.querySelector('void-state')?.textContent).toContain('healthy'));
  };

  afterEach(() => {
    if (el) {
      unmount(el);
      el.remove();
    }
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    window.history.replaceState(null, '', '/');
  });

  const active = () => el.querySelector('void-page[data-domain]:not([hidden])')?.getAttribute('data-domain');
  const nav = (label: string) => {
    const a = [...el.querySelectorAll('void-sidebar a')].find((n) => n.textContent === label);
    if (!a) throw new Error(`no nav link ${label}`);
    a.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
    flush();
  };
  const pop = (path: string) => {
    // Back/Forward: the browser moves the location, then fires popstate.
    window.history.replaceState(null, '', path);
    replace.mockClear();
    window.dispatchEvent(new PopStateEvent('popstate'));
    flush();
  };
  const segmentValue = (label: string) => {
    const c = el.querySelector(`void-segmented-control[aria-label="${label}"]`) as (HTMLElement & { value?: string }) | null;
    return c?.value ?? c?.getAttribute('value');
  };

  it('pushes the fort route on sidebar clicks', async () => {
    await setup('/forts/kaz/hive/agents', { fort: 'kaz' });
    nav('Teams');
    expect(push).toHaveBeenLastCalledWith(null, '', '/forts/kaz/hive/teams');
    expect(window.location.pathname).toBe('/forts/kaz/hive/teams');
    expect(active()).toBe('teams');
    nav('Memory');
    expect(push).toHaveBeenLastCalledWith(null, '', '/forts/kaz/hive/memory');
    nav('Roles & Prompts');
    expect(push).toHaveBeenLastCalledWith(null, '', '/forts/kaz/hive/roles');
  });

  it('pushes the standalone route on sidebar clicks', async () => {
    await setup('/hive/agents');
    nav('Teams');
    expect(push).toHaveBeenLastCalledWith(null, '', '/hive/teams');
    expect(window.location.pathname).toBe('/hive/teams');
  });

  it('keeps the fort prefix of the location when the host passes no fort', async () => {
    await setup('/forts/kaz/hive/agents');
    nav('Memory');
    expect(push).toHaveBeenLastCalledWith(null, '', '/forts/kaz/hive/memory');
  });

  it('does not push a duplicate entry for the active section', async () => {
    await setup('/forts/kaz/hive/teams', { fort: 'kaz' });
    nav('Teams');
    expect(push).not.toHaveBeenCalled();
    expect(active()).toBe('teams');
  });

  it('drops one-shot jump params when re-selecting the active section', async () => {
    await setup('/forts/kaz/hive/teams?seq=4', { fort: 'kaz' });
    nav('Teams');
    expect(push).toHaveBeenLastCalledWith(null, '', '/forts/kaz/hive/teams');
    expect(window.location.search).toBe('');
  });

  it('pushes the roles and base-prompts sub-views', async () => {
    await setup('/forts/kaz/hive/roles', { fort: 'kaz' });
    segment(domain(el, 'roles'), 'Roles or base prompts', 'prompts');
    expect(push).toHaveBeenLastCalledWith(null, '', '/forts/kaz/hive/base-prompts');
    segment(domain(el, 'roles'), 'Roles or base prompts', 'roles');
    expect(push).toHaveBeenLastCalledWith(null, '', '/forts/kaz/hive/roles');
    // The sidebar link remembers the sub-view.
    segment(domain(el, 'roles'), 'Roles or base prompts', 'prompts');
    nav('Teams');
    nav('Roles & Prompts');
    expect(push).toHaveBeenLastCalledWith(null, '', '/forts/kaz/hive/base-prompts');
  });

  it('pushes the accounts and presets sub-views', async () => {
    await setup('/forts/kaz/hive/accounts', { fort: 'kaz' });
    await vi.waitFor(() => expect(segmentValue('Accounts or presets')).toBe('accounts'));
    segment(domain(el, 'accounts'), 'Accounts or presets', 'presets');
    expect(push).toHaveBeenLastCalledWith(null, '', '/forts/kaz/hive/presets');
    segment(domain(el, 'accounts'), 'Accounts or presets', 'images');
    expect(push).toHaveBeenLastCalledWith(null, '', '/forts/kaz/hive/images');
    segment(domain(el, 'accounts'), 'Accounts or presets', 'accounts');
    expect(push).toHaveBeenLastCalledWith(null, '', '/forts/kaz/hive/accounts');
  });

  it('pushes the agents route when showing a team\'s agents', async () => {
    await setup('/forts/kaz/hive/teams', { fort: 'kaz' });
    await vi.waitFor(() => menu(domain(el, 'teams'), 'More actions for Team One', 'agents'));
    expect(push).toHaveBeenLastCalledWith(null, '', '/forts/kaz/hive/agents');
    expect(active()).toBe('agents');
  });

  it('pushes the agents route when showing an account\'s agents', async () => {
    await setup('/forts/kaz/hive/accounts', { fort: 'kaz' });
    await vi.waitFor(() => {
      const b = [...domain(el, 'accounts').querySelectorAll('void-button')].find(
        (x) => x.getAttribute('aria-label') === 'Show agents on acct-a',
      );
      if (!b) throw new Error('no button');
      click(b);
    });
    expect(push).toHaveBeenLastCalledWith(null, '', '/forts/kaz/hive/agents');
    expect(active()).toBe('agents');
  });

  it('does not push on a shallow initial mount', async () => {
    await setup('/forts/kaz/hive/memory', { fort: 'kaz' });
    expect(push).not.toHaveBeenCalled();
    expect(replace).not.toHaveBeenCalled();
    expect(window.location.pathname).toBe('/forts/kaz/hive/memory');
  });

  it('does not push on a deep-link initial mount and keeps its URL', async () => {
    await setup(`/forts/kaz/hive/agents/${AGENT_ID}`, { fort: 'kaz' });
    await vi.waitFor(() => expect(el.querySelector('void-drawer[size="lg"]')).not.toBeNull());
    expect(push).not.toHaveBeenCalled();
    expect(replace).not.toHaveBeenCalled();
    expect(window.location.pathname).toBe(`/forts/kaz/hive/agents/${AGENT_ID}`);
  });

  it('does not push on a workfort:deep-link event', async () => {
    await setup('/forts/kaz/hive/agents', { fort: 'kaz' });
    window.dispatchEvent(new CustomEvent('workfort:deep-link', { detail: { path: '/hive/teams' } }));
    flush();
    expect(active()).toBe('teams');
    expect(push).not.toHaveBeenCalled();
  });

  it('follows popstate to Hive routes without touching history', async () => {
    await setup('/forts/kaz/hive/agents', { fort: 'kaz' });
    pop('/forts/kaz/hive/teams');
    expect(active()).toBe('teams');
    pop('/forts/kaz/hive/base-prompts');
    expect(active()).toBe('roles');
    expect(segmentValue('Roles or base prompts')).toBe('prompts');
    pop('/forts/kaz/hive/roles');
    expect(segmentValue('Roles or base prompts')).toBe('roles');
    pop(`/forts/kaz/hive/agents/${AGENT_ID}`);
    expect(active()).toBe('agents');
    await vi.waitFor(() => expect(el.querySelector('void-drawer[size="lg"]')).not.toBeNull());
    expect(push).not.toHaveBeenCalled();
    expect(replace).not.toHaveBeenCalled();
  });

  it('ignores popstate to a route outside Hive', async () => {
    await setup('/forts/kaz/hive/teams', { fort: 'kaz' });
    pop('/forts/kaz/chat');
    expect(active()).toBe('teams');
    expect(push).not.toHaveBeenCalled();
    expect(replace).not.toHaveBeenCalled();
  });

  it('removes the popstate listener on unmount', async () => {
    await setup('/forts/kaz/hive/teams', { fort: 'kaz' });
    const listener = addSpy.mock.calls.find((c) => c[0] === 'popstate')?.[1];
    expect(listener).toBeTypeOf('function');
    unmount(el);
    expect(removeSpy).toHaveBeenCalledWith('popstate', listener);
  });

  it('replaces a non-admin accounts route with the agents route', async () => {
    await setup('/forts/kaz/hive/accounts', { fort: 'kaz' }, false);
    await vi.waitFor(() => expect(replace).toHaveBeenCalledWith(null, '', '/forts/kaz/hive/agents'));
    expect(window.location.pathname).toBe('/forts/kaz/hive/agents');
    expect(active()).toBe('agents');
    expect(push).not.toHaveBeenCalled();
  });
});
