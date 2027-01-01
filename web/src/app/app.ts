import { ChangeDetectionStrategy, Component, computed, effect, inject, signal } from '@angular/core';
import { NavigationEnd, Router, RouterLink, RouterOutlet } from '@angular/router';
import { toSignal } from '@angular/core/rxjs-interop';
import { filter, map, startWith } from 'rxjs';
import { MatButtonModule } from '@angular/material/button';
import { MatRippleModule } from '@angular/material/core';
import { MatDialog } from '@angular/material/dialog';
import { MatDividerModule } from '@angular/material/divider';
import { MatTooltipModule } from '@angular/material/tooltip';
import { AuthService } from './core/auth/auth.service';
import { WorkspaceStore } from './core/data/workspace-store';
import { Login } from './features/auth/login';
import { WikiTree } from './shared/components/wiki-tree/wiki-tree';
import {
  openCreateDialog,
  openSearchDialog,
  openSettingsDialog,
} from './shared/dialogs/dialog-helpers';

@Component({
  selector: 'app-root',
  imports: [
    RouterLink,
    RouterOutlet,
    MatButtonModule,
    MatDividerModule,
    MatRippleModule,
    MatTooltipModule,
    Login,
    WikiTree,
  ],
  templateUrl: './app.html',
  styleUrl: './app.scss',
  changeDetection: ChangeDetectionStrategy.OnPush,
  host: {
    '(window:keydown)': 'onGlobalKeydown($event)',
  },
})
export class App {
  protected readonly auth = inject(AuthService);
  protected readonly store = inject(WorkspaceStore);
  private readonly router = inject(Router);
  private readonly dialog = inject(MatDialog);

  protected readonly mobileMenuOpen = signal(false);

  private readonly currentUrl = toSignal(
    this.router.events.pipe(
      filter((e): e is NavigationEnd => e instanceof NavigationEnd),
      map((e) => e.urlAfterRedirects),
      startWith(this.router.url)
    ),
    { initialValue: this.router.url }
  );

  protected readonly isBoardActive = computed(() => {
    const url = this.currentUrl();
    return url.startsWith('/board') || url.startsWith('/tickets') || url.startsWith('/history');
  });

  protected readonly isFilesActive = computed(() => this.currentUrl().startsWith('/files'));

  constructor() {
    void this.auth.checkStatus();

    effect(() => {
      document.title = this.auth.serverName();
    });

    effect(() => {
      if (this.auth.authenticated()) {
        void this.store.refresh();
        this.store.startAutoRefresh();
      } else {
        this.store.clear();
      }
    });
  }

  protected closeMobileMenu(): void {
    this.mobileMenuOpen.set(false);
  }

  protected openSearch(): void {
    this.closeMobileMenu();
    openSearchDialog(this.dialog, this.router);
  }

  protected openSettings(): void {
    this.closeMobileMenu();
    openSettingsDialog(this.dialog);
  }

  protected openCreate(
    defaultKind: 'ticket' | 'wiki',
    event?: Event,
    defaultCategoryPath?: string[]
  ): void {
    event?.stopPropagation();
    event?.preventDefault();
    this.closeMobileMenu();
    openCreateDialog(this.dialog, this.router, { defaultKind, defaultCategoryPath });
  }

  protected onGlobalKeydown(event: KeyboardEvent): void {
    if (!this.auth.authenticated()) return;
    if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'k') {
      event.preventDefault();
      this.openSearch();
      return;
    }
    if (this.dialog.openDialogs.length > 0) return;
    const tag = (document.activeElement as HTMLElement | null)?.tagName;
    if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return;

    if (event.key === '1') {
      this.router.navigate(['/board']);
    } else if (event.key === '2') {
      this.router.navigate(['/wiki']);
    } else if (event.key === '3') {
      this.router.navigate(['/files']);
    }
  }
}
