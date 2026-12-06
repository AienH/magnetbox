// Magnet / torrent search engine site list.
// url: replace {q} with encodeURIComponent(query).
// frame: 'yes' = try iframe first; 'no' = always open new tab.

export interface SearchSite {
  id: string;
  name: string;
  url: string;         // {q} placeholder for the encoded query
  frame?: boolean;     // default true; set false if site reliably blocks framing
  note?: string;
}

export interface SearchGroup {
  label: string;
  sites: SearchSite[];
}

export const SEARCH_GROUPS: SearchGroup[] = [
  {
    label: '中文综合',
    sites: [
      { id: 'ciligou',    name: '磁力狗',   url: 'https://ciligou.de/search?word={q}&page=1' },
      { id: 'cilimao',    name: '磁力猫',   url: 'https://clm49.top/search?word={q}&page=1' },
      { id: 'bt4g',       name: 'BT4G',     url: 'https://bt4g.org/search?q={q}&category=all&orderby=relevance&p=1' },
      { id: 'torrentkitty', name: '磁力橘猫', url: 'https://cn.torrentkitty.tv/search/{q}?page=1' },
      { id: 'btmovi',     name: '磁力蜘蛛', url: 'https://btmovi.cyou/so/{q}.html' },
      { id: 'sokitty',    name: 'SoKitty',  url: 'https://w1.sokitty.me/search?key={q}&page=1' },
      { id: 'cilisousuo', name: '磁力搜索CC', url: 'https://cilisousuo.cc/search?q={q}' },
      { id: 'btdig',      name: 'BTDigg',   url: 'https://btdig.com/search?q={q}&p=0&order=0' },
      { id: 'btsow',      name: 'BTSOW',    url: 'https://btsow.rest/search/{q}' },
      { id: 'zhaocili',   name: '找磁力',   url: 'https://zhaocili.cc/search?q={q}' },
      { id: 'zzb',        name: '种子吧',   url: 'https://zzb10.vip/search?wd={q}' },
      { id: 'jojodl',     name: 'JoJoDL',  url: 'https://jojodl.pw/zh/search/ac0/s_{q}', frame: false },
      { id: 'magnetdl',   name: 'MagnetDL', url: 'https://www.magnetdl.com/search/?q={q}', frame: false },
      { id: 'snowfl',     name: 'Snowfl',   url: 'https://snowfl.com/#{q}', frame: false },
    ],
  },
  {
    label: '动漫',
    sites: [
      { id: 'nyaa',    name: 'Nyaa',     url: 'https://nyaa.si/?f=0&c=0_0&q={q}&p=1' },
      { id: 'sukebei', name: 'Sukebei',  url: 'https://sukebei.nyaa.si/?f=0&c=0_0&q={q}&p=1' },
      { id: 'dmhy',    name: '动漫花园', url: 'https://share.dmhy.org/topics/list?keyword={q}' },
      { id: 'sofan',   name: '搜番',     url: 'https://ma.sofan1.cc/search?word={q}&page=1' },
      { id: 'anirena', name: 'AniRena',  url: 'https://www.anirena.com/advsearch.php?term={q}', frame: false },
    ],
  },
  {
    label: '国际',
    sites: [
      { id: '1337x',   name: '1337x',         url: 'https://www.1337x.to/search/{q}/1/', frame: false },
      { id: 'tpb',     name: 'Pirate Bay',    url: 'https://thepiratebay.org/search.php?q={q}', frame: false },
      { id: 'tgx',     name: 'TorrentGalaxy', url: 'https://tgx.rs/torrents.php?search={q}', frame: false },
      { id: 'yts',     name: 'YTS',           url: 'https://yts.mx/browse-movies/{q}', frame: false },
      { id: 'solid',   name: 'SolidTorrents', url: 'https://solidtorrents.to/search?q={q}', frame: false },
      { id: 'knaben',  name: 'Knaben',        url: 'https://knaben.org/search/{q}/0/0', frame: false },
      { id: 'eztv',    name: 'EZTV',          url: 'https://eztv.re/search/{q}', frame: false },
      { id: 'rutracker', name: 'Rutracker',   url: 'https://rutracker.org/forum/tracker.php?nm={q}', frame: false },
    ],
  },
];

export const ALL_SITES: SearchSite[] = SEARCH_GROUPS.flatMap((g) => g.sites);

export function buildSearchUrl(site: SearchSite, query: string): string {
  return site.url.replace('{q}', encodeURIComponent(query));
}
