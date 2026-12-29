import { marked, Renderer } from 'marked';
import { WikiHeading } from '../models/workspace.model';

export function slugify(text: string): string {
  return (
    text
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, '-')
      .replace(/^-|-$/g, '') || 'section'
  );
}

function escapeHtml(str: string): string {
  return str
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

export function formatRelativeTime(iso: string): string {
  const ts = Date.parse(iso);
  if (Number.isNaN(ts)) return iso;
  const diffSec = Math.max(0, Math.floor((Date.now() - ts) / 1000));
  if (diffSec < 60) return 'just now';
  const mins = Math.floor(diffSec / 60);
  if (mins < 60) return `${mins}m ago`;
  const hrs = Math.floor(mins / 60);
  if (hrs < 24) return `${hrs}h ago`;
  const days = Math.floor(hrs / 24);
  if (days < 14) return `${days}d ago`;
  const weeks = Math.floor(days / 7);
  if (weeks < 8) return `${weeks}w ago`;
  return new Date(ts).toISOString().slice(0, 10);
}

const WIKI_LINK_RE = /\[\[([a-z0-9-]+)\]\]/gi;

export function extractWikiRefs(text: string): string[] {
  const refs = new Set<string>();
  for (const match of text.matchAll(WIKI_LINK_RE)) {
    refs.add(match[1].toLowerCase());
  }
  return Array.from(refs);
}

export function renderMarkdown(
  markdown: string,
  resolveWikiTitle?: (slug: string) => string | undefined
): { html: string; headings: WikiHeading[] } {
  const headings: WikiHeading[] = [];
  const renderer = new Renderer();

  const expandWikiLinks = (text: string): string =>
    text.replace(WIKI_LINK_RE, (_, rawSlug: string) => {
      const slug = rawSlug.toLowerCase();
      const label = resolveWikiTitle?.(slug) ?? slug;
      return `<a href="/wiki/${encodeURIComponent(slug)}" class="wiki-ref">${escapeHtml(label)}</a>`;
    });

  renderer.text = function (token) {
    if ('tokens' in token && token.tokens) {
      return this.parser.parseInline(token.tokens);
    }
    return expandWikiLinks(token.text);
  };

  renderer.heading = function ({ tokens, depth }) {
    const rawText = tokens.map((t) => ('text' in t ? t.text : t.raw)).join('');
    const htmlText = this.parser.parseInline(tokens);
    const id = slugify(rawText);
    if (depth === 2 || depth === 3) {
      headings.push({ depth, text: rawText, id });
    }
    return `<h${depth}>${htmlText}</h${depth}>\n`;
  };

  renderer.code = ({ text }) => {
    return `<div class="code-block"><pre><code>${escapeHtml(text)}</code></pre></div>\n`;
  };

  renderer.table = function (token) {
    const headerCells = token.header
      .map((cell) => `<th>${this.parser.parseInline(cell.tokens)}</th>`)
      .join('');
    const bodyRows = token.rows
      .map(
        (row) =>
          `<tr>${row.map((cell) => `<td>${this.parser.parseInline(cell.tokens)}</td>`).join('')}</tr>`
      )
      .join('');
    return `<div class="table-scroll"><table><thead><tr>${headerCells}</tr></thead><tbody>${bodyRows}</tbody></table></div>\n`;
  };

  renderer.html = ({ text }) => escapeHtml(text);

  const html = marked.parse(markdown, {
    renderer,
    gfm: true,
    breaks: false,
    async: false,
  }) as string;

  return { html, headings };
}
