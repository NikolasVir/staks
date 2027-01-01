import { HttpClient } from '@angular/common/http';
import { computed, inject, Injectable, signal } from '@angular/core';
import { firstValueFrom } from 'rxjs';
import {
  Attachment,
  SearchHit,
  Ticket,
  TicketComment,
  TicketStatus,
  WikiPage,
  WikiTreeFolder,
} from '../models/workspace.model';
import { extractTicketRefs, extractWikiRefs } from './markdown';

@Injectable({
  providedIn: 'root',
})
export class WorkspaceStore {
  private readonly http = inject(HttpClient);

  private readonly _wikis = signal<WikiPage[]>([]);
  private readonly _tickets = signal<Ticket[]>([]);
  private readonly _attachments = signal<Attachment[]>([]);
  private readonly _expandedFolders = signal<ReadonlySet<string>>(new Set());
  private readonly _loaded = signal(false);
  private readonly _error = signal<string | null>(null);

  private refreshInFlight = false;
  private pauseCount = 0;
  private silentFailures = 0;
  private pollTimer: ReturnType<typeof setInterval> | null = null;
  private visibilityHandler: (() => void) | null = null;

  readonly wikis = this._wikis.asReadonly();
  readonly tickets = this._tickets.asReadonly();
  readonly attachments = this._attachments.asReadonly();
  readonly loaded = this._loaded.asReadonly();
  readonly error = this._error.asReadonly();

  readonly wikiTree = computed<WikiTreeFolder[]>(() => {
    const roots: WikiTreeFolder[] = [];

    const ensureFolder = (
      siblings: WikiTreeFolder[],
      segment: string,
      pathSoFar: string[],
      depth: number
    ): WikiTreeFolder => {
      const key = pathSoFar.join('/');
      let existing = siblings.find((f) => f.key === key);
      if (!existing) {
        existing = { key, name: segment, path: [...pathSoFar], depth, folders: [], pages: [] };
        siblings.push(existing);
      }
      return existing;
    };

    for (const page of this._wikis()) {
      const segments = page.categoryPath.length ? page.categoryPath : ['General'];
      let currentList = roots;
      let folder!: WikiTreeFolder;
      const pathSoFar: string[] = [];

      for (let i = 0; i < segments.length; i++) {
        pathSoFar.push(segments[i]);
        folder = ensureFolder(currentList, segments[i], pathSoFar, i);
        currentList = folder.folders;
      }
      folder.pages.push(page);
    }

    return roots;
  });

  readonly existingCategoryPaths = computed<string[]>(() => {
    const paths = new Set<string>();
    const walk = (nodes: WikiTreeFolder[]) => {
      for (const n of nodes) {
        paths.add(n.path.join(' / '));
        walk(n.folders);
      }
    };
    walk(this.wikiTree());
    return Array.from(paths);
  });

  clear(): void {
    this.stopAutoRefresh();
    this._wikis.set([]);
    this._tickets.set([]);
    this._attachments.set([]);
    this._expandedFolders.set(new Set());
    this._loaded.set(false);
    this._error.set(null);
    this.silentFailures = 0;
  }

  pausePolling(): void {
    this.pauseCount++;
  }

  resumePolling(): void {
    this.pauseCount = Math.max(0, this.pauseCount - 1);
  }

  startAutoRefresh(intervalMs = 5000): void {
    if (this.pollTimer !== null) return;

    this.pollTimer = setInterval(() => {
      if (document.visibilityState === 'visible' && this.pauseCount === 0) {
        void this.refresh(true);
      }
    }, intervalMs);

    this.visibilityHandler = () => {
      if (document.visibilityState === 'visible' && this.pauseCount === 0) {
        void this.refresh(true);
      }
    };
    document.addEventListener('visibilitychange', this.visibilityHandler);
  }

  stopAutoRefresh(): void {
    if (this.pollTimer !== null) {
      clearInterval(this.pollTimer);
      this.pollTimer = null;
    }
    if (this.visibilityHandler !== null) {
      document.removeEventListener('visibilitychange', this.visibilityHandler);
      this.visibilityHandler = null;
    }
  }

