import { HttpClient } from '@angular/common/http';
import { ChangeDetectionStrategy, Component, inject, OnInit, signal } from '@angular/core';
import { FormBuilder, ReactiveFormsModule, Validators } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { MatDialog, MatDialogModule, MatDialogRef } from '@angular/material/dialog';
import { MatDividerModule } from '@angular/material/divider';
import { MatSnackBar } from '@angular/material/snack-bar';
import { firstValueFrom } from 'rxjs';
import { AuthService } from '../../../core/auth/auth.service';
import { copyToClipboard } from '../../../core/data/clipboard';
import { formatRelativeTime } from '../../../core/data/markdown';
import { APIKey } from '../../../core/models/workspace.model';
import { ConfirmDialog, ConfirmDialogData } from '../confirm-dialog/confirm-dialog';

@Component({
  selector: 'app-settings-dialog',
  imports: [ReactiveFormsModule, MatButtonModule, MatDialogModule, MatDividerModule],
  templateUrl: './settings-dialog.html',
  styleUrl: './settings-dialog.scss',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class SettingsDialog implements OnInit {
  protected readonly auth = inject(AuthService);
  private readonly http = inject(HttpClient);
  private readonly fb = inject(FormBuilder);
  private readonly dialog = inject(MatDialog);
  private readonly dialogRef = inject(MatDialogRef<SettingsDialog>);
  private readonly snackBar = inject(MatSnackBar);

  protected readonly relTime = formatRelativeTime;
  protected readonly keys = signal<APIKey[]>([]);
  protected readonly loading = signal(true);
  protected readonly creating = signal(false);
  protected readonly savingServerName = signal(false);
  protected readonly newlyCreatedKey = signal<{ name: string; key: string } | null>(null);
  protected readonly versionLabel = signal<string | null>(null);
  protected readonly mcpUrl = `${window.location.origin}/mcp`;

  protected readonly serverForm = this.fb.nonNullable.group({
    serverName: [this.auth.serverName(), [Validators.maxLength(64)]],
  });

  protected readonly keyForm = this.fb.nonNullable.group({
    name: ['', [Validators.required]],
  });

  ngOnInit(): void {
    void this.loadKeys();
    void this.loadVersion();
  }

  private async loadVersion(): Promise<void> {
    try {
      const h = await firstValueFrom(this.http.get<{ version?: string }>('/api/health'));
      if (h.version) {
        const ver = h.version === 'dev' ? 'dev' : `v${h.version.replace(/^v/, '')}`;
        this.versionLabel.set(ver);
      }
    } catch {
      // ignore non-critical version readout failure
    }
  }

  private async loadKeys(): Promise<void> {
    this.loading.set(true);
    try {
      this.keys.set(await this.auth.listKeys());
    } catch {
      this.snackBar.open('Failed to load API keys', undefined, { duration: 2500 });
    } finally {
      this.loading.set(false);
    }
  }

  protected isServerNameDirty(): boolean {
    const draft = this.serverForm.controls.serverName.value.trim() || 'STAKS';
    return draft !== this.auth.serverName();
  }

  protected async saveServerName(): Promise<void> {
    if (this.serverForm.invalid || !this.isServerNameDirty() || this.savingServerName()) return;
    this.savingServerName.set(true);
    try {
      const updated = await this.auth.updateSettings({
        serverName: this.serverForm.controls.serverName.value.trim(),
      });
      this.serverForm.controls.serverName.setValue(updated.serverName);
      this.snackBar.open(`Server name set to "${updated.serverName}"`, undefined, {
        duration: 2200,
      });
    } catch {
      this.snackBar.open('Failed to save server name', undefined, { duration: 2500 });
    } finally {
      this.savingServerName.set(false);
    }
  }

  protected async generateKey(): Promise<void> {
    if (this.keyForm.invalid || this.creating()) return;
    const name = this.keyForm.controls.name.value.trim();
    if (!name) return;

    this.creating.set(true);
    try {
      const created = await this.auth.createKey(name);
      this.newlyCreatedKey.set({ name: created.name, key: created.key });
      this.keys.update((list) => [created, ...list]);
      this.keyForm.reset();
    } catch {
      this.snackBar.open('Failed to create API key', undefined, { duration: 2500 });
    } finally {
      this.creating.set(false);
    }
  }

  protected async copyText(text: string, label: string): Promise<void> {
    try {
      await copyToClipboard(text);
      this.snackBar.open(`Copied ${label}`, undefined, { duration: 2000 });
    } catch {
      this.snackBar.open('Clipboard unavailable', undefined, { duration: 2000 });
    }
  }

  protected async revokeKey(k: APIKey): Promise<void> {
    const confirmed = await firstValueFrom(
      this.dialog
        .open<ConfirmDialog, ConfirmDialogData, boolean>(ConfirmDialog, {
          panelClass: 'staks-dialog-panel',
          width: '420px',
          data: {
            title: `Revoke "${k.name}"?`,
            message: 'Any agent or script using this token will lose access immediately.',
            confirmLabel: 'Revoke',
            destructive: true,
          },
        })
        .afterClosed()
    );
    if (!confirmed) return;

    try {
      await this.auth.deleteKey(k.id);
      this.keys.update((list) => list.filter((item) => item.id !== k.id));
      this.snackBar.open(`Revoked ${k.name}`, undefined, { duration: 2200 });
    } catch {
      this.snackBar.open('Failed to revoke API key', undefined, { duration: 2500 });
    }
  }

  protected exportZip(): void {
    window.location.href = '/api/export';
  }

  protected async signOut(): Promise<void> {
    this.dialogRef.close();
    await this.auth.logout();
  }
}
