import { useCallback, useEffect, useMemo, useState } from 'react';
import { api, describeError } from '../api';
import { baseName, formatBytes } from '../utils';
import { Icon } from '../components/Icon';
import { Button, IconButton, useConfirm, useToast } from '../components/ui';
import type { TrashItem } from '../types';

function formatDate(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  return d.toLocaleString('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' });
}

function expireLabel(expireAt: string): string {
  const ms = new Date(expireAt).getTime() - Date.now();
  if (!Number.isFinite(ms)) return '';
  if (ms <= 0) return '已过期，等待清理';
  const days = Math.floor(ms / 86_400_000);
  const hours = Math.floor((ms % 86_400_000) / 3_600_000);
  return days > 0 ? `剩余 ${days} 天 ${hours} 小时` : `剩余 ${hours} 小时`;
}

/** Recycle bin: deleted resources are kept for MB_TRASH_TTL_DAYS before purge. */
export function TrashPage() {
  const [items, setItems] = useState<TrashItem[]>([]);
  const [ttlDays, setTtlDays] = useState(7);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [query, setQuery] = useState('');
  const [busy, setBusy] = useState('');
  const toast = useToast();
  const [confirm, confirmNode] = useConfirm();

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.trash();
      setItems(res.items);
      setTtlDays(res.ttlDays);
      setError('');
    } catch (e) {
      setError(describeError(e));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const visible = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return items;
    return items.filter((it) => it.name.toLowerCase().includes(q) || it.path.toLowerCase().includes(q));
  }, [items, query]);

  const restore = async (item: TrashItem) => {
    setBusy(item.id);
    try {
      await api.trashRestore(item.id);
      toast('已恢复到原位置', 'success');
      await load();
    } catch (e) {
      toast(describeError(e), 'error');
    } finally {
      setBusy('');
    }
  };

  const purge = async (item: TrashItem) => {
    const ok = await confirm({ title: '彻底删除', danger: true, confirmText: '彻底删除', message: `确定要永久删除「${item.name}」吗？此操作无法撤销。` });
    if (!ok) return;
    setBusy(item.id);
    try {
      await api.trashPurge(item.id);
      toast('已彻底删除', 'success');
      await load();
    } catch (e) {
      toast(describeError(e), 'error');
    } finally {
      setBusy('');
    }
  };

  const empty = async () => {
    if (items.length === 0) return;
    const ok = await confirm({
      title: '清空回收站',
      danger: true,
      confirmText: '清空',
      message: `将永久删除回收站里的 ${items.length} 项资源，此操作无法撤销。`,
    });
    if (!ok) return;
    try {
      const res = await api.trashEmpty();
      toast(`已清空，删除 ${res.removed} 项`, 'success');
      await load();
    } catch (e) {
      toast(describeError(e), 'error');
    }
  };

  return (
    <div className="library-page">
      <header className="page-head">
        <div>
          <h1>回收站</h1>
          <p className="muted small">
            删除的资源先进入这里，默认保留 {ttlDays} 天后自动清理 · 共 {items.length} 项
          </p>
        </div>
      </header>

      {error && (
        <div className="alert alert-error" role="alert">
          <Icon name="alert" size={16} /><span>{error}</span>
        </div>
      )}

      <div className="library-toolbar">
        <Button variant="ghost" icon="refresh" onClick={() => void load()}>刷新</Button>
        <Button variant="danger" icon="trash" onClick={() => void empty()} disabled={items.length === 0}>清空回收站</Button>
        <input className="input" placeholder="搜索回收站…" value={query} onChange={(e) => setQuery(e.target.value)} aria-label="搜索回收站" />
      </div>

      {loading && items.length === 0 ? (
        <div className="empty">正在加载…</div>
      ) : visible.length === 0 ? (
        <div className="empty"><Icon name="trash" size={30} /><div>{items.length === 0 ? '回收站是空的' : '没有匹配的资源'}</div></div>
      ) : (
        <ul className="library-grid" data-testid="trash-grid">
          {visible.map((it) => (
            <li key={it.id} className="library-card">
              <div className="library-icon"><Icon name={it.isDir ? 'folder' : 'file'} size={22} /></div>
              <div className="grow library-meta">
                <div className="file-path" title={it.path}>{baseName(it.name)}</div>
                <div className="muted small ellipsis" title={it.path}>{it.path}</div>
                <div className="muted small num">{formatBytes(it.size)} · {formatDate(it.deletedAt)}</div>
                <div className="muted small">{expireLabel(it.expireAt)}</div>
              </div>
              <div className="library-actions">
                <Button size="sm" variant="primary" icon="refresh" disabled={busy === it.id} onClick={() => void restore(it)}>恢复</Button>
                <IconButton icon="trash" label="彻底删除" disabled={busy === it.id} onClick={() => void purge(it)} />
              </div>
            </li>
          ))}
        </ul>
      )}
      {confirmNode}
    </div>
  );
}
