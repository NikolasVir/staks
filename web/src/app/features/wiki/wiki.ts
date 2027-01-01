import {
  afterNextRender,
  afterRenderEffect,
  ChangeDetectionStrategy,
  Component,
  computed,
  effect,
  ElementRef,
  inject,
  Injector,
  signal,
  untracked,
  viewChild,
  viewChildren,
} from '@angular/core';
import { FormsModule } from '@angular/forms';
import { ActivatedRoute, Router } from '@angular/router';
import { toSignal } from '@angular/core/rxjs-interop';
import { map } from 'rxjs';
import { MatAutocompleteModule } from '@angular/material/autocomplete';
import { MatButtonModule } from '@angular/material/button';
import { MatRippleModule } from '@angular/material/core';
import { MatDialog } from '@angular/material/dialog';
import { MatDividerModule } from '@angular/material/divider';
import { MatMenuModule } from '@angular/material/menu';
import { MatSnackBar } from '@angular/material/snack-bar';
import { MatTabsModule } from '@angular/material/tabs';
import { MatTooltipModule } from '@angular/material/tooltip';
import { WorkspaceStore } from '../../core/data/workspace-store';
import { copyToClipboard } from '../../core/data/clipboard';
import { extractClipboardFiles, insertMarkdownAtCursor } from '../../core/data/editor-upload';
import { formatRelativeTime, renderMarkdown, slugify } from '../../core/data/markdown';
import { STATUS_MAP } from '../../core/models/workspace.model';
import {
  navigateToTicket,
  openConfirmDialog,
  openCreateDialog,
} from '../../shared/dialogs/dialog-helpers';

interface CategoryOption {
  fullPath: string;
  label: string;
  depth: number;
}

