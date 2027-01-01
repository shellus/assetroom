import type { MapModel } from './model';
import { hostNode } from './model';
import { ITEM_KINDS, LANGUAGES, MACHINES, PURPOSES, RUNTIMES, SOURCES, SYSTEMS } from './vocab';

export const LEGEND = {
  kind: { label: '内容', items: ITEM_KINDS },
  purpose: { label: '用途', items: PURPOSES },
  language: { label: '语言', items: LANGUAGES },
  runtime: { label: '运行', items: RUNTIMES },
  source: { label: '源码', items: SOURCES },
  machine: { label: '机器', items: MACHINES },
  system: { label: '系统', items: SYSTEMS },
} as const;
export type LegendKey = keyof typeof LEGEND;

export const isHostFilter = (key: LegendKey) => key === 'machine' || key === 'system';

/** 网址中的筛选写作“分类:取值”，无效内容返回 null */
export function parseFilter(raw: string): { key: LegendKey; value: string } | null {
  const [key, value = ''] = raw.split(':');
  if (!Object.hasOwn(LEGEND, key)) return null;
  return Object.hasOwn(LEGEND[key as LegendKey].items, value) ? { key: key as LegendKey, value } : null;
}

/** 符合图例某一项的主机节点或项目图形 */
export function matchLegend(model: MapModel, key: LegendKey, value: string): Set<string> {
  if (key === 'machine' || key === 'system') {
    return new Set(model.hosts.filter((h) => h[key] === value).map((h) => hostNode(h.slug)));
  }
  return new Set(
    model.blocks
      .filter((b) => {
        if (key === 'kind') return b.item.kind === value;
        if (b.item.kind !== 'project') return false;
        if (key === 'runtime') return b.source !== 'code' && b.runtime === value;
        if (key === 'source') return b.source === value;
        return b.item[key] === value;
      })
      .map((b) => b.id),
  );
}
