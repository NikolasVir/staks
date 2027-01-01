import {
  afterRenderEffect,
  ChangeDetectionStrategy,
  Component,
  computed,
  effect,
  ElementRef,
  inject,
  signal,
  viewChild,
} from '@angular/core';
import { FormsModule } from '@angular/forms';
import { ActivatedRoute, Router } from '@angular/router';
import { toSignal } from '@angular/core/rxjs-interop';
import { map } from 'rxjs';
import { MatButtonModule } from '@angular/material/button';
import { MatButtonToggleModule } from '@angular/material/button-toggle';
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
import { formatRelativeTime, renderMarkdown } from '../../core/data/markdown';
import {
  isTicketArchived,
  STATUS_LIST,
  STATUS_MAP,
  TicketStatus,
} from '../../core/models/workspace.model';
import { navigateToTicket, openConfirmDialog } from '../../shared/dialogs/dialog-helpers';

@Component({
  selector: 'app-ticket-view',
  imports: [
    FormsModule,
    MatButtonModule,
    MatButtonToggleModule,
    MatDividerModule,
    MatMenuModule,
    MatRippleModule,
    MatTabsModule,
    MatTooltipModule,
  ],
  templateUrl: './ticket.html',
  styleUrl: './ticket.scss',
  changeDetection: ChangeDetectionStrategy.OnPush,
  host: {
    '(window:keydown)': 'onKeydown($event)',
  },
})
export class TicketView {
  protected readonly store = inject(WorkspaceStore);
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);
  private readonly dialog = inject(MatDialog);
  private readonly snackBar = inject(MatSnackBar);

  protected readonly statuses = STATUS_LIST;
  protected readonly relTime = formatRelativeTime;

  private readonly proseEl = viewChild<ElementRef<HTMLElement>>('proseEl');
  private readonly previewProseEl = viewChild<ElementRef<HTMLElement>>('previewProseEl');
  private readonly commentsFeedEl = viewChild<ElementRef<HTMLElement>>('commentsFeedEl');
  private readonly editorEl = viewChild<ElementRef<HTMLTextAreaElement>>('editorEl');
  private readonly composerEl = viewChild<ElementRef<HTMLTextAreaElement>>('composerEl');

  private readonly routeTicketId = toSignal(
    this.route.paramMap.pipe(map((params) => params.get('id'))),
    { initialValue: null }
  );

  protected readonly ticket = computed(() => {
    const id = this.routeTicketId();
    return id ? this.store.getTicket(id) : undefined;
  });

  protected readonly isArchived = computed(() => {
    const t = this.ticket();
    return t ? isTicketArchived(t) : false;
  });

  protected readonly referencedWikis = computed(() => {
    const t = this.ticket();
    return t ? this.store.wikisForTicket(t) : [];
  });

  protected readonly isEditing = signal(false);
  protected readonly saving = signal(false);
  protected readonly uploadingFile = signal(false);
  protected readonly editorDragOver = signal(false);
  protected readonly composerDragOver = signal(false);
  protected readonly draftTitle = signal('');
  protected readonly draftDescription = signal('');

  protected readonly commentBody = signal('');
  protected readonly composerFocused = signal(false);
  protected readonly posting = signal(false);

  protected readonly composerExpanded = computed(
    () => this.composerFocused() || this.commentBody().trim().length > 0
  );

  protected readonly returnTo = computed(() => {
    this.routeTicketId();
    const raw = (history.state as { returnTo?: string } | null)?.returnTo;
    return raw && !raw.startsWith('/tickets/') ? raw : '/board';
  });

  protected readonly backLabel = computed(() => {
    const target = this.returnTo();
    if (target.startsWith('/history')) return 'History';
    if (target.startsWith('/wiki')) return 'Wiki';
    return 'Board';
  });

  protected readonly renderedDesc = computed(() => {
    const t = this.ticket();
    return t
      ? renderMarkdown(
          t.description,
          (slug) => this.store.getWiki(slug)?.title,
          (id) => this.store.getTicket(id)?.title
        ).html
      : '';
  });

  protected readonly previewRendered = computed(() =>
    renderMarkdown(
      this.draftDescription(),
      (slug) => this.store.getWiki(slug)?.title,
      (id) => this.store.getTicket(id)?.title
    ).html
  );

  constructor() {
    effect(() => {
      this.routeTicketId();
      this.isEditing.set(false);
      this.commentBody.set('');
      this.composerFocused.set(false);
    });

    effect(() => {
      const id = this.routeTicketId();
      if (this.store.loaded() && id && !this.ticket()) {
        this.snackBar.open(`Ticket ${id} not found`, undefined, { duration: 2500 });
        void this.router.navigate(['/board'], { replaceUrl: true });
      }
    });

    afterRenderEffect(() => {
      this.renderedDesc();
      this.previewRendered();
      this.isEditing();
      this.ticket()?.comments;
      this.hydrateCopyButtons(this.proseEl()?.nativeElement);
      this.hydrateCopyButtons(this.previewProseEl()?.nativeElement);
      this.hydrateCopyButtons(this.commentsFeedEl()?.nativeElement);
    });
  }

  private hydrateCopyButtons(root: HTMLElement | undefined): void {
    if (!root) return;
    root.querySelectorAll<HTMLElement>('.code-block').forEach((block) => {
      if (block.querySelector('.copy-btn')) return;
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'copy-btn';
      btn.textContent = 'Copy';
      block.prepend(btn);
    });
  }

  protected renderCommentHtml(body: string): string {
    return renderMarkdown(
      body,
      (slug) => this.store.getWiki(slug)?.title,
      (id) => this.store.getTicket(id)?.title
    ).html;
  }

  protected goBack(): void {
    void this.router.navigateByUrl(this.returnTo());
  }

  protected async onStatusChange(status: TicketStatus): Promise<void> {
    const t = this.ticket();
    if (!t || t.status === status) return;
    try {
      await this.store.moveTicket(t.id, status);
      this.snackBar.open(`${t.id} moved to ${STATUS_MAP[status].label}`, undefined, {
        duration: 2200,
      });
    } catch {
      this.snackBar.open('Failed to update status', undefined, { duration: 2500 });
    }
  }

  protected async toggleNeedsHuman(): Promise<void> {
    const t = this.ticket();
    if (!t) return;
    const next = !t.needsHuman;
    try {
      await this.store.updateTicket(t.id, { needsHuman: next });
      this.snackBar.open(
        next ? `${t.id} flagged as Needs human` : `${t.id} marked AI-ready`,
        undefined,
        { duration: 2200 }
      );
    } catch {
      this.snackBar.open('Failed to update ticket', undefined, { duration: 2500 });
    }
  }

  protected enterEdit(): void {
    const t = this.ticket();
    if (!t) return;
    this.draftTitle.set(t.title);
    this.draftDescription.set(t.description);
    this.isEditing.set(true);
  }

  protected cancelEdit(): void {
    this.isEditing.set(false);
  }

  protected async saveEdit(): Promise<void> {
    const t = this.ticket();
    if (!t || this.saving()) return;
    const title = this.draftTitle().trim() || t.title;

    this.saving.set(true);
    try {
      await this.store.updateTicket(t.id, {
        title,
        description: this.draftDescription(),
      });
      this.isEditing.set(false);
      this.snackBar.open(`Saved ${t.id}`, 'Dismiss', { duration: 2400 });
    } catch {
      this.snackBar.open('Failed to save ticket', undefined, { duration: 2800 });
    } finally {
      this.saving.set(false);
    }
  }

  protected async deleteTicket(): Promise<void> {
    const t = this.ticket();
    if (!t) return;
    const confirmed = await openConfirmDialog(this.dialog, {
      title: `Delete ${t.id}?`,
      message: `"${t.title}" and all its comments will be permanently removed.`,
      confirmLabel: 'Delete',
      destructive: true,
    });
    if (!confirmed) return;

    try {
      await this.store.deleteTicket(t.id);
      this.snackBar.open(`Deleted ${t.id}`, undefined, { duration: 2200 });
      void this.router.navigateByUrl(this.returnTo());
    } catch {
      this.snackBar.open('Failed to delete ticket', undefined, { duration: 2500 });
    }
  }

  protected async copyPermalink(): Promise<void> {
    const t = this.ticket();
    if (!t) return;
    const url = `${window.location.origin}/tickets/${encodeURIComponent(t.id)}`;
    try {
      await copyToClipboard(url);
      this.snackBar.open(`Copied link to ${t.id}`, undefined, { duration: 2200 });
    } catch {
      this.snackBar.open('Clipboard unavailable', undefined, { duration: 2200 });
    }
  }

  protected async copyMarkdown(): Promise<void> {
    const t = this.ticket();
    if (!t) return;
    try {
      await copyToClipboard(`# ${t.id}: ${t.title}\n\n${t.description}`);
      this.snackBar.open('Copied Markdown to clipboard', undefined, { duration: 2200 });
    } catch {
      this.snackBar.open('Clipboard unavailable', undefined, { duration: 2200 });
    }
  }

  protected async postComment(): Promise<void> {
    const t = this.ticket();
    const trimmed = this.commentBody().trim();
    if (!t || !trimmed || this.posting()) return;

    this.posting.set(true);
    try {
      await this.store.addComment(t.id, trimmed);
      this.commentBody.set('');
      this.composerFocused.set(false);
      queueMicrotask(() => {
        const feed = this.commentsFeedEl()?.nativeElement;
        if (feed) feed.scrollTop = feed.scrollHeight;
      });
    } catch {
      this.snackBar.open('Failed to post comment', undefined, { duration: 2500 });
    } finally {
      this.posting.set(false);
    }
  }

  protected onComposerKeydown(event: KeyboardEvent): void {
    if ((event.ctrlKey || event.metaKey) && event.key === 'Enter') {
      event.preventDefault();
      void this.postComment();
    } else if (event.key === 'Escape' && !this.commentBody().trim()) {
      (event.target as HTMLTextAreaElement).blur();
    }
  }

  protected onUploadPaste(event: ClipboardEvent, target: 'editor' | 'composer'): void {
    const files = extractClipboardFiles(event);
    if (!files.length) return;
    event.preventDefault();
    void this.uploadToTarget(files, target);
  }

  protected onUploadDragOver(event: DragEvent, target: 'editor' | 'composer'): void {
    if (!event.dataTransfer?.types.includes('Files')) return;
    event.preventDefault();
    if (target === 'editor') this.editorDragOver.set(true);
    else this.composerDragOver.set(true);
  }

  protected onUploadDragLeave(target: 'editor' | 'composer'): void {
    if (target === 'editor') this.editorDragOver.set(false);
    else this.composerDragOver.set(false);
  }

  protected onUploadDrop(event: DragEvent, target: 'editor' | 'composer'): void {
    this.onUploadDragLeave(target);
    const files = Array.from(event.dataTransfer?.files ?? []);
    if (!files.length) return;
    event.preventDefault();
    void this.uploadToTarget(files, target);
  }

  protected onAttachInput(event: Event, target: 'editor' | 'composer'): void {
    const input = event.target as HTMLInputElement;
    const files = Array.from(input.files ?? []);
    input.value = '';
    if (files.length) {
      void this.uploadToTarget(files, target);
    }
  }

  private async uploadToTarget(files: File[], target: 'editor' | 'composer'): Promise<void> {
    if (this.uploadingFile()) return;
    this.uploadingFile.set(true);
    try {
      const snippets: string[] = [];
      for (const f of files) {
        const created = await this.store.uploadAttachment(f);
        snippets.push(created.markdown);
      }
      if (target === 'editor') {
        insertMarkdownAtCursor(
          this.editorEl()?.nativeElement,
          this.draftDescription,
          snippets.join('\n')
        );
      } else {
        this.composerFocused.set(true);
        insertMarkdownAtCursor(
          this.composerEl()?.nativeElement,
          this.commentBody,
          snippets.join('\n')
        );
      }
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

  protected openWiki(slug: string): void {
    void this.router.navigate(['/wiki', slug]);
  }

  protected async onProseClick(event: Event): Promise<void> {
    const target = event.target as HTMLElement | null;
    const wikiLink = target?.closest<HTMLAnchorElement>('a.wiki-ref');
    if (wikiLink) {
      event.preventDefault();
      const href = wikiLink.getAttribute('href');
      if (href) void this.router.navigateByUrl(href);
      return;
    }

    const ticketLink = target?.closest<HTMLAnchorElement>('a.ticket-ref');
    if (ticketLink) {
      event.preventDefault();
      const href = ticketLink.getAttribute('href') ?? '';
      const ticketId = decodeURIComponent(href.replace(/^\/tickets\//, ''));
      if (ticketId && ticketId !== this.ticket()?.id) {
        navigateToTicket(this.router, ticketId, this.returnTo());
      }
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

    if (event.key.toLowerCase() === 'e' && this.ticket()) {
      event.preventDefault();
      this.enterEdit();
    }
  }
}
