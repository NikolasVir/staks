import { ChangeDetectionStrategy, Component, computed, inject } from '@angular/core';
import { Router, RouterLink } from '@angular/router';
import { CdkDragDrop, DragDropModule } from '@angular/cdk/drag-drop';
import { MatButtonModule } from '@angular/material/button';
import { MatRippleModule } from '@angular/material/core';
import { MatDialog } from '@angular/material/dialog';
import { MatSnackBar } from '@angular/material/snack-bar';
import { WorkspaceStore } from '../../core/data/workspace-store';
import { formatRelativeTime, isTicketRef } from '../../core/data/markdown';
import {
  isTicketArchived,
  STATUS_LIST,
  STATUS_MAP,
  Ticket,
  TicketStatus,
} from '../../core/models/workspace.model';
import { navigateToTicket, openCreateDialog } from '../../shared/dialogs/dialog-helpers';

@Component({
  selector: 'app-board',
  imports: [RouterLink, DragDropModule, MatButtonModule, MatRippleModule],
  templateUrl: './board.html',
  styleUrl: './board.scss',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class Board {
  protected readonly store = inject(WorkspaceStore);
  private readonly dialog = inject(MatDialog);
  private readonly router = inject(Router);
  private readonly snackBar = inject(MatSnackBar);

  protected readonly statuses = STATUS_LIST;
  protected readonly relTime = formatRelativeTime;

  protected readonly archivedCount = computed(
    () => this.store.tickets().filter((t) => isTicketArchived(t)).length
  );

  protected readonly columns = computed(() => {
    const active = this.store.tickets().filter((t) => !isTicketArchived(t));
    return this.statuses.map((meta) => ({
      meta,
      tickets: active.filter((t) => t.status === meta.key),
    }));
  });

  protected excerpt(md: string): string {
    return md
      .replace(/\[\[([a-z0-9-]+)\]\]/gi, (_, raw: string) =>
        isTicketRef(raw)
          ? raw.toUpperCase()
          : (this.store.getWiki(raw.toLowerCase())?.title ?? raw)
      )
      .replace(/[*`#>-]/g, '')
      .replace(/\s+/g, ' ')
      .trim();
  }

  protected async onDrop(event: CdkDragDrop<Ticket[]>, targetStatus: TicketStatus): Promise<void> {
    const ticket = event.item.data as Ticket;
    if (!ticket) return;
    if (event.previousContainer === event.container && event.previousIndex === event.currentIndex) {
      return;
    }
    try {
      await this.store.moveTicket(ticket.id, targetStatus, event.currentIndex);
      if (event.previousContainer !== event.container) {
        this.snackBar.open(`${ticket.id} moved to ${STATUS_MAP[targetStatus].label}`, undefined, {
          duration: 2200,
        });
      }
    } catch {
      this.snackBar.open('Failed to save ticket move', undefined, { duration: 2500 });
    }
  }

  protected openTicket(ticketId: string): void {
    navigateToTicket(this.router, ticketId);
  }

  protected openNewTicket(): void {
    openCreateDialog(this.dialog, this.router, { defaultKind: 'ticket' });
  }
}
