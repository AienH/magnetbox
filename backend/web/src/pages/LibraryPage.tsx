import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { api, describeError } from '../api';
import { navigate } from '../router';
import { copyText, baseName, formatBytes } from '../utils';
import type { FileLinks, LibraryItem } from '../types';
import { Icon } from '../components/Icon';
import { Button, Dialog, Field, Spinner, useConfirm, useToast } from '../components/ui';
import { PlayerGrid } from '../components/PlayerGrid';

type SortKey = 'recent' | 'name' | 'size';

function formatDate(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  return d.toLocaleString('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' });
}

/** One node in the folder tree. */
interface TreeNode {
  name: string;
  /** slash-separated path relative to root ('' = root) */
  path: string;
  children: Map<string, TreeNode>;
  /** number of media files anywhere below */
  fileCount: number;
  directFiles: number;
}

function emptyNode(name: string, path: string): TreeNode {
  return { name, path, children: new Map(), fileCount: 0, directFiles: 0 };
}

function insertPath(root: TreeNode, rel: string): void {
  const parts = rel.split('/').filter(Boolean).slice(0, -1);
  let node = root;
  for (const part of parts) {
    if (!node.children.has(part)) {
      node.children.set(part, emptyNode(part, node.path ? `${node.path}/${part}` : part));
    }
    node = node.children.get(part)!;
    node.fileCount += 1;
  }
  if (parts.length === 0) root.directFiles += 1;
  else root.fileCount += 1;
}

/** Sort tree nodes: folders with subfolders first, then by name. */
function sortedChildren(node: TreeNode): TreeNode[] {
  return [...node.children.values()].sort((a, b) => a.name.localeCompare(b.name, 'zh-CN'));
}

/** A three-dot button that reveals rename / move / delete actions. */
function ItemMenu({
  onRename,
  onMove,
  onDelete,
  disabled,
  variant = 'tree',
}: {
  onRename: () => void;
  onMove: () => void;
  onDelete: () => void;
  disabled?: boolean;
  /** 'tree' = sidebar style (small, inline); 'card' = card action area style */
  variant?: 'tree' | 'card';
}) {
  const [open, setOpen] = useState(false);
  const ref = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!open) return;
    const handler = (e: MouseEvent) => {
      if (!ref.current?.contains(e.target as Node)) setOpen(false);
    };
    document.addEventListener('mousedown', handler);
    return () => document.removeEventListener('mousedown', handler);
  }, [open]);

  return (
    <div className={variant === 'card' ? 'item-menu-wrap' : 'folder-actions-wrap'} ref={ref}>
      <button
        type="button"
        className={variant === 'card' ? 'item-menu-btn' : 'tree-action-btn'}
        aria-label="更多操作"
        disabled={disabled}
        onClick={(e) => { e.stopPropagation(); setOpen((v) => !v); }}
      >
        <Icon name="list" size={12} />
      </button>
      {open && (
        <div className="folder-menu" role="menu">
          <button type="button" role="menuitem" onClick={() => { setOpen(false); onRename(); }}>
            <Icon name="edit" size={14} />重命名
          </button>
          <button type="button" role="menuitem" onClick={() => { setOpen(false); onMove(); }}>
            <Icon name="folder" size={14} />移动到
          </button>
          <button type="button" role="menuitem" className="danger" onClick={() => { setOpen(false); onDelete(); }}>
            <Icon name="trash" size={14} />删除到回收站
          </button>
        </div>
      )}
    </div>
  );
}

/** Thin wrapper so tree rows can still pass a TreeNode object. */
function FolderActions({
  node,
  onRename,
  onMove,
  onDelete,
}: {
  node: TreeNode;
  onRename: (node: TreeNode) => void;
  onMove: (node: TreeNode) => void;
  onDelete: (node: TreeNode) => void;
}) {
  return (
    <ItemMenu
      onRename={() => onRename(node)}
      onMove={() => onMove(node)}
      onDelete={() => onDelete(node)}
    />
  );
}

