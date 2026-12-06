import { useStore } from '../store';
import { formatSpeed, statusLabels } from '../utils';
import { Icon } from './Icon';
import { useUi } from './ui-context';

/** Bottom bar: task counters by state, aggregate speeds and the active bandwidth limits. */
export function StatusBar() {
  const s = useStore();
  const { openLimits } = useUi();
  const st = s.stats;
  const parts: string[] = [];
  if (st && st.downloading) parts.push(`${statusLabels.downloading} ${st.downloading}`);
  if (st && st.seeding) parts.push(`${statusLabels.seeding} ${st.seeding}`);
  if (st && st.paused) parts.push(`${statusLabels.paused} ${st.paused}`);
  if (st && st.failed) parts.push(`${statusLabels.failed} ${st.failed}`);
  if (st && st.completed) parts.push(`${statusLabels.completed} ${st.completed}`);
  return (
    <footer className="statusbar">
      <span className="ellipsis">{parts.length ? parts.join(' · ') : '暂无任务'}</span>
      <span className="grow" />
      {s.stale && !s.offline && (
        <span className="stale-hint" title="实时推送中断，正在使用轮询数据">
          <Icon name="wifiOff" size={13} /> 数据可能延迟
        </span>
      )}
      <button type="button" className="limit-btn" onClick={openLimits} title="修改速度限制" data-testid="limits-button">
        <Icon name="download" size={13} /> {formatSpeed(st?.downSpeed ?? 0)}
        <Icon name="upload" size={13} /> {formatSpeed(st?.upSpeed ?? 0)}
        <span className="limit-tag">{st?.limits.download || st?.limits.upload ? '已限速' : '不限速'}</span>
      </button>
    </footer>
  );
}
