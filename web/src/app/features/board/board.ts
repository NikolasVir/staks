import {
  ChangeDetectionStrategy,
  Component,
  computed,
  effect,
  inject,
  OnDestroy,
} from '@angular/core';
import { ActivatedRoute, Router, RouterLink } from '@angular/router';
import { toSignal } from '@angular/core/rxjs-interop';
import { map } from 'rxjs';
import { CdkDragDrop, DragDropModule } from '@angular/cdk/drag-drop';
import { MatButtonModule } from '@angular/material/button';
import { MatRippleModule } from '@angular/material/core';
import { MatDialog, MatDialogRef } from '@angular/material/dialog';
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
import { openCreateDialog, openTicketDialog } from '../../shared/dialogs/dialog-helpers';
import { TicketDialog } from '../../shared/dialogs/ticket-dialog/ticket-dialog';

@Component({
  selector: 'app-board',
  imports: [RouterLink, DragDropModule, MatButtonModule, MatRippleModule],
  templateUrl: './board.html',
  styleUrl: './board.scss',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class Board implements OnDestroy {
  protected readonly store = inject(WorkspaceStore);
  private readonly dialog = inject(MatDialog);
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);
  private readonly snackBar = inject(MatSnackBar);

  protected readonly statuses = STATUS_LIST;
  protected readonly relTime = formatRelativeTime;

  private readonly routeTicketId = toSignal(
    this.route.paramMap.pipe(map((params) => params.get('id'))),
    { initialValue: null }
  );

  private activeDialogRef: MatDialogRef<TicketDialog> | null = null;
  private openedTicketId: string | null = null;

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

  constructor() {
    effect(() => {
      const id = this.routeTicketId();
      const loaded = this.store.loaded();

      if (!id) {
        if (this.activeDialogRef) {
          this.openedTicketId = null;
          this.activeDialogRef.close({ skipNavigate: true });
          this.activeDialogRef = null;
        }
        return;
      }

      if (!loaded || this.openedTicketId === id) return;

      const ticket = this.store.getTicket(id);
      if (!ticket) {
        this.snackBar.open(`Ticket ${id} not found`, undefined, { duration: 2500 });
        void this.router.navigate(['/board'], { replaceUrl: true });
        return;
      }

      const returnTo =
        (history.state as { returnTo?: string } | null)?.returnTo || '/board';

      if (this.activeDialogRef) {
        this.activeDialogRef.close({ skipNavigate: true });
        this.activeDialogRef = null;
      }

      this.openedTicketId = id;
      const ref = this.dialog.open(TicketDialog, {
        panelClass: 'staks-dialog-panel',
        width: '680px',
        maxWidth: '94vw',
        data: { ticketId: id },
      });
      this.activeDialogRef = ref;

      ref.afterClosed().subscribe((result) => {
        if (this.activeDialogRef === ref) {
          this.activeDialogRef = null;
          this.openedTicketId = null;
        }

        if (result?.skipNavigate) return;
        if (result?.navigateWikiId) {
          void this.router.navigate(['/wiki', result.navigateWikiId]);
        } else if (result?.navigateTicketId) {
          void this.router.navigate(['/tickets', result.navigateTicketId], {
            state: { returnTo },
          });
        } else {
          void this.router.navigateByUrl(returnTo);
        }
      });
    });
  }

  ngOnDestroy(): void {
    if (this.activeDialogRef) {
      this.activeDialogRef.close({ skipNavigate: true });
      this.activeDialogRef = null;
    }
  }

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
    openTicketDialog(this.dialog, this.router, ticketId);
  }

  protected openNewTicket(): void {
    openCreateDialog(this.dialog, this.router, { defaultKind: 'ticket' });
  }
}
