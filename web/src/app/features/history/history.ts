import { ChangeDetectionStrategy, Component, computed, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { Router, RouterLink } from '@angular/router';
import { MatButtonModule } from '@angular/material/button';
import { MatButtonToggleModule } from '@angular/material/button-toggle';
import { MatRippleModule } from '@angular/material/core';
import { MatDialog } from '@angular/material/dialog';
import { WorkspaceStore } from '../../core/data/workspace-store';
import { formatRelativeTime } from '../../core/data/markdown';
import { isTicketArchived, STATUS_MAP, Ticket } from '../../core/models/workspace.model';
import { openTicketDialog } from '../../shared/dialogs/dialog-helpers';

type HistoryScope = 'all' | 'archived' | 'done' | 'active';

@Component({
  selector: 'app-history',
  imports: [FormsModule, RouterLink, MatButtonModule, MatButtonToggleModule, MatRippleModule],
  templateUrl: './history.html',
  styleUrl: './history.scss',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class History {
  protected readonly store = inject(WorkspaceStore);
  private readonly dialog = inject(MatDialog);
  private readonly router = inject(Router);

  protected readonly statusMap = STATUS_MAP;
  protected readonly relTime = formatRelativeTime;
  protected readonly isArchived = isTicketArchived;

  protected readonly scope = signal<HistoryScope>('all');
  protected readonly filter = signal('');

  protected readonly counts = computed(() => {
    const all = this.store.tickets();
    let archived = 0;
    let done = 0;
    let active = 0;
    for (const t of all) {
      const arch = isTicketArchived(t);
      if (arch) archived++;
      if (t.status === 'done') done++;
      if (!arch) active++;
    }
    return { all: all.length, archived, done, active };
  });

  protected readonly tickets = computed<Ticket[]>(() => {
    const scope = this.scope();
    const q = this.filter().trim().toLowerCase();

    return [...this.store.tickets()]
      .filter((t) => {
        if (scope === 'archived' && !isTicketArchived(t)) return false;
        if (scope === 'done' && t.status !== 'done') return false;
        if (scope === 'active' && isTicketArchived(t)) return false;
        if (!q) return true;
        return `${t.id} ${t.title} ${t.author} ${t.status}`.toLowerCase().includes(q);
      })
      .sort((a, b) => {
        const ta = Date.parse(a.completedAt ?? a.updatedAt) || 0;
        const tb = Date.parse(b.completedAt ?? b.updatedAt) || 0;
        return tb - ta;
      });
  });

  protected openTicket(id: string): void {
    openTicketDialog(this.dialog, this.router, id);
  }
}