@Component({
  selector: 'app-wiki',
  imports: [
    FormsModule,
    MatAutocompleteModule,
    MatButtonModule,
    MatDividerModule,
    MatMenuModule,
    MatRippleModule,
    MatTabsModule,
    MatTooltipModule,
  ],
  templateUrl: './wiki.html',
  styleUrl: './wiki.scss',
  changeDetection: ChangeDetectionStrategy.OnPush,
  host: {
    '(window:keydown)': 'onKeydown($event)',
    '(window:scroll)': 'onWindowScroll()',
  },
})
export class Wiki {
  protected readonly store = inject(WorkspaceStore);
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);
  private readonly dialog = inject(MatDialog);
  private readonly snackBar = inject(MatSnackBar);
  private readonly injector = inject(Injector);

  protected readonly statusMap = STATUS_MAP;
  protected readonly relTime = formatRelativeTime;

  private readonly tocButtons = viewChildren<ElementRef<HTMLButtonElement>>('tocBtn');
  private readonly proseEl = viewChild<ElementRef<HTMLElement>>('proseEl');
  private readonly previewProseEl = viewChild<ElementRef<HTMLElement>>('previewProseEl');
  private readonly editorEl = viewChild<ElementRef<HTMLTextAreaElement>>('editorEl');

  private readonly routeSlug = toSignal(
    this.route.paramMap.pipe(map((params) => params.get('slug'))),
    { initialValue: null }
  );

  protected readonly activePage = computed(() => {
    const slug = this.routeSlug();
    const list = this.store.wikis();
    if (!list.length) return undefined;
    return (slug ? list.find((w) => w.id === slug) : undefined) ?? list[0];
  });

  private readonly activePageId = computed(() => this.activePage()?.id ?? null);

  protected readonly isEditing = signal(false);
  protected readonly saving = signal(false);
  protected readonly uploadingFile = signal(false);
  protected readonly editorDragOver = signal(false);
  protected readonly draftTitle = signal('');
  protected readonly draftCategory = signal('');
  protected readonly draftContent = signal('');
  protected readonly activeHeadingId = signal<string | null>(null);
  protected readonly tocIndicatorTop = signal(0);
  protected readonly tocIndicatorHeight = signal(28);
  protected readonly tocIndicatorVisible = signal(false);

  private scrollLockUntil = 0;

  protected readonly categoryOptions = computed<CategoryOption[]>(() => {
    const q = this.draftCategory().trim().toLowerCase();
    const all = this.store.existingCategoryPaths().map((fullPath) => {
      const parts = fullPath.split(' / ');
      return { fullPath, label: parts[parts.length - 1], depth: parts.length - 1 };
    });
    if (!q || all.some((o) => o.fullPath.toLowerCase() === q)) {
      return all;
    }
    return all.filter((o) => o.fullPath.toLowerCase().includes(q));
  });

  protected readonly newCategorySuggestion = computed<string | null>(() => {
    const raw = this.draftCategory().trim();
    if (!raw) return null;
    const normalized = raw
      .split('/')
      .map((s) => s.trim())
      .filter(Boolean)
      .join(' / ');
    if (!normalized) return null;
    const exists = this.store
      .existingCategoryPaths()
      .some((p) => p.toLowerCase() === normalized.toLowerCase());
    return exists ? null : normalized;
  });

  protected readonly rendered = computed(() => {
    const page = this.activePage();
    return page
      ? renderMarkdown(
          page.content,
          (slug) => this.store.getWiki(slug)?.title,
          (id) => this.store.getTicket(id)?.title
        )
      : { html: '', headings: [] };
  });

  protected readonly previewRendered = computed(() =>
    renderMarkdown(
      this.draftContent(),
      (slug) => this.store.getWiki(slug)?.title,
      (id) => this.store.getTicket(id)?.title
    )
  );

  protected readonly linkedTickets = computed(() => {
    const page = this.activePage();
    return page ? this.store.ticketsForWiki(page.id) : [];
  });

  constructor() {
    effect(() => {
      const id = this.activePageId();
      this.isEditing.set(false);
      const page = untracked(() => (id ? this.store.getWiki(id) : undefined));
      if (page) {
        this.store.expandCategoryPath(page.categoryPath);
      }
      const firstHeading = page ? renderMarkdown(page.content).headings[0]?.id ?? null : null;
      this.activeHeadingId.set(firstHeading);
      afterNextRender(() => this.syncTocIndicator(), { injector: this.injector });
    });

    effect(() => {
      this.activeHeadingId();
      this.tocButtons();
      afterNextRender(() => this.syncTocIndicator(), { injector: this.injector });
    });

    afterRenderEffect(() => {
      this.rendered();
      this.previewRendered();
      this.isEditing();
      this.hydrateProse(this.proseEl()?.nativeElement);
      this.hydrateProse(this.previewProseEl()?.nativeElement);
    });
  }

  private hydrateProse(root: HTMLElement | undefined): void {
    if (!root) return;
    root.querySelectorAll<HTMLElement>('h2, h3').forEach((heading) => {
      heading.id = slugify(heading.textContent ?? '');
    });
    root.querySelectorAll<HTMLElement>('.code-block').forEach((block) => {
      if (block.querySelector('.copy-btn')) return;
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'copy-btn';
      btn.textContent = 'Copy';
      block.prepend(btn);
    });
  }

  private syncTocIndicator(): void {
    const id = this.activeHeadingId();
    const buttons = this.tocButtons();
    const match = buttons.find((ref) => ref.nativeElement.dataset['headingId'] === id);
    if (!match) {
      this.tocIndicatorVisible.set(false);
      return;
    }
    const el = match.nativeElement;
    this.tocIndicatorTop.set(el.offsetTop);
    this.tocIndicatorHeight.set(el.offsetHeight);
    this.tocIndicatorVisible.set(true);
  }

  protected onWindowScroll(): void {
    if (this.isEditing() || Date.now() < this.scrollLockUntil) return;
    const headings = this.rendered().headings;
    if (!headings.length) return;

    let current = headings[0].id;
    const threshold = 72;
    for (const h of headings) {
      const el = document.getElementById(h.id);
      if (el && el.getBoundingClientRect().top <= threshold) {
        current = h.id;
      }
    }
    if (current !== this.activeHeadingId()) {
      this.activeHeadingId.set(current);
    }
  }

  protected enterEdit(): void {
    const page = this.activePage();
    if (!page) return;
    this.draftTitle.set(page.title);
    this.draftCategory.set(page.categoryPath.join(' / '));
    this.draftContent.set(page.content);
    this.isEditing.set(true);
  }

  protected cancelEdit(): void {
    this.isEditing.set(false);
  }

  protected async saveEdit(): Promise<void> {
    const page = this.activePage();
    if (!page || this.saving()) return;
    const title = this.draftTitle().trim() || page.title;
    const segments = this.draftCategory()
      .split('/')
      .map((s) => s.trim())
      .filter(Boolean);

    this.saving.set(true);
    try {
      const updated = await this.store.updateWiki(page.id, {
        title,
        categoryPath: segments.length ? segments : page.categoryPath,
        content: this.draftContent(),
      });
      this.isEditing.set(false);
      this.snackBar.open(`Saved ${updated.title}`, 'Dismiss', { duration: 2400 });
    } catch {
      this.snackBar.open('Failed to save wiki page', undefined, { duration: 2800 });
    } finally {
      this.saving.set(false);
    }
  }

  protected async deletePage(): Promise<void> {
    const page = this.activePage();
    if (!page) return;
    const confirmed = await openConfirmDialog(this.dialog, {
      title: `Delete "${page.title}"?`,
      message: 'This permanently removes the wiki page and cannot be undone.',
      confirmLabel: 'Delete',
      destructive: true,
    });
    if (!confirmed) return;

    try {
      await this.store.deleteWiki(page.id);
      this.snackBar.open(`Deleted ${page.title}`, undefined, { duration: 2200 });
      const next = this.store.wikis()[0];
      void this.router.navigate(next ? ['/wiki', next.id] : ['/wiki']);
    } catch {
      this.snackBar.open('Failed to delete wiki page', undefined, { duration: 2500 });
    }
  }

  protected async copyPermalink(): Promise<void> {
    const page = this.activePage();
    if (!page) return;
    const url = `${window.location.origin}/wiki/${encodeURIComponent(page.id)}`;
    try {
      await copyToClipboard(url);
      this.snackBar.open(`Copied link to ${page.title}`, undefined, { duration: 2200 });
    } catch {
      this.snackBar.open('Clipboard unavailable', undefined, { duration: 2200 });
    }
  }

  protected async copyMarkdown(): Promise<void> {
    const page = this.activePage();
    if (!page) return;
    try {
      await copyToClipboard(`# ${page.title}\n\n${page.content}`);
      this.snackBar.open('Copied Markdown to clipboard', undefined, { duration: 2200 });
    } catch {
      this.snackBar.open('Clipboard unavailable', undefined, { duration: 2200 });
    }
  }

  protected openNewWiki(): void {
    openCreateDialog(this.dialog, this.router, {
      defaultKind: 'wiki',
      defaultCategoryPath: this.activePage()?.categoryPath,
    });
  }

  protected onEditorPaste(event: ClipboardEvent): void {
    const files = extractClipboardFiles(event);
    if (!files.length) return;
    event.preventDefault();
    void this.uploadToEditor(files);
  }

  protected onEditorDragOver(event: DragEvent): void {
    if (!event.dataTransfer?.types.includes('Files')) return;
    event.preventDefault();
    this.editorDragOver.set(true);
  }

  protected onEditorDragLeave(): void {
    this.editorDragOver.set(false);
  }

  protected onEditorDrop(event: DragEvent): void {
    this.editorDragOver.set(false);
    const files = Array.from(event.dataTransfer?.files ?? []);
    if (!files.length) return;
    event.preventDefault();
    void this.uploadToEditor(files);
  }

  protected onAttachFileInput(event: Event): void {
    const input = event.target as HTMLInputElement;
    const files = Array.from(input.files ?? []);
    input.value = '';
    if (files.length) {
      void this.uploadToEditor(files);
    }
  }

  private async uploadToEditor(files: File[]): Promise<void> {
    if (this.uploadingFile()) return;
    this.uploadingFile.set(true);
    try {
      const snippets: string[] = [];
      for (const f of files) {
        const created = await this.store.uploadAttachment(f);
        snippets.push(created.markdown);
      }
      insertMarkdownAtCursor(this.editorEl()?.nativeElement, this.draftContent, snippets.join('\n'));
      this.snackBar.open(
        snippets.length === 1 ? 'Uploaded file and inserted Markdown' : `Uploaded ${snippets.length} files`,
        undefined,
        { duration: 2200 }
      );
    } catch {
      this.snackBar.open('File upload failed', undefined, { duration: 2600 });
    } finally {
      this.uploadingFile.set(false);
    }
  }

  protected openTicket(ticketId: string): void {
    navigateToTicket(this.router, ticketId);
  }

  protected jumpToHeading(id: string): void {
    this.activeHeadingId.set(id);
    this.scrollLockUntil = Date.now() + 650;
    const el = document.getElementById(id);
    el?.scrollIntoView({ behavior: 'smooth', block: 'start' });
  }

  protected async onProseClick(event: Event): Promise<void> {
    const target = event.target as HTMLElement | null;
    const wikiLink = target?.closest<HTMLAnchorElement>('a.wiki-ref');
    if (wikiLink) {
      event.preventDefault();
      const href = wikiLink.getAttribute('href');
      if (href) this.router.navigateByUrl(href);
      return;
    }

    const ticketLink = target?.closest<HTMLAnchorElement>('a.ticket-ref');
    if (ticketLink) {
      event.preventDefault();
      const href = ticketLink.getAttribute('href') ?? '';
      const ticketId = decodeURIComponent(href.replace(/^\/tickets\//, ''));
      if (ticketId) this.openTicket(ticketId);
      return;
    }

    const btn = target?.closest<HTMLElement>('.copy-btn');
    if (!btn) return;
    const code = btn.closest('.code-block')?.querySelector('pre code')?.textContent ?? '';
    try {
      await copyToClipboard(code);
      btn.textContent = 'Copied';
      btn.classList.add('is-copied');
      setTimeout(() => {
        btn.textContent = 'Copy';
        btn.classList.remove('is-copied');
      }, 1500);
    } catch {
      this.snackBar.open('Clipboard unavailable', undefined, { duration: 2000 });
    }
  }

  protected onKeydown(event: KeyboardEvent): void {
    if (this.dialog.openDialogs.length > 0) return;

    if (this.isEditing()) {
      if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 's') {
        event.preventDefault();
        void this.saveEdit();
      } else if (event.key === 'Escape') {
        event.preventDefault();
        this.cancelEdit();
      }
      return;
    }

    const tag = (document.activeElement as HTMLElement | null)?.tagName;
    if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return;

    if (event.key.toLowerCase() === 'e' && this.activePage()) {
      event.preventDefault();
      this.enterEdit();
    }
  }
}
