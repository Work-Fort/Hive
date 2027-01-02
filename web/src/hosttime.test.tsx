// Times follow the time zone and hour format that Scope publishes, also when
// the time zone rules of the web view are older than those of the host.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flush } from 'solid-js';
import type { FleetPause } from './api';
import { FULL_HIVE } from './fullhive';
import { mount, unmount } from './index';
import { summarize } from './pause/model';
import { formatTime } from './profiles/shared';
import { domain, fakeHive, menu } from './testing';
import { formatMoment, isSameDay } from './time';

const SOURCES = import.meta.glob<string>(['./**/*.{ts,tsx}', '!./**/*.test.{ts,tsx}'], { query: '?raw', import: 'default', eager: true });

/** Edmonton stays at UTC-6 in winter: rules from before that say UTC-7. */
const EDMONTON = { timeZone: 'America/Edmonton', offsets: [{ fromUtcMs: 0, offsetMinutes: -360 }] };
const TOKYO = { timeZone: 'Asia/Tokyo', offsets: [{ fromUtcMs: 0, offsetMinutes: 540 }] };

const tell = (name: string, detail: object) => {
  window.dispatchEvent(new CustomEvent(name, { detail }));
  flush();
};
const setZone = (detail: object) => tell('workfort:time-zone', detail);
const setHourCycle = (hourCycle?: string) => tell('workfort:hour-cycle', { hourCycle });
/** Intl puts a narrow no-break space before AM and PM. */
const plain = (text: string | null | undefined) => (text ?? '').replace(/\s+/g, ' ');

/** Node's Intl with the old rules for Edmonton and, as in an old web view, without offsets as time zones. */
function staleIntl() {
  const Real = Intl.DateTimeFormat;
  vi.stubGlobal('Intl', Object.create(Intl, {
    DateTimeFormat: {
      value: function (locale?: string, options: Intl.DateTimeFormatOptions = {}) {
        if (/^[+-]\d/.test(options.timeZone ?? '')) throw new RangeError(`Invalid time zone: ${options.timeZone}`);
        return new Real(locale, options.timeZone === 'America/Edmonton' ? { ...options, timeZone: 'Etc/GMT+7' } : options);
      },
    },
  }));
}

