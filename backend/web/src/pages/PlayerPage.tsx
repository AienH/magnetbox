import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { RefObject } from 'react';
import Hls from 'hls.js';
import { api, describeError, playlistUrl } from '../api';
import { navigate } from '../router';
import { useStore } from '../store';
import type { FileInfo, FileLinks, MediaResponse, Task } from '../types';
import { baseName, copyText, formatBytes, formatDuration, isPlayable } from '../utils';
import { Icon } from '../components/Icon';
import { Button, IconButton, Spinner, useToast } from '../components/ui';
import { useUi } from '../components/ui-context';
import { PlayerGrid } from '../components/PlayerGrid';

interface Props {
  taskId: string;
  fileIndex: number;
  from?: string;
  libPath?: string; // set when playing a library file without an associated task
}

const SPEEDS = [0.5, 0.75, 1, 1.25, 1.5, 2];

interface TouchGestureCallbacks {
  onScrubChange: (delta: number) => void;
  onScrubCommit: () => void;
  onFastForwardStart: () => void;
  onFastForwardEnd: () => void;
}

function useTouchGestures(
  ref: RefObject<HTMLDivElement | null>,
  totalRef: RefObject<number>,
  callbacks: TouchGestureCallbacks,
) {
  const cbRef = useRef<TouchGestureCallbacks>(callbacks);
  cbRef.current = callbacks;

  useEffect(() => {
    const el = ref.current;
    if (!el) return;

    let startX = 0;
    let startY = 0;
    let isFastForwarding = false;
    let isScrubbing = false;
    let longPressTimer = 0;

    const onTouchStart = (e: TouchEvent) => {
      const target = e.target as HTMLElement | null;
      if (target && target.closest('.player-controls')) return;
      const touch = e.touches[0];
      startX = touch.clientX;
      startY = touch.clientY;
      isFastForwarding = false;
      isScrubbing = false;

      longPressTimer = window.setTimeout(() => {
        isFastForwarding = true;
        cbRef.current.onFastForwardStart();
      }, 500);
    };

    const onTouchMove = (e: TouchEvent) => {
      const touch = e.touches[0];
      const dx = touch.clientX - startX;
      const dy = touch.clientY - startY;

      // Cancel long-press if the finger moves, but don't scrub.
      if (Math.abs(dx) > 10 || Math.abs(dy) > 10) {
        window.clearTimeout(longPressTimer);
      }
    };

    const onTouchEnd = () => {
      window.clearTimeout(longPressTimer);
      if (isFastForwarding) {
        cbRef.current.onFastForwardEnd();
      } else if (isScrubbing) {
        cbRef.current.onScrubCommit();
      }
      isFastForwarding = false;
      isScrubbing = false;
    };

    el.addEventListener('touchstart', onTouchStart, { passive: false });
    el.addEventListener('touchmove', onTouchMove, { passive: false });
    el.addEventListener('touchend', onTouchEnd, { passive: false });
    el.addEventListener('touchcancel', onTouchEnd, { passive: false });

    return () => {
      window.clearTimeout(longPressTimer);
      el.removeEventListener('touchstart', onTouchStart);
      el.removeEventListener('touchmove', onTouchMove);
      el.removeEventListener('touchend', onTouchEnd);
      el.removeEventListener('touchcancel', onTouchEnd);
    };
  }, [ref, totalRef]);
}

function httpVirtualFile(task: Task): FileInfo | undefined {
  if (task.kind !== 'http' || !task.name) return undefined;
  return { index: 0, path: task.name, size: task.totalSize, completed: task.completedSize, selected: true, media: 'video' };
}

function modeLabel(m: MediaResponse): string {
  if (m.decision.mode === 'direct') return '直接播放';
  if (m.decision.videoTranscode) return '实时转码';
  if (m.decision.audioTranscode) return '转封装 + 音频转码';
  return '边下边播 · 转封装';
}

