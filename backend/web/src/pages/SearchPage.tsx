import { useRef, useState } from 'react';
import { api, describeError } from '../api';
import { Icon } from '../components/Icon';
import { Button, Spinner, useToast } from '../components/ui';
import { copyText } from '../utils';
import { useUi } from '../components/ui-context';

type SearchResult = {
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
};

export function SearchPage() {
  const [query, setQuery] = useState('');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [results, setResults] = useState<SearchResult[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(0);
  const [submitted, setSubmitted] = useState('');
  const [sources, setSources] = useState<string[]>([]);
  const inputRef = useRef<HTMLInputElement>(null);
  const toast = useToast();
  const { openNewTask } = useUi();

  const doSearch = async (q: string, p: number) => {
    if (!q.trim()) return;
    setLoading(true);
    setError('');
    try {
      const res = await api.search(q.trim(), p);
      setResults(res.results);
      setTotal(res.total);
      setPage(p);
      setSubmitted(q.trim());
      setSources(res.sources ?? []);
    } catch (e) {
      setError(describeError(e));
    } finally {
      setLoading(false);
    }
  };

  const submit = () => doSearch(query, 0);

  const copyMagnet = (r: SearchResult) => {
    const link = r.magnet ?? (r.infoHash ? `magnet:?xt=urn:btih:${r.infoHash}` : '');
    if (!link) { toast('没有磁力链接', 'error'); return; }
    void copyText(link).then(() => toast('已复制磁力链接', 'success'));
  };

  const addTask = (r: SearchResult) => {
    const link = r.magnet ?? (r.infoHash ? `magnet:?xt=urn:btih:${r.infoHash}` : '');
    if (!link) { toast('没有磁力链接', 'error'); return; }
    void copyText(link).then(() => { toast('链接已复制，请在新建任务中粘贴', 'info'); openNewTask(); });
  };

  const totalPages = total > 0 ? Math.ceil(total / 25) : 0;

  return (
    <div className="search-page">
      {/* Search bar */}
      <div className="search-bar">
        <div className="search-input-wrap">
          <Icon name="search" size={16} className="search-icon" />
          <input
            ref={inputRef}
            className="search-input"
            type="text"
            placeholder="输入关键词搜索磁力资源…"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => { if (e.key === 'Enter') submit(); }}
            autoFocus
          />
          {query && (
            <button
              type="button"
              className="search-clear"
              aria-label="清空"
              onClick={() => { setQuery(''); inputRef.current?.focus(); }}
            >
              <Icon name="close" size={14} />
            </button>
          )}
        </div>
        <Button variant="primary" onClick={submit} icon="search" disabled={loading}>搜索</Button>
      </div>

      {/* Loading */}
      {loading && (
        <div className="search-loading">
          <Spinner size={24} />
          <span>正在搜索…</span>
        </div>
      )}

      {!loading && error && (
        <div className="alert alert-error">{error}</div>
      )}

      {!loading && !error && submitted && results.length === 0 && (
        <div className="search-empty">
          <Icon name="search" size={40} className="search-empty-icon" />
          <p>没有找到「{submitted}」相关的资源</p>
          {sources.length > 0 && <p className="muted small">已搜索：{sources.join('、')}</p>}
        </div>
      )}

      {!loading && results.length > 0 && (
        <>
          <div className="search-meta muted small">
            约 {total.toLocaleString()} 条结果，第 {page + 1} 页
            {sources.length > 0 && <span className="search-sources">来源：{sources.join(' + ')}</span>}
          </div>

          <ul className="search-results">
            {results.map((r, i) => (
              <li key={r.infoHash ?? i} className="search-item">
                <div className="search-item-name" title={r.name}>{r.name}</div>
                <div className="search-item-meta muted small">
                  {r.size && <span>{r.size}</span>}
                  {r.seeders != null && r.seeders > 0 && (
                    <span className="search-seeders">↑{r.seeders}</span>
                  )}
                  {r.leechers != null && r.leechers > 0 && (
                    <span className="search-leechers">↓{r.leechers}</span>
                  )}
                  {r.files != null && r.files > 0 && <span>{r.files} 个文件</span>}
                  {r.age && <span>{r.age}</span>}
                  {r.source && <span className="search-source-tag">{r.source}</span>}
                </div>
                <div className="search-item-actions">
                  <button
                    type="button"
                    className="search-action-btn"
                    onClick={() => copyMagnet(r)}
                    title="复制磁力链接"
                  >
                    <Icon name="copy" size={14} />
                    复制链接
                  </button>
                  <button
                    type="button"
                    className="search-action-btn primary"
                    onClick={() => addTask(r)}
                    title="新建下载任务（自动复制链接）"
                  >
                    <Icon name="download" size={14} />
                    下载
                  </button>
                  {r.detailUrl && (
                    <a
                      href={r.detailUrl}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="search-action-btn"
                      title="查看详情"
                    >
                      <Icon name="external" size={14} />
                      详情
                    </a>
                  )}
                </div>
              </li>
            ))}
          </ul>

          {totalPages > 1 && (
            <div className="search-pager">
              <Button
                variant="ghost"
                icon="rewind"
                disabled={page === 0}
                onClick={() => void doSearch(submitted, page - 1)}
              >上一页</Button>
              <span className="muted small">{page + 1} / {totalPages}</span>
              <Button
                variant="ghost"
                icon="forward"
                disabled={page >= totalPages - 1}
                onClick={() => void doSearch(submitted, page + 1)}
              >下一页</Button>
            </div>
          )}
        </>
      )}

      {!submitted && !loading && (
        <div className="search-empty">
          <Icon name="globe" size={48} className="search-empty-icon" />
          <p>输入关键词后按回车或点击搜索</p>
          <p className="muted small">聚合 The Pirate Bay、DHT 等多个索引，返回磁力链接直接下载</p>
        </div>
      )}
    </div>
  );
}
