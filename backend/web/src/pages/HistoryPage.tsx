import { useCallback, useEffect, useMemo, useState } from 'react';
import { api, describeError } from '../api';
import { copyText, formatBytes } from '../utils';
import { Icon } from '../components/Icon';
import { Button, IconButton, useConfirm, useToast } from '../components/ui';
import type { HistoryItem } from '../types';

const kindLabels: Record<HistoryItem['kind'], string> = {
  bt: '种子',
  http: '直链',
  upload: '上传',
};

function formatDate(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  return d.toLocaleString('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' });
}

/** Download history: links and names of everything that has finished. */
export function HistoryPage() {
  const [items, setItems] = useState<HistoryItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [query, setQuery] = useState('');
  const [busy, setBusy] = useState<number | null>(null);
  const toast = useToast();
  const [confirm, confirmNode] = useConfirm();

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.history();
      setItems(res.items);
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
    return items.filter((it) => it.name.toLowerCase().includes(q) || it.uri.toLowerCase().includes(q) || (it.infoHash ?? '').toLowerCase().includes(q));
  }, [items, query]);

  const copy = async (text: string) => {
    const method = await copyText(text);
    if (method === 'prompt') window.prompt('请手动复制下面的链接：', text);
    else toast('链接已复制', 'success');
  };

  const redownload = async (item: HistoryItem) => {
    if (!item.uri) return;
    setBusy(item.id);
    try {
      await api.addTask({ uri: item.uri });
      toast('已重新添加到下载队列', 'success');
    } catch (e) {
      toast(describeError(e), 'error');
    } finally {
      setBusy(null);
    }
  };

  const remove = async (item: HistoryItem) => {
    const ok = await confirm({ title: '删除记录', message: `删除「${item.name}」的历史记录？不会删除磁盘上的文件。` });
    if (!ok) return;
    try {
      await api.historyDelete(item.id);
      await load();
    } catch (e) {
      toast(describeError(e), 'error');
    }
  };

  const clear = async () => {
    if (items.length === 0) return;
    const ok = await confirm({ title: '清空历史', danger: true, confirmText: '清空', message: `将清空全部 ${items.length} 条下载历史，不会删除文件。` });
    if (!ok) return;
    try {
      await api.historyClear();
      toast('历史已清空', 'success');
      await load();
    } catch (e) {
      toast(describeError(e), 'error');
    }
  };

  return (
    <div className="library-page">
      <header className="page-head">
        <div>
          <h1>历史下载</h1>
          <p className="muted small">记录已完成任务的名称与下载链接，可一键复制或重新下载 · 共 {items.length} 条</p>
        </div>
      </header>

      {error && (
        <div className="alert alert-error" role="alert"><Icon name="alert" size={16} /><span>{error}</span></div>
      )}

      <div className="library-toolbar">
        <Button variant="ghost" icon="refresh" onClick={() => void load()}>刷新</Button>
        <Button variant="danger" icon="trash" onClick={() => void clear()} disabled={items.length === 0}>清空历史</Button>
        <input className="input" placeholder="搜索名称、链接或哈希…" value={query} onChange={(e) => setQuery(e.target.value)} aria-label="搜索历史下载" />
      </div>

      {loading && items.length === 0 ? (
        <div className="empty">正在加载…</div>
      ) : visible.length === 0 ? (
        <div className="empty"><Icon name="rewind" size={30} /><div>{items.length === 0 ? '还没有下载历史' : '没有匹配的记录'}</div></div>
      ) : (
        <ul className="library-grid" data-testid="history-grid">
          {visible.map((it) => (
            <li key={it.id} className="library-card">
              <div className="library-icon"><Icon name={it.kind === 'upload' ? 'upload' : 'download'} size={22} /></div>
              <div className="grow library-meta">
                <div className="file-path" title={it.name}>{it.name}</div>
                <div className="muted small ellipsis" title={it.uri || it.name}>{it.uri || '本地上传（无下载链接）'}</div>
                <div className="muted small num">
                  <span className="badge">{kindLabels[it.kind]}</span>
                  {' '}{formatBytes(it.totalSize)} · {formatDate(it.finishedAt)}
                </div>
              </div>
              <div className="library-actions">
                {it.uri && (
                  <>
                    <IconButton icon="copy" label="复制下载链接" onClick={() => void copy(it.uri)} />
                    <Button size="sm" variant="primary" icon="download" disabled={busy === it.id} onClick={() => void redownload(it)}>重新下载</Button>
                  </>
                )}
                <IconButton icon="close" label="删除记录" onClick={() => void remove(it)} />
              </div>
            </li>
          ))}
        </ul>
      )}
      {confirmNode}
    </div>
  );
}
