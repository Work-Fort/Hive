// @vitest-environment happy-dom
// No bar puts more than four controls in one line (the product rule for every WorkFort UI).
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import { FULL_HIVE } from './fullhive';
import { mount, unmount } from './index';
import { button, choose, click, domain, fakeHive, menu, tab } from './testing';

const MAX_CONTROLS = 4;
const VIEWPORTS = [
  ['wide', 1440],
  ['narrow', 390],
] as const;

const BARS = 'void-toolbar, void-actions, void-drawer-actions, void-dialog-actions';
/** What counts as one control: a segmented control counts each of its segments, a row of tabs counts once. */
const CONTROLS =
  'void-button, void-input, void-select, void-checkbox, void-switch, void-tag, void-toggle, void-pagination, void-segmented-control-item, void-tabs, void-combobox, a[href]';

/** The controls a bar shows in its line: what is in a menu or a popover is not. */
const lineControls = (bar: Element) =>
  [...bar.querySelectorAll(CONTROLS)].filter(
    (c) => c.closest(BARS) === bar && !c.closest('void-popover-content, void-dropdown-menu-content') && !c.parentElement?.closest(CONTROLS),
  );
const nameOf = (c: Element) => c.getAttribute('aria-label') ?? c.textContent?.trim() ?? '';
const describeBar = (bar: Element) => `${bar.localName} "${bar.getAttribute('aria-label') ?? ''}": ${lineControls(bar).map(nameOf).join(' | ')}`;

function checkBars(root: ParentNode) {
  const bars = [...root.querySelectorAll(BARS)];
  expect(bars.filter((b) => lineControls(b).length > MAX_CONTROLS).map(describeBar)).toEqual([]);
  for (const m of root.querySelectorAll('void-dropdown-menu')) {
    expect(nameOf(m.querySelector('void-dropdown-menu-trigger void-button')!)).toMatch(/^More actions( for .+)?$/);
    // Once an item is destructive, no harmless one follows.
    const destructive = [...m.querySelectorAll('void-dropdown-menu-item')].map((i) => i.hasAttribute('destructive'));
    expect(destructive).toEqual([...destructive].sort((a, b) => Number(a) - Number(b)));
  }
  return bars.length;
}

