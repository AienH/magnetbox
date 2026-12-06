/**
 * Module-level upload queue.
 *
 * XHRs are owned here, not inside any React component. That means navigating
 * away from UploadPage never cancels an in-progress upload. Components
 * subscribe to the store via `subscribeUploads` and read the current snapshot
 * via `getUploads`.
 */
import type { LibraryItem } from './types';

export type UploadStatus = 'pending' | 'uploading' | 'done' | 'error';

export interface UploadSlot {
  id: string;
  file: File;
  folder: string;
  status: UploadStatus;
  percent: number;
  result?: LibraryItem;
  error?: string;
}

type Listener = () => void;

let slots: UploadSlot[] = [];
const listeners = new Set<Listener>();

function notify() {
  for (const l of listeners) l();
}

export function getUploads(): UploadSlot[] {
  return slots;
}

export function subscribeUploads(l: Listener): () => void {
  listeners.add(l);
  return () => listeners.delete(l);
}

/** Enqueue files for upload. Returns immediately; uploads run sequentially in the background. */
export function enqueueUploads(files: File[], folder: string): void {
  const newSlots: UploadSlot[] = files.map((file) => ({
    id: `${Date.now()}-${Math.random().toString(36).slice(2)}-${file.name}`,
    file,
    folder,
    status: 'pending' as UploadStatus,
    percent: 0,
  }));
  slots = [...slots, ...newSlots];
  notify();
  // Kick off the queue (no-op if already running).
  void drainQueue();
}

/** Remove completed/failed slots from the visible list. */
export function clearFinishedUploads(): void {
  slots = slots.filter((s) => s.status === 'uploading' || s.status === 'pending');
  notify();
}

let draining = false;

async function drainQueue(): Promise<void> {
  if (draining) return;
  draining = true;
  try {
    for (;;) {
      const next = slots.find((s) => s.status === 'pending');
      if (!next) break;
      await runUpload(next);
    }
  } finally {
    draining = false;
  }
}

function runUpload(slot: UploadSlot): Promise<void> {
  return new Promise<void>((resolve) => {
    slot.status = 'uploading';
    slot.percent = 0;
    notify();

    const form = new FormData();
    form.append('folder', slot.folder);
    form.append('file', slot.file, slot.file.name);

    const xhr = new XMLHttpRequest();
    xhr.open('POST', '/api/upload');
    xhr.withCredentials = true;
    xhr.setRequestHeader('X-Requested-With', 'magnetbox');

    xhr.upload.onprogress = (e) => {
      if (e.lengthComputable) {
        slot.percent = Math.round((e.loaded / e.total) * 100);
        notify();
      }
    };

    xhr.onload = () => {
      if (xhr.status >= 200 && xhr.status < 300) {
        try {
          slot.result = JSON.parse(xhr.responseText) as LibraryItem;
          slot.status = 'done';
          slot.percent = 100;
        } catch {
          slot.status = 'error';
          slot.error = '服务器返回的数据无效';
        }
      } else {
        let message = `上传失败（HTTP ${xhr.status}）`;
        try {
          const data = JSON.parse(xhr.responseText) as { error?: { message?: string } };
          if (data?.error?.message) message = data.error.message;
        } catch { /* keep generic */ }
        slot.status = 'error';
        slot.error = message;
      }
      notify();
      resolve();
    };

    xhr.onerror = () => {
      slot.status = 'error';
      slot.error = '无法连接到服务器，请检查网络或服务是否在运行';
      notify();
      resolve();
    };

    xhr.send(form);
  });
}
