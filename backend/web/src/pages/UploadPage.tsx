import { useCallback, useEffect, useRef, useState, type DragEvent, useSyncExternalStore } from 'react';
import { api } from '../api';
import { copyText, formatBytes } from '../utils';
import { Icon } from '../components/Icon';
import { Button, Field, useToast } from '../components/ui';
import type { SambaStatus } from '../types';
import { clearFinishedUploads, enqueueUploads, getUploads, subscribeUploads } from '../uploadStore';

type SmbEntry = { name: string; isDir: boolean; size: number; modifiedAt: string };

/** Samba share file browser + server-side import panel. */
function SmbImportPanel({ folders }: { folders: string[] }) {
  const [available, setAvailable] = useState<boolean | null>(null); // null = not yet probed
  const [path, setPath] = useState('');
  const [entries, setEntries] = useState<SmbEntry[]>([]);
  const [loadingBrowse, setLoadingBrowse] = useState(false);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [importFolder, setImportFolder] = useState('');
  const [importing, setImporting] = useState(false);
  const [importResult, setImportResult] = useState<{ ok: string[]; errors: string[] } | null>(null);
  const toast = useToast();

  const browse = useCallback((p: string) => {
    setLoadingBrowse(true);
    setSelected(new Set());
    setImportResult(null);
    api.smbBrowse(p)
      .then((res) => {
        setPath(p);
        setEntries(res.items);
        setAvailable(true);
      })
      .catch((e: unknown) => {
        const msg = e instanceof Error ? e.message : String(e);
        // If the server says MB_SMB_SHARE_DIR is not configured, hide the panel.
        if (msg.includes('未配置') || msg.includes('smb_not_configured')) {
          setAvailable(false);
        } else {
          toast(msg, 'error');
        }
      })
      .finally(() => setLoadingBrowse(false));
  }, [toast]);

  // Probe on mount.
  useEffect(() => { browse(''); }, [browse]);

  if (available === false) return null;
  if (available === null) return null; // still probing — render nothing

  const dirs = entries.filter((e) => e.isDir);
  const files = entries.filter((e) => !e.isDir);

  const pathParts = path === '' || path === '/' ? [] : path.split('/').filter(Boolean);

  const toggleFile = (name: string) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(name)) next.delete(name);
      else next.add(name);
      return next;
    });
  };

  const selectAll = () => {
    setSelected(new Set(files.map((f) => (path && path !== '/' ? path + '/' + f.name : f.name))));
  };

  const makeFullPath = (name: string) => path && path !== '/' ? path + '/' + name : name;

  const startImport = async () => {
    if (selected.size === 0) { toast('请先勾选要导入的文件', 'error'); return; }
    setImporting(true);
    setImportResult(null);
    try {
      const res = await api.smbImport(Array.from(selected), importFolder);
      setImportResult({
        ok: res.imported.map((i) => i.dst),
        errors: res.errors.map((e) => `${e.src}: ${e.error}`),
      });
      if (res.imported.length > 0) {
        toast(`已导入 ${res.imported.length} 个文件`, 'success');
        setSelected(new Set());
      }
      if (res.errors.length > 0) {
        toast(`${res.errors.length} 个文件导入失败`, 'error');
      }
    } catch (e: unknown) {
      toast(e instanceof Error ? e.message : '导入失败', 'error');
    } finally {
      setImporting(false);
    }
  };

  return (
    <section className="panel">
      <h2>从 Samba 共享导入</h2>
      <p className="muted small">直接在服务端复制文件，速度仅受磁盘限制，无需通过浏览器传输。</p>

      {/* Breadcrumb */}
      <nav className="crumbs" aria-label="Samba 目录路径">
        <button type="button" className="crumb" onClick={() => browse('')}>共享根目录</button>
        {pathParts.map((seg, i) => {
          const p = pathParts.slice(0, i + 1).join('/');
          return (
            <span key={p}>
              <span className="crumb-sep">/</span>
              <button type="button" className="crumb" onClick={() => browse(p)}>{seg}</button>
            </span>
          );
        })}
      </nav>

      {loadingBrowse ? (
        <div className="muted small" style={{ padding: '12px 0' }}>加载中…</div>
      ) : (
        <ul className="upload-list smb-list">
          {dirs.map((e) => (
            <li key={e.name} className="smb-dir-row">
              <Icon name="folder" size={15} />
              <button type="button" className="btn-link grow ellipsis" style={{ textAlign: 'left' }}
                onClick={() => browse(makeFullPath(e.name))}>
                {e.name}
              </button>
            </li>
          ))}
          {files.map((e) => {
            const full = makeFullPath(e.name);
            const checked = selected.has(full);
            return (
              <li key={e.name} className={checked ? 'smb-file-row selected' : 'smb-file-row'}
                onClick={() => toggleFile(full)} style={{ cursor: 'pointer' }}>
                <input type="checkbox" checked={checked} onChange={() => toggleFile(full)}
                  onClick={(ev) => ev.stopPropagation()} />
                <Icon name="video" size={15} />
                <span className="grow ellipsis" title={e.name}>{e.name}</span>
                <span className="muted small num">{formatBytes(e.size)}</span>
              </li>
            );
          })}
          {dirs.length === 0 && files.length === 0 && (
            <li className="muted small" style={{ padding: '8px 0' }}>此目录为空</li>
          )}
        </ul>
      )}

      {files.length > 0 && (
        <div className="row gap" style={{ marginTop: 6 }}>
          <button type="button" className="btn-link small muted" onClick={selectAll}>全选</button>
          <button type="button" className="btn-link small muted" onClick={() => setSelected(new Set())}>取消全选</button>
          <span className="muted small">{selected.size > 0 ? `已选 ${selected.size} 个` : ''}</span>
        </div>
      )}

      <div className="field-grid" style={{ marginTop: 10 }}>
        <Field label="保存到文件夹" hint="留空则保存在下载目录根目录">
          <select className="input" value={importFolder} onChange={(e) => setImportFolder(e.target.value)}>
            <option value="">下载目录根目录</option>
            {folders.map((f) => <option key={f} value={f}>{f}</option>)}
          </select>
        </Field>
      </div>

      <div className="row gap" style={{ marginTop: 10 }}>
        <Button variant="primary" icon="upload" onClick={() => void startImport()}
          disabled={selected.size === 0 || importing}>
          {importing ? '导入中…' : `导入到服务器${selected.size > 0 ? `（${selected.size}）` : ''}`}
        </Button>
      </div>

      {importResult && (
        <div className="upload-results" style={{ marginTop: 12 }}>
          {importResult.ok.length > 0 && (
            <ul className="upload-list">
              {importResult.ok.map((p) => (
                <li key={p}>
                  <Icon name="video" size={15} />
                  <span className="grow ellipsis muted small">{p}</span>
                  <span className="muted small">已导入</span>
                </li>
              ))}
            </ul>
          )}
          {importResult.errors.length > 0 && (
            <ul className="upload-list" style={{ marginTop: 6 }}>
              {importResult.errors.map((msg, i) => (
                <li key={i} className="upload-item-error">
                  <Icon name="alert" size={15} />
                  <span className="grow ellipsis small text-danger">{msg}</span>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </section>
  );
}

/** Upload local media into the server's library (and onward to Samba storage). */
export function UploadPage() {
  const [folders, setFolders] = useState<string[]>([]);
  const [folder, setFolder] = useState('');
  const [customFolder, setCustomFolder] = useState('');
  const [pendingFiles, setPendingFiles] = useState<File[]>([]);
  const [samba, setSamba] = useState<SambaStatus | null>(null);
  const [webdav, setWebdav] = useState('');
  const [dragging, setDragging] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);
  const toast = useToast();

  // Subscribe to the module-level upload store — survives navigation.
  const uploads = useSyncExternalStore(subscribeUploads, getUploads);

  const target = customFolder.trim() || folder;

  useEffect(() => {
    void api.folders().then((res) => setFolders(res.folders)).catch(() => undefined);
    void api.sambaStatus().then(setSamba).catch(() => undefined);
    void api.webdavPing().then((res) => setWebdav(res.url)).catch(() => undefined);
  }, []);

  const addFiles = useCallback((list: FileList | File[]) => {
    const next = Array.from(list).filter((f) => f.size > 0);
    if (next.length === 0) return;
    setPendingFiles((prev) => [...prev, ...next]);
  }, []);

  const onDrop = (e: DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    setDragging(false);
    if (e.dataTransfer.files.length) addFiles(e.dataTransfer.files);
  };

  const start = () => {
    if (pendingFiles.length === 0) {
      toast('请先选择要上传的文件', 'error');
      return;
    }
    enqueueUploads(pendingFiles, target);
    setPendingFiles([]);
    if (inputRef.current) inputRef.current.value = '';
  };

  const copyWebdav = async () => {
    if (!webdav) return;
    const method = await copyText(location.origin + webdav);
    if (method === 'prompt') window.prompt('请手动复制 WebDAV 地址：', location.origin + webdav);
    else toast('WebDAV 地址已复制', 'success');
  };

  const doneUploads = uploads.filter((s) => s.status === 'done' || s.status === 'error');
  const activeUploads = uploads.filter((s) => s.status === 'uploading' || s.status === 'pending');

  return (
    <div className="library-page">
      <header className="page-head">
        <div>
          <h1>文件上传</h1>
          <p className="muted small">把本地影视资源上传到服务器，与已完成资源统一管理；可用 PotPlayer 通过 Samba / WebDAV 直接播放</p>
        </div>
      </header>

      <div className="upload-layout">
        <section className="panel">
          <h2>从本地上传</h2>
          <div
            className={`drop-zone ${dragging ? 'dragging' : ''}`}
            onDragOver={(e) => { e.preventDefault(); setDragging(true); }}
            onDragLeave={() => setDragging(false)}
            onDrop={onDrop}
            onClick={() => inputRef.current?.click()}
            role="button"
            tabIndex={0}
            onKeyDown={(e) => (e.key === 'Enter' || e.key === ' ') && inputRef.current?.click()}
          >
            <Icon name="upload" size={32} />
            <div>拖拽文件到这里，或点击选择</div>
            <div className="muted small">支持一次选择多个文件</div>
            <input
              ref={inputRef}
              type="file"
              multiple
              hidden
              onChange={(e) => e.target.files && addFiles(e.target.files)}
            />
          </div>

          {pendingFiles.length > 0 && (
            <ul className="upload-list">
              {pendingFiles.map((f, i) => (
                <li key={`${f.name}-${i}`}>
                  <Icon name="file" size={15} />
                  <span className="grow ellipsis" title={f.name}>{f.name}</span>
                  <span className="muted small num">{formatBytes(f.size)}</span>
                  <IconButtonRemove onClick={() => setPendingFiles((prev) => prev.filter((_, idx) => idx !== i))} />
                </li>
              ))}
            </ul>
          )}

          <div className="field-grid">
            <Field label="保存到文件夹" hint="留空则保存在下载目录根目录">
              <select className="input" value={folder} onChange={(e) => setFolder(e.target.value)}>
                <option value="">下载目录根目录</option>
                {folders.map((f) => <option key={f} value={f}>{f}</option>)}
              </select>
            </Field>
            <Field label="或新建文件夹">
              <input className="input" value={customFolder} onChange={(e) => setCustomFolder(e.target.value)} placeholder="例如：电影/2026" />
            </Field>
          </div>

          <div className="row gap">
            <Button variant="primary" icon="upload" onClick={start} disabled={pendingFiles.length === 0}>
              {`开始上传${pendingFiles.length ? `（${pendingFiles.length}）` : ''}`}
            </Button>
          </div>

          {/* Active + pending uploads — shown even after navigating away and back */}
          {activeUploads.length > 0 && (
            <div className="upload-results">
              <h3>正在上传</h3>
              <ul className="upload-list">
                {activeUploads.map((s) => (
                  <li key={s.id}>
                    <Icon name="upload" size={15} />
                    <div className="grow upload-item-body">
                      <div className="ellipsis" title={s.file.name}>{s.file.name}</div>
                      {s.status === 'uploading' ? (
                        <div className="upload-progress-inline">
                          <div className="progress">
                            <div className="progress-fill" style={{ width: `${s.percent}%` }} />
                          </div>
                          <span className="muted small num">{s.percent}%</span>
                        </div>
                      ) : (
                        <div className="muted small">等待中…</div>
                      )}
                    </div>
                    <span className="muted small num">{formatBytes(s.file.size)}</span>
                  </li>
                ))}
              </ul>
            </div>
          )}

          {/* Completed / failed uploads — persist until cleared */}
          {doneUploads.length > 0 && (
            <div className="upload-results">
              <div className="upload-results-head">
                <h3>上传记录</h3>
                <button type="button" className="btn-link muted small" onClick={clearFinishedUploads}>清除</button>
              </div>
              <ul className="upload-list">
                {doneUploads.map((s) => (
                  <li key={s.id} className={s.status === 'error' ? 'upload-item-error' : ''}>
                    <Icon name={s.status === 'error' ? 'alert' : 'video'} size={15} />
                    <div className="grow upload-item-body">
                      <div className="ellipsis" title={s.file.name}>{s.file.name}</div>
                      {s.status === 'error'
                        ? <div className="muted small text-danger">{s.error}</div>
                        : <div className="muted small">{s.result?.path}</div>
                      }
                    </div>
                    <span className="muted small num">{formatBytes(s.file.size)}</span>
                  </li>
                ))}
              </ul>
            </div>
          )}
        </section>

        <SmbImportPanel folders={folders} />

        <aside className="panel">
          <h2>播放器与存储</h2>
          <div className="info-stack">
            <div>
              <div className="muted small">Samba 服务</div>
              <div>{samba?.configured ? samba.host : '未配置'}</div>
              {samba?.shares.length ? (
                <div className="muted small">{samba.shares.map((s) => s.name).join('、')}</div>
              ) : null}
            </div>
            <div>
              <div className="muted small">WebDAV 地址</div>
              <div className="row gap wrap">
                <code className="mono small">{webdav ? location.origin + webdav : '未启用'}</code>
                {webdav && <Button size="sm" variant="ghost" icon="copy" onClick={() => void copyWebdav()}>复制</Button>}
              </div>
            </div>
            <p className="muted small">
              在「资源管理」中点击「本地播放」，即可复制 smb:// 地址、potplayer:// 链接，或下载 .strm 文件交给本地播放器。
            </p>
          </div>
        </aside>
      </div>
    </div>
  );
}

function IconButtonRemove({ onClick }: { onClick: () => void }) {
  return (
    <button type="button" className="icon-btn" title="移除" aria-label="移除" onClick={onClick}>
      <Icon name="close" size={14} />
    </button>
  );
}