describe('TestMaxFourControlsPerLine', () => {
  let el: HTMLElement;

  const open = (route: string, hive: Record<string, unknown> = FULL_HIVE) => {
    window.history.replaceState(null, '', route);
    fakeHive(hive);
    mount(el, { apiBase: '', route });
  };
  const bar = (label: string) => {
    const found = el.querySelector(`void-toolbar[aria-label="${label}"]`);
    if (!found) throw new Error(`no bar ${label}`);
    return found;
  };
  const agentsLoaded = () => vi.waitFor(() => expect(el.querySelector('p[role="status"]')?.textContent).toContain('of 60 agents'));
  const table = () => domain(el, 'agents').querySelector('void-table[aria-label="Agent profiles"]')!;
  const selectRow = (id: string) => {
    table().dispatchEvent(new CustomEvent('void-change', { detail: { value: [id] } }));
    flush();
  };
  const items = (root: ParentNode) => [...root.querySelectorAll('void-dropdown-menu-item')].map((i) => i.textContent?.trim());

  beforeEach(() => {
    el = document.createElement('div');
    document.body.append(el);
  });
  afterEach(() => {
    unmount(el);
    el.remove();
  });

  describe.each(VIEWPORTS)('at a %s viewport', (_name, width) => {
    beforeEach(() => {
      (window as unknown as { happyDOM: { setViewport(v: { width: number }): void } }).happyDOM.setViewport({ width });
      expect(window.innerWidth).toBe(width);
    });

    it.each([
      ['/hive/agents', 'agents', 'Edit lead-0'],
      ['/hive/teams', 'teams', 'More actions for Platform'],
      ['/hive/teams', 'teams', 'More actions for hive'],
      ['/hive/roles', 'roles', 'Open lead'],
      ['/hive/base-prompts', 'roles', 'More actions for bounded'],
      ['/hive/memory/org', 'memory', 'More actions for Conventions'],
      ['/hive/memory/team/t1', 'memory', 'More actions for Team notes'],
      ['/hive/devices', 'devices', 'More actions for android R1'],
      ['/hive/accounts', 'accounts', 'Sign in to chatgpt-new'],
      ['/hive/presets', 'accounts', 'More actions for careful'],
      ['/hive/images', 'accounts', 'More actions for adjutant-acp default'],
      ['/hive/tool-sets', 'accounts', 'More actions for media'],
      ['/hive/runtime-env', 'accounts', 'Edit adjutant-acp'],
      ['/hive/keepers', 'accounts', 'Save'],
    ])('%s (%s) keeps every bar to four controls', async (route, section, loaded) => {
      open(route);
      await vi.waitFor(() => button(loaded, domain(el, section)), { timeout: 3000 });
      expect(checkBars(el)).toBeGreaterThan(0);
    });

    it('keeps the bars of a filtered, selected roster and of the inspector to four controls', async () => {
      open('/hive/agents');
      await agentsLoaded();
      expect(lineControls(bar('Agent filters')).map(nameOf).slice(-2)).toEqual(['Filters', 'More actions']);
      expect(lineControls(bar('Agent filters'))).toHaveLength(4);

      const filters = bar('Agent filters');
      choose(filters, 'Account', 'claude-main');
      choose(filters, 'Model', 'model-b');
      choose(filters, 'Auto switch', 'on');
      expect(lineControls(bar('Active filters')).map(nameOf)).toEqual(['Account: claude-main', 'Model: model-b', 'Auto switch: On', 'Clear all']);
      choose(filters, 'Lifecycle', 'lead');
      choose(filters, 'Provider', 'anthropic');
      expect(filters.querySelector('void-popover-trigger void-badge')?.textContent).toBe('5');
      expect(lineControls(bar('Active filters'))).toHaveLength(4);
      expect(items(bar('Active filters'))).toHaveLength(3);

      selectRow('agent-0');
      expect(lineControls(bar('Selected agents')).map(nameOf)).toEqual(['Edit selected', 'Move or roll out', 'More actions']);
      click(button('Edit lead-0', el));
      expect(el.querySelector('void-drawer')).not.toBeNull();
      checkBars(el);
    });
  });

  it('labels the sections of the Filters popover', async () => {
    open('/hive/agents');
    await agentsLoaded();
    const labels = [...bar('Agent filters').querySelectorAll('void-popover-content void-field')].map((f) => f.getAttribute('label'));
    expect(labels.slice(0, 4)).toEqual(['Account', 'Model', 'Auto switch', 'Lifecycle']);
  });

  it('reaches every action that moved into a menu by click', async () => {
    open('/hive/agents');
    await agentsLoaded();
    const filters = bar('Agent filters');
    expect(items(filters)).toEqual(['New agent', 'Show advanced columns', 'Reset filters']);
    expect(() => menu(filters, 'More actions', 'reset')).toThrow('disabled');
    menu(filters, 'More actions', 'advanced');
    expect(table().querySelector('thead')!.textContent).toContain('Credential');
    expect(items(filters)).toEqual(['New agent', 'Hide advanced columns', 'Reset filters']);
    menu(filters, 'More actions', 'advanced');
    expect(table().querySelector('thead')!.textContent).not.toContain('Credential');

    for (const [label, value] of [['Account', 'claude-main'], ['Model', 'model-b'], ['Auto switch', 'on'], ['Lifecycle', 'lead']]) choose(filters, label, value);
    // A filter whose chip is in the menu is removed there.
    menu(bar('Active filters'), 'More actions', 'model');
    expect([...bar('Active filters').querySelectorAll('void-tag')].map((t) => t.textContent)).not.toContain('Model: model-b');
    menu(filters, 'More actions', 'reset');
    expect(el.querySelector('void-toolbar[aria-label="Active filters"]')).toBeNull();

    selectRow('agent-0');
    expect(items(bar('Selected agents'))).toEqual(['Select all matching', 'Clear selection']);
    menu(bar('Selected agents'), 'More actions', 'all');
    expect(bar('Selected agents').querySelector('strong')?.textContent).toBe('60');
    menu(bar('Selected agents'), 'More actions', 'clear');
    expect(el.querySelector('void-toolbar[aria-label="Selected agents"]')).toBeNull();
  });

  it('reaches the actions of a menu by keyboard', async () => {
    open('/hive/agents');
    await agentsLoaded();
    const filters = bar('Agent filters');
    const dropdown = filters.querySelector('void-dropdown-menu') as HTMLElement & { open: boolean };
    const trigger = dropdown.querySelector('void-button') as HTMLElement;
    const press = (target: Element, key: string) => {
      target.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, composed: true, cancelable: true }));
      flush();
    };
    press(trigger, 'ArrowDown');
    await vi.waitFor(() => expect(dropdown.open).toBe(true));
    press(dropdown.querySelector('void-dropdown-menu-item[value="advanced"]')!, 'Enter');
    await vi.waitFor(() => expect(table().querySelector('thead')!.textContent).toContain('Credential'));
    expect(dropdown.open).toBe(false);
  });

  it('clears every filter from inside the Filters panel', async () => {
    open('/hive/agents');
    await agentsLoaded();
    const panel = bar('Agent filters').querySelector('void-popover-content')!;
    const clearAll = () => button('Clear all', panel);
    expect(clearAll().hasAttribute('disabled')).toBe(true);
    choose(panel, 'Model', 'model-b');
    choose(panel, 'Lifecycle', 'lead');
    expect(clearAll().hasAttribute('disabled')).toBe(false);
    click(clearAll());
    expect(el.querySelector('void-toolbar[aria-label="Active filters"]')).toBeNull();
    expect(clearAll().hasAttribute('disabled')).toBe(true);
  });

  it('lines the Filters button up with the fields beside it', async () => {
    open('/hive/agents');
    await agentsLoaded();
    const filters = bar('Agent filters');
    const line = [filters.querySelector('void-input')!, filters.querySelector('void-select')!, button('Filters', filters)];
    // The size attribute alone sets the height, and md is the default.
    expect(line.map((c) => c.getAttribute('size') ?? 'md')).toEqual(['md', 'md', 'md']);
  });

  const TABS = ['accounts', 'presets', 'images', 'tool-sets', 'runtime-env', 'keepers'];
  const accountsTabs = () => domain(el, 'accounts').querySelector<HTMLElement & { value: string }>('void-tabs')!;
  const tabValues = () => [...accountsTabs().querySelectorAll('void-tabs-list > void-tabs-trigger')].map((t) => t.getAttribute('value'));
  const panels = () => [...accountsTabs().querySelectorAll(':scope > void-tabs-content')].filter((c) => c.childElementCount > 0).map((c) => c.getAttribute('value'));

  it.each(TABS)('opens /hive/%s on its tab and offers every Accounts & Models view as a tab', async (route) => {
    open(`/hive/${route}`);
    await vi.waitFor(() => expect(tabValues()).toEqual(TABS));
    expect(accountsTabs().value).toBe(route);
    await vi.waitFor(() => expect(accountsTabs().querySelector('void-tabs-trigger[active]')?.getAttribute('value')).toBe(route));
    expect(panels()).toEqual([route]);
    // No view hides in a menu.
    const menus = [...domain(el, 'accounts').querySelectorAll('void-dropdown-menu-trigger void-button')].map(nameOf);
    expect(menus).not.toContain('More actions');
  });

  it('opens every Accounts & Models tab by click', async () => {
    open('/hive/accounts');
    await vi.waitFor(() => expect(tabValues()).toEqual(TABS));
    for (const value of [...TABS.slice(1), 'accounts']) {
      tab(domain(el, 'accounts'), 'Accounts & Models', value);
      expect(window.location.pathname).toBe(`/hive/${value}`);
      expect(panels()).toEqual([value]);
    }
  });

  describe('narrow header', () => {
    const sidebar = () => el.querySelector('void-sidebar')!;
    const hidden = (c: Element | undefined) => c?.getAttribute('data-void-hide') === 'narrow';
    const state = () => sidebar().querySelector('void-state')!;

    it('hides the healthy status, the counts, Refresh and the section labels', async () => {
      open('/hive/agents');
      await agentsLoaded();
      await vi.waitFor(() => expect(state().textContent).toContain('Hive healthy'));
      expect(hidden(state())).toBe(true);
      expect(hidden(button('Refresh', sidebar()))).toBe(true);
      expect(hidden([...sidebar().querySelectorAll('[data-void-type="caption"]')].find((c) => c.textContent?.includes('60 agents')))).toBe(true);
      const labels = [...sidebar().querySelectorAll('[data-void-type="label"]')];
      expect(labels.map((l) => l.textContent?.trim())).toEqual(['Fleet', 'Providers']);
      expect(labels.every(hidden)).toBe(true);
    });

    it('keeps every link in one list, so on one line', async () => {
      open('/hive/agents');
      await agentsLoaded();
      const lists = sidebar().querySelectorAll('void-nav-links');
      expect(lists).toHaveLength(1);
      expect([...lists[0].querySelectorAll(':scope > a')].map((a) => a.textContent)).toEqual([
        'Agents', 'Teams', 'Roles & Prompts', 'Memory', 'My devices', 'Accounts & Models',
      ]);
    });

    it('scrolls the row to the link of the open page', async () => {
      const rect = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
        const at = this.textContent === 'Accounts & Models' ? [500, 140] : [0, 390];
        return new DOMRect(at[0], 0, at[1], 28);
      });
      try {
        open('/hive/accounts');
        await vi.waitFor(() => expect(sidebar().querySelector('void-nav-links')!.scrollLeft).toBe(375));
      } finally {
        rect.mockRestore();
      }
    });

    it.each([
      ['degraded', { status: 'degraded', checks: [] }],
      ['unhealthy', { status: 'unhealthy', checks: [] }],
      ['unknown', { $status: 500, error: 'down' }],
    ])('keeps the status visible when Hive is %s', async (status, health) => {
      open('/hive/agents', { ...FULL_HIVE, '/v1/health': health });
      await agentsLoaded();
      await vi.waitFor(() => expect(hidden(state())).toBe(false));
      expect(state().textContent).toContain(`Hive ${status}`);
    });
  });
});

