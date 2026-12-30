import { ChangeDetectionStrategy, Component, computed, inject, signal } from '@angular/core';
import { FormBuilder, ReactiveFormsModule, Validators } from '@angular/forms';
import { toSignal } from '@angular/core/rxjs-interop';
import { MAT_DIALOG_DATA, MatDialogModule, MatDialogRef } from '@angular/material/dialog';
import { MatAutocompleteModule } from '@angular/material/autocomplete';
import { MatButtonModule } from '@angular/material/button';
import { MatButtonToggleModule } from '@angular/material/button-toggle';
import { MatSnackBar } from '@angular/material/snack-bar';
import { WorkspaceStore } from '../../../core/data/workspace-store';
import { STATUS_LIST, TicketStatus } from '../../../core/models/workspace.model';

export interface CreateDialogData {
  defaultKind?: 'ticket' | 'wiki';
  defaultCategoryPath?: string[];
}

export interface CategoryOption {
  fullPath: string;
  label: string;
  depth: number;
}

@Component({
  selector: 'app-create-dialog',
  imports: [
    ReactiveFormsModule,
    MatAutocompleteModule,
    MatButtonModule,
    MatButtonToggleModule,
    MatDialogModule,
  ],
  templateUrl: './create-dialog.html',
  styleUrl: './create-dialog.scss',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class CreateDialog {
  protected readonly store = inject(WorkspaceStore);
  private readonly fb = inject(FormBuilder);
  private readonly dialogRef = inject(MatDialogRef<CreateDialog>);
  private readonly data = inject<CreateDialogData | null>(MAT_DIALOG_DATA, { optional: true });
  private readonly snackBar = inject(MatSnackBar);

  protected readonly kind: 'ticket' | 'wiki' = this.data?.defaultKind ?? 'ticket';
  protected readonly statuses = STATUS_LIST;
  protected readonly submitted = signal(false);
  protected readonly submitting = signal(false);

  private readonly defaultCategory =
    this.data?.defaultCategoryPath?.join(' / ') ||
    this.store.existingCategoryPaths()[0] ||
    'General';

  protected readonly form = this.fb.nonNullable.group({
    categoryPath: [this.defaultCategory],
    title: ['', [Validators.required]],
    status: ['backlog' as TicketStatus],
    needsHuman: [false],
    body: [''],
  });

  private readonly categoryQuery = toSignal(this.form.controls.categoryPath.valueChanges, {
    initialValue: this.form.controls.categoryPath.value,
  });

  protected readonly categoryOptions = computed<CategoryOption[]>(() => {
    const q = (this.categoryQuery() ?? '').trim().toLowerCase();
    const all = this.store.existingCategoryPaths().map((fullPath) => {
      const parts = fullPath.split(' / ');
      return {
        fullPath,
        label: parts[parts.length - 1],
        depth: parts.length - 1,
      };
    });
    if (!q || all.some((o) => o.fullPath.toLowerCase() === q)) {
      return all;
    }
    return all.filter((o) => o.fullPath.toLowerCase().includes(q));
  });

  protected readonly newCategorySuggestion = computed<string | null>(() => {
    const raw = (this.categoryQuery() ?? '').trim();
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

  protected toggleNeedsHuman(): void {
    const ctrl = this.form.controls.needsHuman;
    ctrl.setValue(!ctrl.value);
  }

  protected async submit(): Promise<void> {
    this.submitted.set(true);
    if (this.form.invalid || this.submitting()) {
      return;
    }
    const v = this.form.getRawValue();
    const title = v.title.trim();
    if (!title) return;

    this.submitting.set(true);
    try {
      if (this.kind === 'ticket') {
        const ticket = await this.store.createTicket({
          title,
          status: v.status,
          description: v.body,
          needsHuman: v.needsHuman,
        });
        this.snackBar.open(`Created ${ticket.id}`, undefined, { duration: 2200 });
        this.dialogRef.close({ kind: 'ticket', id: ticket.id });
      } else {
        const segments = v.categoryPath
          .split('/')
          .map((s) => s.trim())
          .filter(Boolean);
        const page = await this.store.createWiki(
          segments.length ? segments : ['General'],
          title,
          v.body
        );
        this.snackBar.open(`Created ${page.title}`, undefined, { duration: 2200 });
        this.dialogRef.close({ kind: 'wiki', id: page.id });
      }
    } catch {
      this.snackBar.open(
        this.kind === 'ticket' ? 'Failed to create ticket' : 'Failed to create wiki page',
        undefined,
        { duration: 2800 }
      );
      this.submitting.set(false);
    }
  }
}
