import { lazy, Suspense, useCallback, useEffect, useMemo, useState } from 'react';
import { api, UNAUTHORIZED_EVENT } from './api';
import { FilesDialog, type FilesMode } from './components/FilesDialog';
import { LimitsDialog } from './components/LimitsDialog';
import { NewTaskDialog } from './components/NewTaskDialog';
import { Sidebar } from './components/Sidebar';
import { StatusBar } from './components/StatusBar';
import { TaskTable } from './components/TaskTable';
import { TopBar } from './components/TopBar';
import { UiContext } from './components/ui-context';
import { Spinner, ToastProvider } from './components/ui';
import { LoginPage } from './pages/LoginPage';
import { SystemPage } from './pages/SystemPage';
import { navigate, useHashRoute } from './router';
import { startLiveFeed, useStore } from './store';
import type { Me, Task } from './types';

// hls.js is large: load the player (and only the player) on demand.
const PlayerPage = lazy(() => import('./pages/PlayerPage').then((m) => ({ default: m.PlayerPage })));
const LibraryPage = lazy(() => import('./pages/LibraryPage').then((m) => ({ default: m.LibraryPage })));
const TrashPage = lazy(() => import('./pages/TrashPage').then((m) => ({ default: m.TrashPage })));
const HistoryPage = lazy(() => import('./pages/HistoryPage').then((m) => ({ default: m.HistoryPage })));
const UploadPage = lazy(() => import('./pages/UploadPage').then((m) => ({ default: m.UploadPage })));
const SearchPage = lazy(() => import('./pages/SearchPage').then((m) => ({ default: m.SearchPage })));

export default function App() {
  const [me, setMe] = useState<Me | null>(null);

  useEffect(() => {
    api
      .me()
      .then(setMe)
      .catch(() => setMe({ authenticated: false, username: '', noAuth: false }));
  }, []);

  useEffect(() => {
    const onUnauthorized = () => setMe({ authenticated: false, username: '', noAuth: false });
    window.addEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
    return () => window.removeEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
  }, []);

  if (!me) return <div className="splash">正在连接…</div>;
  if (!me.authenticated) return <LoginPage onLogin={setMe} />;
  return (
    <ToastProvider>
      <Shell />
    </ToastProvider>
  );
}

function Shell() {
  const route = useHashRoute();
  const store = useStore();
  const [query, setQuery] = useState(route.page === 'tasks' ? route.query : '');
  const [newTaskOpen, setNewTaskOpen] = useState(false);
  const [limitsOpen, setLimitsOpen] = useState(false);
  const [filesTarget, setFilesTarget] = useState<{ taskId: string; mode: FilesMode } | null>(null);

  useEffect(() => {
    startLiveFeed();
  }, []);

  useEffect(() => {
    if (route.page === 'tasks') setQuery(route.query);
  }, [route]);

  const openNewTask = useCallback(() => setNewTaskOpen(true), []);
  const openLimits = useCallback(() => setLimitsOpen(true), []);
  const openFiles = useCallback((taskId: string, mode: FilesMode) => setFilesTarget({ taskId, mode }), []);

  const ui = useMemo(() => ({ openNewTask, openLimits, openFiles }), [openNewTask, openLimits, openFiles]);

  const setRouteQuery = (q: string) => {
    setQuery(q);
    const base = route.page === 'tasks' && route.filter !== 'all' ? `/filter/${route.filter}` : '/';
    navigate(q ? `${base}?q=${encodeURIComponent(q)}` : base);
  };

  const folders = useMemo(
    () => Array.from(new Set(store.tasks.map((t) => t.folder).filter(Boolean) as string[])).sort(),
    [store.tasks],
  );

  // The player is immersive: no sidebar, top bar or status bar.
  if (route.page === 'player') {
    const playerProps = 'taskId' in route
      ? { taskId: route.taskId, fileIndex: route.fileIndex, from: route.from }
      : { libPath: route.libPath, taskId: '', fileIndex: 0, from: route.from };
    return (
      <UiContext.Provider value={ui}>
        <Suspense fallback={<div className="splash"><Spinner size={24} /></div>}>
          <PlayerPage {...playerProps} />
        </Suspense>
        <FilesDialog
          target={filesTarget}
          task={store.tasks.find((t) => t.id === filesTarget?.taskId)}
          onClose={() => setFilesTarget(null)}
          onPlay={(idx) => {
            setFilesTarget(null);
            if ('taskId' in route) navigate(`/play/${filesTarget?.taskId ?? route.taskId}/${idx}`);
          }}
        />
      </UiContext.Provider>
    );
  }

  // When a torrent is added for file selection, open its file list once metadata arrives.
  const filesTask = store.tasks.find((t) => t.id === filesTarget?.taskId);

  return (
    <UiContext.Provider value={ui}>
      <div className="app">
        <Sidebar filter={route.page === 'tasks' ? route.filter : 'all'} page={route.page} />
        <main className="main">
          <TopBar query={query} onQuery={setRouteQuery} onNewTask={openNewTask} />
          <div className="content">
            {store.offline && (
              <div className="alert alert-error banner" role="alert">
                无法连接到服务器，正在自动重试…
              </div>
            )}
            {route.page === 'library' ? (
              <Suspense fallback={<div className="splash"><Spinner size={24} /></div>}>
                <LibraryPage />
              </Suspense>
            ) : route.page === 'trash' ? (
              <Suspense fallback={<div className="splash"><Spinner size={24} /></div>}>
                <TrashPage />
              </Suspense>
            ) : route.page === 'history' ? (
              <Suspense fallback={<div className="splash"><Spinner size={24} /></div>}>
                <HistoryPage />
              </Suspense>
            ) : route.page === 'upload' ? (
              <Suspense fallback={<div className="splash"><Spinner size={24} /></div>}>
                <UploadPage />
              </Suspense>
            ) : route.page === 'system' ? (
              <SystemPage />
            ) : route.page === 'search' ? (
              <Suspense fallback={<div className="splash"><Spinner size={24} /></div>}>
                <SearchPage />
              </Suspense>
            ) : (
              <TaskTable tasks={store.tasks} filter={route.page === 'tasks' ? route.filter : 'all'} query={query} />
            )}
          </div>
          <StatusBar />
        </main>
      </div>
      <NewTaskDialog
        open={newTaskOpen}
        onClose={() => setNewTaskOpen(false)}
        folders={folders}
        onAdded={(task: Task, chooseFiles: boolean) => {
          if (chooseFiles) setFilesTarget({ taskId: task.id, mode: 'select' });
        }}
      />
      <LimitsDialog
        open={limitsOpen}
        limits={store.stats?.limits ?? { download: 0, upload: 0 }}
        onClose={() => setLimitsOpen(false)}
      />
      <FilesDialog
        target={filesTarget}
        task={filesTask}
        onClose={() => setFilesTarget(null)}
        onPlay={(idx) => {
          setFilesTarget(null);
          navigate(`/play/${filesTarget?.taskId}/${idx}?from=library`);
        }}
      />
    </UiContext.Provider>
  );
}
