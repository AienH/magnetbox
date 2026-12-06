import { useEffect, useState } from 'react';

// Hash routing: no server-side routes are needed, so the SPA works from any sub-path and the
// embedded binary only has to serve index.html.

export type Route =
  | { page: 'tasks'; filter: string; query: string }
  | { page: 'player'; taskId: string; fileIndex: number; from?: string }
  | { page: 'player'; libPath: string; from?: string }
  | { page: 'library' }
  | { page: 'trash' }
  | { page: 'history' }
  | { page: 'upload' }
  | { page: 'search' }
  | { page: 'system' };

export function navigate(hash: string) {
  location.hash = hash.startsWith('#') ? hash : `#${hash}`;
}

export function parseHash(hash: string): Route {
  const raw = hash.replace(/^#\/?/, '');
  const [pathPart, queryPart = ''] = raw.split('?');
  const parts = pathPart.split('/').filter(Boolean);
  const query = new URLSearchParams(queryPart).get('q') ?? '';
  if (parts[0] === 'play' && parts[1]) {
    const idx = Number.parseInt(parts[2] ?? '0', 10);
    const from = new URLSearchParams(queryPart).get('from') ?? undefined;
    return { page: 'player', taskId: parts[1], fileIndex: Number.isFinite(idx) && idx >= 0 ? idx : 0, from };
  }
  if (parts[0] === 'playlib') {
    // path is everything after /playlib/, URL-encoded
    const libPath = decodeURIComponent(parts.slice(1).join('/'));
    const from = new URLSearchParams(queryPart).get('from') ?? undefined;
    return { page: 'player', libPath, from };
  }
  if (parts[0] === 'library') return { page: 'library' };
  if (parts[0] === 'trash') return { page: 'trash' };
  if (parts[0] === 'history') return { page: 'history' };
  if (parts[0] === 'upload') return { page: 'upload' };
  if (parts[0] === 'search') return { page: 'search' };
  if (parts[0] === 'system') return { page: 'system' };
  if (parts[0] === 'filter' && parts[1]) return { page: 'tasks', filter: parts[1], query };
  return { page: 'tasks', filter: 'all', query };
}

export function useHashRoute(): Route {
  const [route, setRoute] = useState<Route>(() => parseHash(location.hash));
  useEffect(() => {
    const onChange = () => setRoute(parseHash(location.hash));
    window.addEventListener('hashchange', onChange);
    return () => window.removeEventListener('hashchange', onChange);
  }, []);
  return route;
}
