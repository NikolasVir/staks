import { ChangeDetectionStrategy, Component, computed, inject, signal } from '@angular/core';
import { FormBuilder, ReactiveFormsModule, Validators } from '@angular/forms';
import { MAT_DIALOG_DATA, MatDialog, MatDialogModule, MatDialogRef } from '@angular/material/dialog';
import { MatButtonModule } from '@angular/material/button';
import { MatButtonToggleModule } from '@angular/material/button-toggle';
import { MatSnackBar } from '@angular/material/snack-bar';
import { MatTooltipModule } from '@angular/material/tooltip';
import { WorkspaceStore } from '../../../core/data/workspace-store';
import { formatRelativeTime, renderMarkdown } from '../../../core/data/markdown';
import {
  isTicketArchived,
  STATUS_LIST,
  STATUS_MAP,
  TicketStatus,
} from '../../../core/models/workspace.model';
import { openConfirmDialog } from '../dialog-helpers';

export interface TicketDialogData {
  ticketId: string;
}

@Component({
  selector: 'app-ticket-dialog',
  imports: [
    ReactiveFormsModule,
    MatButtonModule,
    MatButtonToggleModule,
    MatDialogModule,
    MatTooltipModule,
  ],
  templateUrl: './ticket-dialog.html',
  styleUrl: './ticket-dialog.scss',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class TicketDialog {
  private readonly store = inject(WorkspaceStore);
  private readonly dialog = inject(MatDialog);
  private readonly dialogRef = inject(MatDialogRef<TicketDialog>);
  private readonly data = inject<TicketDialogData>(MAT_DIALOG_DATA);
  private readonly fb = inject(FormBuilder);
  private readonly snackBar = inject(MatSnackBar);

  protected readonly statuses = STATUS_LIST;
  protected readonly relTime = formatRelativeTime;
  protected readonly posting = signal(false);
  protected readonly isEditing = signal(false);
  protected readonly savingEdit = signal(false);

  protected readonly ticket = computed(() => this.store.getTicket(this.data.ticketId));
  protected readonly isArchived = computed(() => {
    const t = this.ticket();
    return t ? isTicketArchived(t) : false;
  });

  protected readonly referencedWikis = computed(() => {
    const t = this.ticket();
    return t ? this.store.wikisForTicket(t) : [];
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

  protected readonly editForm = this.fb.nonNullable.group({
    title: ['', [Validators.required]],
    description: [''],
  });

  protected readonly commentForm = this.fb.nonNullable.group({
    body: ['', [Validators.required]],
  });

  protected renderCommentHtml(body: string): string {
    return renderMarkdown(
      body,
      (slug) => this.store.getWiki(slug)?.title,
      (id) => this.store.getTicket(id)?.title
    ).html;
  }

  protected async copyPermalink(): Promise<void> {
    const t = this.ticket();
    if (!t) return;
    const url = `${window.location.origin}/tickets/${encodeURIComponent(t.id)}`;
    try {
      await navigator.clipboard.writeText(url);
      this.snackBar.open(`Copied link to ${t.id}`, undefined, { duration: 2200 });
    } catch {
      this.snackBar.open('Clipboard unavailable', undefined, { duration: 2200 });
    }
  }

  protected startEdit(): void {
    const t = this.ticket();
    if (!t) return;
    this.editForm.setValue({ title: t.title, description: t.description });
    this.isEditing.set(true);
  }

  protected cancelEdit(): void {
    this.isEditing.set(false);
  }

  protected async saveEdit(): Promise<void> {
    const t = this.ticket();
    if (!t || this.editForm.invalid || this.savingEdit()) return;
    const { title, description } = this.editForm.getRawValue();
    const cleanTitle = title.trim();
    if (!cleanTitle) return;

    this.savingEdit.set(true);
    try {
      await this.store.updateTicket(t.id, { title: cleanTitle, description });
      this.isEditing.set(false);
      this.snackBar.open(`Updated ${t.id}`, undefined, { duration: 2000 });
    } catch {
      this.snackBar.open('Failed to update ticket', undefined, { duration: 2500 });
    } finally {
      this.savingEdit.set(false);
    }
  }

  protected async deleteTicket(): Promise<void> {
    const t = this.ticket();
    if (!t) return;
    const confirmed = await openConfirmDialog(this.dialog, {
      title: `Delete ${t.id}?`,
      message: `"${t.title}" and all its activity comments will be permanently removed.`,
      confirmLabel: 'Delete',
      destructive: true,
    });
    if (!confirmed) return;

    try {
      await this.store.deleteTicket(t.id);
      this.snackBar.open(`Deleted ${t.id}`, undefined, { duration: 2200 });
      this.dialogRef.close();
    } catch {
      this.snackBar.open('Failed to delete ticket', undefined, { duration: 2500 });
    }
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

  protected async postComment(): Promise<void> {
    const t = this.ticket();
    if (!t || this.commentForm.invalid || this.posting()) return;
    const trimmed = this.commentForm.controls.body.value.trim();
    if (!trimmed) return;
    this.posting.set(true);
    try {
      await this.store.addComment(t.id, trimmed);
      this.commentForm.reset();
    } catch {
      this.snackBar.open('Failed to post update', undefined, { duration: 2500 });
    } finally {
      this.posting.set(false);
    }
  }

  protected onProseClick(event: MouseEvent): void {
    const target = event.target as HTMLElement | null;
    const wikiLink = target?.closest<HTMLAnchorElement>('a.wiki-ref');
    if (wikiLink) {
      event.preventDefault();
      const href = wikiLink.getAttribute('href') ?? '';
      const slug = decodeURIComponent(href.replace(/^\/wiki\//, ''));
      if (slug) this.jumpToWiki(slug);
      return;
    }

    const ticketLink = target?.closest<HTMLAnchorElement>('a.ticket-ref');
    if (ticketLink) {
      event.preventDefault();
      const href = ticketLink.getAttribute('href') ?? '';
      const ticketId = decodeURIComponent(href.replace(/^\/tickets\//, ''));
      if (ticketId && ticketId !== this.ticket()?.id) {
        this.jumpToTicket(ticketId);
      }
    }
  }

  protected jumpToWiki(wikiId: string): void {
    this.dialogRef.close({ navigateWikiId: wikiId });
  }

  protected jumpToTicket(ticketId: string): void {
    this.dialogRef.close({ navigateTicketId: ticketId });
  }
}