describe('TestHostTimeParity', () => {
  beforeEach(() => {
    setZone({});
    setHourCycle();
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.resetModules();
    for (const name of ['__WORKFORT_TIME_ZONE__', '__WORKFORT_TIME_ZONE_OFFSETS__', '__WORKFORT_HOUR_CYCLE__']) Reflect.deleteProperty(window, name);
    setZone({});
    setHourCycle();
  });

  describe('with time zone rules older than the host', () => {
    const at = '2027-01-02T07:30:00Z';
    const load = async (published: Record<string, unknown>) => {
      staleIntl();
      Object.assign(window, published);
      vi.resetModules(); // the settings are read when the module loads
      return import('./time');
    };

    it('uses the offsets of the host', async () => {
      const stale = await load({ __WORKFORT_TIME_ZONE__: 'America/Edmonton' });
      expect(plain(stale.formatMoment(at, undefined, 'en-US'))).toBe('1/2/2027, 12:30:00 AM');
      const right = await load({ __WORKFORT_TIME_ZONE__: 'America/Edmonton', __WORKFORT_TIME_ZONE_OFFSETS__: EDMONTON.offsets });
      expect(plain(right.formatMoment(at, undefined, 'en-US'))).toBe('1/2/2027, 1:30:00 AM');
    });

    it('never labels such a time as UTC', async () => {
      const { formatMoment: format } = await load({ __WORKFORT_TIME_ZONE_OFFSETS__: EDMONTON.offsets });
      expect(plain(format(at, { hour: 'numeric', minute: '2-digit', timeZoneName: 'short' }, 'en-US'))).toBe('1:30 AM UTC-6');
      expect(format(at)).not.toMatch(/UTC|GMT/);
    });
  });

  describe('the day of a pause', () => {
    const text = (paused_at: string, now: string) => {
      const p: FleetPause = { revision: '1', fort: { paused: true, mode: 'AGENT_PAUSE_MODE_IMMEDIATE', revision: '1', paused_at, updated_by: 'Kaz' }, teams: [], agents: [] };
      return plain(summarize(p, { team: String, agent: String }, true, new Date(now))!.text);
    };

    it('changes at midnight of the host, not of UTC or the browser', () => {
      setZone(EDMONTON);
      // 23:30 on January 1 and 00:30 on January 2 are one day in UTC.
      expect(text('2027-01-02T05:30:00Z', '2027-01-02T05:59:59Z')).toContain('stopped all agents at 11:30 PM.');
      expect(text('2027-01-02T05:30:00Z', '2027-01-02T06:00:00Z')).toContain('stopped all agents on Jan 1 at 11:30 PM.');
      // 17:30 and 18:30 on January 1 are two days in UTC.
      expect(text('2027-01-01T23:30:00Z', '2027-01-02T00:30:00Z')).toContain('stopped all agents at 5:30 PM.');
      expect(isSameDay('2027-01-02T05:30:00Z', '2027-01-02T06:30:00Z')).toBe(false);
    });

    it('follows the hour format and leaves out a time it does not know', () => {
      setZone(EDMONTON);
      setHourCycle('h23');
      expect(text('2027-01-01T23:30:00Z', '2027-01-02T00:30:00Z')).toContain('stopped all agents at 17:30.');
      expect(text('', '2027-01-02T00:30:00Z')).toContain('stopped all agents.');
    });
  });

  it('shows the time of the browser without Scope', () => {
    const at = '2027-01-02T07:30:00Z';
    expect(plain(formatTime(at))).toBe(plain(new Date(at).toLocaleString()));
    expect(plain(formatMoment(at, { hour: 'numeric', minute: '2-digit', second: '2-digit' }))).toBe(plain(new Date(at).toLocaleTimeString()));
    expect(formatTime('soon')).toBe('soon');
    expect(formatTime(undefined)).toBe('');
  });

  describe('in the open UI', () => {
    let el: HTMLElement;
    const open = (route: string, routes: Record<string, unknown>) => {
      fakeHive({ ...FULL_HIVE, ...routes });
      window.history.replaceState(null, '', route);
      el = document.createElement('div');
      document.body.append(el);
      mount(el, { apiBase: '', route });
    };
    afterEach(() => {
      unmount(el);
      el.remove();
      window.history.replaceState(null, '', '/');
    });

    /** Changes both settings, and expects the shown time to follow at once. */
    const follows = async (shown: () => string | null | undefined) => {
      setHourCycle('h12');
      setZone(EDMONTON);
      await vi.waitFor(() => expect(plain(shown())).toMatch(/\b1:30(:00)? AM/), { timeout: 3000 });
      setHourCycle('h23');
      expect(plain(shown())).toMatch(/\b0?1:30(:00)?(?! AM)/);
      setZone(TOKYO);
      expect(plain(shown())).toMatch(/\b16:30/);
      expect(shown()).not.toContain('UTC');
    };

    it('updates a list', async () => {
      open('/hive/model-issues', {
        '/v1/model-issues': { issues: [{ id: 'mi_1', account: 'claude-main', model: 'model-a', reason: 'hidden', since: '2027-01-02T07:30:00Z', teams: [], agents: [] }] },
      });
      await follows(() => el.querySelector('[data-model-issue] void-card-description')?.textContent);
    }, 15_000);

    it('updates the pause bar', async () => {
      open('/hive/agents', {
        '/v1/fleet/pause': { revision: '1', fort: { paused: true, mode: 'AGENT_PAUSE_MODE_IMMEDIATE', revision: '1', paused_at: '2027-01-02T07:30:00Z', updated_by: 'Kaz' } },
      });
      await follows(() => el.querySelector('[data-fleet-pause] void-alert-description')?.textContent);
    }, 15_000);

    it('updates the end of a lease', async () => {
      const agents = (FULL_HIVE['/v1/agents'] as object[]).map((a, i) => (i ? a : { ...a, CurrentWorkflowID: 'wf', LeaseExpiresAt: '2027-01-02T07:30:00Z' }));
      open('/hive/agents', { '/v1/agents': agents });
      const filters = () => domain(el, 'agents').querySelector('void-toolbar[aria-label="Agent filters"]');
      await vi.waitFor(() => expect(filters()).not.toBeNull(), { timeout: 3000 });
      menu(filters()!, 'More actions', 'advanced');
      await follows(() => [...domain(el, 'agents').querySelectorAll('td [data-void-type="caption"]')].find((c) => c.textContent?.startsWith('until '))?.textContent);
    }, 15_000);
  });

  it('is the only way a source formats a date', () => {
    // Numbers name their locale: n.toLocaleString('en-US').
    const direct = /\.toLocale(?:Date|Time)String\(|\.toLocaleString\((?!'en-US')|\.to(?:Date|Time)String\(|\bDateTimeFormat\(/g;
    expect(Object.keys(SOURCES)).toContain('./profiles/SignIn.tsx');
    const found = Object.entries(SOURCES).flatMap(([file, source]) => [...source.matchAll(direct)].map((m) => `${file}: ${m[0]}`));
    expect(found).toEqual([]);
  });
});