describe('TestAgentsRosterNoStackedRoutineBadges', () => {
  let el: HTMLElement;

  type Profile = { agent_id: string; effective: object };
  const patched = (id: string, patch: (p: Profile) => object) =>
    (FULL_HIVE['/v1/agent-profiles'] as Profile[]).map((p) => (p.agent_id === id ? { ...p, ...patch(p) } : p));
  const open = async (profiles: unknown = FULL_HIVE['/v1/agent-profiles']) => {
    window.history.replaceState(null, '', '/hive/agents');
    fakeHive({ ...FULL_HIVE, '/v1/agent-profiles': profiles });
    mount(el, { apiBase: '', route: '/hive/agents' });
    await vi.waitFor(() => expect(row('agent-0').querySelector('[data-auto-switch-state]')).not.toBeNull());
  };
  const row = (id: string) => el.querySelector(`void-table[aria-label="Agent profiles"] tr[data-value="${id}"]`)!;
  const badges = (id: string) => [...row(id).querySelectorAll('void-badge')].map((b) => [b.textContent?.trim(), b.getAttribute('color')]);
  const autoSwitch = (id: string) => row(id).querySelector('[data-auto-switch-state]')!;
  const subline = (id: string) => autoSwitch(id).closest('div[data-void-type="caption"]')!.textContent;

  beforeEach(() => {
    el = document.createElement('div');
    document.body.append(el);
  });
  afterEach(() => {
    unmount(el);
    el.remove();
  });

  it('shows override and auto-switch as caption text, without a badge', async () => {
    await open();
    expect(el.querySelectorAll('void-table[aria-label="Agent profiles"] tbody void-badge')).toHaveLength(0);

    expect(subline('agent-0')).toBe('claude-main · Override · Auto-switch');
    expect(autoSwitch('agent-0').getAttribute('data-auto-switch-state')).toBe('on');
    expect(autoSwitch('agent-0').getAttribute('title')).toBe('Automatic account switching is on.');

    expect(subline('agent-1')).toBe('gemini · Auto-switch off');
    expect(autoSwitch('agent-1').getAttribute('data-auto-switch-state')).toBe('off');
    expect(autoSwitch('agent-1').getAttribute('title')).toBe('Automatic account switching is off.');
  });

  it('still marks an account outside the auto-switch list', async () => {
    await open(patched('agent-0', () => ({ auto_switch_off_list: true })));
    expect(badges('agent-0')).toEqual([['Auto-switch off list', 'warning']]);
    expect(autoSwitch('agent-0').getAttribute('data-auto-switch-state')).toBe('on');
    expect(autoSwitch('agent-0').getAttribute('title')).toBe('Automatic account switching is on, but this account is not in the agent’s list.');
    expect(subline('agent-0')).toContain('Override');
  });

  it('still marks a model that is no longer offered', async () => {
    await open(patched('agent-0', (p) => ({ effective: { ...p.effective, model_unavailable: true } })));
    expect(badges('agent-0')).toEqual([['model no longer offered', 'warning']]);
    expect(row('agent-0').querySelector('void-badge')!.hasAttribute('data-model-retired')).toBe(true);
    expect(subline('agent-0')).toBe('claude-main · Override · Auto-switch');
  });
});

