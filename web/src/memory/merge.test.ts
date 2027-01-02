import { describe, expect, it } from 'vitest';
import { type Version, changedWords, merge3 } from './merge';

const v = (content: string, title = 'T', load: Version['load'] = 'always'): Version => ({ title, content, load });
const base = '# Doc\n\nintro\n\n## Rules\n\none\ntwo\nthree\n\n## End\n\nbye';

describe('merge3', () => {
  it('puts changes of different parts together', () => {
    const m = merge3(v(base), v(base.replace('intro', 'my intro')), v(base.replace('bye', 'see you'), 'T2'));
    expect(m.conflicts).toEqual([]);
    expect(m.others).toBe(2);
    expect(m.changes).toBe(2);
    expect(m.combine([])).toEqual(v(base.replace('intro', 'my intro').replace('bye', 'see you'), 'T2'));
  });

  it('asks about a part that both changed, under its heading', () => {
    const m = merge3(v(base), v(base.replace('two', 'mine')), v(base.replace('two', 'theirs').replace('bye', 'see you')));
    expect(m.conflicts).toEqual([{ name: 'Rules', mine: 'mine', theirs: 'theirs' }]);
    expect(m.others).toBe(1);
    expect(m.changes).toBe(2);
    expect(m.combine(['mine']).content).toBe(base.replace('two', 'mine').replace('bye', 'see you'));
    expect(m.combine(['theirs']).content).toBe(base.replace('two', 'theirs').replace('bye', 'see you'));
  });

  it('keeps each pick with its own conflict, in title, load and text', () => {
    const m = merge3(
      v(base, 'T', 'always'),
      v(base.replace('intro', 'm1').replace('bye', 'm2'), 'Tm', 'reference'),
      v(base.replace('intro', 't1').replace('bye', 't2'), 'Tt', 'always'),
    );
    expect(m.conflicts.map((c) => c.name)).toEqual(['Title', 'Doc', 'End']);
    expect(m.combine(['theirs', 'mine', 'theirs'])).toEqual(v(base.replace('intro', 'm1').replace('bye', 't2'), 'Tt', 'reference'));
  });

  it('does not ask about the same change on both sides', () => {
    const both = v(base.replace('two', 'same'));
    const m = merge3(v(base), both, both);
    expect([m.conflicts.length, m.others, m.changes]).toEqual([0, 0, 1]);
    expect(m.combine([])).toEqual(both);
  });

  it('keeps removed parts, empty texts and inserted lines', () => {
    const removed = base.replace('one\ntwo\nthree\n', '');
    const m = merge3(v(base), v(removed), v(base.replace('two', 'theirs')));
    expect(m.conflicts).toEqual([{ name: 'Rules', mine: '', theirs: 'one\ntheirs\nthree' }]);
    expect(m.combine(['mine']).content).toBe(removed);
    expect(merge3(v(''), v('a'), v('')).combine([]).content).toBe('a');
    expect(merge3(v('a\nb'), v('x\na\nb'), v('a\nb\ny')).combine([]).content).toBe('x\na\nb\ny');
  });

  it('gives back one side when the other did not change, whatever the texts', () => {
    // A small generator with a fixed seed, so that a failure repeats.
    let seed = 7;
    const rand = (n: number) => (seed = (seed * 48271) % 2147483647) % n;
    const text = () => Array.from({ length: rand(9) }, () => 'abcd'[rand(4)]).join('\n');
    for (let i = 0; i < 500; i++) {
      const [b, m, t] = [text(), text(), text()];
      expect(merge3(v(b), v(m), v(b)).combine([]).content).toBe(m);
      expect(merge3(v(b), v(b), v(t)).combine([]).content).toBe(t);
      const both = merge3(v(b), v(m), v(t));
      if (both.others === 0) expect(both.combine([]).content).toBe(m);
    }
  });

  it('does not take a comment in a code block for a heading', () => {
    const code = '## Setup\n\n```\n# install\nrun\n```';
    expect(merge3(v(code), v(code.replace('run', 'a')), v(code.replace('run', 'b'))).conflicts[0].name).toBe('Setup');
  });
});

describe('changedWords', () => {
  it('marks what the other side does not have', () => {
    expect(changedWords('deploy on the blue server', 'deploy on my server')).toEqual([
      { text: 'deploy on ', changed: false },
      { text: 'the blue', changed: true },
      { text: ' server', changed: false },
    ]);
  });

  const marked = (text: string, other: string) => changedWords(text, other).map((w) => (w.changed ? `[${w.text}]` : w.text)).join('');
  it.each([
    ['one', 'Deploy with the release script.', 'Deploy from the pipeline once.', 'Deploy [with the release script.]'],
    ['two', 'run A then wait B now', 'run C then wait D now', 'run [A then wait B] now'],
    ['three', 'run A then wait for B now', 'run C then wait for D now', 'run [A] then wait for [B] now'],
  ])('marks %s unchanged word(s) between two changed parts as it reads best', (_, text, other, want) => {
    expect(marked(text, other)).toBe(want);
  });

  it('leaves unchanged words at the start and the end unmarked', () => {
    expect(marked('so A it', 'so B it')).toBe('so [A] it');
  });
});
