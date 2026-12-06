import { useMemo, useState } from 'react';
import { api, describeError } from '../api';
import { navigate } from '../router';
import { useStore } from '../store';
import { filterLabels, formatSpeed, matchesFilter } from '../utils';
import type { Filter } from '../types';
import { Icon } from './Icon';
import { IconButton } from './ui';
import { useUi } from './ui-context';

const FILTERS: Filter[] = ['all', 'downloading', 'seeding', 'completed', 'paused', 'failed'];

const filterIcons: Record<Filter, 'list' | 'download' | 'upload' | 'check' | 'pause' | 'alert'> = {
  all: 'list',
  downloading: 'download',
  seeding: 'upload',
  completed: 'check',
  paused: 'pause',
  failed: 'alert',
};

interface Props {
  filter: string;
  page: string;
}

export function Sidebar({ filter, page }: Props) {
  const s = useStore();
  const { openLimits } = useUi();
  const [expanded, setExpanded] = useState(false);

  const counts = useMemo(() => {
    const out: Record<string, number> = { all: s.tasks.length };
    for (const f of FILTERS.slice(1)) out[f] = s.tasks.filter((t) => matchesFilter(t, f)).length;
    return out;
  }, [s.tasks]);

  const logout = async () => {
    try {
      await api.logout();
    } catch {
      /* the cookie may already be gone; returning to the login screen is still correct */
    }
    location.reload();
  };

  const closeIfMobile = () => {
    if (window.innerWidth <= 900) setExpanded(false);
  };

  return (
    <>
      {expanded && (
        <div
          className="sidebar-overlay"
          role="presentation"
          onClick={() => setExpanded(false)}
        />
      )}
      <nav className={`sidebar${expanded ? ' expanded' : ''}`} aria-label="主导航">
        <div className="sidebar-header">
          <button
            type="button"
            className="sidebar-toggle"
            onClick={() => setExpanded((v) => !v)}
            aria-label={expanded ? '收起导航' : '展开导航'}
          >
            <Icon name="menu" size={18} />
          </button>
          <div
            className="brand"
            onClick={() => { navigate('/'); closeIfMobile(); }}
            role="link"
            tabIndex={0}
            onKeyDown={(e) => { if (e.key === 'Enter') { navigate('/'); closeIfMobile(); } }}
          >
            <span className="brand-mark">
              <Icon name="magnet" size={20} />
            </span>
            <span className="brand-name">MagnetBox</span>
          </div>
        </div>
      <ul className="nav-list">
        {FILTERS.map((f) => (
          <li key={f}>
            <button
              type="button"
              className={`nav-item ${page === 'tasks' && filter === f ? 'active' : ''}`}
              onClick={() => { navigate(f === 'all' ? '/' : `/filter/${f}`); closeIfMobile(); }}
              data-testid={`nav-${f}`}
            >
              <Icon name={filterIcons[f]} size={17} />
              <span className="grow">{filterLabels[f]}</span>
              <span className="count num">{counts[f] ?? 0}</span>
            </button>
          </li>
        ))}
        <li className="nav-divider" aria-hidden="true" />
        <li>
          <button type="button" className={`nav-item ${page === 'search' ? 'active' : ''}`} onClick={() => { navigate('/search'); closeIfMobile(); }} data-testid="nav-search">
            <Icon name="search" size={17} />
            <span className="grow">磁力搜索</span>
          </button>
        </li>
        <li>
          <button type="button" className={`nav-item ${page === 'library' ? 'active' : ''}`} onClick={() => { navigate('/library'); closeIfMobile(); }} data-testid="nav-library">
            <Icon name="video" size={17} />
            <span className="grow">资源管理</span>
          </button>
        </li>
        <li>
          <button type="button" className={`nav-item ${page === 'trash' ? 'active' : ''}`} onClick={() => { navigate('/trash'); closeIfMobile(); }} data-testid="nav-trash">
            <Icon name="trash" size={17} />
            <span className="grow">回收站</span>
          </button>
        </li>
        <li>
          <button type="button" className={`nav-item ${page === 'history' ? 'active' : ''}`} onClick={() => { navigate('/history'); closeIfMobile(); }} data-testid="nav-history">
            <Icon name="rewind" size={17} />
            <span className="grow">历史下载</span>
          </button>
        </li>
        <li>
          <button type="button" className={`nav-item ${page === 'upload' ? 'active' : ''}`} onClick={() => { navigate('/upload'); closeIfMobile(); }} data-testid="nav-upload">
            <Icon name="upload" size={17} />
            <span className="grow">文件上传</span>
          </button>
        </li>
      </ul>
      <ul className="nav-list nav-bottom">
        <li>
          <button type="button" className={`nav-item ${page === 'system' ? 'active' : ''}`} onClick={() => { navigate('/system'); closeIfMobile(); }} data-testid="nav-system">
            <Icon name="server" size={17} />
            <span className="grow">系统信息</span>
          </button>
        </li>
        <li>
          <button type="button" className="nav-item" onClick={() => { openLimits(); closeIfMobile(); }}>
            <Icon name="gauge" size={17} />
            <span className="grow">速度限制</span>
            <span className="count num small">{s.stats?.limits.download ? '限' : ''}</span>
          </button>
        </li>
      </ul>
      <div className="sidebar-foot">
        <span className={`conn ${s.offline ? 'off' : s.connected ? 'on' : ''}`} title={s.connected ? '实时连接正常' : s.offline ? '网络已断开' : '正在重新连接…'}>
          <Icon name={s.offline ? 'wifiOff' : 'gauge'} size={14} />
          {s.offline ? '离线' : s.connected ? '在线' : '连接中'}
        </span>
        <IconButton icon="logout" label="退出登录" size={16} onClick={() => void logout().catch((e) => void describeError(e))} />
      </div>
    </nav>
    </>
  );
}

export function SpeedIndicator({ direction, value }: { direction: 'down' | 'up'; value: number }) {
  return (
    <span className={`speed-ind ${direction}`} title={direction === 'down' ? '总下载速度' : '总上传速度'}>
      <Icon name={direction === 'down' ? 'download' : 'upload'} size={14} />
      <span className="num">{formatSpeed(value)}</span>
    </span>
  );
}
