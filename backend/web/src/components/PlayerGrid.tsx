/**
 * One local/remote player that can be invoked via a URL scheme.
 * `build` receives (httpUrl, webdavUrl, authedWebdavUrl).
 * Falls back to httpUrl when no WebDAV URL is supplied.
 */
interface PlayerApp {
  id: string;
  name: string;
  platform: 'desktop' | 'mobile' | 'all';
  color: string;
  letter: string;
  build: (http: string, webdav: string, authed: string) => string;
}

// Detect coarse-pointer (touch) devices as "mobile".
const isMobile = () => window.matchMedia('(pointer: coarse)').matches;

const APPS: PlayerApp[] = [
  // Desktop only
  {
    id: 'potplayer', name: 'PotPlayer', platform: 'desktop', color: '#e2b07e', letter: 'P',
    // PotPlayer accepts potplayer://http://... directly
    build: (http) => `potplayer://${http}`,
  },
  // Mobile only
  {
    id: 'mxplayer', name: 'MX Player', platform: 'mobile', color: '#00b4d8', letter: 'M',
    build: (_h, _w, authed) => `intent:${authed}#Intent;package=com.mxtech.videoplayer.ad;end`,
  },
  {
    id: 'mxplayer_pro', name: 'MX Player Pro', platform: 'mobile', color: '#0077b6', letter: 'M',
    build: (_h, _w, authed) => `intent:${authed}#Intent;package=com.mxtech.videoplayer.pro;end`,
  },
  {
    id: 'system', name: '系统播放器', platform: 'mobile', color: '#555', letter: '▶',
    // Standard Android VIEW intent — triggers the built-in player (iQOO etc.)
    build: (_h, _w, authed) => `intent:${authed}#Intent;action=android.intent.action.VIEW;type=video/*;end`,
  },
];

interface Props {
  /** Absolute HTTP URL of the file (used for PotPlayer and as fallback). */
  httpUrl: string;
  /** WebDAV URL without credentials. Falls back to httpUrl when absent. */
  webdav?: string;
  /** WebDAV URL with credentials embedded, e.g. http://user:pass@host/webdav/... */
  authedWebdav?: string;
}

/** A grid of one-click "open in local player" buttons using protocol handlers. */
export function PlayerGrid({ httpUrl, webdav, authedWebdav }: Props) {
  const mobile = isMobile();
  const wdav = webdav ?? httpUrl;
  const authed = authedWebdav ?? wdav;

  const visible = APPS.filter((a) =>
    a.platform === 'all' || (mobile ? a.platform === 'mobile' : a.platform === 'desktop'),
  );

  return (
    <div className="player-grid" role="list">
      {visible.map((a) => {
        const href = a.build(httpUrl, wdav, authed);
        return (
          <a
            key={a.id}
            role="listitem"
            className="player-app"
            href={href}
            onClick={(e) => { e.preventDefault(); window.location.href = href; }}
            title={`用 ${a.name} 打开`}
            data-testid={`player-app-${a.id}`}
          >
            <span className="player-logo" style={{ background: a.color }}>{a.letter}</span>
            <span className="player-app-name">{a.name}</span>
          </a>
        );
      })}
    </div>
  );
}
