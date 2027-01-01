/** 地图上可区分的取值；图例、字段选项与样式类名共用同一份定义。 */
export const PURPOSES = {
  proxy: '代理网络',
  ingress: '公网入口',
  storage: '备份与存储',
  account: '账号与保险库',
  ai: 'AI 与 Agent',
  devops: '开发与发布',
  monitor: '监控与统计',
  messaging: '邮件与通信',
  docs: '资料与笔记',
  media: '娱乐',
  business: '业务应用',
  other: '未分类',
} as const;
export type Purpose = keyof typeof PURPOSES;

export const LANGUAGES = {
  typescript: 'TypeScript',
  javascript: 'JavaScript',
  python: 'Python',
  go: 'Go',
  rust: 'Rust',
  java: 'Java',
  php: 'PHP',
  shell: 'Shell',
  html: 'HTML',
  none: '现成软件或未填',
} as const;
export type Language = keyof typeof LANGUAGES;

export const RUNTIMES = {
  compose: 'Docker',
  systemd: 'systemd',
  cron: '定时任务',
  binary: '本机程序',
  external: '外部托管',
} as const;
export type Runtime = keyof typeof RUNTIMES;

export const MACHINES = { workstation: '电脑', nas: 'NAS', server: '服务器', vm: '虚拟机', phone: '手机', platform: '托管平台' } as const;
export type Machine = keyof typeof MACHINES;

export const SYSTEMS = { windows: 'Windows', linux: 'Linux', macos: 'macOS', android: 'Android', ios: 'iOS', unknown: '系统未填' } as const;
/** 托管平台没有操作系统 */
export type System = keyof typeof SYSTEMS | 'hosted';

/** 能放进主机的资产；与接口中的资产类型同名 */
export const ITEM_KINDS = { project: '项目', pointer: '数据与备份', credential: '凭据' } as const;
export type ItemKind = keyof typeof ITEM_KINDS;

export const SOURCES = { code: '只有源码', both: '部署含源码' } as const;

export const RELATIONS: Record<string, string> = {
  depends: '依赖',
  calls: '调用',
  exposes: '提供入口给',
  'backs-up': '备份',
  deploys: '部署',
  'similar-to': '类似',
  credential: '使用凭据',
  accesses: '访问',
  parent: '属于',
};

export function pick<T extends object>(table: T, raw: unknown, fallback: keyof T): keyof T {
  const key = typeof raw === 'string' ? raw.trim().toLowerCase() : '';
  return Object.hasOwn(table, key) ? (key as keyof T) : fallback;
}
