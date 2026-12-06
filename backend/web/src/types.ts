// Shared API types. They mirror the Go structs in internal/engine, internal/stream and internal/api.

export type Status = 'resolving' | 'downloading' | 'paused' | 'seeding' | 'completed' | 'failed';

export interface FileInfo {
  index: number;
  path: string;
  size: number;
  completed: number;
  selected: boolean;
  media: '' | 'video' | 'audio';
}

export interface Task {
  id: string;
  kind: 'bt' | 'http';
  name: string;
  status: Status;
  progress: number;
  totalSize: number;
  completedSize: number;
  downloadedBytes: number;
  uploadedBytes: number;
  downSpeed: number;
  upSpeed: number;
  eta: number;
  ratio: number;
  ratioLimit: number;
  peers: number;
  seeds: number;
  hasMetadata: boolean;
  fileCount: number;
  videoFiles?: number[];
  uri: string;
  infoHash?: string;
  savePath: string;
  folder: string;
  createdAt: string;
  updatedAt: string;
  error?: string;
  files?: FileInfo[];
}

/** A file that is actually present in the server's download directory. */
export interface LibraryItem {
  id: string;
  name: string;
  path: string;
  size: number;
  modifiedAt: string;
  media: '' | 'video' | 'audio';
  taskId?: string;
  fileIndex?: number;
  taskName?: string;
}

/** A resource moved to the recycle bin. */
export interface TrashItem {
  id: string;
  name: string;
  path: string;
  size: number;
  isDir: boolean;
  deletedAt: string;
  expireAt: string;
}

/** A previously downloaded link (torrent, HTTP or uploaded file). */
export interface HistoryItem {
  id: number;
  kind: 'bt' | 'http' | 'upload';
  uri: string;
  name: string;
  infoHash?: string;
  totalSize: number;
  finishedAt: string;
}

/** All player links for one library file. */
export interface FileLinks {
  name: string;
  smb?: string;
  potplayer: string;
  webdav: string;
  webdavAuthed?: string;
  share?: string;
}

export interface SambaShare {
  name: string;
  uri: string;
}

export interface SambaStatus {
  host: string;
  configured: boolean;
  shares: SambaShare[];
}

export interface Limits {
  download: number;
  upload: number;
}

export interface Stats {
  torrents: number;
  downloading: number;
  seeding: number;
  paused: number;
  completed: number;
  failed: number;
  downSpeed: number;
  upSpeed: number;
  listenPort: number;
  publicIps: string[];
  limits: Limits;
}

export interface Me {
  authenticated: boolean;
  username: string;
  noAuth: boolean;
}

export interface MediaStream {
  index: number;
  codecName: string;
  codecType: string;
  profile?: string;
  pixelFormat?: string;
  width?: number;
  height?: number;
  channels?: number;
  bitRate?: number;
  level?: number;
  default: boolean;
}

export interface MediaInfo {
  container: string;
  duration: number;
  size: number;
  bitRate: number;
  video?: MediaStream;
  audio?: MediaStream;
  audioIndex: number;
}

export interface Decision {
  mode: 'direct' | 'hls' | 'unsupported';
  reason?: string;
  audioTranscode: boolean;
  videoTranscode: boolean;
}

export interface MediaResponse {
  file: FileInfo;
  media: MediaInfo;
  decision: Decision;
  rawUrl: string;
}

export interface HlsSession {
  sessionId: string;
  playlistUrl: string;
}

export interface StreamPolicy {
  hevc: boolean;
  allowTranscode: boolean;
  hlsSegmentSeconds: number;
  readaheadBytes: number;
}

export interface SystemInfo {
  version: string;
  startedAt: string;
  uptime: string;
  stats: Stats;
  paths: { data: string; download: string; cache: string };
  ffmpegPath: string;
  trackers: string[];
  dht: boolean;
  torrentPort: number;
  authEnabled: boolean;
  stream: StreamPolicy;
}

export interface WsMessage {
  type: 'snapshot' | 'tasks';
  tasks: Task[];
  stats?: Stats;
}

export type Filter = 'all' | 'downloading' | 'seeding' | 'completed' | 'paused' | 'failed';
