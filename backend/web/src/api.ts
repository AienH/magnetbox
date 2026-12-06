// Typed fetch wrapper: same-origin cookies, uniform error mapping, and bounded retries.
// Rules: 4xx is never retried, 5xx and network failures are retried (GET only, at most 3 times),
// a failing fetch surfaces as an "offline" error so the UI can show a banner instead of crashing.
import type {
  FileLinks,
  HlsSession,
  HistoryItem,
  LibraryItem,
  Limits,
  Me,
  MediaResponse,
  SambaStatus,
  SystemInfo,
  Task,
  TrashItem,
} from './types';

const RETRY_DELAYS_MS = [500, 1000, 2000];
export const UNAUTHORIZED_EVENT = 'magnetbox:unauthorized';

export class ApiError extends Error {
  code: string;
  status: number;
  requestId?: string;
  offline: boolean;

  constructor(message: string, opts: { code?: string; status?: number; requestId?: string; offline?: boolean }) {
    super(message);
    this.name = 'ApiError';
    this.code = opts.code ?? 'unknown';
    this.status = opts.status ?? 0;
    this.requestId = opts.requestId;
    this.offline = opts.offline ?? false;
  }
}

const friendlyMessages: Record<string, string> = {
  unauthenticated: '登录已失效，请重新登录',
  session_expired: '登录已过期，请重新登录',
  bad_credentials: '用户名或密码错误',
  too_many_attempts: '尝试次数过多，请稍后再试',
};

interface RequestOptions {
  signal?: AbortSignal;
  headers?: Record<string, string>;
}

async function request<T>(method: string, path: string, body?: unknown, opts: RequestOptions = {}): Promise<T> {
  const isGet = method === 'GET';
  let attempt = 0;
  for (;;) {
    try {
      return await once<T>(method, path, body, opts);
    } catch (err) {
      const e = err as ApiError;
      const retryable = isGet && (e.offline || e.status >= 500) && attempt < RETRY_DELAYS_MS.length;
      if (!retryable) throw e;
      await sleep(RETRY_DELAYS_MS[attempt], opts.signal);
      attempt += 1;
    }
  }
}

async function once<T>(method: string, path: string, body: unknown, opts: RequestOptions): Promise<T> {
  const headers: Record<string, string> = { 'X-Requested-With': 'magnetbox', ...opts.headers };
  let payload: BodyInit | undefined;
  if (body instanceof FormData) {
    payload = body; // the browser sets the multipart boundary
  } else if (body !== undefined) {
    headers['Content-Type'] = 'application/json';
    payload = JSON.stringify(body);
  }
  let res: Response;
  try {
    res = await fetch(path, { method, credentials: 'same-origin', headers, body: payload, signal: opts.signal });
  } catch (err) {
    if ((err as Error).name === 'AbortError') throw err;
    throw new ApiError('无法连接到服务器，请检查网络或服务是否在运行', { code: 'offline', offline: true });
  }
  if (res.status === 401) {
    window.dispatchEvent(new Event(UNAUTHORIZED_EVENT));
  }
  if (!res.ok) {
    let code = `http_${res.status}`;
    let message = `请求失败（HTTP ${res.status}）`;
    let requestId: string | undefined;
    try {
      const data = (await res.json()) as { error?: { code?: string; message?: string; requestId?: string } };
      if (data?.error) {
        code = data.error.code ?? code;
        message = data.error.message ?? message;
        requestId = data.error.requestId;
      }
    } catch {
      /* non-JSON error body: keep the generic message */
    }
    throw new ApiError(friendlyMessages[code] ?? message, { code, status: res.status, requestId });
  }
  if (res.status === 204) return undefined as T;
  return (await res.json()) as T;
}

const sleep = (ms: number, signal?: AbortSignal) =>
  new Promise<void>((resolve, reject) => {
    const t = window.setTimeout(resolve, ms);
    signal?.addEventListener('abort', () => {
      window.clearTimeout(t);
      reject(new DOMException('Aborted', 'AbortError'));
    });
  });

