import { MatDialog } from '@angular/material/dialog';
import { Router } from '@angular/router';
import { firstValueFrom } from 'rxjs';
import { ConfirmDialog, ConfirmDialogData } from './confirm-dialog/confirm-dialog';
import { CreateDialog, CreateDialogData } from './create-dialog/create-dialog';
import { SearchDialog } from './search-dialog/search-dialog';
import { SettingsDialog } from './settings-dialog/settings-dialog';
import { SearchHit } from '../../core/models/workspace.model';

export function navigateToTicket(
  router: Router,
  ticketId: string,
  explicitReturnTo?: string
): void {
  const current = router.url;
  const returnTo =
    explicitReturnTo ?? (current.startsWith('/tickets/') ? '/board' : current || '/board');
  void router.navigate(['/tickets', ticketId], { state: { returnTo } });
}

export function openCreateDialog(
  dialog: MatDialog,
  router: Router,
  data: CreateDialogData
): void {
  const ref = dialog.open(CreateDialog, {
    panelClass: 'staks-dialog-panel',
    width: '620px',
    maxWidth: '94vw',
    data,
  });
  ref.afterClosed().subscribe((result) => {
    if (result?.kind === 'wiki' && result.id) {
      router.navigate(['/wiki', result.id]);
    } else if (result?.kind === 'ticket') {
      router.navigate(['/board']);
    }
  });
}

export function openSearchDialog(dialog: MatDialog, router: Router): void {
  if (dialog.openDialogs.length > 0) return;
  const ref = dialog.open<SearchDialog, undefined, SearchHit>(SearchDialog, {
    panelClass: 'staks-search-panel',
    width: '620px',
    maxWidth: '94vw',
    position: { top: '10vh' },
  });
  ref.afterClosed().subscribe((hit) => {
    if (!hit) return;
    if (hit.kind === 'wiki') {
      void router.navigate(['/wiki', hit.id]);
    } else {
      navigateToTicket(router, hit.id);
    }
  });
}

export function openSettingsDialog(dialog: MatDialog): void {
  dialog.open(SettingsDialog, {
    panelClass: 'staks-dialog-panel',
    width: '560px',
    maxWidth: '94vw',
  });
}

export function openConfirmDialog(dialog: MatDialog, data: ConfirmDialogData): Promise<boolean> {
  return firstValueFrom(
    dialog
      .open<ConfirmDialog, ConfirmDialogData, boolean>(ConfirmDialog, {
        panelClass: 'staks-dialog-panel',
        width: '420px',
        maxWidth: '92vw',
        data,
      })
      .afterClosed()
  ).then((res) => Boolean(res));
}
