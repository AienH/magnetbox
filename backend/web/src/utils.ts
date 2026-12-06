import type { FileInfo, Status, Task } from './types';

export function formatBytes(n: number, digits = 1): string {
  if (!Number.isFinite(n) || n < 0) return '—';
  if (n === 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];
  const i = Math.min(Math.floor(Math.log(n) / Math.log(1024)), units.length - 1);
  const v = n / 1024 ** i;
  return `${v >= 100 || i === 0 ? v.toFixed(0) : v.toFixed(digits)} ${units[i]}`;
}

export function formatSpeed(bytesPerSecond: number): string {
  if (!bytesPerSecond || bytesPerSecond <= 0) return '0 KB/s';
  return `${formatBytes(bytesPerSecond)}/s`;
}

export function formatEta(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) return '—';
  if (seconds < 1) return '即将完成';
  const s = Math.round(seconds);
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const sec = s % 60;
  if (h > 0) return `${h}小时${m}分`;
  if (m > 0) return `${m}分${sec}秒`;
  return `${sec}秒`;
}

export function formatDuration(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) seconds = 0;
  const s = Math.floor(seconds);
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const sec = s % 60;
  const mm = String(m).padStart(2, '0');
  const ss = String(sec).padStart(2, '0');
  return h > 0 ? `${h}:${mm}:${ss}` : `${m}:${ss}`;
}

export function formatTime(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '—';
  const now = new Date();
  const sameDay = d.toDateString() === now.toDateString();
  const hm = `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
  return sameDay ? hm : `${d.getMonth() + 1}/${d.getDate()} ${hm}`;
}

export const statusLabels: Record<Status, string> = {
  resolving: '获取信息',
  downloading: '下载中',
  paused: '已暂停',
  seeding: '做种中',
  completed: '已完成',
  failed: '失败',
};

export const filterLabels: Record<string, string> = {
  all: '全部任务',
  downloading: '正在下载',
  seeding: '正在做种',
  completed: '已完成',
  paused: '已暂停',
  failed: '失败',
};

export function matchesFilter(task: Task, filter: string): boolean {
  switch (filter) {
    case 'downloading':
      return task.status === 'downloading' || task.status === 'resolving';
    case 'seeding':
      return task.status === 'seeding';
    case 'completed':
      return task.status === 'completed';
    case 'paused':
      return task.status === 'paused';
    case 'failed':
      return task.status === 'failed';
    default:
      return true;
  }
}

export function baseName(path: string): string {
  const parts = path.replace(/\\/g, '/').split('/');
  return parts[parts.length - 1] || path;
}

export function isPlayable(f: FileInfo): boolean {
  return f.media === 'video' || f.media === 'audio';
}

export function parseRateInput(input: string): number | null {
  const s = input.trim().toLowerCase();
  if (!s || s === '0') return 0;
  const m = /^(\d+(?:\.\d+)?)\s*(b\/s|kb\/s|mb\/s|gb\/s|kb|mb|gb|k|m|g|kbps|mbps|gbps)?$/.exec(s);
  if (!m) return null;
  const n = parseFloat(m[1]);
  const mult: Record<string, number> = {
    'b/s': 1,
    'kb/s': 1024,
    'mb/s': 1024 ** 2,
    'gb/s': 1024 ** 3,
    kb: 1024,
    mb: 1024 ** 2,
    gb: 1024 ** 3,
    k: 1024,
    m: 1024 ** 2,
    g: 1024 ** 3,
    kbps: 125,
    mbps: 125_000,
    gbps: 125_000_000,
  };
  return Math.round(n * (mult[m[2] ?? ''] ?? 1));
}

export function rateToInput(bytesPerSecond: number): string {
  if (!bytesPerSecond) return '';
  if (bytesPerSecond >= 1024 ** 2 && bytesPerSecond % 1024 ** 2 === 0) return `${bytesPerSecond / 1024 ** 2} MB/s`;
  if (bytesPerSecond >= 1024 && bytesPerSecond % 1024 === 0) return `${bytesPerSecond / 1024} KB/s`;
  return `${bytesPerSecond} B/s`;
}

export function errorText(task: Task): string {
  return task.error ?? '';
}

/**
 * Copies text in HTTPS and plain-HTTP contexts alike.
 * navigator.clipboard is unavailable on insecure origins, so fall back to a
 * hidden textarea + document.execCommand('copy'), then to window.prompt.
 */
export async function copyText(text: string): Promise<'clipboard' | 'exec' | 'prompt'> {
  if (navigator.clipboard?.writeText && window.isSecureContext) {
    try {
      await navigator.clipboard.writeText(text);
      return 'clipboard';
    } catch {
      /* fall through to the legacy path */
    }
  }
  const ta = document.createElement('textarea');
  ta.value = text;
  ta.setAttribute('readonly', '');
  ta.style.position = 'fixed';
  ta.style.top = '-1000px';
  ta.style.opacity = '0';
  document.body.appendChild(ta);
  try {
    ta.select();
    ta.setSelectionRange(0, text.length);
    const ok = document.execCommand('copy');
    return ok ? 'exec' : 'prompt';
  } catch {
    return 'prompt';
  } finally {
    document.body.removeChild(ta);
  }
}
