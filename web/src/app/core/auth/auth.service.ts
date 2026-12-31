import { HttpClient } from '@angular/common/http';
import { inject, Injectable, signal } from '@angular/core';
import { firstValueFrom } from 'rxjs';
import { APIKey, APIKeyCreated, AuthStatus, ServerSettings } from '../models/workspace.model';

@Injectable({
  providedIn: 'root',
})
export class AuthService {
  private readonly http = inject(HttpClient);

  private readonly _ready = signal(false);
  private readonly _setupRequired = signal(false);
  private readonly _authenticated = signal(false);
  private readonly _user = signal<string | null>(null);
  private readonly _serverName = signal('STAKS');

  readonly ready = this._ready.asReadonly();
  readonly setupRequired = this._setupRequired.asReadonly();
  readonly authenticated = this._authenticated.asReadonly();
  readonly user = this._user.asReadonly();
  readonly serverName = this._serverName.asReadonly();

  async checkStatus(): Promise<void> {
    try {
      const status = await firstValueFrom(this.http.get<AuthStatus>('/api/auth/status'));
      this.applyStatus(status);
    } catch {
      this._authenticated.set(false);
    } finally {
      this._ready.set(true);
    }
  }

  async setup(username: string, password: string): Promise<void> {
    const status = await firstValueFrom(
      this.http.post<AuthStatus>('/api/auth/setup', { username, password })
    );
    this.applyStatus(status);
  }

  async login(password: string): Promise<void> {
    const status = await firstValueFrom(this.http.post<AuthStatus>('/api/auth/login', { password }));
    this.applyStatus(status);
  }

  async logout(): Promise<void> {
    try {
      await firstValueFrom(this.http.post('/api/auth/logout', {}));
    } finally {
      this._authenticated.set(false);
      this._user.set(null);
    }
  }

  handleUnauthorized(): void {
    if (this._authenticated()) {
      this._authenticated.set(false);
      this._user.set(null);
    }
  }

  listKeys(): Promise<APIKey[]> {
    return firstValueFrom(this.http.get<APIKey[]>('/api/keys'));
  }

  createKey(name: string): Promise<APIKeyCreated> {
    return firstValueFrom(this.http.post<APIKeyCreated>('/api/keys', { name }));
  }

  deleteKey(id: number): Promise<void> {
    return firstValueFrom(this.http.delete<void>(`/api/keys/${id}`));
  }

  async updateSettings(patch: { serverName: string }): Promise<ServerSettings> {
    const res = await firstValueFrom(this.http.patch<ServerSettings>('/api/settings', patch));
    this._serverName.set(res.serverName || 'STAKS');
    return res;
  }

  private applyStatus(status: AuthStatus): void {
    this._setupRequired.set(status.setupRequired);
    this._authenticated.set(status.authenticated);
    this._user.set(status.user ?? null);
    if (status.serverName) {
      this._serverName.set(status.serverName);
    }
  }
}
