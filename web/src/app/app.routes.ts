import { Routes } from '@angular/router';

export const routes: Routes = [
  { path: '', pathMatch: 'full', redirectTo: 'board' },
  {
    path: 'board',
    loadComponent: () => import('./features/board/board').then((m) => m.Board),
  },
  {
    path: 'tickets/:id',
    loadComponent: () => import('./features/ticket/ticket').then((m) => m.TicketView),
  },
  {
    path: 'history',
    loadComponent: () => import('./features/history/history').then((m) => m.History),
  },
  {
    path: 'files',
    loadComponent: () => import('./features/files/files').then((m) => m.Files),
  },
  {
    path: 'wiki',
    loadComponent: () => import('./features/wiki/wiki').then((m) => m.Wiki),
  },
  {
    path: 'wiki/:slug',
    loadComponent: () => import('./features/wiki/wiki').then((m) => m.Wiki),
  },
  { path: '**', redirectTo: 'board' },
];
