import { useSyncExternalStore } from 'react';
import { GetUIState, SaveUIState } from '../../wailsjs/go/main/App';
import { paneIds, removePane } from './layout';
import type { LayoutNode, TabGroup } from './layout';
import type { SSHProfile, StreamSpec, TerminalTab } from '../types';

// A workspace is a saved set of title-bar tabs with their split layouts,
// where every pane is a saved host. The last session also supports quick connections.

type QuickSSH = Pick<SSHProfile, 'name' | 'host' | 'port' | 'username' | 'authType' | 'keyPath' | 'sftpOnly'>;
export type WorkspacePane =
  | { kind: 'ssh'; profileId: string; container?: TerminalTab['container'] }
  | { kind: 'rdp'; profileId: string }
  | { kind: 'stream'; profileId: string }
  | { kind: 'quickSSH'; target: QuickSSH; container?: TerminalTab['container'] }
  | { kind: 'quickStream'; target: StreamSpec };

export interface Workspace {
  id: string;
  name: string;
  /** Layout trees; their pane ids are keys of `panes`. */
  groups: { root: LayoutNode; focus: string }[];
  panes: Record<string, WorkspacePane>;
  /** Index of the tab that was visible. */
  active: number;
}

function paneOf(tab: TerminalTab | undefined, saved: Set<string>, session: boolean): WorkspacePane | null {
  if (!tab) return null;
  if (tab.rdp && saved.has(tab.rdp.id)) return { kind: 'rdp', profileId: tab.rdp.id };
  if (tab.stream?.id && saved.has(tab.stream.id)) return { kind: 'stream', profileId: tab.stream.id };
  if (tab.profile && saved.has(tab.profile.id)) {
    return { kind: 'ssh', profileId: tab.profile.id, container: session ? tab.container : undefined };
  }
  // Never turn a deleted host into a quick connection. Whitelist SSH fields:
  // the live profile can contain passwords, proxy credentials and commands.
  if (session && tab.profile && !tab.profile.id) {
    const { name, host, port, username, authType, keyPath, sftpOnly } = tab.profile;
    return { kind: 'quickSSH', target: { name, host, port, username, authType, keyPath, sftpOnly }, container: tab.container };
  }
  if (session && tab.stream && !tab.stream.id) return { kind: 'quickStream', target: tab.stream };
  return null;
}

/**
 * Captures the open tabs (or only `groupIds`). Null if nothing is left.
 */
export function snapshot(
  name: string,
  groups: TabGroup[],
  tabs: TerminalTab[],
  activeTabId: string | null,
  saved: Set<string>,
  { groupIds, session = false }: { groupIds?: string[]; session?: boolean } = {}
): Workspace | null {
  const panes: Record<string, WorkspacePane> = {};
  const out: Workspace['groups'] = [];
  let active = 0;
  for (const g of groups) {
    if (groupIds && !groupIds.includes(g.id)) continue;
    let root: LayoutNode | null = g.root;
    for (const id of paneIds(g.root)) {
      const p = paneOf(tabs.find((t) => t.id === id), saved, session);
      if (p) panes[id] = p;
      else if (root) root = removePane(root, id);
    }
    if (!root) continue;
    if (activeTabId && paneIds(root).includes(activeTabId)) active = out.length;
    const focus = paneIds(root).includes(g.focus) ? g.focus : paneIds(root)[0];
    out.push({ root, focus });
  }
  if (out.length === 0) return null;
  return { id: session ? 'session' : crypto.randomUUID(), name, groups: out, panes, active };
}

