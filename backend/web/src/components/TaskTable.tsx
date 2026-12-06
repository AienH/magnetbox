import { useMemo, useState } from 'react';
import { api, describeError } from '../api';
import type { Task } from '../types';
import {
  baseName,
  errorText,
  formatBytes,
  formatEta,
  formatSpeed,
  isPlayable,
  matchesFilter,
  statusLabels,
} from '../utils';
import { navigate } from '../router';
import { Icon } from './Icon';
import { IconButton, ProgressBar, useConfirm, useToast } from './ui';
import { useUi } from './ui-context';

interface Props {
  tasks: Task[];
  filter: string;
  query: string;
}

const mediaExt = /\.(mp4|m4v|mov|webm|mkv|avi|wmv|flv|ts|m2ts|mpg|mpeg|rmvb|rm|3gp|ogv|mp3|m4a|aac|ogg|opus|wav|flac)$/i;

function playableIndexes(t: Task): number[] {
  if (t.kind === 'bt') {
    if (t.videoFiles && t.videoFiles.length) return t.videoFiles;
    return (t.files ?? []).filter(isPlayable).map((f) => f.index);
  }
  return t.status === 'completed' && mediaExt.test(t.name) ? [0] : [];
}

function displayName(t: Task): string {
  if (t.name) return t.name;
  if (!t.hasMetadata && t.kind === 'bt') {
    // Magnet links may carry a display name before metadata arrives.
    try {
      const dn = /(?:^|&)dn=([^&]*)/.exec(t.uri)?.[1];
      if (dn) return decodeURIComponent(dn);
    } catch {
      /* malformed percent-encoding: fall through */
    }
    return '正在识别磁力链接…';
  }
  return baseName(t.uri.split('?')[0]) || t.uri || '未命名';
}

