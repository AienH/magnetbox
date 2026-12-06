import { useEffect, useMemo, useState } from 'react';
import { api, describeError } from '../api';
import { baseName, formatBytes, isPlayable } from '../utils';
import type { Task } from '../types';
import { Button, Dialog, Spinner, useToast } from './ui';
import { Icon } from './Icon';

export type FilesMode = 'select' | 'play';

interface Target {
  taskId: string;
  mode: FilesMode;
}

interface Props {
  target: Target | null;
  task: Task | undefined;
  onClose: () => void;
  onPlay?: (fileIndex: number) => void;
}

/** Lists the files of a torrent: pick what to download, or pick what to play. */
export function FilesDialog({ target, task: liveTask, onClose, onPlay }: Props) {
  const [checked, setChecked] = useState<Set<number>>(new Set());
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [initialised, setInitialised] = useState(false);
  // WebSocket/HTTP list snapshots deliberately omit per-file details (Snapshot(false)).
  // Fetch the full task on open, otherwise the dialog sits on "文件列表加载中…" forever.
  const [detail, setDetail] = useState<Task | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailError, setDetailError] = useState('');
  const toast = useToast();
  const task = detail && detail.id === target?.taskId ? detail : liveTask;
  const files = useMemo(() => task?.files ?? [], [task?.files]);
  const mode = target?.mode ?? 'select';

  useEffect(() => {
    if (!target) {
      setDetail(null);
      setDetailLoading(false);
      setDetailError('');
      return;
    }
    const taskId = target.taskId;
    let cancelled = false;
    let inFlight = false;
    const load = async (first: boolean) => {
      if (inFlight) return;
      inFlight = true;
      if (first) setDetailLoading(true);
      try {
        const { task: full } = await api.getTask(taskId);
        if (!cancelled) {
          setDetail(full);
          setDetailError('');
        }
      } catch (e) {
        if (!cancelled && first) setDetailError(describeError(e));
      } finally {
        inFlight = false;
        if (!cancelled && first) setDetailLoading(false);
      }
    };
    void load(true);
    const timer = window.setInterval(() => void load(false), 3000);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [target?.taskId]);

  // Seed the checkbox state from the live selection the first time metadata shows up.
  useEffect(() => {
    if (initialised || files.length === 0) return;
    setChecked(new Set(files.filter((f) => f.selected).map((f) => f.index)));
    setInitialised(true);
  }, [files, initialised]);

  useEffect(() => {
    if (!target) {
      setInitialised(false);
      setChecked(new Set());
      setError('');
    }
  }, [target]);

  if (!target) return null;

  const allChecked = files.length > 0 && checked.size === files.length;
  const noneChecked = files.length > 0 && checked.size === 0;
  const toggle = (idx: number) =>
    setChecked((set) => {
      const next = new Set(set);
      if (next.has(idx)) next.delete(idx);
      else next.add(idx);
      return next;
    });

  const save = async (startAfterSave: boolean) => {
    if (noneChecked) {
      setError('至少选择一个文件');
      return;
    }
    setBusy(true);
    setError('');
    try {
      await api.selectFiles(target.taskId, [...checked].sort((a, b) => a - b));
      if (startAfterSave && task && task.status !== 'completed') await api.resume(target.taskId);
      toast(startAfterSave ? '已开始下载' : '文件选择已保存', 'success');
      onClose();
    } catch (e) {
      setError(describeError(e));
    } finally {
      setBusy(false);
    }
  };

  const total = files.reduce((n, f) => n + f.size, 0);
  const selectedBytes = files.filter((f) => checked.has(f.index)).reduce((n, f) => n + f.size, 0);
  const paused = task?.status === 'paused';

  return (
    <Dialog open title={mode === 'play' ? '选择要播放的文件' : '选择要下载的文件'} onClose={onClose} width={720}>
      {error && (
        <div className="alert alert-error" role="alert">
          <Icon name="alert" size={16} />
          <span>{error}</span>
        </div>
      )}
      {detailError && (
        <div className="alert alert-error" role="alert">
          <Icon name="alert" size={16} />
          <span>加载文件列表失败：{detailError}</span>
        </div>
      )}
      {!task && !detailLoading && <div className="empty">任务不存在</div>}
      {!task && detailLoading && (
        <div className="empty">
          <Spinner />
          <div>正在加载任务信息…</div>
        </div>
      )}
      {task && !task.hasMetadata && (
        <div className="empty" data-testid="files-waiting">
          <Spinner />
          <div>
            正在获取种子信息…
            <div className="muted small">
              这需要从做种者那里下载元数据。如果长时间没有响应，请检查 Tracker / DHT 设置，或确认该资源仍有做种。
              {task.peers > 0 && ` 已连接 ${task.peers} 个节点`}
            </div>
          </div>
        </div>
      )}
      {task && task.hasMetadata && files.length === 0 && (
        <div className="empty">
          <Spinner />
          <div>{detailLoading ? '正在加载文件列表…' : '文件列表加载中…'}</div>
        </div>
      )}
      {files.length > 0 && (
        <>
          <div className="files-summary">
            {mode === 'select' ? (
              <>
                <label className="check">
                  <input
                    type="checkbox"
                    checked={allChecked}
                    onChange={() => setChecked(allChecked ? new Set() : new Set(files.map((f) => f.index)))}
                  />
                  <span>{allChecked ? '取消全选' : '全选'}</span>
                </label>
                <span className="muted">
                  已选 {checked.size} / {files.length} 个 · {formatBytes(selectedBytes)} / {formatBytes(total)}
                </span>
              </>
            ) : (
              <span className="muted">{files.length} 个可播放文件</span>
            )}
          </div>
          <ul className="file-list" data-testid="file-list">
            {files.map((f) => {
              const pct = f.size > 0 ? (f.completed / f.size) * 100 : 100;
              return (
                <li key={f.index} className={`file-row ${!isPlayable(f) && mode === 'play' ? 'dim' : ''}`}>
                  {mode === 'select' ? (
                    <input type="checkbox" checked={checked.has(f.index)} onChange={() => toggle(f.index)} aria-label={f.path} data-testid={`file-check-${f.index}`} />
                  ) : (
                    <Icon name={isPlayable(f) ? 'play' : 'file'} size={16} className={isPlayable(f) ? 'accent' : 'muted'} />
                  )}
                  <div className="grow file-meta">
                    <div className="file-path" title={f.path}>
                      {files.length > 1 && files.some((x) => baseName(x.path) === baseName(f.path) && x.index !== f.index) ? f.path : baseName(f.path)}
                    </div>
                    <div className="progress thin">
                      <div className={`progress-fill ${pct >= 100 ? 'done' : ''}`} style={{ width: `${pct}%` }} />
                    </div>
                  </div>
                  <span className="num muted">{formatBytes(f.size)}</span>
                  {mode === 'play' && isPlayable(f) && (
                    <Button size="sm" variant="default" icon="play" onClick={() => onPlay?.(f.index)} data-testid={`file-play-${f.index}`}>
                      播放
                    </Button>
                  )}
                </li>
              );
            })}
          </ul>
        </>
      )}
      {mode === 'select' && files.length > 0 && (
        <div className="dialog-foot-inline">
          <Button variant="ghost" onClick={onClose} disabled={busy}>
            取消
          </Button>
          {paused ? (
            <Button variant="primary" icon="download" onClick={() => save(true)} disabled={busy} data-testid="files-start">
              {busy ? '处理中…' : '开始下载'}
            </Button>
          ) : (
            <Button variant="primary" icon="check" onClick={() => save(false)} disabled={busy} data-testid="files-save">
              {busy ? '保存中…' : '保存选择'}
            </Button>
          )}
        </div>
      )}
    </Dialog>
  );
}