  async refresh(silent = false): Promise<void> {
    if (this.refreshInFlight) return;
    if (silent && this.pauseCount > 0) return;

    this.refreshInFlight = true;
    try {
      const [wikis, tickets, attachments] = await Promise.all([
        firstValueFrom(this.http.get<WikiPage[]>('/api/wiki')),
        firstValueFrom(this.http.get<Ticket[]>('/api/tickets')),
        firstValueFrom(this.http.get<Attachment[]>('/api/attachments')),
      ]);
      // Discard stale background poll if a drag or mutation started mid-flight.
      if (silent && this.pauseCount > 0) return;

      const nextWikis = wikis ?? [];
      const nextTickets = tickets ?? [];
      const nextAttachments = attachments ?? [];

      if (JSON.stringify(this._wikis()) !== JSON.stringify(nextWikis)) {
        this._wikis.set(nextWikis);
      }
      if (JSON.stringify(this._tickets()) !== JSON.stringify(nextTickets)) {
        this._tickets.set(nextTickets);
      }
      if (JSON.stringify(this._attachments()) !== JSON.stringify(nextAttachments)) {
        this._attachments.set(nextAttachments);
      }
      this.silentFailures = 0;
      this._error.set(null);

      // Expand top-level folders on initial load
      if (!this._loaded() && nextWikis.length) {
        this._expandedFolders.set(new Set(nextWikis.map((w) => w.categoryPath[0] ?? 'General')));
      }
    } catch {
      this.silentFailures++;
      if (!silent || !this._loaded() || this.silentFailures >= 2) {
        this._error.set('Unable to reach STAKS API');
      }
    } finally {
      this.refreshInFlight = false;
      this._loaded.set(true);
    }
  }

  isFolderExpanded(key: string): boolean {
    return this._expandedFolders().has(key);
  }

