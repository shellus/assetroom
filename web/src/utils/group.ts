import type { AssetSummary } from '../api/types';

const SYSTEM_PREFIX = 'system:';
/** 没有归类标签的项目 */
export const OTHER_GROUP = 'other';

const SYSTEM_LABELS: Record<string, string> = {
  backup: '备份',
  'public-ingress': '公网入口',
  'account-management': '账号管理',
  proxy: '代理网络',
};

export function groupLabel(key: string): string {
  if (key === OTHER_GROUP) return '其他项目';
  return SYSTEM_LABELS[key] ?? key.replace(/-/g, ' ');
}

export function groupOf(asset: Pick<AssetSummary, 'tags'>): string {
  const tag = asset.tags.find((t) => t.startsWith(SYSTEM_PREFIX));
  return tag ? tag.slice(SYSTEM_PREFIX.length) : OTHER_GROUP;
}

export interface ProjectGroup {
  key: string;
  items: AssetSummary[];
}

/** 项目按 system: 标签分组，数量多的在前，未归类的固定在最后 */
export function groupProjects(projects: AssetSummary[]): ProjectGroup[] {
  const map = new Map<string, AssetSummary[]>();
  for (const p of projects) {
    const key = groupOf(p);
    map.set(key, [...(map.get(key) ?? []), p]);
  }
  return Array.from(map, ([key, items]) => ({ key, items })).sort(
    (a, b) => Number(a.key === OTHER_GROUP) - Number(b.key === OTHER_GROUP) || b.items.length - a.items.length,
  );
}

export type AssetStatus = 'active' | 'archived' | 'deleted';

export function assetStatus(a: Pick<AssetSummary, 'deleted_at' | 'archived_at'>): AssetStatus {
  if (a.deleted_at) return 'deleted';
  return a.archived_at ? 'archived' : 'active';
}

export function matchesKeyword(a: AssetSummary, keyword: string): boolean {
  const kw = keyword.trim().toLowerCase();
  return !kw || [`${a.kind}/${a.slug}`, a.title, a.summary, ...a.tags].some((v) => v.toLowerCase().includes(kw));
}
