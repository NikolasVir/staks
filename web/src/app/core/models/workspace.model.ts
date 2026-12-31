export type TicketStatus = 'backlog' | 'in_progress' | 'blocked' | 'done';

export interface WikiHeading {
  depth: 2 | 3;
  text: string;
  id: string;
}

export interface WikiPage {
  id: string;
  categoryPath: string[];
  title: string;
  content: string;
  updatedAt: string;
  updatedBy: string;
}

export interface WikiTreeFolder {
  key: string;
  name: string;
  path: string[];
  depth: number;
  folders: WikiTreeFolder[];
  pages: WikiPage[];
}

export interface TicketComment {
  id: number;
  author: string;
  body: string;
  createdAt: string;
}

export interface Ticket {
  id: string;
  title: string;
  status: TicketStatus;
  position: number;
  description: string;
  needsHuman: boolean;
  author: string;
  updatedAt: string;
  completedAt: string | null;
  comments: TicketComment[];
}

export const DONE_RETENTION_MS = 7 * 24 * 60 * 60 * 1000;

export function isTicketArchived(ticket: Ticket, nowMs = Date.now()): boolean {
  if (ticket.status !== 'done') return false;
  const ts = ticket.completedAt ?? ticket.updatedAt;
  const ms = Date.parse(ts);
  return !Number.isNaN(ms) && nowMs - ms > DONE_RETENTION_MS;
}

export interface SearchHit {
  kind: 'wiki' | 'ticket';
  id: string;
  title: string;
  meta: string;
}

export interface AuthStatus {
  setupRequired: boolean;
  authenticated: boolean;
  user?: string;
  serverName?: string;
}

export interface ServerSettings {
  serverName: string;
}

export interface APIKey {
  id: number;
  name: string;
  prefix: string;
  createdAt: string;
  lastUsedAt: string | null;
}

export interface APIKeyCreated extends APIKey {
  key: string;
}

export interface Attachment {
  id: string;
  filename: string;
  mimeType: string;
  sizeBytes: number;
  sha256: string;
  description: string;
  uploadedBy: string;
  createdAt: string;
  updatedAt: string;
  url: string;
  markdown: string;
}

export function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  const units = ['KB', 'MB', 'GB'];
  let val = bytes / 1024;
  let i = 0;
  while (val >= 1024 && i < units.length - 1) {
    val /= 1024;
    i++;
  }
  return `${val < 10 ? val.toFixed(1) : Math.round(val)} ${units[i]}`;
}

export function isPreviewableImage(mimeType: string): boolean {
  return ['image/png', 'image/jpeg', 'image/webp', 'image/gif', 'image/avif'].includes(
    mimeType.toLowerCase()
  );
}

export function isPreviewableText(mimeType: string): boolean {
  const mt = mimeType.toLowerCase();
  return (
    mt.startsWith('text/') ||
    mt === 'application/json' ||
    mt === 'application/yaml' ||
    mt === 'application/toml' ||
    mt === 'application/xml' ||
    mt === 'image/svg+xml'
  );
}

export interface StatusMeta {
  key: TicketStatus;
  label: string;
  colorVar: string;
}

export const STATUS_LIST: readonly StatusMeta[] = [
  { key: 'backlog', label: 'Backlog', colorVar: 'var(--st-backlog)' },
  { key: 'in_progress', label: 'In Progress', colorVar: 'var(--st-progress)' },
  { key: 'blocked', label: 'Blocked', colorVar: 'var(--st-blocked)' },
  { key: 'done', label: 'Done', colorVar: 'var(--st-done)' },
];

export const STATUS_MAP: Record<TicketStatus, StatusMeta> = {
  backlog: STATUS_LIST[0],
  in_progress: STATUS_LIST[1],
  blocked: STATUS_LIST[2],
  done: STATUS_LIST[3],
};
