// Runs the UI with browser storage that records and refuses every use, which
// also covers the packages it bundles. See noBrowserStorage.test.ts.
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import { FULL_HIVE } from './fullhive';
import { button, click, domain, fakeHive, modals } from './testing';

const TRAPS: [name: string, target: object, key: string][] = [
  ...['localStorage', 'sessionStorage', 'indexedDB', 'caches', 'cookieStore', 'openDatabase'].map(
    (key): [string, object, string] => [key, window, key],
  ),
  ['document.cookie', document, 'cookie'],
  ['navigator.storage', navigator, 'storage'],
];

/** Every section loads in one test, so leave a slow machine time for it. */
const WAIT = { timeout: 3000 };
const TEST_MS = 30_000;

/** Every use, also one whose error the UI caught. */
const used: string[] = [];
const restore: (() => void)[] = [];

describe('TestNoBrowserStorageAtRuntime', () => {
  let ui: typeof import('./index');
  let el: HTMLElement;

  beforeAll(async () => {
    for (const [name, target, key] of TRAPS) {
      const before = Object.getOwnPropertyDescriptor(target, key);
      const refuse = () => {
        used.push(name);
        throw new Error(`browser storage used: ${name}`);
      };
      // Not enumerable: under Node, Lit loads a DOM shim that copies every
      // enumerable global, and Node's own storage globals are among them.
      Object.defineProperty(target, key, { configurable: true, enumerable: false, get: refuse, set: refuse });
      restore.push(() => {
        if (before) Object.defineProperty(target, key, before);
        else Reflect.deleteProperty(target, key);
      });
    }
    // Only now, so that what the modules do when they load is seen too.
    ui = await import('./index');
  }, TEST_MS);
  afterAll(() => {
    for (const undo of restore) undo();
  });

  beforeEach(() => {
    el = document.createElement('div');
    document.body.append(el);
  });
  afterEach(() => {
    ui.unmount(el);
    el.remove();
    vi.unstubAllGlobals();
    window.history.replaceState(null, '', '/');
  });

  const open = async (route: string) => {
    window.history.replaceState(null, '', route);
    fakeHive(FULL_HIVE);
    ui.mount(el, { apiBase: '', route });
    await vi.waitFor(() => expect(links()).toHaveLength(7), WAIT);
  };
  const links = () => [...el.querySelectorAll<HTMLElement>('void-sidebar void-nav-links > a')];
  const shows = (section: string, text: string) =>
    vi.waitFor(() => {
      expect(domain(el, section).hidden).toBe(false);
      expect(domain(el, section).textContent).toContain(text);
    }, WAIT);

  it('uses none when it loads and the user opens every section', async () => {
    await open('/hive/agents');
    await shows('agents', 'lead-0');
    for (const [label, section, text] of [
      ['Teams', 'teams', 'Platform'],
      ['Roles & Prompts', 'roles', 'lead'],
      ['Memory', 'memory', 'Conventions'],
      ['My devices', 'devices', 'R1'],
      ['Policy', 'policy', 'service-flow'],
      ['Accounts & Models', 'accounts', 'claude-main'],
      ['Agents', 'agents', 'lead-0'],
    ]) {
      links().find((a) => a.textContent === label)!.click();
      flush();
      await shows(section, text);
    }
    expect(used).toEqual([]);
  }, TEST_MS);

  it('uses none when a deep link opens a view and the user opens an agent', async () => {
    await open('/hive/base-prompts');
    await shows('roles', 'bounded');
    window.dispatchEvent(new CustomEvent('workfort:deep-link', { detail: { path: '/hive/presets' } }));
    flush();
    await shows('accounts', 'careful');
    links().find((a) => a.textContent === 'Agents')!.click();
    flush();
    click(await vi.waitFor(() => button('Edit lead-0', domain(el, 'agents')), WAIT));
    await vi.waitFor(() => expect(modals(el).length).toBeGreaterThan(0), WAIT);
    expect(used).toEqual([]);
  }, TEST_MS);

  // Last: it fills the record the other tests expect to be empty.
  it.each(TRAPS)('would notice a use of %s', (name, target, key) => {
    used.length = 0;
    expect(() => Reflect.get(target, key)).toThrow(name);
    expect(() => Reflect.set(target, key, 'x')).toThrow(name);
    expect(used).toEqual([name, name]);
  });
});