/** Skip unavailable hosts and give every pane and split a fresh id. */
export function instantiate(ws: Workspace, resolve: (p: WorkspacePane, id: string) => TerminalTab | undefined) {
  const ids = new Map<string, string>();
  const tabs: TerminalTab[] = [];
  const walk = (n: LayoutNode): LayoutNode | null => {
    if (n.kind === 'pane') {
      const pane = ws.panes[n.id];
      const id = crypto.randomUUID();
      const tab = pane && resolve(pane, id);
      if (!tab) return null;
      ids.set(n.id, id);
      tabs.push(tab);
      return { kind: 'pane', id };
    }
    const children: LayoutNode[] = [];
    const sizes: number[] = [];
    n.children.forEach((c, i) => {
      const m = walk(c);
      if (m) {
        children.push(m);
        sizes.push(n.sizes[i] ?? 1 / n.children.length);
      }
    });
    if (children.length === 0) return null;
    if (children.length === 1) return children[0];
    const sum = sizes.reduce((a, b) => a + b, 0) || 1;
    return { kind: 'split', id: crypto.randomUUID(), dir: n.dir, children, sizes: sizes.map((x) => x / sum) };
  };
  const groups: TabGroup[] = [];
  let active: string | null = null;
  ws.groups.forEach((g, i) => {
    const root = walk(g.root);
    if (!root) return;
    const focus = ids.get(g.focus) ?? paneIds(root)[0];
    groups.push({ id: crypto.randomUUID(), root, focus });
    if (i === ws.active || active === null) active = focus;
  });
  return { groups, tabs, active };
}

function validLayout(n: LayoutNode): boolean {
  if (typeof n?.id !== 'string') return false;
  return n.kind === 'pane' || (n.kind === 'split' && Array.isArray(n.children) &&
    Array.isArray(n.sizes) && n.sizes.every(Number.isFinite) && n.children.every(validLayout));
}

function isWorkspace(x: unknown): x is Workspace {
  const w = x as Workspace;
  return !!w && typeof w.name === 'string' && Array.isArray(w.groups) && w.groups.every((g) => validLayout(g?.root))
    && typeof w.panes === 'object' && w.panes !== null;
}

// --- named workspaces (shared list) ---

let list: Workspace[] = [];
const listeners = new Set<() => void>();
const emit = () => listeners.forEach((l) => l());

export async function loadWorkspaces(): Promise<Workspace[]> {
  try {
    const raw = await GetUIState('workspaces');
    const parsed: unknown = raw ? JSON.parse(raw) : [];
    list = Array.isArray(parsed) ? parsed.filter(isWorkspace) : [];
    emit();
  } catch {
    // locked or damaged: keep what we have
  }
  return list;
}

async function persist(next: Workspace[]) {
  list = next;
  emit();
  await SaveUIState('workspaces', JSON.stringify(next));
}

export function useWorkspaces(): Workspace[] {
  return useSyncExternalStore(
    (cb) => {
      listeners.add(cb);
      return () => listeners.delete(cb);
    },
    () => list
  );
}

/** Saves a workspace; one with the same name (any case) is replaced. */
export function saveWorkspace(ws: Workspace): Promise<void> {
  const same = list.find((w) => w.name.toLowerCase() === ws.name.toLowerCase());
  const item = same ? { ...ws, id: same.id } : ws;
  return persist(same ? list.map((w) => (w.id === same.id ? item : w)) : [...list, item]);
}

export function deleteWorkspace(id: string): Promise<void> {
  return persist(list.filter((w) => w.id !== id));
}

// --- the previous session ---

export async function loadLastSession(): Promise<Workspace | null> {
  try {
    const raw = await GetUIState('session');
    lastSaved = raw;
    const parsed: unknown = raw ? JSON.parse(raw) : null;
    return isWorkspace(parsed) ? parsed : null;
  } catch {
    return null;
  }
}

let lastSaved = '';
let pending: string | undefined;
let saving = false;

/** Save immediately so quitting after a tab change doesn't lose it. While a
 * write is in flight, keep only the latest layout (e.g. dragging a divider). */
export async function rememberSession(ws: Workspace | null) {
  pending = ws ? JSON.stringify(ws) : '';
  if (saving) return;
  saving = true;
  try {
    while (pending !== undefined) {
      const value: string = pending;
      pending = undefined;
      if (value === lastSaved) continue;
      try {
        await SaveUIState('session', value);
        lastSaved = value;
      } catch {
        // A lock can interrupt a write. Retry on unlock or the next change.
      }
    }
  } finally {
    saving = false;
  }
}
