// A tiny external store fed by the WebSocket snapshot feed (with HTTP polling as a fallback).
import { useEffect, useReducer } from 'react';
import { api } from './api';
import type { Stats, Task, WsMessage } from './types';

type Listener = () => void;

class Store {
  tasks: Task[] = [];
  stats: Stats | null = null;
  /** websocket is open and delivering */
  connected = false;
  /** last message age exceeded; UI should show a reconnecting hint */
  stale = true;
  /** the last HTTP request failed at the network level */
  offline = false;
  private listeners = new Set<Listener>();

  subscribe = (fn: Listener) => {
    this.listeners.add(fn);
    return () => {
      this.listeners.delete(fn);
    };
  };

  emit() {
    for (const fn of this.listeners) fn();
  }

  apply(msg: WsMessage) {
    this.tasks = msg.tasks ?? [];
    if (msg.stats) this.stats = msg.stats;
    this.stale = false;
    this.emit();
  }
}

export const store = new Store();

export function useStore(): Store {
  // getSnapshot used to return the Store instance itself. React compares snapshots by
  // identity (Object.is) and therefore skipped every re-render even though emit() fired
  // once a second — progress only moved after a full page reload. Subscribe explicitly
  // and force a render on every emit instead.
  const [, force] = useReducer((n: number) => n + 1, 0);
  useEffect(() => store.subscribe(force), []);
  return store;
}

/** Manual "refresh now": fetch a fresh snapshot regardless of the WebSocket state. */
export async function refreshNow(): Promise<void> {
  try {
    const { tasks } = await api.listTasks();
    store.apply({ type: 'tasks', tasks });
    store.offline = false;
  } catch {
    store.offline = true;
    store.stale = true;
  }
  store.emit();
}

let socket: WebSocket | null = null;
let reconnectTimer = 0;
let attempts = 0;
let pollTimer = 0;
let staleTimer = 0;
let started = false;

function wsUrl() {
  const proto = location.protocol === 'https:' ? 'wss' : 'ws';
  return `${proto}://${location.host}/api/ws`;
}

function markConnected() {
  attempts = 0;
  if (!store.connected || store.stale) {
    store.connected = true;
    store.stale = false;
    store.emit();
  }
  window.clearTimeout(staleTimer);
  staleTimer = window.setTimeout(() => {
    if (store.stale) return;
    store.stale = true;
    store.emit();
  }, 8000);
}

function scheduleReconnect() {
  socket = null;
  if (store.connected) {
    store.connected = false;
    store.emit();
  }
  window.clearTimeout(reconnectTimer);
  const delay = Math.min(30000, 1000 * 2 ** attempts) + Math.random() * 500;
  attempts += 1;
  reconnectTimer = window.setTimeout(connect, delay);
}

function connect() {
  if (socket || document.visibilityState === 'hidden') return;
  let ws: WebSocket;
  try {
    ws = new WebSocket(wsUrl());
  } catch {
    scheduleReconnect();
    return;
  }
  socket = ws;
  ws.onopen = markConnected;
  ws.onmessage = (ev) => {
    try {
      store.apply(JSON.parse(String(ev.data)) as WsMessage);
      markConnected();
    } catch {
      /* malformed frame: ignore */
    }
  };
  ws.onclose = () => {
    if (socket === ws) scheduleReconnect();
  };
  ws.onerror = () => {
    ws.close();
  };
}

// Polling keeps the list alive when the WebSocket cannot be established (some reverse proxies).
async function poll() {
  if (store.connected && !store.stale) return;
  try {
    const { tasks } = await api.listTasks();
    store.apply({ type: 'tasks', tasks });
    store.offline = false;
  } catch {
    store.offline = true;
    store.emit();
  }
}

/** Starts the live feed exactly once per page. */
export function startLiveFeed() {
  if (started) return;
  started = true;
  connect();
  poll();
  pollTimer = window.setInterval(poll, 4000);
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'visible') connect();
  });
  window.addEventListener('online', connect);
  window.addEventListener('offline', () => {
    store.offline = true;
    store.emit();
  });
}

export function stopLiveFeed() {
  started = false;
  window.clearInterval(pollTimer);
  window.clearTimeout(reconnectTimer);
  socket?.close();
  socket = null;
}
