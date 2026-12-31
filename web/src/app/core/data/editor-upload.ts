import { WritableSignal } from '@angular/core';

export function insertMarkdownAtCursor(
  textarea: HTMLTextAreaElement | undefined,
  draft: WritableSignal<string>,
  snippet: string
): void {
  const current = draft();
  if (!textarea) {
    const sep = current.length > 0 && !current.endsWith('\n') ? '\n' : '';
    draft.set(`${current}${sep}${snippet}`);
    return;
  }

  const start = textarea.selectionStart ?? current.length;
  const end = textarea.selectionEnd ?? current.length;
  const before = current.slice(0, start);
  const after = current.slice(end);
  const prefix = before.length > 0 && !before.endsWith('\n') && !before.endsWith(' ') ? '\n' : '';
  const suffix = after.length > 0 && !after.startsWith('\n') && !after.startsWith(' ') ? '\n' : '';
  const inserted = `${prefix}${snippet}${suffix}`;
  draft.set(`${before}${inserted}${after}`);

  const caret = start + inserted.length;
  queueMicrotask(() => {
    textarea.focus();
    textarea.setSelectionRange(caret, caret);
  });
}

export function extractClipboardFiles(event: ClipboardEvent): File[] {
  const files: File[] = [];
  const items = event.clipboardData?.items;
  if (items) {
    for (let i = 0; i < items.length; i++) {
      const item = items[i];
      if (item.kind === 'file') {
        const f = item.getAsFile();
        if (f) files.push(f);
      }
    }
  }
  return files;
}
