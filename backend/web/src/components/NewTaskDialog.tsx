import { useEffect, useRef, useState } from 'react';
import { api, describeError } from '../api';
import type { Task } from '../types';
import { Button, Dialog, Field, useToast } from './ui';
import { Icon } from './Icon';

interface HeaderRow {
  k: string;
  v: string;
}

interface Props {
  open: boolean;
  onClose: () => void;
  folders: string[];
  /** called after every task that was created; chooseFiles is true for torrents added paused for file selection */
  onAdded: (task: Task, chooseFiles: boolean) => void;
}

const SAMPLE = 'magnet:?xt=urn:btih:…  或种子链接 / HTTP 直链，每行一个';

/** Mirrors the server's URI classifier: only torrents support per-file selection. */
function isTorrentUri(link: string): boolean {
  const s = link.trim().toLowerCase();
  return s.startsWith('magnet:?') || s.startsWith('magnet:') || s.includes('.torrent') || s.startsWith('bcachet:');
}

export function NewTaskDialog({ open, onClose, folders, onAdded }: Props) {
  const [uri, setUri] = useState('');
  const [folder, setFolder] = useState('');
  // Torrents default to "pick files first" so a magnet link never silently downloads
  // every file in the pack (common with mixed packs containing samples/NFO/etc.).
  const [chooseFiles, setChooseFiles] = useState(true);
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [headers, setHeaders] = useState<HeaderRow[]>([{ k: '', v: '' }]);
  const [file, setFile] = useState<File | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const fileInput = useRef<HTMLInputElement>(null);
  const toast = useToast();

  useEffect(() => {
    if (!open) return;
    setUri('');
    setFolder('');
    setFile(null);
    setError('');
    setChooseFiles(true);
    setShowAdvanced(false);
    setHeaders([{ k: '', v: '' }]);
  }, [open]);

  const links = uri
    .split(/\r?\n/)
    .map((s) => s.trim())
    .filter(Boolean);

  const submit = async () => {
    if (file) {
      setBusy(true);
      setError('');
      try {
        const res = await api.addTorrentFile(file, folder, chooseFiles);
        toast('种子文件已添加', 'success');
        onAdded(res.task, chooseFiles && res.task.kind === 'bt');
        onClose();
      } catch (e) {
        setError(describeError(e));
      } finally {
        setBusy(false);
      }
      return;
    }
    if (links.length === 0) {
      setError('请粘贴至少一个链接');
      return;
    }
    setBusy(true);
    setError('');
    let okCount = 0;
    const failures: string[] = [];
    for (const link of links) {
      try {
        const hdrs: Record<string, string> = {};
        for (const h of headers) {
          if (h.k.trim()) hdrs[h.k.trim()] = h.v;
        }
        const pickFirst = chooseFiles && isTorrentUri(link);
        const res = await api.addTask({
          uri: link,
          folder,
          paused: pickFirst,
          headers: Object.keys(hdrs).length ? hdrs : undefined,
        });
        okCount += 1;
        onAdded(res.task, pickFirst && res.task.kind === 'bt');
      } catch (e) {
        failures.push(describeError(e));
      }
    }
    setBusy(false);
    if (okCount > 0) toast(`已添加 ${okCount} 个任务`, 'success');
    if (failures.length > 0) {
      setError(failures.map((f, i) => `${links[i] ? '' : ''}${f}`).join('；'));
      return;
    }
    onClose();
  };

  const canSubmit = !busy && (file !== null || links.length > 0);

  return (
    <Dialog
      open={open}
      onClose={onClose}
      title="新建任务"
      width={620}
      footer={
        <>
          <span className="dialog-foot-info">{links.length > 1 ? `${links.length} 个链接` : ''}</span>
          <Button variant="ghost" onClick={onClose}>
            取消
          </Button>
          <Button variant="primary" icon="plus" onClick={submit} disabled={!canSubmit}>
            {busy ? '添加中…' : '添加任务'}
          </Button>
        </>
      }
    >
      <div className="stack">
        {error && (
          <div className="alert alert-error" role="alert">
            <Icon name="alert" size={16} />
            <span>{error}</span>
          </div>
        )}
        <Field label="链接" hint={SAMPLE}>
          <textarea
            className="input textarea"
            rows={4}
            value={uri}
            onChange={(e) => setUri(e.target.value)}
            placeholder={SAMPLE}
            spellCheck={false}
            autoComplete="off"
            disabled={file !== null}
          />
        </Field>
        <div className="row">
          <div className="grow">
            <Field label="保存到子目录（留空为默认目录）">
              <input className="input" list="mb-folders" value={folder} onChange={(e) => setFolder(e.target.value)} placeholder="例如 movies" />
              <datalist id="mb-folders">
                {folders.map((f) => (
                  <option key={f} value={f} />
                ))}
              </datalist>
            </Field>
          </div>
          <div className="upload-box">
            <span className="field-label">或上传种子文件</span>
            <div className="row">
              <input
                ref={fileInput}
                type="file"
                accept=".torrent,application/x-bittorrent"
                className="hidden-input"
                data-testid="torrent-file"
                onChange={(e) => setFile(e.target.files?.[0] ?? null)}
              />
              <Button
                onClick={() => fileInput.current?.click()}
                icon="upload"
                disabled={busy}
                title="选择本地 .torrent 文件"
              >
                选择文件
              </Button>
              {file && (
                <span className="file-chip" title={file.name}>
                  {file.name}
                  <button type="button" className="chip-x" aria-label="移除种子文件" onClick={() => setFile(null)}>
                    <Icon name="close" size={13} />
                  </button>
                </span>
              )}
            </div>
          </div>
        </div>
        <label className="check">
          <input type="checkbox" checked={chooseFiles} onChange={(e) => setChooseFiles(e.target.checked)} />
          <span>种子/磁链：添加后先选择要下载的文件（默认开启，避免整包下载）</span>
        </label>
        <button type="button" className="link-btn" onClick={() => setShowAdvanced((v) => !v)}>
          {showAdvanced ? '收起高级选项' : '高级选项（自定义请求头）'}
        </button>
        {showAdvanced && (
          <div className="headers-editor">
            {headers.map((h, i) => (
              <div className="row" key={i}>
                <input
                  className="input"
                  placeholder="Header，如 Referer"
                  value={h.k}
                  onChange={(e) => setHeaders((list) => list.map((x, j) => (j === i ? { ...x, k: e.target.value } : x)))}
                />
                <input
                  className="input grow"
                  placeholder="值"
                  value={h.v}
                  onChange={(e) => setHeaders((list) => list.map((x, j) => (j === i ? { ...x, v: e.target.value } : x)))}
                />
                <Button variant="ghost" icon="close" aria-label="删除此请求头" disabled={headers.length === 1} onClick={() => setHeaders((list) => (list.length === 1 ? list : list.filter((_, j) => j !== i)))} />
              </div>
            ))}
            <Button variant="ghost" size="sm" icon="plus" onClick={() => setHeaders((list) => [...list, { k: '', v: '' }])}>
              添加请求头
            </Button>
          </div>
        )}
      </div>
    </Dialog>
  );
}
