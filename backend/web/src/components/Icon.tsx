import type { CSSProperties } from 'react';

// A small hand-drawn icon set (24x24, stroke based) so the app ships without an icon font or CDN.
const icons = {
  play: { d: 'M8 5v14l11-7z', fill: true },
  pause: { d: 'M6 5h4v14H6zM14 5h4v14h-4z', fill: true },
  trash: { d: 'M4 7h16M10 11v6M14 11v6M6 7l1 13h10l1-13M9 7V4h6v3' },
  folder: { d: 'M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z' },
  link: { d: 'M10 14a5 5 0 0 0 7 0l3-3a5 5 0 0 0-7-7l-1 1M14 10a5 5 0 0 0-7 0l-3 3a5 5 0 0 0 7 7l1-1' },
  sliders: { d: 'M4 6h10M18 6h2M14 4v4M4 12h4M12 12h8M8 10v4M4 18h12M20 18h0M16 16v4' },
  download: { d: 'M12 4v12M6 11l6 6 6-6M5 20h14' },
  upload: { d: 'M12 20V8M6 13l6-6 6 6M5 4h14' },
  magnet: { d: 'M6 3v8a6 6 0 0 0 12 0V3M6 3h4v8a2 2 0 0 0 4 0V3h4' },
  video: { d: 'M3 7a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2zM16 10l5-3v10l-5-3' },
  file: { d: 'M6 3h8l5 5v13H6zM14 3v5h5' },
  close: { d: 'M6 6l12 12M18 6L6 18' },
  search: { d: 'M11 4a7 7 0 1 0 0 14 7 7 0 0 0 0-14zM20 20l-4-4' },
  check: { d: 'M5 13l4 4 10-10' },
  plus: { d: 'M12 5v14M5 12h14' },
  info: { d: 'M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18zM12 11v6M12 8h.01' },
  refresh: { d: 'M20 12a8 8 0 1 1-2.3-5.7M20 4v5h-5' },
  external: { d: 'M14 4h6v6M20 4l-9 9M19 14v6H5V6h6' },
  volume: { d: 'M4 10v4h4l5 4V6L8 10zM16 9a4 4 0 0 1 0 6' },
  mute: { d: 'M4 10v4h4l5 4V6L8 10zM17 9l4 6M21 9l-4 6' },
  fullscreen: { d: 'M4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5' },
  chevronDown: { d: 'M6 9l6 6 6-6' },
  alert: { d: 'M12 3l10 18H2zM12 10v5M12 18h.01' },
  wifiOff: { d: 'M2 2l20 20M8.5 16.5a5 5 0 0 1 7 0M5 12.5a10 10 0 0 1 3-2M12 20h.01' },
  menu: { d: 'M4 6h16M4 12h16M4 18h16' },
  list: { d: 'M8 6h13M8 12h13M8 18h13M3 6h.01M3 12h.01M3 18h.01' },
  server: { d: 'M3 5h18v6H3zM3 13h18v6H3zM7 8h.01M7 16h.01' },
  logout: { d: 'M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4M16 17l5-5-5-5M21 12H9' },
  copy: { d: 'M9 9h11v11H9zM5 15H4V4h11v1' },
  gauge: { d: 'M12 14l4-5M4 18a9 9 0 1 1 16 0' },
  rewind: { d: 'M11 19l-7-7 7-7M20 19l-7-7 7-7' },
  forward: { d: 'M13 5l7 7-7 7M4 5l7 7-7 7' },
  loader: { d: 'M12 3v3M12 18v3M3 12h3M18 12h3M5.6 5.6l2.1 2.1M16.3 16.3l2.1 2.1M5.6 18.4l2.1-2.1M16.3 7.7l2.1-2.1' },
  edit: { d: 'M11 4H4a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7M18.5 2.5a2.1 2.1 0 0 1 3 3L12 15l-4 1 1-4z' },
  globe: { d: 'M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18zM3 12h18M12 3c-2.5 2.5-4 5.7-4 9s1.5 6.5 4 9M12 3c2.5 2.5 4 5.7 4 9s-1.5 6.5-4 9' },
} as const;

export type IconName = keyof typeof icons;

interface IconProps {
  name: IconName;
  size?: number;
  className?: string;
  style?: CSSProperties;
}

export function Icon({ name, size = 18, className, style }: IconProps) {
  const icon = icons[name];
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill={'fill' in icon && icon.fill ? 'currentColor' : 'none'}
      stroke={'fill' in icon && icon.fill ? 'none' : 'currentColor'}
      strokeWidth={1.8}
      strokeLinecap="round"
      strokeLinejoin="round"
      className={className}
      style={style}
      aria-hidden="true"
      focusable="false"
    >
      <path d={icon.d} />
    </svg>
  );
}
