import { ChangeDetectionStrategy, Component, effect, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { MatRippleModule } from '@angular/material/core';
import { MatDialogModule, MatDialogRef } from '@angular/material/dialog';
import { WorkspaceStore } from '../../../core/data/workspace-store';
import { SearchHit, STATUS_MAP, TicketStatus } from '../../../core/models/workspace.model';

@Component({
  selector: 'app-search-dialog',
  imports: [FormsModule, MatButtonModule, MatDialogModule, MatRippleModule],
  templateUrl: './search-dialog.html',
  styleUrl: './search-dialog.scss',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class SearchDialog {
  private readonly store = inject(WorkspaceStore);
  private readonly dialogRef = inject(MatDialogRef<SearchDialog>);

  protected readonly query = signal('');
  protected readonly selectedIndex = signal(0);
  protected readonly results = signal<SearchHit[]>([]);

  private searchSeq = 0;

  constructor() {
    effect((onCleanup) => {
      const q = this.query().trim();
      const seq = ++this.searchSeq;

      if (!q) {
        this.results.set(this.localAll());
        return;
      }

      const timer = setTimeout(() => {
        void this.store
          .search(q)
          .then((hits) => {
            if (seq === this.searchSeq) {
              this.results.set(hits.map((h) => this.formatHit(h)));
              this.selectedIndex.set(0);
            }
          })
          .catch(() => {
            if (seq === this.searchSeq) {
              this.results.set(this.localFilter(q));
            }
          });
      }, 110);

      onCleanup(() => clearTimeout(timer));
    });
  }

  private formatHit(hit: SearchHit): SearchHit {
    if (hit.kind === 'ticket' && hit.meta in STATUS_MAP) {
      return { ...hit, meta: STATUS_MAP[hit.meta as TicketStatus].label };
    }
    return hit;
  }

  private localAll(): SearchHit[] {
    return [
      ...this.store.wikis().map((w) => ({
        kind: 'wiki' as const,
        id: w.id,
        title: w.title,
        meta: w.categoryPath.join(' / '),
      })),
      ...this.store.tickets().map((t) => ({
        kind: 'ticket' as const,
        id: t.id,
        title: `${t.id} — ${t.title}`,
        meta: STATUS_MAP[t.status].label,
      })),
    ];
  }

  private localFilter(query: string): SearchHit[] {
    const q = query.toLowerCase();
    const hits: SearchHit[] = [];
    for (const w of this.store.wikis()) {
      const cat = w.categoryPath.join(' / ');
      if (`${w.title} ${cat} ${w.id} ${w.content}`.toLowerCase().includes(q)) {
        hits.push({ kind: 'wiki', id: w.id, title: w.title, meta: cat });
      }
    }
    for (const t of this.store.tickets()) {
      if (`${t.id} ${t.title} ${t.status} ${t.description}`.toLowerCase().includes(q)) {
        hits.push({
          kind: 'ticket',
          id: t.id,
          title: `${t.id} — ${t.title}`,
          meta: STATUS_MAP[t.status].label,
        });
      }
    }
    return hits;
  }

  protected onQueryChange(value: string): void {
    this.query.set(value);
    this.selectedIndex.set(0);
  }

  protected onKeydown(event: KeyboardEvent): void {
    const list = this.results();
    if (!list.length) return;
    if (event.key === 'ArrowDown') {
      event.preventDefault();
      this.selectedIndex.update((i) => (i + 1) % list.length);
    } else if (event.key === 'ArrowUp') {
      event.preventDefault();
      this.selectedIndex.update((i) => (i - 1 + list.length) % list.length);
    } else if (event.key === 'Enter') {
      event.preventDefault();
      const hit = list[this.selectedIndex()];
      if (hit) this.select(hit);
    }
  }

  protected select(hit: SearchHit): void {
    this.dialogRef.close(hit);
  }
}