  toggleFolder(key: string): void {
    this._expandedFolders.update((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  }

  expandCategoryPath(segments: string[]): void {
    if (!segments.length) return;
    this._expandedFolders.update((prev) => {
      const next = new Set(prev);
      for (let i = 1; i <= segments.length; i++) {
        next.add(segments.slice(0, i).join('/'));
      }
      return next;
    });
  }

  getWiki(id: string): WikiPage | undefined {
    return this._wikis().find((w) => w.id === id);
  }

  getTicket(id: string): Ticket | undefined {
    return this._tickets().find((t) => t.id === id);
  }

  wikisForTicket(ticket: Ticket): WikiPage[] {
    const blob = [ticket.description, ...ticket.comments.map((c) => c.body)].join('\n');
    return extractWikiRefs(blob)
      .map((slug) => this.getWiki(slug))
      .filter((page): page is WikiPage => page !== undefined);
  }

  ticketsForWiki(wikiId: string): Ticket[] {
    const pageContent = this.getWiki(wikiId)?.content ?? '';
    const pageTicketRefs = extractTicketRefs(pageContent);
    return this._tickets().filter((t) => {
      const ticketBlob = [t.description, ...t.comments.map((c) => c.body)].join('\n');
      return extractWikiRefs(ticketBlob).includes(wikiId) || pageTicketRefs.includes(t.id);
    });
  }

  async updateWiki(
    id: string,
    input: { title: string; categoryPath: string[]; content: string }
  ): Promise<WikiPage> {
    const updated = await firstValueFrom(
      this.http.put<WikiPage>(`/api/wiki/${encodeURIComponent(id)}`, input)
    );
    this._wikis.update((list) => list.map((p) => (p.id === id ? updated : p)));
    this.expandCategoryPath(updated.categoryPath);
    return updated;
  }

  async createWiki(categoryPath: string[], title: string, content: string): Promise<WikiPage> {
    const created = await firstValueFrom(
      this.http.post<WikiPage>('/api/wiki', { categoryPath, title, content })
    );
    this._wikis.update((list) => [...list, created]);
    this.expandCategoryPath(created.categoryPath);
    return created;
  }

  async deleteWiki(id: string): Promise<void> {
    await firstValueFrom(this.http.delete(`/api/wiki/${encodeURIComponent(id)}`));
    this._wikis.update((list) => list.filter((p) => p.id !== id));
  }

  async createTicket(input: {
    title: string;
    status: TicketStatus;
    description: string;
    needsHuman?: boolean;
  }): Promise<Ticket> {
    const created = await firstValueFrom(this.http.post<Ticket>('/api/tickets', input));
    this._tickets.update((list) => [created, ...list]);
    return created;
  }

  async moveTicket(id: string, status: TicketStatus, position?: number): Promise<void> {
    // Optimistic local update for snappy drag-and-drop
    const snapshot = this._tickets();
    this._tickets.update((list) => {
      const idx = list.findIndex((t) => t.id === id);
      if (idx === -1) return list;
      const prev = list[idx];
      const completedAt =
        status === 'done'
          ? prev.status === 'done' && prev.completedAt
            ? prev.completedAt
            : new Date().toISOString()
          : null;
      const moved: Ticket = { ...prev, status, position: position ?? 0, completedAt };
      const remaining = list.filter((t) => t.id !== id);
      if (position === undefined) return [moved, ...remaining];
      const colItems = remaining.filter((t) => t.status === status);
      const anchor = colItems[position];
      if (!anchor) return [...remaining, moved];
      const insertAt = remaining.indexOf(anchor);
      const next = [...remaining];
      next.splice(insertAt, 0, moved);
      return next;
    });

    this.pausePolling();
    try {
      const updated = await firstValueFrom(
        this.http.patch<Ticket>(`/api/tickets/${encodeURIComponent(id)}`, {
          status,
          position: position ?? 0,
        })
      );
      this._tickets.update((list) => list.map((t) => (t.id === id ? updated : t)));
    } catch {
      this._tickets.set(snapshot);
      throw new Error('Failed to move ticket');
    } finally {
      this.resumePolling();
    }
  }

  async addComment(ticketId: string, body: string): Promise<TicketComment> {
    const comment = await firstValueFrom(
      this.http.post<TicketComment>(`/api/tickets/${encodeURIComponent(ticketId)}/comments`, {
        body,
      })
    );
    this._tickets.update((list) =>
      list.map((t) =>
        t.id === ticketId
          ? {
              ...t,
              author: comment.author,
              updatedAt: comment.createdAt,
              comments: [...t.comments, comment],
            }
          : t
      )
    );
    return comment;
  }

  async updateTicket(
    id: string,
    patch: { title?: string; description?: string; needsHuman?: boolean }
  ): Promise<Ticket> {
    const updated = await firstValueFrom(
      this.http.patch<Ticket>(`/api/tickets/${encodeURIComponent(id)}`, patch)
    );
    this._tickets.update((list) => list.map((t) => (t.id === id ? updated : t)));
    return updated;
  }

  async deleteTicket(id: string): Promise<void> {
    await firstValueFrom(this.http.delete(`/api/tickets/${encodeURIComponent(id)}`));
    this._tickets.update((list) => list.filter((t) => t.id !== id));
  }

  async uploadAttachment(file: File, description?: string): Promise<Attachment> {
    const form = new FormData();
    form.append('file', file, file.name);
    if (description?.trim()) {
      form.append('description', description.trim());
    }
    const created = await firstValueFrom(this.http.post<Attachment>('/api/attachments', form));
    this._attachments.update((list) => [created, ...list]);
    return created;
  }

  async updateAttachment(
    id: string,
    patch: { filename?: string; description?: string }
  ): Promise<Attachment> {
    const updated = await firstValueFrom(
      this.http.patch<Attachment>(`/api/attachments/${encodeURIComponent(id)}`, patch)
    );
    this._attachments.update((list) => list.map((a) => (a.id === id ? updated : a)));
    return updated;
  }

  async replaceAttachmentFile(id: string, file: File): Promise<Attachment> {
    const form = new FormData();
    form.append('file', file, file.name);
    const updated = await firstValueFrom(
      this.http.put<Attachment>(`/api/attachments/${encodeURIComponent(id)}/file`, form)
    );
    this._attachments.update((list) => list.map((a) => (a.id === id ? updated : a)));
    return updated;
  }

  async deleteAttachment(id: string): Promise<void> {
    await firstValueFrom(this.http.delete(`/api/attachments/${encodeURIComponent(id)}`));
    this._attachments.update((list) => list.filter((a) => a.id !== id));
  }

  async fetchAttachmentText(id: string, sha256?: string): Promise<string> {
    const url = sha256
      ? `/api/attachments/${encodeURIComponent(id)}/file?v=${encodeURIComponent(sha256)}`
      : `/api/attachments/${encodeURIComponent(id)}/file`;
    return firstValueFrom(this.http.get(url, { responseType: 'text' }));
  }

  async search(query: string): Promise<SearchHit[]> {
    const q = query.trim();
    if (!q) {
      return [
        ...this._wikis().map((w) => ({
          kind: 'wiki' as const,
          id: w.id,
          title: w.title,
          meta: w.categoryPath.join(' / '),
        })),
        ...this._tickets().map((t) => ({
          kind: 'ticket' as const,
          id: t.id,
          title: `${t.id} — ${t.title}`,
          meta: t.status,
        })),
      ];
    }
    return firstValueFrom(
      this.http.get<SearchHit[]>('/api/search', { params: { q } })
    );
  }
}
