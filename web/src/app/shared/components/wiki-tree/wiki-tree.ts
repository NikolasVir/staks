import { ChangeDetectionStrategy, Component, inject, input, output } from '@angular/core';
import { RouterLink, RouterLinkActive } from '@angular/router';
import { MatRippleModule } from '@angular/material/core';
import { MatTooltipModule } from '@angular/material/tooltip';
import { WorkspaceStore } from '../../../core/data/workspace-store';
import { WikiTreeFolder } from '../../../core/models/workspace.model';

@Component({
  selector: 'app-wiki-tree',
  imports: [RouterLink, RouterLinkActive, MatRippleModule, MatTooltipModule, WikiTree],
  templateUrl: './wiki-tree.html',
  styleUrl: './wiki-tree.scss',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class WikiTree {
  protected readonly store = inject(WorkspaceStore);

  readonly folders = input.required<WikiTreeFolder[]>();
  readonly pageSelected = output<void>();
  readonly createInCategory = output<string[]>();

  protected onAddClick(path: string[], event: Event): void {
    event.stopPropagation();
    event.preventDefault();
    this.createInCategory.emit(path);
  }
}
