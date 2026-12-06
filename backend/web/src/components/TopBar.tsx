import { useState } from 'react';
import { Icon } from './Icon';
import { Button, useToast } from './ui';
import { SpeedIndicator } from './Sidebar';
import { refreshNow, useStore } from '../store';

interface Props {
  query: string;
  onQuery: (q: string) => void;
  onNewTask: () => void;
}

export function TopBar({ query, onQuery, onNewTask }: Props) {
  const s = useStore();
  const toast = useToast();
  const [refreshing, setRefreshing] = useState(false);

  const refresh = async () => {
    if (refreshing) return;
    setRefreshing(true);
    try {
      await refreshNow();
      toast(s.offline ? '刷新失败，请检查连接' : '进度已刷新', s.offline ? 'error' : 'success');
    } finally {
      setRefreshing(false);
    }
  };

  return (
    <header className="topbar">
      <Button variant="primary" icon="plus" onClick={onNewTask} data-testid="new-task">
        <span className="new-task-label">新建任务</span>
      </Button>
      <Button variant="ghost" icon="refresh" onClick={() => void refresh()} disabled={refreshing} data-testid="refresh" title="立即刷新任务进度">
        {refreshing ? '刷新中…' : '刷新'}
      </Button>
      <div className="search">
        <Icon name="search" size={16} />
        <input
          type="search"
          value={query}
          onChange={(e) => onQuery(e.target.value)}
          placeholder="搜索任务名称或链接"
          aria-label="搜索任务"
          data-testid="search"
        />
      </div>
      <div className="topbar-speeds">
        <SpeedIndicator direction="down" value={s.stats?.downSpeed ?? 0} />
        <SpeedIndicator direction="up" value={s.stats?.upSpeed ?? 0} />
      </div>
    </header>
  );
}