describe('TestRowActionButtonsAreVisibleButtons', () => {
  let el: HTMLElement;

  beforeEach(() => {
    el = document.createElement('div');
    document.body.append(el);
  });
  afterEach(() => {
    unmount(el);
    el.remove();
  });

  it.each([
    ['/hive/agents', 'agents', 'Edit lead-0'],
    ['/hive/teams', 'teams', 'Edit Platform default'],
    ['/hive/roles', 'roles', 'Open lead'],
    ['/hive/base-prompts', 'roles', 'View bounded'],
    ['/hive/memory/org', 'memory', 'View Conventions'],
    ['/hive/accounts', 'accounts', 'Edit claude-main'],
    ['/hive/presets', 'accounts', 'Edit careful'],
    ['/hive/images', 'accounts', 'Edit adjutant-acp default'],
    ['/hive/runtime-env', 'accounts', 'Edit adjutant-acp'],
    ['/hive/runtime-env', 'accounts', 'Remove adjutant-acp'],
  ])('%s (%s) draws "%s" with a border', async (route, section, name) => {
    window.history.replaceState(null, '', route);
    fakeHive(FULL_HIVE);
    mount(el, { apiBase: '', route });
    const action = await vi.waitFor(() => button(name, domain(el, section)), { timeout: 3000 });
    expect(action.closest('tr')).not.toBeNull();
    expect(action.getAttribute('variant')).toBe('outline');

    // Nor does any other button of the page, or Refresh in the sidebar, look like plain text.
    const ghosts = [...el.querySelectorAll('void-button[variant="ghost"]')];
    expect(ghosts.map(nameOf)).toEqual([]);
    expect(button('Refresh', el).getAttribute('variant')).toBe('outline');
  });
});