export const api = {
  me: () => request<Me>('GET', '/api/auth/me'),
  login: (username: string, password: string) =>
    request<{ username: string; expiresIn: number }>('POST', '/api/auth/login', { username, password }),
  logout: () => request<void>('POST', '/api/auth/logout'),

  listTasks: (signal?: AbortSignal) => request<{ tasks: Task[] }>('GET', '/api/tasks', undefined, { signal }),
  getTask: (id: string) => request<{ task: Task }>('GET', `/api/tasks/${id}`),
  addTask: (body: {
    uri: string;
    folder?: string;
    select?: number[];
    paused?: boolean;
    headers?: Record<string, string>;
  }) => request<{ task: Task }>('POST', '/api/tasks', body),
  addTorrentFile: (file: File, folder: string, paused: boolean) => {
    const form = new FormData();
    form.append('torrent', file, file.name);
    if (folder) form.append('folder', folder);
    if (paused) form.append('paused', 'true');
    return request<{ task: Task }>('POST', '/api/tasks', form);
  },
  pause: (id: string) => request<{ task: Task }>('POST', `/api/tasks/${id}/pause`),
  resume: (id: string) => request<{ task: Task }>('POST', `/api/tasks/${id}/resume`),
  remove: (id: string, files: boolean) => request<void>('DELETE', `/api/tasks/${id}${files ? '?files=true' : ''}`),
  selectFiles: (id: string, select: number[]) =>
    request<{ task: Task }>('PUT', `/api/tasks/${id}/files`, { select }),

  media: (taskId: string, fileIndex: number, signal?: AbortSignal) =>
    request<MediaResponse>('GET', `/api/tasks/${taskId}/files/${fileIndex}/media`, undefined, { signal }),

  taskFileLinks: (taskId: string, fileIndex: number) =>
    request<FileLinks>('GET', `/api/tasks/${taskId}/files/${fileIndex}/links`),
  openHls: (taskId: string, fileIndex: number, startTime: number) =>
    request<HlsSession>('POST', `/api/tasks/${taskId}/files/${fileIndex}/hls`, { startTime }),
  pingSession: (sessionId: string) => request<{ status: string }>('POST', `/api/stream/${sessionId}/ping`),
  closeSession: (sessionId: string) => request<void>('DELETE', `/api/stream/${sessionId}`),

  // Library-path-based playback: no task required.
  libraryMedia: (path: string, signal?: AbortSignal) =>
    request<MediaResponse>('GET', `/api/library/media?path=${encodeURIComponent(path)}`, undefined, { signal }),
  openLibraryHls: (path: string, startTime: number) =>
    request<HlsSession>('POST', '/api/library/hls', { path, startTime }),
  libraryRawUrl: (path: string) => `/api/library/raw?path=${encodeURIComponent(path)}`,

  library: () => request<{ items: LibraryItem[]; root: string }>('GET', '/api/library'),

  // Recycle bin.
  trash: () => request<{ items: TrashItem[]; ttlDays: number }>('GET', '/api/trash'),
  trashDelete: (path: string) => request<TrashItem>('DELETE', `/api/trash/entry?path=${encodeURIComponent(path)}`),
  trashRestore: (id: string) => request<{ path: string }>('POST', `/api/trash/${encodeURIComponent(id)}/restore`),
  trashPurge: (id: string) => request<void>('DELETE', `/api/trash/${encodeURIComponent(id)}`),
  trashEmpty: () => request<{ removed: number }>('POST', '/api/trash/empty'),

  // Download history.
  history: (limit = 500) => request<{ items: HistoryItem[] }>('GET', `/api/history?limit=${limit}`),
  historyDelete: (id: number) => request<void>('DELETE', `/api/history/${id}`),
  historyClear: () => request<void>('DELETE', '/api/history'),

  // Folder & file management.
  folders: () => request<{ folders: string[] }>('GET', '/api/fs/folders'),
  mkdir: (path: string) => request<{ path: string }>('POST', '/api/fs/mkdir', { path }),
  move: (from: string, to: string) => request<{ path: string }>('POST', '/api/fs/move', { from, to }),
  links: (path: string, share?: string) =>
    request<FileLinks>('GET', `/api/fs/links?path=${encodeURIComponent(path)}${share ? `&share=${encodeURIComponent(share)}` : ''}`),
  strmUrl: (path: string) => `/api/fs/strm?path=${encodeURIComponent(path)}`,

  // Samba share import (server-side copy, no network transfer).
  smbBrowse: (path: string) =>
    request<{ path: string; items: { name: string; isDir: boolean; size: number; modifiedAt: string }[] }>(
      'GET', `/api/smb/browse?path=${encodeURIComponent(path)}`
    ),
  smbImport: (files: string[], folder: string) =>
    request<{
      imported: { src: string; dst: string; size: number }[];
      errors: { src: string; error: string }[];
    }>('POST', '/api/smb/import', { files, folder }),

  search: (q: string, page = 0) =>
    request<{
      query: string;
      page: number;
      total: number;
      sources?: string[];
      results: {
        name: string;
        infoHash?: string;
        magnet?: string;
        size?: string;
        seeders?: number;
        leechers?: number;
        files?: number;
        age?: string;
        source?: string;
        detailUrl?: string;
      }[];
    }>('GET', `/api/search?q=${encodeURIComponent(q)}&p=${page}`),

  upload: (file: File, folder: string, onProgress?: (percent: number) => void) => {
    const form = new FormData();
    form.append('folder', folder);
    form.append('file', file, file.name);
    return new Promise<LibraryItem>((resolve, reject) => {
      const xhr = new XMLHttpRequest();
      xhr.open('POST', '/api/upload');
      xhr.withCredentials = true;
      xhr.setRequestHeader('X-Requested-With', 'magnetbox');
      xhr.upload.onprogress = (e) => {
        if (e.lengthComputable && onProgress) onProgress(Math.round((e.loaded / e.total) * 100));
      };
      xhr.onload = () => {
        if (xhr.status >= 200 && xhr.status < 300) {
          try {
            resolve(JSON.parse(xhr.responseText) as LibraryItem);
          } catch {
            reject(new ApiError('服务器返回的数据无效', { status: xhr.status }));
          }
        } else {
          let code = `http_${xhr.status}`;
          let message = `上传失败（HTTP ${xhr.status}）`;
          try {
            const data = JSON.parse(xhr.responseText) as { error?: { code?: string; message?: string } };
            if (data?.error) {
              code = data.error.code ?? code;
              message = data.error.message ?? message;
            }
          } catch {
            /* keep generic message */
          }
          if (xhr.status === 401) window.dispatchEvent(new Event(UNAUTHORIZED_EVENT));
          reject(new ApiError(friendlyMessages[code] ?? message, { code, status: xhr.status }));
        }
      };
      xhr.onerror = () => reject(new ApiError('无法连接到服务器，请检查网络或服务是否在运行', { code: 'offline', offline: true }));
      xhr.send(form);
    });
  },
  sambaStatus: () => request<SambaStatus>('GET', '/api/samba/shares'),
  sambaLink: (path: string) => request<FileLinks>('GET', `/api/samba/link?path=${encodeURIComponent(path)}`),
  webdavPing: () => request<{ enabled: boolean; url: string }>('GET', '/api/webdav/ping'),

  systemInfo: () => request<SystemInfo>('GET', '/api/system/info'),
  setLimits: (limits: Limits) => request<Limits>('PUT', '/api/system/limits', limits),
};

export const playlistUrl = (sessionId: string) => `/api/stream/${sessionId}/index.m3u8`;

export function describeError(err: unknown): string {
  if (err instanceof ApiError) return err.message;
  if (err instanceof Error && err.message) return err.message;
  return '发生未知错误';
}
