import React from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { MarkdownView } from './markdown';

describe('MarkdownView', () => {
  it('renders headings, code blocks, tables, and lists offline without dangerous links', () => {
    const src = [
      '# 标题一',
      '',
      '正常文本 **加粗** 与 `inline()`，以及[官网](https://example.com)和[危险脚本](javascript:alert(1))。',
      '',
      '| 通道 | 状态 |',
      '| --- | --- |',
      '| CH1 | OK |',
      '',
      '```ts',
      'const x = "<script>alert(1)</script>";',
      '```',
      '',
      '- 条目 A',
      '- 条目 B',
    ].join('\n');

    const html = renderToStaticMarkup(<MarkdownView content={src} />);
    expect(html).toContain('<h1');
    expect(html).toContain('<strong>加粗</strong>');
    expect(html).toContain('href="https://example.com"');
    expect(html).not.toContain('javascript:');
    expect(html).not.toContain('<script>');
    expect(html).toContain('&lt;script&gt;alert(1)&lt;/script&gt;');
    expect(html).toContain('<table');
    expect(html).toContain('CH1');
    expect(html).toContain('条目 A');
  });

  it('escapes raw HTML XSS payloads as inert text and survives unclosed streaming fences', () => {
    const html = renderToStaticMarkup(
      <MarkdownView content={'<img src=x onerror=alert(1)>\n\n```python\nprint("streaming")'} />,
    );
    expect(html).not.toContain('<img');
    expect(html).toContain('&lt;img src=x onerror=alert(1)&gt;');
    expect(html).toContain('print(&quot;streaming&quot;)');
  });

  it('blocks protocol-relative // and /admin links while allowing anchor and safe relative links', () => {
    const html = renderToStaticMarkup(
      <MarkdownView content={'[外跳](//evil.example/x) [后台](/admin/v1/logs) [章节](#sec) [文档](/docs/help)'} />,
    );
    expect(html).not.toContain('href="//evil.example/x"');
    expect(html).not.toContain('href="/admin/v1/logs"');
    expect(html).toContain('href="#sec"');
    expect(html).toContain('href="/docs/help"');
  });
});
