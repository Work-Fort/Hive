// @vitest-environment happy-dom
import { render } from '@solidjs/web';
import { afterEach, describe, expect, it } from 'vitest';
import { ConflictDialog, avatarColor } from './ConflictDialog';
import { timeAgo } from './conflict';

describe('conflict window without the starting text', () => {
  let dispose: (() => void) | undefined;
  afterEach(() => dispose?.());

  it('shows both texts in full, without marks and without "Save combined"', () => {
    const el = document.createElement('div');
    const nothing = () => undefined;
    const theirs = { ID: 'd1', Kind: 'org_memory', Title: 'T', Content: 'their text', RoleID: '', AgentID: '', CreatedAt: '', UpdatedAt: '', Revision: 2 } as const;
    dispose = render(
      () => (
        <ConflictDialog
          problem={{ kind: 'changed', theirs, by: 'hive-dev', at: '2026-01-01T00:00:00Z' }}
          mine={{ title: 'T', content: 'my text', load: 'always' }}
          busy={false}
          failure=""
          mayRestore={false}
          onSaveMine={nothing}
          onSaveCombined={nothing}
          onRestore={nothing}
          onSaveAsNew={nothing}
          onBack={nothing}
        />
      ),
      el,
    );
    expect(el.textContent).toContain('my text');
    expect(el.textContent).toContain('their text');
    expect(el.querySelector('mark, void-radio-group')).toBeNull();
    const avatar = el.querySelector('void-avatar')!;
    expect(['alt', 'color', 'data-void-color'].map((a) => avatar.getAttribute(a))).toEqual(['hive-dev', 'auto', avatarColor('hive-dev')]);
    expect([...el.querySelectorAll('void-dialog-actions void-button')].map((b) => b.textContent)).toEqual(['Back to writing', 'Save only mine']);
  });
});

describe('avatarColor', () => {
  it('gives a name one of the eight colours, whatever its case', () => {
    expect(avatarColor(' Hive-Dev ')).toBe(avatarColor('hive-dev'));
    for (const name of ['kaz', 'hive-dev', 'Zoë', '']) expect(avatarColor(name)).toMatch(/^[1-8]$/);
  });
});

describe('timeAgo', () => {
  const now = Date.parse('2026-05-10T12:00:00Z');
  it.each([
    ['2026-05-10T12:00:05Z', 'now'],
    ['2026-05-10T11:56:00Z', '4 minutes ago'],
    ['2026-05-10T10:01:00Z', '1 hour ago'],
    ['2026-05-09T11:00:00Z', 'yesterday'],
    ['2026-04-01T11:00:00Z', ''],
    ['nonsense', ''],
  ])('%s is "%s"', (at, words) => expect(timeAgo(at, now)).toBe(words));
});
