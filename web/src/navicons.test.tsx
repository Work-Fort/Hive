// @vitest-environment happy-dom
// The sidebar and the inspector's tabs follow the WorkFort design guide: icon, name, count at the end.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { FULL_HIVE } from './fullhive';
import { mount, unmount } from './index';
import { button, click, domain, fakeHive } from './testing';

const SECTIONS = [
  ['agents', 'Agents'],
  ['teams', 'Teams'],
  ['roles', 'Roles & Prompts'],
  ['memory', 'Memory'],
  ['devices', 'My devices'],
  ['policy', 'Policy'],
  ['accounts', 'Accounts & Models'],
] as const;

const doc = (ID: string) => ({ ID, Title: ID, Content: 'text' });
const PROVISIONING = {
  base_prompts: [{ id: 'bp_1', name: 'bounded', content: 'x' }, { id: 'bp_2', name: 'other', content: 'x' }],
  roles: [{ chain: [{ role: 'lead', documents: [doc('d1'), doc('d2'), doc('d3')] }] }],
  org_memory: [doc('o1')],
  memory: [doc('m1'), doc('m2'), doc('m3')],
};

describe('TestSidebarIconsAndInspectorTabCounts', () => {
  let el: HTMLElement;

  const open = (route: string, hive: Record<string, unknown> = {}) => {
    window.history.replaceState(null, '', route);
    fakeHive({ ...FULL_HIVE, ...hive });
    mount(el, { apiBase: '', route });
  };
  const links = () => [...el.querySelectorAll('void-sidebar void-nav-links > a')];
  const linksLoaded = () => vi.waitFor(() => expect(links()).toHaveLength(SECTIONS.length));
  const accent = 'var(--void-color-accent)';
  const color = (e: Element) => getComputedStyle(e).getPropertyValue('color');

  beforeEach(() => {
    el = document.createElement('div');
    document.body.append(el);
    // Shows whether the rule applies, without the theme's stylesheet.
    document.documentElement.style.setProperty('--void-color-accent', 'rgb(1, 2, 3)');
  });
  afterEach(() => {
    unmount(el);
    el.remove();
    document.documentElement.removeAttribute('style');
  });

  it('draws a different icon before the name of every section', async () => {
    open('/hive/agents');
    await linksLoaded();
    expect(links().map((a) => a.textContent)).toEqual(SECTIONS.map(([, label]) => label));
    for (const link of links()) {
      expect(link.querySelectorAll('svg')).toHaveLength(1);
      expect(link.firstElementChild?.localName).toBe('svg');
      // The name of the link stays its text.
      expect(link.querySelector('svg')!.getAttribute('aria-hidden')).toBe('true');
      expect(link.querySelectorAll('svg path').length).toBeGreaterThan(0);
    }
    expect(new Set(links().map((a) => a.querySelector('svg')!.innerHTML)).size).toBe(SECTIONS.length);
  });

  it.each(SECTIONS)('gives only the icon of the open section the accent colour: %s', async (section, label) => {
    open(`/hive/${section}`);
    await linksLoaded();
    const current = links().filter((a) => a.getAttribute('aria-current') === 'page');
    expect(current.map((a) => a.textContent)).toEqual([label]);
    const accented = links().filter((a) => ['rgb(1, 2, 3)', accent].includes(color(a.querySelector('svg')!)));
    expect(accented).toEqual(current);
    // The text of the link is not accented.
    expect(['rgb(1, 2, 3)', accent]).not.toContain(color(current[0]));
  });

  const triggers = () => [...el.querySelectorAll('void-drawer void-tabs-trigger')];
  const ownText = (t: Element) =>
    [...t.childNodes].filter((n) => n.nodeType === Node.TEXT_NODE).map((n) => n.textContent).join('').trim();
  const counts = () => triggers().map((t) => [ownText(t), t.querySelector('[data-tab-count]')?.textContent]);
  const inspect = async (provisioning: unknown) => {
    open('/hive/agents', { '/v1/agents/agent-0/provisioning': provisioning });
    click(await vi.waitFor(() => button('Edit lead-0', domain(el, 'agents'))));
  };

  it('shows the counts of the inspector tabs as elements after the names', async () => {
    await inspect(PROVISIONING);
    await vi.waitFor(() =>
      expect(counts()).toEqual([
        ['Profile & Model', undefined],
        ['Roles & Prompts', '5'],
        ['Agent Memory', '3'],
      ]),
    );
    for (const t of triggers()) expect(t.textContent).not.toMatch(/[()]/);
    // Read aloud, the count is a word of its own.
    expect(triggers()[2].textContent).toBe('Agent Memory 3');
  });

  it('shows a count of zero, and none while the counts are unknown', async () => {
    await inspect({ $status: 500, error: 'down' });
    await vi.waitFor(() => expect(triggers()).toHaveLength(3));
    expect(counts().map(([, n]) => n)).toEqual([undefined, undefined, undefined]);
    unmount(el);
    await inspect({});
    await vi.waitFor(() => expect(counts().map(([, n]) => n)).toEqual([undefined, '0', '0']));
  });
});