function TreeView({
  node,
  current,
  onSelect,
  depth,
  onRenameFolder,
  onMoveFolder,
  onDeleteFolder,
}: {
  node: TreeNode;
  current: string;
  onSelect: (path: string) => void;
  depth: number;
  onRenameFolder: (node: TreeNode) => void;
  onMoveFolder: (node: TreeNode) => void;
  onDeleteFolder: (node: TreeNode) => void;
}) {
  const kids = sortedChildren(node);
  const [open, setOpen] = useState(depth < 1);
  const active = current === node.path;
  const hasKids = kids.length > 0;

  return (
    <div className="tree-branch">
      {depth >= 0 && (
        <div
          className={`tree-row ${active ? 'active' : ''}`}
          style={{ paddingLeft: depth * 14 + 8 }}
        >
          {hasKids ? (
            <button
              type="button"
              className="tree-caret"
              onClick={() => setOpen((v) => !v)}
              aria-label={open ? '折叠' : '展开'}
            >
              <Icon name="chevronDown" size={12} style={{ transform: open ? '' : 'rotate(-90deg)' }} />
            </button>
          ) : (
            <span className="tree-caret blank" />
          )}
          <button type="button" className="tree-label" onClick={() => onSelect(node.path)} title={node.path || '根目录'}>
            <Icon name="folder" size={15} />
            <span className="ellipsis">{node.name || '全部资源'}</span>
          </button>
          {depth >= 0 && node.path && (
            <FolderActions
              node={node}
              onRename={onRenameFolder}
              onMove={onMoveFolder}
              onDelete={onDeleteFolder}
            />
          )}
        </div>
      )}
      {open &&
        kids.map((k) => (
          <TreeView
            key={k.path}
            node={k}
            current={current}
            onSelect={onSelect}
            depth={depth + 1}
            onRenameFolder={onRenameFolder}
            onMoveFolder={onMoveFolder}
            onDeleteFolder={onDeleteFolder}
          />
        ))}
    </div>
  );
}