export function PlayerPage({ taskId, fileIndex, from, libPath }: Props) {
  const toast = useToast();
  const { openFiles } = useUi();
  const tasks = useStore().tasks;
  const storeTask = tasks.find((t) => t.id === taskId);
  const [fetchedTask, setFetchedTask] = useState<import('../types').Task | null>(null);
  const [taskFetchDone, setTaskFetchDone] = useState(false);
  const task = storeTask ?? fetchedTask ?? undefined;

  // If the task isn't in the live store (e.g. completed and removed), fetch it once.
  useEffect(() => {
    if (storeTask) { setTaskFetchDone(true); return; }
    setTaskFetchDone(false);
    let cancelled = false;
    api.getTask(taskId)
      .then(({ task: t }) => { if (!cancelled) { setFetchedTask(t); setTaskFetchDone(true); } })
      .catch(() => { if (!cancelled) { setFetchedTask(null); setTaskFetchDone(true); } });
    return () => { cancelled = true; };
  }, [taskId, storeTask]);

  const files = useMemo(() => task?.files ?? [], [task?.files]);
  const file = task?.files?.find((f) => f.index === fileIndex) ?? (task ? httpVirtualFile(task) : undefined);
  const playable = useMemo(() => files.filter(isPlayable), [files]);

  const videoRef = useRef<HTMLVideoElement>(null);
  const shellRef = useRef<HTMLDivElement>(null);
  const hlsRef = useRef<Hls | null>(null);
  const sessionRef = useRef<string | null>(null);
  const hlsGen = useRef(0);
  const seekTimer = useRef(0);
  const idleTimer = useRef(0);

  const [media, setMedia] = useState<MediaResponse | null>(null);
  const [phase, setPhase] = useState<'loading' | 'ready' | 'error'>('loading');
  const [error, setError] = useState('');
  const [loadError, setLoadError] = useState('');
  const [reloadKey, setReloadKey] = useState(0);
  const [forceDirect, setForceDirect] = useState(false);
  const [sessionStart, setSessionStart] = useState(0);
  const [available, setAvailable] = useState(0);
  const [time, setTime] = useState(0);
  const [playing, setPlaying] = useState(false);
  const [waiting, setWaiting] = useState(false);
  const [volume, setVol] = useState(() => Math.min(1, Math.max(0, Number(localStorage.getItem('mb.volume') ?? '1'))));
  const [muted, setMute] = useState(() => localStorage.getItem('mb.muted') === '1');
  const [rate, setRate] = useState(1);
  const rateRef = useRef(1);
  const [scrub, setScrub] = useState<number | null>(null);
  const [idle, setIdle] = useState(false);
  const [isFastForwarding, setIsFastForwarding] = useState(false);
  const [stalled, setStalled] = useState(false);
  const stallTimer = useRef(0);
  const lastTimeRef = useRef(0);
  const hasPlayedRef = useRef(false);
  const [fileLinks, setFileLinks] = useState<FileLinks | null>(null);

  const totalRef = useRef(0);
  const shownTimeRef = useRef(0);

  const teardown = useCallback(() => {
    // Invalidate any in-flight seek so a late HLS response can't resurrect a session.
    hlsGen.current += 1;
    hasPlayedRef.current = false;
    window.clearTimeout(seekTimer.current);
    // Pause and detach the video element first so buffered audio stops immediately.
    const video = videoRef.current;
    if (video) {
      video.pause();
      video.src = '';
      video.load();
    }
    hlsRef.current?.destroy();
    hlsRef.current = null;
    const sid = sessionRef.current;
    sessionRef.current = null;
    if (sid) api.closeSession(sid).catch(() => undefined);
  }, []);

  const mode = media ? (forceDirect ? 'direct' : media.decision.mode) : 'direct';

  // Close the server-side remux session even when the tab is closed abruptly.
  useEffect(() => {
    const onHide = () => {
      const sid = sessionRef.current;
      if (!sid) return;
      void fetch(`/api/stream/${sid}`, { method: 'DELETE', keepalive: true, credentials: 'same-origin', headers: { 'X-Requested-With': 'magnetbox' } }).catch(() => undefined);
    };
    window.addEventListener('pagehide', onHide);
    return () => {
      window.removeEventListener('pagehide', onHide);
      teardown();
    };
  }, [teardown]);

  // Fetch WebDAV/authed links for the local-player buttons once media is known.
  useEffect(() => {
    if (!media) { setFileLinks(null); return; }
    let cancelled = false;
    if (libPath) {
      api.links(libPath).then((l) => { if (!cancelled) setFileLinks(l); }).catch(() => undefined);
    } else {
      api.taskFileLinks(taskId, fileIndex).then((l) => { if (!cancelled) setFileLinks(l); }).catch(() => undefined);
    }
    return () => { cancelled = true; };
  }, [media, libPath, taskId, fileIndex]);
  useEffect(() => {
    const ctrl = new AbortController();
    setMedia(null);
    setPhase('loading');
    setLoadError('');
    setForceDirect(false);
    teardown();
    if (libPath) {
      api
        .libraryMedia(libPath, ctrl.signal)
        .then((m) => {
          setMedia(m);
          setPhase('ready');
        })
        .catch((e: unknown) => {
          if (ctrl.signal.aborted || (e instanceof DOMException && e.name === 'AbortError')) return;
          setLoadError(describeError(e));
          setPhase('error');
        });
    } else {
      api
        .media(taskId, fileIndex, ctrl.signal)
        .then((m) => {
          setMedia(m);
          setPhase('ready');
        })
        .catch((e: unknown) => {
          if (ctrl.signal.aborted || (e instanceof DOMException && e.name === 'AbortError')) return;
          setLoadError(describeError(e));
          setPhase('error');
        });
    }
    return () => ctrl.abort();
  }, [taskId, fileIndex, libPath, reloadKey, teardown]);

  const startHls = useCallback(
    async (start: number) => {
      const video = videoRef.current;
      if (!video) return;
      const gen = hlsGen.current + 1;
      hlsGen.current = gen;
      setError('');
      setWaiting(true);
      setAvailable(0);
      try {
        const s = libPath
          ? await api.openLibraryHls(libPath, start)
          : await api.openHls(taskId, fileIndex, start);
        if (gen !== hlsGen.current) {
          // A newer seek superseded this one: drop the session we just created.
          api.closeSession(s.sessionId).catch(() => undefined);
          return;
        }
        const oldHls = hlsRef.current;
        const oldSid = sessionRef.current;
        hlsRef.current = null;
        oldHls?.destroy();
        sessionRef.current = s.sessionId;
        if (oldSid && oldSid !== s.sessionId) api.closeSession(oldSid).catch(() => undefined);
        setSessionStart(start);
        const url = playlistUrl(s.sessionId);
        if (video.canPlayType('application/vnd.apple.mpegurl')) {
          video.src = url;
          void video.play().catch(() => undefined);
          setWaiting(false);
          return;
        }
        if (!Hls.isSupported()) {
          setError('当前浏览器不支持 HLS 播放');
          setWaiting(false);
          return;
        }
        const hls = new Hls({
          // Same-origin requests already carry the session cookie; flag it explicitly for
          // reverse-proxy deployments where the API lives behind another hostname.
          xhrSetup: (xhr) => {
            xhr.withCredentials = true;
          },
          liveDurationInfinity: false,
          enableWorker: true,
          lowLatencyMode: false,
          backBufferLength: 60,
          // Large buffer so that speed-up (1.25×–2×) drains it slowly enough to
          // keep playback smooth without triggering a media-error recovery cycle.
          maxBufferLength: 120,
          maxMaxBufferLength: 300,
          manifestLoadingTimeOut: 30000,
          levelLoadingTimeOut: 30000,
          fragLoadingTimeOut: 120000,
        });
        hlsRef.current = hls;
        let networkRetries = 0;
        const MAX_NETWORK_RETRIES = 6;
        hls.on(Hls.Events.ERROR, (_ev, data) => {
          if (gen !== hlsGen.current) return;
          if (!data.fatal) return;
          if (data.type === Hls.ErrorTypes.NETWORK_ERROR) {
            if (networkRetries < MAX_NETWORK_RETRIES) {
              networkRetries += 1;
              // Exponential backoff: 500ms, 1s, 2s, 4s, 8s, 16s
              const delay = Math.min(500 * Math.pow(2, networkRetries - 1), 16000);
              setTimeout(() => {
                if (gen === hlsGen.current) hls.startLoad();
              }, delay);
            } else {
              setError('网络错误，分片加载失败，请拖动进度条重新缓冲或点击重试');
            }
            return;
          }
          if (data.type === Hls.ErrorTypes.MEDIA_ERROR) {
            hls.recoverMediaError();
            return;
          }
          setError(`播放出错（${String(data.details)}），请重试或拖动进度条重新缓冲`);
        });
        // Reset retry counter when a fragment loads successfully.
        hls.on(Hls.Events.FRAG_LOADED, () => { networkRetries = 0; });
        hls.on(Hls.Events.LEVEL_LOADED, (_ev, data) => {
          if (gen !== hlsGen.current) return;
          // The playlist grows while ffmpeg remuxes; remember how much is playable.
          setAvailable(Math.max(0, data.details.totalduration));
          setWaiting(false);
        });
        hls.loadSource(url);
        hls.attachMedia(video);
        hls.on(Hls.Events.MANIFEST_PARSED, () => {
          if (gen !== hlsGen.current) return;
          video.playbackRate = rateRef.current;
          void video.play().catch(() => undefined);
          setWaiting(false);
        });
      } catch (e) {
        if (gen !== hlsGen.current) return;
        setError(describeError(e));
        setWaiting(false);
      }
    },
    [taskId, fileIndex, libPath],
  );

  useEffect(() => {
    if (!media || phase !== 'ready') return;
    if (mode === 'hls') void startHls(0);
    else {
      const video = videoRef.current;
      if (video && mode === 'direct') void video.play().catch(() => undefined);
    }
  }, [media, mode, phase, startHls]);

  // Keep the remux session alive while this player is mounted.
  useEffect(() => {
    const timer = window.setInterval(() => {
      const sid = sessionRef.current;
      if (sid) api.pingSession(sid).catch(() => undefined);
    }, 8000);
    return () => window.clearInterval(timer);
  }, []);

  // Stall detector: if the video is buffering and time hasn't moved for 20s, surface
  // a recovery button instead of freezing silently with the spinner.
  useEffect(() => {
    if (!waiting) {
      window.clearTimeout(stallTimer.current);
      setStalled(false);
      lastTimeRef.current = time;
      return;
    }
    lastTimeRef.current = time;
    window.clearTimeout(stallTimer.current);
    stallTimer.current = window.setTimeout(() => {
      // Only mark stalled if time still hasn't moved.
      setStalled(true);
    }, 20000);
    return () => window.clearTimeout(stallTimer.current);
  }, [waiting, time]);

  // Auto-hide controls when the pointer rests.
  useEffect(() => {
    const shell = shellRef.current;
    if (!shell) return;
    const wake = () => {
      setIdle(false);
      window.clearTimeout(idleTimer.current);
      idleTimer.current = window.setTimeout(() => setIdle(playing), 2600);
    };
    shell.addEventListener('pointermove', wake);
    shell.addEventListener('pointerdown', wake);
    wake();
    return () => {
      shell.removeEventListener('pointermove', wake);
      shell.removeEventListener('pointerdown', wake);
      window.clearTimeout(idleTimer.current);
    };
  }, [playing]);

  const total = media?.media.duration || videoRef.current?.duration || 0;
  const shownTime = scrub ?? (mode === 'hls' ? sessionStart + time : time);
  totalRef.current = total;
  shownTimeRef.current = shownTime;

  const seekTo = useCallback(
    (t: number) => {
      const video = videoRef.current;
      if (!video) return;
      const clamped = Math.max(0, Math.min(t, total > 0 ? total - 0.2 : t));
      if (mode !== 'hls') {
        video.currentTime = clamped;
        return;
      }
      const end = sessionStart + available;
      if (clamped >= sessionStart - 0.5 && clamped <= end + 0.5) {
        // Already remuxed: an instant seek, no ffmpeg restart.
        window.clearTimeout(seekTimer.current);
        video.currentTime = Math.max(0, clamped - sessionStart);
      } else {
        // Outside the remuxed range: coalesce rapid drags into one session start so
        // dragging the timeline doesn't spawn a new ffmpeg process per pointer event.
        window.clearTimeout(seekTimer.current);
        seekTimer.current = window.setTimeout(() => void startHls(Math.floor(clamped)), 220);
      }
    },
    [mode, sessionStart, available, startHls, total],
  );

  const togglePlay = () => {
    const video = videoRef.current;
    if (!video) return;
    if (video.paused) void video.play().catch(() => undefined);
    else video.pause();
  };

  const toggleFullscreen = () => {
    const shell = shellRef.current;
    const video = videoRef.current as (HTMLVideoElement & { webkitEnterFullscreen?: () => void }) | null;
    if (!shell) return;
    if (document.fullscreenElement) {
      void document.exitFullscreen();
    } else if (document.fullscreenEnabled && shell.requestFullscreen) {
      // Standard Fullscreen API (Android Chrome, desktop)
      void shell.requestFullscreen().catch(() => undefined);
    } else {
      // iOS Safari fallback: document.fullscreenEnabled is false
      video?.webkitEnterFullscreen?.();
    }
  };

  // volume and playbackRate are not React props on media elements: apply them imperatively.
  useEffect(() => {
    const video = videoRef.current;
    if (video) video.volume = volume;
  }, [volume, phase]);

  useEffect(() => {
    rateRef.current = rate;
    const video = videoRef.current;
    if (video) video.playbackRate = rate;
  }, [rate, phase]);

  const setVolume = (v: number) => {
    const next = Math.min(1, Math.max(0, v));
    setVol(next);
    if (next > 0) setMute(false);
    localStorage.setItem('mb.volume', String(next));
  };
  const toggleMute = () => {
    setMute((m) => {
      localStorage.setItem('mb.muted', m ? '0' : '1');
      return !m;
    });
  };

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null;
      if (target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA')) return;
      const video = videoRef.current;
      if (!video) return;
      switch (e.key) {
        case ' ':
        case 'k':
          e.preventDefault();
          togglePlay();
          break;
        case 'ArrowLeft':
          e.preventDefault();
          seekTo(shownTime - 5);
          break;
        case 'ArrowRight':
          e.preventDefault();
          seekTo(shownTime + 5);
          break;
        case 'ArrowUp':
          e.preventDefault();
          setVolume(volume + 0.05);
          break;
        case 'ArrowDown':
          e.preventDefault();
          setVolume(volume - 0.05);
          break;
        case 'm':
          toggleMute();
          break;
        case 'f':
          toggleFullscreen();
          break;
        case 'Escape':
          break;
        default:
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  });

  useTouchGestures(shellRef, totalRef, {
    onScrubChange: () => { /* swipe-to-scrub removed */ },
    onScrubCommit: () => { /* swipe-to-scrub removed */ },
    onFastForwardStart: () => {
      setIsFastForwarding(true);
      const v = videoRef.current;
      if (v) v.playbackRate = 1.25;
    },
    onFastForwardEnd: () => {
      setIsFastForwarding(false);
      const v = videoRef.current;
      if (v) v.playbackRate = rate;
    },
  });

  const copyLink = async () => {
    if (!media) return;
    const url = `${location.origin}${media.rawUrl}`;
    try {
      const method = await copyText(url);
      if (method === 'prompt') {
        window.prompt('请手动复制下面的播放地址：', url);
        toast('浏览器阻止了自动复制，请在弹窗中手动复制', 'info');
      } else {
        toast('播放地址已复制，可粘贴到 PotPlayer / VLC', 'success');
      }
    } catch {
      window.prompt('请手动复制下面的播放地址：', url);
    }
  };

  const downloadPct = file && file.size > 0 ? Math.min(100, (file.completed / file.size) * 100) : 0;
  // All three bars share ONE time coordinate so the playhead, the buffered range and
  // the remuxed range line up. Byte-download progress is shown separately in the sidebar.
  let bufferFrom = 0;
  let bufferTo = 0;
  {
    const video = videoRef.current;
    if (video && total > 0) {
      const offset = mode === 'hls' ? sessionStart : 0;
      const t = shownTime - offset;
      // Prefer the range covering the playhead; fall back to the furthest buffered point.
      for (let i = 0; i < video.buffered.length; i += 1) {
        if (video.buffered.start(i) <= t + 0.5 && t <= video.buffered.end(i) + 0.5) {
          bufferFrom = video.buffered.start(i) + offset;
          bufferTo = video.buffered.end(i) + offset;
          break;
        }
      }
      if (bufferTo === 0 && video.buffered.length > 0) {
        for (let i = 0; i < video.buffered.length; i += 1) {
          bufferTo = Math.max(bufferTo, video.buffered.end(i) + offset);
        }
      }
      // HLS: ffmpeg has remuxed [sessionStart, sessionStart + available]; count that as
      // playable too even before hls.js reports it buffered.
      if (mode === 'hls' && available > 0) {
        bufferFrom = bufferFrom === 0 ? sessionStart : Math.min(bufferFrom, sessionStart);
        bufferTo = Math.max(bufferTo, sessionStart + available);
      }
    }
  }
  const pctOf = (sec: number) => (total > 0 ? Math.min(100, Math.max(0, (sec / total) * 100)) : 0);
  const playedPct = pctOf(shownTime);
  const bufferFromPct = pctOf(bufferFrom);
  const bufferToPct = Math.max(pctOf(bufferTo), playedPct);

  const nextFile = playable.find((f) => f.index > fileIndex);

  if (!task && !libPath) {
    if (!taskFetchDone) {
      return (
        <div className="empty-state">
          <Spinner size={28} />
          <div className="empty-title">正在加载任务信息…</div>
        </div>
      );
    }
    return (
      <div className="empty-state">
        <Icon name="alert" size={36} />
        <div className="empty-title">任务不存在或已被删除</div>
        <Button variant="default" onClick={() => navigate('/')}>
          返回任务列表
        </Button>
      </div>
    );
  }

  return (
    <div className="player">
      <div className={`player-shell ${idle ? 'idle' : ''}`} ref={shellRef}>
        {phase === 'loading' && (
          <div className="player-overlay" data-testid="player-loading">
            <Spinner size={28} />
            <div>正在读取媒体信息…</div>
            <div className="muted small">首次播放需要先下载文件头所在的分片，可能需要等待几秒到一分钟</div>
          </div>
        )}
        {phase === 'error' && (
          <div className="player-overlay" data-testid="player-error">
            <Icon name="alert" size={32} />
            <div className="overlay-title">无法播放</div>
            <div className="muted">{loadError}</div>
            <div className="row gap">
              <Button
                variant="primary"
                icon="refresh"
                onClick={() => {
                  setPhase('loading');
                  setReloadKey((k) => k + 1);
                }}
              >
                重试
              </Button>
              <Button onClick={() => navigate('/')}>返回</Button>
            </div>
          </div>
        )}
        {phase === 'ready' && media && media.decision.mode === 'unsupported' && !forceDirect && (
          <div className="player-overlay" data-testid="player-unsupported">
            <Icon name="alert" size={32} />
            <div className="overlay-title">该视频需要转码才能在浏览器播放</div>
            <div className="muted">{media.decision.reason}</div>
            <div className="row gap wrap">
              <Button variant="primary" icon="copy" onClick={() => void copyLink()}>
                复制地址用本地播放器打开
              </Button>
              <Button onClick={() => setForceDirect(true)}>仍要尝试直接播放</Button>
              <Button variant="ghost" onClick={() => openFiles(taskId, 'play')}>
                播放其他文件
              </Button>
            </div>
            <div className="muted small">如需浏览器内直接观看，可在服务端设置 MB_ALLOW_TRANSCODE=true 开启实时转码（CPU 占用较高）。</div>
          </div>
        )}
        {phase === 'ready' && media && (media.decision.mode !== 'unsupported' || forceDirect) && (
          <video
            ref={videoRef}
            className="player-video"
            src={mode === 'direct' ? media.rawUrl : undefined}
            autoPlay
            playsInline
            muted={muted}
            onTimeUpdate={(e) => setTime(e.currentTarget.currentTime)}
            onPlay={() => {
              hasPlayedRef.current = true;
              setPlaying(true);
              setWaiting(false);
            }}
            onPause={() => setPlaying(false)}
            onWaiting={() => setWaiting(true)}
            onPlaying={() => setWaiting(false)}
            onCanPlay={() => setWaiting(false)}
            onEnded={() => setPlaying(false)}
            onClick={() => {
              // Touch devices fire a synthetic click after every tap, which would pause
              // playback (especially annoying in fullscreen). Only desktop mouse
              // clicks toggle play; on touch, use the control-bar button.
              if (window.matchMedia('(pointer: coarse)').matches) return;
              togglePlay();
            }}
            onDoubleClick={toggleFullscreen}
            data-testid="video"
          />
        )}
        {error && phase === 'ready' && (
          <div className="player-toast" role="alert">
            <Icon name="alert" size={16} />
            <span className="grow">{error}</span>
            <IconButton icon="close" label="关闭" size={16} onClick={() => setError('')} />
          </div>
        )}
        {isFastForwarding && phase === 'ready' && (
          <div className="player-gesture-badge">1.25× 长按加速中</div>
        )}
        {waiting && hasPlayedRef.current && !error && phase === 'ready' && (
          <div className="player-toast" data-testid="player-waiting">
            <Spinner size={16} />
            <span>{libPath ? '正在转封装，等待分片…' : `缓冲中，等待分片下载…（已下载 ${downloadPct.toFixed(0)}%）`}</span>
            {stalled && (
              <button className="toast-retry" onClick={() => seekTo(time)}>重试</button>
            )}
          </div>
        )}
        {media && phase === 'ready' && (media.decision.mode !== 'unsupported' || forceDirect) && (
          <div className="player-controls">
            <input
              className="timeline"
              type="range"
              min={0}
              max={Math.max(total, 0.1)}
              step={0.1}
              value={Math.min(shownTime, Math.max(total, 0.1))}
              onChange={(e) => setScrub(Number(e.target.value))}
              onPointerUp={() => {
                if (scrub !== null) seekTo(scrub);
                setScrub(null);
              }}
              onKeyUp={(e) => {
                if (['ArrowLeft', 'ArrowRight', 'Home', 'End', 'PageUp', 'PageDown'].includes(e.key)) {
                  seekTo(Number(e.currentTarget.value));
                  setScrub(null);
                }
              }}
              aria-label="播放进度"
              style={{
                background: `linear-gradient(to right, var(--buffer) ${bufferFromPct}%, var(--buffer) ${bufferToPct}%, transparent ${bufferToPct}%), linear-gradient(to right, var(--accent) 0%, var(--accent) ${playedPct}%, transparent ${playedPct}%)`,
              }}
              data-testid="timeline"
            />
            <div className="download-track" title="绿色＝当前可播放的缓冲范围，与上方播放时间轴对齐；文件字节下载进度见右侧">
              <div className="remux-fill" style={{ left: `${bufferFromPct}%`, width: `${Math.max(0, bufferToPct - bufferFromPct)}%` }} />
            </div>
            <div className="controls-row">
              <IconButton icon={playing ? 'pause' : 'play'} label={playing ? '暂停' : '播放'} size={22} onClick={togglePlay} data-testid="toggle-play" />
              <IconButton icon="forward" label="快进 10 秒" size={18} onClick={() => seekTo(shownTime + 10)} />
              <span className="time num">
                {formatDuration(shownTime)} / {formatDuration(total)}
              </span>
              <div className="grow" />
              <span className="mode-badge" title={media.decision.reason || modeLabel(media)}>
                {modeLabel(media)}
              </span>
              <select
                className="rate-select"
                value={rate}
                onChange={(e) => setRate(Number(e.target.value))}
                aria-label="播放速度"
              >
                {SPEEDS.map((s) => (
                  <option key={s} value={s}>
                    {s}x
                  </option>
                ))}
              </select>
              <IconButton icon={muted || volume === 0 ? 'mute' : 'volume'} label={muted ? '取消静音' : '静音'} onClick={toggleMute} />
              <input
                className="volume"
                type="range"
                min={0}
                max={1}
                step={0.02}
                value={muted ? 0 : volume}
                onChange={(e) => setVolume(Number(e.target.value))}
                aria-label="音量"
              />
              <IconButton className="copy-btn" icon="copy" label="复制播放地址（用本地播放器打开）" onClick={() => void copyLink()} />
              <IconButton icon="fullscreen" label="全屏" onClick={toggleFullscreen} />
            </div>
          </div>
        )}
      </div>
      <aside className="player-side">
        <button type="button" className="back-link" onClick={() => navigate(from ? `/${from}` : '/')}>
          <Icon name="chevronDown" size={16} style={{ transform: 'rotate(90deg)' }} />
          {from === 'library' ? '返回资源管理' : from === 'trash' ? '返回回收站' : from === 'history' ? '返回历史下载' : '返回任务列表'}
        </button>
        <h2 className="player-title" title={libPath ?? task?.name}>
          {libPath ? baseName(libPath) : task?.name}
        </h2>
        {file && !libPath && (
          <div className="player-file">
            <div className="file-path" title={file.path}>
              {baseName(file.path)}
            </div>
            <div className="muted small num">
              {formatBytes(file.completed)} / {formatBytes(file.size)} · 已下载 {downloadPct.toFixed(1)}%
            </div>
            <div className="progress thin">
              <div className="progress-fill" style={{ width: `${downloadPct}%` }} />
            </div>
          </div>
        )}
        {media?.media?.video && (
          <div className="muted small codec-line">
            {media.media.video.codecName.toUpperCase()} {media.media.video.width}×{media.media.video.height}
            {media.media.audio ? ` · ${media.media.audio.codecName.toUpperCase()} ${media.media.audio.channels || ''}ch` : ''}
            {!libPath && task?.kind === 'bt' && ` · 节点 ${task.peers}`}
          </div>
        )}
        {media && (
          <PlayerGrid
            httpUrl={`${location.origin}${media.rawUrl}`}
            webdav={fileLinks ? new URL(fileLinks.webdav, location.origin).toString() : undefined}
            authedWebdav={fileLinks?.webdavAuthed ?? undefined}
          />
        )}
        {playable.length > 1 && !libPath && (
          <>
            <div className="side-head">
              <span>播放列表（{playable.length}）</span>
              {nextFile && (
                <Button
                  size="sm"
                  variant="ghost"
                  onClick={() => navigate(`/play/${taskId}/${nextFile.index}${from ? `?from=${from}` : ''}`)}
                  data-testid="next-episode"
                >
                  下一集
                </Button>
              )}
            </div>
            <ul className="episode-list">
              {playable.map((f) => (
                <li key={f.index}>
                  <button
                    type="button"
                    className={`episode ${f.index === fileIndex ? 'active' : ''}`}
                    onClick={() => navigate(`/play/${taskId}/${f.index}${from ? `?from=${from}` : ''}`)}
                    title={f.path}
                    data-testid={`episode-${f.index}`}
                  >
                    <Icon name={f.index === fileIndex ? 'play' : 'video'} size={15} />
                    <span className="ellipsis">{baseName(f.path)}</span>
                    <span className="num muted small">{formatBytes(f.size)}</span>
                  </button>
                </li>
              ))}
            </ul>
          </>
        )}
        {!libPath && task && playable.length <= 1 && task.fileCount > playable.length && task.kind === 'bt' && (
          <Button variant="default" icon="list" onClick={() => openFiles(taskId, 'select')}>
            管理下载文件
          </Button>
        )}
        <p className="muted small side-tip">
          绿色进度条＝可播放范围，与时间轴同一基准；右侧百分比＝文件字节下载进度。拖动到未缓冲处会在后台重新转封装，保持当前画面不中断；正在观看的文件优先下载。关闭页面后服务器自动回收缓存。
        </p>
      </aside>
    </div>
  );
}
