import { describe, expect, it } from 'vitest';
import { escapeHTML, renderMarkdown } from './markdown';

describe('renderMarkdown', () => {
  it('renders headings, paragraphs, lists, code and emphasis', () => {
    const html = renderMarkdown(
      ['# Title', '', 'Some **bold** and *em* with `code`.', '', '- one', '- two', '', '1. first', '', '```sh', 'echo <hi>', '```', '', '> quoted', '', '---'].join('\n'),
    );
    expect(html).toContain('<h1>Title</h1>');
    expect(html).toContain('<p>Some <strong>bold</strong> and <em>em</em> with <code>code</code>.</p>');
    expect(html).toContain('<ul><li>one</li><li>two</li></ul>');
    expect(html).toContain('<ol><li>first</li></ol>');
    expect(html).toContain('<pre><code data-lang="sh">echo &lt;hi&gt;</code></pre>');
    expect(html).toContain('<blockquote><p>quoted</p></blockquote>');
    expect(html).toContain('<hr>');
  });

  it('renders task lists as disabled checkboxes', () => {
    expect(renderMarkdown('- [x] done\n- [ ] open')).toBe(
      '<ul><li><input type="checkbox" disabled checked> done</li><li><input type="checkbox" disabled> open</li></ul>',
    );
  });

  it('never passes HTML from the document through', () => {
    const html = renderMarkdown('<img src=x onerror=alert(1)>\n\n<script>alert(1)</script>\n\n**<b onclick="x">hi</b>**');
    // Only escaped text remains: no element and no attribute of the document's own.
    expect(html).not.toMatch(/<img|<script|<b |onclick="/);
    expect(html).toContain('&lt;img src=x onerror=alert(1)&gt;');
    expect(html).toContain('&lt;script&gt;');
  });

  it('keeps web and relative links but drops dangerous schemes', () => {
    expect(renderMarkdown('[docs](https://example.com/a?b=1&c=2)')).toBe(
      '<p><a href="https://example.com/a?b=1&amp;c=2" rel="noopener noreferrer" target="_blank">docs</a></p>',
    );
    expect(renderMarkdown('[rel](/hive/agents)')).toContain('href="/hive/agents"');
    for (const bad of ['javascript:alert`1`', 'JaVaScRiPt:void0', 'data:text/html,x', 'vbscript:x', '//evil.example']) {
      const html = renderMarkdown(`[click](${bad})`);
      expect(html).toBe('<p>click</p>');
    }
    // A quote in the target cannot break out of the attribute.
    expect(renderMarkdown('[q](https://e.com/"onmouseover="x)')).not.toContain('"onmouseover="');
  });

  it('does not format inside code spans', () => {
    expect(renderMarkdown('`**not bold**`')).toBe('<p><code>**not bold**</code></p>');
  });

  it('escapes every special character', () => {
    expect(escapeHTML(`<a href="x">'&'</a>`)).toBe('&lt;a href=&quot;x&quot;&gt;&#39;&amp;&#39;&lt;/a&gt;');
  });
});
