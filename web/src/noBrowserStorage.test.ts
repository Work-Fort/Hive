// Scope may wipe browser storage at any time and it does not follow the user
// to another device, so the UI keeps no state in it: state belongs in Hive's
// database. This reads the sources; noBrowserStorage.runtime.test.ts runs them.
import { describe, expect, it } from 'vitest';
import indexHTML from '../index.html?raw';

const SOURCES: Record<string, string> = {
  ...import.meta.glob<string>(['./**/*', '!./**/*.test.{ts,tsx}'], {
    query: '?raw',
    import: 'default',
    eager: true,
    exhaustive: true,
  }),
  '../index.html': indexHTML,
};

/**
 * What no source may mention. Strings and comments count too, so that
 * window['localStorage'] does not pass; reword a comment that is caught.
 */
const BANNED: Record<string, RegExp[]> = {
  localStorage: [/localStorage/],
  sessionStorage: [/sessionStorage/],
  indexedDB: [/indexedDB/i],
  caches: [/\bcaches\b/, /\bCacheStorage\b/],
  // Property access, bracket access and destructuring; the plain word is fine.
  'document.cookie': [/\.\s*cookie\b/, /(['"`])cookie\1/, /\{[^{}]*\bcookie\b[^{}]*\}\s*=/],
  cookieStore: [/cookieStore/i],
  openDatabase: [/\bopenDatabase\b/],
  'navigator.storage': [
    /\bnavigator\s*[?!]?\s*\.\s*storage/,
    /\bnavigator\s*[?!]?\s*(?:\.\s*)?\[\s*(['"`])storage/,
    /\{[^{}]*\bstorage(?:Buckets)?\b[^{}]*\}\s*=\s*(?:\w+\s*\.\s*)*navigator\b/,
  ],
};

/** The banned storage a source mentions, as "file:line: name". */
function findStorage(file: string, source: string): string[] {
  return Object.entries(BANNED).flatMap(([name, patterns]) =>
    patterns.flatMap((pattern) =>
      [...source.matchAll(new RegExp(pattern, `${pattern.flags}g`))].map(
        (m) => `${file}:${source.slice(0, m.index).split('\n').length}: ${name}`,
      ),
    ),
  );
}

describe('TestNoBrowserStorageInSources', () => {
  it('reads the sources of the whole UI as written', () => {
    const files = Object.keys(SOURCES);
    for (const file of ['./App.tsx', './index.tsx', './main.tsx', './api.ts', './memory/MemoryPanel.tsx', '../index.html']) {
      expect(files).toContain(file);
    }
    expect(files.filter((f) => /\.test\.tsx?$/.test(f))).toEqual([]);
    // Not compiled: the imports of types and the markup are still there.
    expect(SOURCES['./App.tsx']).toContain("import type { JSX } from '@solidjs/web';");
    expect(SOURCES['../index.html']).toContain('<div id="app">');
  });

  it('finds no browser storage', () => {
    expect(Object.entries(SOURCES).flatMap(([file, source]) => findStorage(file, source))).toEqual([]);
  });

  it.each([
    ['localStorage', "localStorage.setItem('a', 'b')"],
    ['localStorage', 'window.localStorage'],
    ['localStorage', "window['localStorage']"],
    ['localStorage', 'const { localStorage: s } = globalThis'],
    ['sessionStorage', 'sessionStorage.clear()'],
    ['sessionStorage', 'self["sessionStorage"]'],
    ['indexedDB', "indexedDB.open('hive')"],
    ['indexedDB', 'globalThis[`indexedDB`]'],
    ['caches', "await caches.open('v1')"],
    ['caches', 'window.caches'],
    ['caches', 'globalThis.caches'],
    ['caches', "self['caches']"],
    ['caches', 'let c: CacheStorage'],
    ['document.cookie', "document.cookie = 'a=b'"],
    ['document.cookie', 'window.document?.cookie'],
    ['document.cookie', "document['cookie']"],
    ['document.cookie', 'const { cookie } = document'],
    ['cookieStore', "cookieStore.get('a')"],
    ['cookieStore', "window['cookieStore']"],
    ['openDatabase', "openDatabase('hive', '1', '', 1)"],
    ['openDatabase', "window['openDatabase']"],
    ['navigator.storage', 'navigator.storage.getDirectory()'],
    ['navigator.storage', 'window.navigator?.storage'],
    ['navigator.storage', "navigator['storage']"],
    ['navigator.storage', "navigator?.['storage']"],
    ['navigator.storage', 'const { storage } = window.navigator'],
  ])('catches %s in: %s', (name, source) => {
    expect(findStorage('x.ts', `\n${source}`)).toContain(`x.ts:2: ${name}`);
  });

  it.each(['const cached = cache.get(id)', 'a cookie is a biscuit', "const storage = 'the storage of a node'", 'navigator.clipboard'])(
    'allows: %s',
    (source) => {
      expect(findStorage('x.ts', source)).toEqual([]);
    },
  );
});
