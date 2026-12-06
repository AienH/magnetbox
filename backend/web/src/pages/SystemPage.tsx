import { useEffect, useState } from 'react';
import { api, describeError } from '../api';
import type { SystemInfo } from '../types';
import { formatBytes, formatSpeed } from '../utils';
import { Icon } from '../components/Icon';
import { Button } from '../components/ui';

export function SystemPage() {
  const [info, setInfo] = useState<SystemInfo | null>(null);
  const [error, setError] = useState('');

  const load = () => {
    setError('');
    api
      .systemInfo()
      .then(setInfo)
      .catch((e: unknown) => setError(describeError(e)));
  };
  useEffect(load, []);

  if (error && !info) {
    return (
      <div className="empty-state">
        <Icon name="alert" size={36} />
        <div className="empty-title">无法读取系统信息</div>
        <div className="muted">{error}</div>
        <Button onClick={load}>重试</Button>
      </div>
    );
  }
  if (!info) return null;

  const rows: [string, string][] = [
    ['版本', info.version],
    ['运行时间', info.uptime],
    ['启动于', new Date(info.startedAt).toLocaleString()],
    ['监听端口（BT）', String(info.torrentPort)],
    ['公网 IP', info.stats.publicIps.length ? info.stats.publicIps.join(', ') : '尚未探测到'],
    ['DHT', info.dht ? '开启' : '关闭'],
    ['UPnP / 端口映射', '见 MB_UPNP 配置'],
    ['ffmpeg', info.ffmpegPath],
    ['下载目录', info.paths.download],
    ['缓存目录（转封装）', info.paths.cache],
    ['数据目录', info.paths.data],
    ['HLS 分片时长', `${info.stream.hlsSegmentSeconds} 秒`],
    ['预读缓冲', formatBytes(info.stream.readaheadBytes)],
    ['HEVC 直接播放', info.stream.hevc ? '允许' : '关闭'],
    ['实时转码', info.stream.allowTranscode ? '开启' : '关闭'],
    ['登录保护', info.authEnabled ? '开启' : '关闭（MB_ALLOW_NO_AUTH）'],
  ];

  return (
    <div className="page">
      <h1 className="page-title">系统信息</h1>
      {error && <div className="alert alert-error">{error}</div>}
      <section className="card">
        <h3>任务概览</h3>
        <div className="stat-grid">
          <div className="stat">
            <span className="stat-value num">{info.stats.torrents}</span>
            <span className="muted">任务</span>
          </div>
          <div className="stat">
            <span className="stat-value num">{info.stats.downloading}</span>
            <span className="muted">下载中</span>
          </div>
          <div className="stat">
            <span className="stat-value num">{info.stats.seeding}</span>
            <span className="muted">做种中</span>
          </div>
          <div className="stat">
            <span className="stat-value num">{info.stats.paused}</span>
            <span className="muted">已暂停</span>
          </div>
          <div className="stat">
            <span className="stat-value num">{info.stats.failed}</span>
            <span className="muted">失败</span>
          </div>
        </div>
        <div className="row gap">
          <span className="speed-ind down">
            <Icon name="download" size={14} /> {formatSpeed(info.stats.downSpeed)}
          </span>
          <span className="speed-ind up">
            <Icon name="upload" size={14} /> {formatSpeed(info.stats.upSpeed)}
          </span>
        </div>
      </section>
      <section className="card">
        <h3>运行配置</h3>
        <dl className="detail-grid wide">
          {rows.map(([k, v]) => (
            <div className="detail-row" key={k}>
              <dt>{k}</dt>
              <dd className="ellipsis" title={v}>
                {v}
              </dd>
            </div>
          ))}
        </dl>
      </section>
      <section className="card">
        <h3>Tracker 列表（{info.trackers.length}）</h3>
        {info.trackers.length === 0 ? (
          <p className="muted">未配置 Tracker，仅通过 DHT 和已知节点发现 peers。</p>
        ) : (
          <ul className="tracker-list">
            {info.trackers.map((t) => (
              <li key={t} className="num">
                {t}
              </li>
            ))}
          </ul>
        )}
      </section>
    </div>
  );
}
