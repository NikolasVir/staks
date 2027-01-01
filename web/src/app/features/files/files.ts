import { ChangeDetectionStrategy, Component, computed, effect, inject, signal, untracked } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { MatButtonToggleModule } from '@angular/material/button-toggle';
import { MatRippleModule } from '@angular/material/core';
import { MatDialog } from '@angular/material/dialog';
import { MatSnackBar } from '@angular/material/snack-bar';
import { MatTooltipModule } from '@angular/material/tooltip';
import { copyToClipboard } from '../../core/data/clipboard';
import { formatRelativeTime } from '../../core/data/markdown';
import { WorkspaceStore } from '../../core/data/workspace-store';
import {
  Attachment,
  formatBytes,
  isPreviewableImage,
  isPreviewableText,
} from '../../core/models/workspace.model';
import { openConfirmDialog } from '../../shared/dialogs/dialog-helpers';

type FileScope = 'all' | 'images' | 'text' | 'other';

const MAX_INLINE_TEXT_PREVIEW_BYTES = 200 * 1024;

@Component({
  selector: 'app-files',
  imports: [
    FormsModule,
    MatButtonModule,
    MatButtonToggleModule,
    MatRippleModule,
    MatTooltipModule,
  ],
  templateUrl: './files.html',
  styleUrl: './files.scss',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class Files {
  protected readonly store = inject(WorkspaceStore);
  private readonly dialog = inject(MatDialog);
  private readonly snackBar = inject(MatSnackBar);

  protected readonly relTime = formatRelativeTime;
  protected readonly fmtBytes = formatBytes;
  protected readonly isImage = isPreviewableImage;
  protected readonly isText = isPreviewableText;

  protected readonly scope = signal<FileScope>('all');
  protected readonly filter = signal('');
  protected readonly dragOver = signal(false);
  protected readonly uploading = signal(false);

  protected readonly selectedId = signal<string | null>(null);
  protected readonly editFilename = signal('');
  protected readonly editDescription = signal('');
  protected readonly saving = signal(false);
  protected readonly replacing = signal(false);

  protected readonly textPreview = signal<string | null>(null);
  protected readonly textPreviewLoading = signal(false);
  protected readonly textPreviewNote = signal<string | null>(null);

  private previewSeq = 0;
  private lastSelectedId: string | null = null;
  private lastPreviewKey: string | null = null;

  protected readonly counts = computed(() => {
    const all = this.store.attachments();
    let images = 0;
    let text = 0;
    let other = 0;
    for (const a of all) {
      if (isPreviewableImage(a.mimeType)) images++;
      else if (isPreviewableText(a.mimeType)) text++;
      else other++;
    }
    return { all: all.length, images, text, other };
  });

  protected readonly filtered = computed(() => {
    const scope = this.scope();
    const q = this.filter().trim().toLowerCase();
    return this.store.attachments().filter((a) => {
      if (scope === 'images' && !isPreviewableImage(a.mimeType)) return false;
      if (scope === 'text' && !isPreviewableText(a.mimeType)) return false;
      if (scope === 'other' && (isPreviewableImage(a.mimeType) || isPreviewableText(a.mimeType))) {
        return false;
      }
      if (!q) return true;
      return `${a.id} ${a.filename} ${a.description} ${a.mimeType} ${a.uploadedBy}`
        .toLowerCase()
        .includes(q);
    });
  });

  protected readonly selected = computed<Attachment | undefined>(() => {
    const id = this.selectedId();
    if (!id) return undefined;
    return this.store.attachments().find((a) => a.id === id);
  });

  protected readonly metaDirty = computed(() => {
    const a = this.selected();
    if (!a) return false;
    return (
      this.editFilename().trim() !== a.filename ||
      this.editDescription().trim() !== a.description
    );
  });

  constructor() {
    effect(() => {
      const a = this.selected();
      if (!a) {
        this.lastSelectedId = null;
        this.lastPreviewKey = null;
        this.textPreview.set(null);
        this.textPreviewNote.set(null);
        this.textPreviewLoading.set(false);
        return;
      }

      const selectionChanged = a.id !== this.lastSelectedId;
      this.lastSelectedId = a.id;
      if (selectionChanged || !untracked(() => this.metaDirty())) {
        this.editFilename.set(a.filename);
        this.editDescription.set(a.description);
      }

      const previewKey = `${a.id}:${a.sha256}`;
      if (previewKey === this.lastPreviewKey) {
        return;
      }
      this.lastPreviewKey = previewKey;
      const seq = ++this.previewSeq;

      if (!isPreviewableText(a.mimeType)) {
        this.textPreview.set(null);
        this.textPreviewNote.set(null);
        this.textPreviewLoading.set(false);
        return;
      }
      if (a.sizeBytes > MAX_INLINE_TEXT_PREVIEW_BYTES) {
        this.textPreview.set(null);
        this.textPreviewNote.set(
          `File is ${formatBytes(a.sizeBytes)} — download or open raw to view full contents.`
        );
        this.textPreviewLoading.set(false);
        return;
      }

      this.textPreviewLoading.set(true);
      this.textPreviewNote.set(null);
      void this.store
        .fetchAttachmentText(a.id, a.sha256)
        .then((content) => {
          if (seq === this.previewSeq) {
            this.textPreview.set(content);
          }
        })
        .catch(() => {
          if (seq === this.previewSeq) {
            this.textPreview.set(null);
            this.textPreviewNote.set('Unable to load text preview.');
          }
        })
        .finally(() => {
          if (seq === this.previewSeq) {
            this.textPreviewLoading.set(false);
          }
        });
    });
  }

  protected iconFor(a: Attachment): string {
    if (isPreviewableImage(a.mimeType)) return 'image';
    if (a.mimeType === 'text/csv' || a.mimeType === 'text/tab-separated-values') return 'table';
    if (a.mimeType === 'application/pdf') return 'picture_as_pdf';
    if (a.mimeType === 'application/zip') return 'folder_zip';
    if (isPreviewableText(a.mimeType)) return 'description';
    return 'insert_drive_file';
  }

  protected select(a: Attachment): void {
    this.selectedId.set(this.selectedId() === a.id ? null : a.id);
  }

  protected closeDetail(): void {
    this.selectedId.set(null);
  }

  protected onFileInput(event: Event): void {
    const input = event.target as HTMLInputElement;
    const files = Array.from(input.files ?? []);
    input.value = '';
    if (files.length) {
      void this.uploadFiles(files);
    }
  }

  protected onDragOver(event: DragEvent): void {
    event.preventDefault();
    this.dragOver.set(true);
  }

  protected onDragLeave(event: DragEvent): void {
    if (event.currentTarget === event.target) {
      this.dragOver.set(false);
    }
  }

  protected onDrop(event: DragEvent): void {
    event.preventDefault();
    this.dragOver.set(false);
    const files = Array.from(event.dataTransfer?.files ?? []);
    if (files.length) {
      void this.uploadFiles(files);
    }
  }

  private async uploadFiles(files: File[]): Promise<void> {
    if (this.uploading()) return;
    this.uploading.set(true);
    let uploaded = 0;
    let last: Attachment | null = null;
    try {
      for (const f of files) {
        last = await this.store.uploadAttachment(f);
        uploaded++;
      }
      if (last) {
        this.selectedId.set(last.id);
      }
      this.snackBar.open(
        uploaded === 1 && last ? `Uploaded ${last.filename} (${last.id})` : `Uploaded ${uploaded} files`,
        undefined,
        { duration: 2400 }
      );
    } catch {
      this.snackBar.open('Upload failed (check file size limit)', undefined, { duration: 3000 });
    } finally {
      this.uploading.set(false);
    }
  }

  protected async saveMeta(): Promise<void> {
    const a = this.selected();
    if (!a || !this.metaDirty() || this.saving()) return;
    const filename = this.editFilename().trim();
    if (!filename) {
      this.snackBar.open('Filename cannot be empty', undefined, { duration: 2200 });
      return;
    }
    this.saving.set(true);
    try {
      const updated = await this.store.updateAttachment(a.id, {
        filename,
        description: this.editDescription().trim(),
      });
      this.snackBar.open(`Saved ${updated.id}`, undefined, { duration: 2000 });
    } catch {
      this.snackBar.open('Failed to update file metadata', undefined, { duration: 2500 });
    } finally {
      this.saving.set(false);
    }
  }

  protected onReplaceInput(event: Event): void {
    const input = event.target as HTMLInputElement;
    const file = input.files?.[0];
    input.value = '';
    const a = this.selected();
    if (!a || !file) return;
    void this.replaceFile(a.id, file);
  }

  private async replaceFile(id: string, file: File): Promise<void> {
    if (this.replacing()) return;
    this.replacing.set(true);
    try {
      const updated = await this.store.replaceAttachmentFile(id, file);
      this.snackBar.open(`Replaced ${updated.id} with ${updated.filename}`, undefined, {
        duration: 2400,
      });
    } catch {
      this.snackBar.open('Failed to replace file', undefined, { duration: 2600 });
    } finally {
      this.replacing.set(false);
    }
  }

  protected async deleteFile(a: Attachment, event?: Event): Promise<void> {
    event?.stopPropagation();
    const confirmed = await openConfirmDialog(this.dialog, {
      title: `Delete ${a.filename}?`,
      message: `Removes ${a.id} from disk. Any Markdown links pointing to ${a.url} will stop loading.`,
      confirmLabel: 'Delete',
      destructive: true,
    });
    if (!confirmed) return;

    try {
      await this.store.deleteAttachment(a.id);
      if (this.selectedId() === a.id) {
        this.selectedId.set(null);
      }
      this.snackBar.open(`Deleted ${a.id}`, undefined, { duration: 2200 });
    } catch {
      this.snackBar.open('Failed to delete file', undefined, { duration: 2500 });
    }
  }

  protected async copyText(text: string, label: string, event?: Event): Promise<void> {
    event?.stopPropagation();
    try {
      await copyToClipboard(text);
      this.snackBar.open(`Copied ${label}`, undefined, { duration: 2000 });
    } catch {
      this.snackBar.open('Clipboard unavailable', undefined, { duration: 2000 });
    }
  }
}