/** Filesystem-backed resource manager for everything under the download root. */
export function LibraryPage() {
  const [items, setItems] = useState<LibraryItem[]>([]);
  const [root, setRoot] = useState('');
  const [folders, setFolders] = useState<string[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [query, setQuery] = useState('');
  const [sort, setSort] = useState<SortKey>('recent');
  const [onlyMedia, setOnlyMedia] = useState(false);
  const [current, setCurrent] = useState(''); // current folder ('' = root/all)
  const [newFolderOpen, setNewFolderOpen] = useState(false);
  const [newFolderName, setNewFolderName] = useState('');

  // move dialog — shared for files and folders
  const [moveTarget, setMoveTarget] = useState<{ path: string; name: string } | null>(null);
  const [moveTo, setMoveTo] = useState('');

  // rename dialog — shared for files and folders
  const [renameTarget, setRenameTarget] = useState<{ path: string; name: string } | null>(null);
  const [renameTo, setRenameTo] = useState('');
  const renameInputRef = useRef<HTMLInputElement>(null);
  // Select the name portion (before the last dot) once when the dialog opens
  useEffect(() => {
    const el = renameInputRef.current;
    if (!el || !renameTarget) return;
    el.focus();
    const dot = el.value.lastIndexOf('.');
    if (dot > 0) el.setSelectionRange(0, dot);
    else el.select();
  }, [renameTarget]);

  const [linksTarget, setLinksTarget] = useState<LibraryItem | null>(null);
  const [links, setLinks] = useState<FileLinks | null>(null);
  const [busy, setBusy] = useState('');

  // multi-select state
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [selectMode, setSelectMode] = useState(false);

  const toast = useToast();
  const [confirm, confirmNode] = useConfirm();

  const load = useCallback(async (silent = false) => {
    if (!silent) setLoading(true);
    try {
      const [res, folderRes] = await Promise.all([api.library(), api.folders()]);
      setItems(res.items);
      setRoot(res.root);
      setFolders(folderRes.folders);
      setError('');
    } catch (e) {
      setError(describeError(e));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
    const timer = window.setInterval(() => void load(true), 15000);
    return () => window.clearInterval(timer);
  }, [load]);

  // Build the folder tree from file paths plus the folder list (so empty folders show).
  const tree = useMemo(() => {
    const rootNode = emptyNode('根目录', '');
    for (const it of items) insertPath(rootNode, it.path);
    // Folders with no files yet still deserve a node.
    const ensure = (rel: string) => {
      const parts = rel.split('/').filter(Boolean);
      let node = rootNode;
      for (const part of parts) {
        if (!node.children.has(part)) {
          node.children.set(part, emptyNode(part, node.path ? `${node.path}/${part}` : part));
        }
        node = node.children.get(part)!;
      }
    };
    for (const f of folders) ensure(f);
    return rootNode;
  }, [items, folders]);

  // Files visible in the current folder (or everywhere when searching).
  const searching = query.trim() !== '';
  const visible = useMemo(() => {
    const q = query.trim().toLowerCase();
    const prefix = current ? `${current}/` : '';
    let list = items.filter((it) => {
      if (!searching && prefix && !it.path.startsWith(prefix)) return false;
      if (!searching && current && it.path.slice(prefix.length).includes('/')) return false;
      if (onlyMedia && !it.media) return false;
      if (!q) return true;
      return it.name.toLowerCase().includes(q) || it.path.toLowerCase().includes(q);
    });
    list = [...list];
    if (sort === 'name') list.sort((a, b) => baseName(a.name).localeCompare(baseName(b.name), 'zh-CN'));
    else if (sort === 'size') list.sort((a, b) => b.size - a.size);
    else list.sort((a, b) => b.modifiedAt.localeCompare(a.modifiedAt));
    return list;
  }, [items, query, sort, onlyMedia, current, searching]);

  const mediaCount = items.filter((it) => it.media === 'video' || it.media === 'audio').length;
  const totalBytes = items.reduce((n, it) => n + it.size, 0);

  const crumbs = useMemo(() => {
    if (!current) return [];
    return current.split('/').map((part, i, arr) => ({
      name: part,
      path: arr.slice(0, i + 1).join('/'),
    }));
  }, [current]);

  const createFolder = async () => {
    const name = (current ? `${current}/` : '') + newFolderName.trim().replace(/^\/+|\/+$/g, '');
    if (!newFolderName.trim()) {
      toast('请输入文件夹名称', 'error');
      return;
    }
    try {
      await api.mkdir(name);
      toast('文件夹已创建', 'success');
      setNewFolderOpen(false);
      setNewFolderName('');
      await load(true);
    } catch (e) {
      toast(describeError(e), 'error');
    }
  };

  const openMove = (path: string, name: string) => {
    const dir = path.includes('/') ? path.slice(0, path.lastIndexOf('/')) : '';
    setMoveTarget({ path, name });
    setMoveTo(dir);
  };

  const doMove = async () => {
    if (!moveTarget) return;
    const to = moveTo.trim();
    if (to === '' ? false : to === moveTarget.path) {
      toast('请选择目标文件夹', 'error');
      return;
    }
    setBusy('move');
    try {
      await api.move(moveTarget.path, to || '');
      toast('已移动', 'success');
      setMoveTarget(null);
      await load(true);
    } catch (e) {
      toast(describeError(e), 'error');
    } finally {
      setBusy('');
    }
  };

  const openRename = (path: string, name: string) => {
    setRenameTarget({ path, name: baseName(name) });
    setRenameTo(baseName(name));
  };

  const doRename = async () => {
    if (!renameTarget) return;
    const newName = renameTo.trim();
    if (!newName || newName === renameTarget.name) {
      toast('请输入新名称', 'error');
      return;
    }
    const dir = renameTarget.path.includes('/')
      ? renameTarget.path.slice(0, renameTarget.path.lastIndexOf('/'))
      : '';
    const newPath = dir ? `${dir}/${newName}` : newName;
    setBusy('rename');
    try {
      await api.move(renameTarget.path, newPath);
      toast('已重命名', 'success');
      setRenameTarget(null);
      await load(true);
    } catch (e) {
      toast(describeError(e), 'error');
    } finally {
      setBusy('');
    }
  };

  const remove = async (path: string, label: string) => {
    const ok = await confirm({
      title: '删除到回收站',
      message: `「${label}」将被移入回收站，默认保留 7 天后自动清理。`,
      confirmText: '移入回收站',
    });
    if (!ok) return;
    // Optimistic: remove from list immediately so the UI responds instantly
    setItems((prev) => prev.filter((it) => it.path !== path));
    try {
      await api.trashDelete(path);
      toast('已移入回收站', 'success');
      setSelected(new Set());
      // Silent refresh to sync any server-side changes (folder sizes etc.)
      void load(true);
    } catch (e) {
      toast(describeError(e), 'error');
      // Restore the list on failure
      void load(true);
    }
  };

  // ── multi-select bulk actions ───────────────────────────────────────────────

  const toggleSelect = (id: string) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const toggleAll = () => {
    if (selected.size === visible.length) {
      setSelected(new Set());
    } else {
      setSelected(new Set(visible.map((it) => it.id)));
    }
  };

  const exitSelectMode = () => {
    setSelectMode(false);
    setSelected(new Set());
  };

  const selectedItems = visible.filter((it) => selected.has(it.id));

  const bulkDelete = async () => {
    if (selectedItems.length === 0) return;
    const ok = await confirm({
      title: `删除 ${selectedItems.length} 个文件到回收站`,
      message: `选中的 ${selectedItems.length} 个文件将被移入回收站，默认保留 7 天后自动清理。`,
      confirmText: '移入回收站',
    });
    if (!ok) return;
    const paths = new Set(selectedItems.map((it) => it.path));
    // Optimistic: remove all selected items immediately
    setItems((prev) => prev.filter((it) => !paths.has(it.path)));
    exitSelectMode();
    try {
      await Promise.all(selectedItems.map((it) => api.trashDelete(it.path)));
      toast(`${selectedItems.length} 个文件已移入回收站`, 'success');
      void load(true);
    } catch (e) {
      toast(describeError(e), 'error');
      void load(true);
    }
  };

  const bulkMove = () => {
    if (selectedItems.length === 0) return;
    const dir = selectedItems[0].path.includes('/')
      ? selectedItems[0].path.slice(0, selectedItems[0].path.lastIndexOf('/'))
      : '';
    // Reuse move dialog with a synthetic "bulk" target
    setMoveTarget({ path: '__bulk__', name: `${selectedItems.length} 个文件` });
    setMoveTo(dir);
  };

  const doBulkMove = async () => {
    if (!moveTarget || moveTarget.path !== '__bulk__') return;
    const to = moveTo.trim();
    setBusy('move');
    try {
      await Promise.all(selectedItems.map((it) => api.move(it.path, to || '')));
      toast(`${selectedItems.length} 个文件已移动`, 'success');
      setMoveTarget(null);
      exitSelectMode();
      await load(true);
    } catch (e) {
      toast(describeError(e), 'error');
    } finally {
      setBusy('');
    }
  };

  const openLinks = async (item: LibraryItem) => {
    setLinksTarget(item);
    setLinks(null);
    try {
      setLinks(await api.links(item.path));
    } catch (e) {
      toast(describeError(e), 'error');
    }
  };

  const copy = async (text: string, label: string) => {
    const method = await copyText(text);
    if (method === 'prompt') {
      window.prompt(`请手动复制${label}：`, text);
    } else {
      toast(`${label}已复制`, 'success');
    }
  };

  const isBulkMove = moveTarget?.path === '__bulk__';

  return (
    <div className="library-page">
      <header className="page-head">
        <div>
          <h1>资源管理</h1>
          <p className="muted small">
            {current ? `当前目录：${current}` : '下载根目录'} · {items.length} 个文件 · {mediaCount} 个可播放 · {formatBytes(totalBytes)}
          </p>
          {root && <p className="muted small mono" title={root}>{root}</p>}
        </div>
      </header>

      {error && (
        <div className="alert alert-error" role="alert">
          <Icon name="alert" size={16} />
          <span>{error}</span>
        </div>
      )}

      <div className="library-body">
        <aside className="library-tree" data-testid="library-tree">
          <div className="library-tree-head">
            <Icon name="folder" size={15} />
            <span>目录</span>
          </div>
          <TreeView
            node={tree}
            current={current}
            onSelect={setCurrent}
            depth={-1}
            onRenameFolder={(node) => openRename(node.path, node.name)}
            onMoveFolder={(node) => openMove(node.path, node.name)}
            onDeleteFolder={(node) => void remove(node.path, node.name)}
          />
        </aside>

        <section className="library-main">
          <div className="library-toolbar">
            <nav className="crumbs" aria-label="目录路径">
              <button type="button" className="crumb" onClick={() => setCurrent('')}>
                <Icon name="folder" size={14} />
                <span>根目录</span>
              </button>
              {crumbs.map((c, i) => (
                <span key={c.path} className="crumb-step">
                  <span className="muted">/</span>
                  <button
                    type="button"
                    className={`crumb ${i === crumbs.length - 1 ? 'current' : ''}`}
                    onClick={() => setCurrent(c.path)}
                  >
                    <span>{c.name}</span>
                  </button>
                </span>
              ))}
            </nav>
            <div className="grow" />
            <Button variant="ghost" icon="refresh" onClick={() => void load()}>刷新</Button>
            <Button variant="ghost" icon="folder" onClick={() => setNewFolderOpen(true)}>新建文件夹</Button>
            <Button variant="primary" icon="upload" onClick={() => navigate('/upload')}>上传文件</Button>
            <Button
              variant={selectMode ? 'primary' : 'ghost'}
              icon="check"
              onClick={() => { if (selectMode) exitSelectMode(); else setSelectMode(true); }}
            >
              {selectMode ? '取消选择' : '多选'}
            </Button>
            <input
              className="input"
              placeholder="搜索全部文件…"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              aria-label="搜索资源"
            />
            <select className="input" value={sort} onChange={(e) => setSort(e.target.value as SortKey)} aria-label="排序">
              <option value="recent">最近修改</option>
              <option value="name">文件名</option>
              <option value="size">文件大小</option>
            </select>
            <label className="check">
              <input type="checkbox" checked={onlyMedia} onChange={(e) => setOnlyMedia(e.target.checked)} />
              <span>仅音视频</span>
            </label>
          </div>

          {/* Selection action bar */}
          {selectMode && (
            <div className="select-bar">
              <label className="select-all-check">
                <input
                  type="checkbox"
                  checked={visible.length > 0 && selected.size === visible.length}
                  ref={(el) => { if (el) el.indeterminate = selected.size > 0 && selected.size < visible.length; }}
                  onChange={toggleAll}
                />
                <span>全选（{selected.size}/{visible.length}）</span>
              </label>
              <div className="grow" />
              {selected.size > 0 && (
                <>
                  <span className="muted small">已选 {selected.size} 个</span>
                  <Button size="sm" variant="ghost" icon="folder" onClick={bulkMove}>移动</Button>
                  {selected.size === 1 && (
                    <Button
                      size="sm"
                      variant="ghost"
                      icon="edit"
                      onClick={() => {
                        const it = selectedItems[0];
                        openRename(it.path, it.name);
                      }}
                    >
                      重命名
                    </Button>
                  )}
                  <Button size="sm" variant="ghost" icon="trash" onClick={() => void bulkDelete()}>
                    删除
                  </Button>
                </>
              )}
            </div>
          )}

          {searching && current ? (
            <p className="muted small library-searchhint">正在全库搜索「{query.trim()}」，不受当前目录限制</p>
          ) : null}

          {loading && items.length === 0 ? (
            <div className="empty"><Spinner /><div>正在扫描下载目录…</div></div>
          ) : visible.length === 0 ? (
            <div className="empty">
              <Icon name="folder" size={30} />
              <div>{items.length === 0 ? '下载目录里还没有文件' : searching ? '没有匹配的资源' : '此目录为空'}</div>
            </div>
          ) : (
            <ul className="library-grid" data-testid="library-grid">
              {visible.map((it) => {
                const playable = Boolean(it.media);
                const isSelected = selected.has(it.id);
                return (
                  <li
                    key={it.id}
                    className={`library-card ${isSelected ? 'selected' : ''} ${selectMode ? 'selectable' : ''}`}
                    onClick={selectMode ? () => toggleSelect(it.id) : undefined}
                  >
                    {selectMode && (
                      <div className="card-checkbox">
                        <input
                          type="checkbox"
                          checked={isSelected}
                          onChange={() => toggleSelect(it.id)}
                          onClick={(e) => e.stopPropagation()}
                          aria-label={`选择 ${baseName(it.name)}`}
                        />
                      </div>
                    )}
                    <div className="library-card-top">
                      <div className="library-icon">
                        <Icon name={it.media === 'video' ? 'video' : it.media === 'audio' ? 'play' : 'file'} size={22} />
                      </div>
                      <div className="library-meta">
                        <div className="file-path" title={it.path}>{baseName(it.name)}</div>
                        <div className="muted small ellipsis" title={it.path}>{it.path}</div>
                        <div className="muted small num">{formatBytes(it.size)} · {formatDate(it.modifiedAt)}</div>
                      </div>
                    </div>
                    {!selectMode && (
                      <div className="library-actions">
                        {playable && (
                          <Button
                            size="sm"
                            variant="primary"
                            icon="play"
                            onClick={() => {
                              if (it.taskId) navigate(`/play/${it.taskId}/${it.fileIndex}?from=library`);
                              else navigate(`/playlib/${encodeURIComponent(it.path)}?from=library`);
                            }}
                            data-testid={`library-play-${it.id}`}
                          >
                            播放
                          </Button>
                        )}
                        {it.media && (
                          <Button size="sm" variant="ghost" icon="external" onClick={() => void openLinks(it)} data-testid={`library-local-${it.id}`}>
                            本地播放
                          </Button>
                        )}
                        <ItemMenu
                          variant="card"
                          onRename={() => openRename(it.path, it.name)}
                          onMove={() => openMove(it.path, it.name)}
                          onDelete={() => void remove(it.path, it.name)}
                        />
                      </div>
                    )}
                  </li>
                );
              })}
            </ul>
          )}
        </section>
      </div>

      {/* New folder dialog */}
      <Dialog
        open={newFolderOpen}
        onClose={() => setNewFolderOpen(false)}
        title={current ? `在「${current}」下新建文件夹` : '新建文件夹'}
        footer={
          <>
            <Button variant="ghost" onClick={() => setNewFolderOpen(false)}>取消</Button>
            <Button variant="primary" onClick={() => void createFolder()}>创建</Button>
          </>
        }
      >
        <Field label="文件夹路径" hint={current ? `将创建在 ${current}/ 下` : '支持多级路径，例如：电影/纪录片'}>
          <input className="input" value={newFolderName} onChange={(e) => setNewFolderName(e.target.value)} placeholder="文件夹名称" />
        </Field>
      </Dialog>

      {/* Move dialog — used for single file, bulk, and folders */}
      <Dialog
        open={moveTarget !== null}
        onClose={() => setMoveTarget(null)}
        title={`移动「${moveTarget ? moveTarget.name : ''}」`}
        footer={
          <>
            <Button variant="ghost" onClick={() => setMoveTarget(null)}>取消</Button>
            <Button
              variant="primary"
              icon="check"
              disabled={busy === 'move'}
              onClick={() => void (isBulkMove ? doBulkMove() : doMove())}
            >
              移动
            </Button>
          </>
        }
      >
        <Field label="目标文件夹" hint="可选择已有文件夹，也可以直接输入新路径；留空则移到根目录">
          <input
            className="input"
            list="library-folders"
            value={moveTo}
            onChange={(e) => setMoveTo(e.target.value)}
            placeholder="根目录（留空）"
          />
          <datalist id="library-folders">
            {folders.map((f) => <option key={f} value={f} />)}
          </datalist>
        </Field>
      </Dialog>

      {/* Rename dialog — shared for files and folders */}
      <Dialog
        open={renameTarget !== null}
        onClose={() => setRenameTarget(null)}
        title={`重命名「${renameTarget ? renameTarget.name : ''}」`}
        footer={
          <>
            <Button variant="ghost" onClick={() => setRenameTarget(null)}>取消</Button>
            <Button variant="primary" icon="check" disabled={busy === 'rename'} onClick={() => void doRename()}>
              重命名
            </Button>
          </>
        }
      >
        <Field label="新名称">
          <input
            className="input"
            value={renameTo}
            onChange={(e) => setRenameTo(e.target.value)}
            onKeyDown={(e) => { if (e.key === 'Enter') void doRename(); }}
            placeholder="输入新名称"
            ref={renameInputRef}
          />
        </Field>
      </Dialog>

      {/* Local player links dialog */}
      <Dialog
        open={linksTarget !== null}
        onClose={() => { setLinksTarget(null); setLinks(null); }}
        title={`本地播放「${linksTarget ? baseName(linksTarget.name) : ''}」`}
        width={640}
      >
        {!links ? (
          <div className="empty"><Spinner /><div>正在生成播放链接…</div></div>
        ) : (
          <div className="info-stack">
            <PlayerGrid httpUrl={new URL(links.webdav, location.origin).toString()} webdav={new URL(links.webdav, location.origin).toString()} authedWebdav={links.webdavAuthed ?? undefined} />
            <div className="link-row">
              <div className="muted small">WebDAV 地址</div>
              <code className="mono small break-all">{new URL(links.webdav, location.origin).toString()}</code>
              <Button size="sm" variant="ghost" icon="copy" onClick={() => void copy(new URL(links.webdav, location.origin).toString(), 'WebDAV 地址')}>复制</Button>
            </div>
            {links.smb && (
              <div className="link-row">
                <div className="muted small">Samba 直链</div>
                <code className="mono small break-all">{links.smb}</code>
                <Button size="sm" variant="ghost" icon="copy" onClick={() => void copy(links.smb!, 'Samba 地址')}>复制</Button>
              </div>
            )}
            <div className="link-row">
              <div className="muted small">.strm 文件</div>
              <a className="btn btn-default btn-sm" href={api.strmUrl(linksTarget!.path)} download><Icon name="download" size={15} />下载 .strm</a>
            </div>
            <p className="muted small">
              点击播放器图标会尝试调起对应本地 / 移动端播放器；若未安装则无反应。iOS 推荐 Infuse 或 nPlayer，macOS 推荐 IINA，Windows 推荐 PotPlayer 或 MPC-HC。
            </p>
          </div>
        )}
      </Dialog>
      {confirmNode}
    </div>
  );
}