export function TaskTable({ tasks, filter, query }: Props) {
  const { openFiles } = useUi();
  const toast = useToast();
  const [confirm, confirmNode] = useConfirm();
  const [expanded, setExpanded] = useState<string | null>(null);
  const [deleteFiles, setDeleteFiles] = useState(false);

  const visible = useMemo(() => {
    const q = query.trim().toLowerCase();
    return tasks
      .filter((t) => matchesFilter(t, filter))
      .filter((t) => !q || t.name.toLowerCase().includes(q) || t.uri.toLowerCase().includes(q) || t.infoHash?.includes(q));
  }, [tasks, filter, query]);

  const act = async (fn: () => Promise<unknown>, okMsg?: string) => {
    try {
      await fn();
      if (okMsg) toast(okMsg, 'success');
    } catch (e) {
      toast(describeError(e), 'error');
    }
  };

  const play = (t: Task) => {
    const idxs = playableIndexes(t);
    if (idxs.length === 1) navigate(`/play/${t.id}/${idxs[0]}`);
    else openFiles(t.id, 'play');
  };

  const remove = async (t: Task) => {
    setDeleteFiles(false);
    const ok = await confirm({
      title: '删除任务',
      message: `确定要删除「${displayName(t)}」吗？`,
      confirmText: '删除',
      danger: true,
      extra: (
        <label className="check">
          <input type="checkbox" checked={deleteFiles} onChange={(e) => setDeleteFiles(e.target.checked)} data-testid="delete-files" />
          <span>同时删除已下载的文件</span>
        </label>
      ),
    });
    if (ok) await act(() => api.remove(t.id, deleteFiles), '任务已删除');
  };

  if (visible.length === 0) {
    return (
      <div className="empty-state" data-testid="empty-state">
        <Icon name={tasks.length === 0 ? 'magnet' : 'search'} size={40} />
        <div className="empty-title">{tasks.length === 0 ? '还没有任务' : '没有匹配的任务'}</div>
        <div className="muted">{tasks.length === 0 ? '点击右上角「新建任务」，粘贴磁力链接或 HTTP 直链开始下载' : '换个关键词或筛选条件试试'}</div>
      </div>
    );
  }

  return (
    <div className="table-wrap">
      <div className="thead" role="row">
        <span>文件名</span>
        <span>大小</span>
        <span>进度</span>
        <span>速度</span>
        <span>状态 / 剩余</span>
        <span className="right">操作</span>
      </div>
      <ul className="task-list" data-testid="task-list">
        {visible.map((t) => {
          const name = displayName(t);
          const open = expanded === t.id;
          const canPause = t.status === 'downloading' || t.status === 'resolving' || t.status === 'seeding';
          const playable = playableIndexes(t);
          const showFiles = t.kind === 'bt' && t.hasMetadata && t.fileCount > 0;
          const done = t.status === 'completed' || (t.totalSize > 0 && t.completedSize >= t.totalSize && t.status !== 'failed');
          return (
            <li key={t.id} className={`task-row ${open ? 'open' : ''}`} data-testid="task-row" data-status={t.status}>
              <div
                className="tr-main"
                role="button"
                tabIndex={0}
                onClick={() => setExpanded(open ? null : t.id)}
                onKeyDown={(e) => (e.key === 'Enter' || e.key === ' ') && setExpanded(open ? null : t.id)}
                aria-expanded={open}
              >
                <span className="cell-name">
                  <span className={`kind-icon kind-${t.kind}`}>
                    <Icon name={t.kind === 'bt' ? 'magnet' : 'link'} size={16} />
                  </span>
                  <span className="name-text" title={name}>
                    {name}
                    {t.kind === 'bt' && t.fileCount > 1 && <span className="badge">{t.fileCount} 个文件</span>}
                  </span>
                </span>
                <span className="cell-size num">{formatBytes(t.totalSize)}</span>
                <span className="cell-progress">
                  <ProgressBar value={t.progress} status={t.status} />
                  <span className="pct num">{done ? '100%' : `${Math.floor(t.progress * 100)}%`}</span>
                </span>
                <span className="cell-speed num">
                  {t.status === 'seeding' ? (
                    <span className="up">
                      <Icon name="upload" size={13} /> {formatSpeed(t.upSpeed)}
                    </span>
                  ) : (
                    <>
                      <span className="down">
                        <Icon name="download" size={13} /> {formatSpeed(t.downSpeed)}
                      </span>
                      {t.kind === 'bt' && t.upSpeed > 0 && (
                        <span className="up">
                          <Icon name="upload" size={13} /> {formatSpeed(t.upSpeed)}
                        </span>
                      )}
                    </>
                  )}
                </span>
                <span className="cell-status">
                  <span className={`status status-${t.status}`}>
                    {(t.status === 'downloading' || t.status === 'resolving') && !done && <span className="dot" />}
                    {t.status === 'downloading' && t.totalSize > 0 && !done ? `${statusLabels[t.status]} · ${formatEta(t.eta)}` : statusLabels[t.status]}
                  </span>
                </span>
                <span className="cell-actions" onClick={(e) => e.stopPropagation()}>
                  {canPause && <IconButton icon="pause" label="暂停" onClick={() => void act(() => api.pause(t.id), '已暂停')} data-testid="pause" />}
                  {(t.status === 'paused' || t.status === 'failed') && (
                    <IconButton icon="play" label={t.status === 'failed' ? '重试' : '继续'} onClick={() => void act(() => api.resume(t.id), t.status === 'failed' ? '正在重试' : '已继续')} data-testid="resume" />
                  )}
                  {playable.length > 0 && <IconButton icon="video" label="播放" className="accent" onClick={() => play(t)} data-testid="play" />}
                  {showFiles && <IconButton icon="list" label="文件列表" onClick={() => openFiles(t.id, 'select')} />}
                  <IconButton icon="trash" label="删除" onClick={() => void remove(t)} data-testid="delete" />
                </span>
              </div>
              {open && (
                <div className="tr-detail">
                  <dl className="detail-grid">
                    <dt>已下载</dt>
                    <dd className="num">{formatBytes(t.completedSize)}</dd>
                    <dt>保存位置</dt>
                    <dd title={t.savePath} className="ellipsis">
                      {t.savePath}
                    </dd>
                    {t.kind === 'bt' && (
                      <>
                        <dt>连接</dt>
                        <dd className="num">
                          {t.peers} 个节点 · {t.seeds} 个做种
                        </dd>
                        <dt>分享率</dt>
                        <dd className="num">
                          {t.ratio < 0 ? '∞' : t.ratio.toFixed(2)}
                          {t.ratioLimit > 0 ? ` / 目标 ${t.ratioLimit}` : ' / 不限制'}
                        </dd>
                        <dt>上传量</dt>
                        <dd className="num">{formatBytes(t.uploadedBytes)}</dd>
                      </>
                    )}
                    <dt>链接</dt>
                    <dd className="ellipsis" title={t.uri}>
                      {t.uri || '（本地种子文件）'}
                    </dd>
                    <dt>添加时间</dt>
                    <dd>{new Date(t.createdAt).toLocaleString()}</dd>
                  </dl>
                  {t.status === 'failed' && errorText(t) && (
                    <div className="alert alert-error">
                      <Icon name="alert" size={16} />
                      <span>{errorText(t)}</span>
                    </div>
                  )}
                  {t.status === 'resolving' && !t.hasMetadata && (
                    <div className="alert">
                      <Icon name="info" size={16} />
                      <span>正在从 DHT / Tracker / 已知节点获取种子元数据，冷门资源可能需要等待较长时间。</span>
                    </div>
                  )}
                </div>
              )}
            </li>
          );
        })}
      </ul>
      {confirmNode}
    </div>
  );
}
