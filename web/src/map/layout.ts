import { forgeNode, hostNode, type Block, type Forge, type Host, type MapModel, type Scope } from './model';
import type { Machine } from './vocab';

export interface Rect {
  x: number;
  y: number;
  w: number;
  h: number;
}

export interface PlacedBlock extends Rect {
  block: Block;
}

export interface MapNode extends Rect {
  id: string;
  host?: Host;
  forge?: Forge;
  blocks: PlacedBlock[];
}

export type Positions = Record<string, { x: number; y: number }>;

export const HEADER = 48;
export const NAS_BAYS = 42;
export const STAND = 26;
const BLOCK_GAP = 14;
const HOST_GAP_X = 60;
const HOST_GAP_Y = 56;
const GROUP_PAD = 40;
const GROUP_GAP = 60;
const FORGE = { w: 170, h: 84, gap: 104 };
const MIN_WIDTH = 158;

/** 主机内容区左右边距与底部额外高度 */
const FRAME: Record<Machine, { side: number; bottom: number }> = {
  workstation: { side: 16, bottom: STAND },
  nas: { side: 18, bottom: NAS_BAYS + 10 },
  server: { side: 27, bottom: 0 },
  vm: { side: 16, bottom: 0 },
};

/** 重要性越高图形越大 */
export function blockSize(level: number | null): { w: number; h: number } {
  if (level !== null && level >= 90) return { w: 126, h: 60 };
  if (level !== null && level < 60) return { w: 104, h: 48 };
  return { w: 114, h: 52 };
}

function hostNodeOf(host: Host, blocks: Block[]): MapNode {
  const frame = FRAME[host.machine];
  const sized = blocks
    .map((block) => ({ block, ...blockSize(block.project.level), x: 0, y: 0 }))
    .sort(
      (a, b) =>
        b.h - a.h ||
        a.block.project.purpose.localeCompare(b.block.project.purpose) ||
        a.block.id.localeCompare(b.block.id),
    );
  const area = sized.reduce((s, b) => s + (b.w + BLOCK_GAP) * (b.h + BLOCK_GAP), 0);
  const firstRow = sized.slice(0, 2).reduce((s, b) => s + b.w + BLOCK_GAP, -BLOCK_GAP);
  const limit = Math.max(firstRow, Math.sqrt(area * 1.5));
  let x = 0;
  let y = HEADER + BLOCK_GAP;
  let rowHeight = 0;
  let width = 0;
  for (const b of sized) {
    if (x > 0 && x + b.w > limit) {
      x = 0;
      y += rowHeight + BLOCK_GAP;
      rowHeight = 0;
    }
    b.x = frame.side + x;
    b.y = y;
    x += b.w + BLOCK_GAP;
    rowHeight = Math.max(rowHeight, b.h);
    width = Math.max(width, x - BLOCK_GAP);
  }
  return {
    id: hostNode(host.slug),
    host,
    blocks: sized,
    x: 0,
    y: 0,
    w: Math.max(MIN_WIDTH, width) + frame.side * 2,
    h: (sized.length > 0 ? y + rowHeight + BLOCK_GAP : HEADER + 6) + frame.bottom,
  };
}

interface Packed {
  w: number;
  h: number;
  at: Positions;
}

/** 在 (x0, y0) 起、宽度不超过 width 的区域内逐行摆放 */
function shelf(nodes: MapNode[], x0: number, y0: number, width: number, at: Positions): { right: number; bottom: number } {
  let x = x0;
  let y = y0;
  let rowHeight = 0;
  let right = x0;
  for (const n of nodes) {
    if (x > x0 && x + n.w > x0 + width) {
      x = x0;
      y += rowHeight + HOST_GAP_Y;
      rowHeight = 0;
    }
    at[n.id] = { x, y };
    right = Math.max(right, x + n.w);
    x += n.w + HOST_GAP_X;
    rowHeight = Math.max(rowHeight, n.h);
  }
  return { right, bottom: y + rowHeight };
}

/** 最大的主机放左侧，其余较大的主机填在它右边，小主机与空主机依次排在下方 */
function packGroup(nodes: MapNode[], width: number): Packed {
  const at: Positions = {};
  const [first, ...others] = nodes;
  at[first.id] = { x: 0, y: 0 };
  const sideX = first.w + HOST_GAP_X;
  const side: MapNode[] = [];
  let sideBox = { right: first.w, bottom: 0 };
  for (const n of others) {
    if (n.blocks.length === 0 || n.w > width - sideX) break;
    const trial = shelf([...side, n], sideX, 0, width - sideX, {});
    if (trial.bottom > first.h * 1.08 && side.length > 0) break;
    side.push(n);
    sideBox = trial;
  }
  shelf(side, sideX, 0, width - sideX, at);
  let right = Math.max(first.w, sideBox.right);
  let bottom = Math.max(first.h, sideBox.bottom);
  const rest = others.slice(side.length);
  for (const part of [rest.filter((n) => n.blocks.length > 0), rest.filter((n) => n.blocks.length === 0)]) {
    if (part.length === 0) continue;
    const box = shelf(part, 0, bottom + HOST_GAP_Y, width, at);
    right = Math.max(right, box.right);
    bottom = box.bottom;
  }
  return { w: right, h: bottom, at };
}

const SCOPES: Scope[] = ['personal', 'company', 'other'];

export function buildNodes(model: MapModel): MapNode[] {
  const byHost = new Map<string, Block[]>();
  for (const b of model.blocks) byHost.set(b.host, [...(byHost.get(b.host) ?? []), b]);
  const hosts = model.hosts.map((h) => hostNodeOf(h, byHost.get(h.slug) ?? []));
  const forges = model.forges.map((forge) => ({ id: forgeNode(forge.id), forge, blocks: [], x: 0, y: 0, w: FORGE.w, h: FORGE.h }));
  return [...hosts, ...forges];
}

/** 自动布局：按归属分区，各区宽度取整张图在宽屏下显示最大的组合 */
export function autoLayout(nodes: MapNode[], model: MapModel): Positions {
  // 承载相同项目的主机排在一起
  const signature = (n: MapNode) => n.blocks.map((b) => b.block.project.slug).sort().join(',');
  const groups = SCOPES.map((scope) =>
    nodes
      .filter((n) => n.host?.scope === scope)
      .sort(
        (a, b) =>
          b.blocks.length - a.blocks.length || signature(a).localeCompare(signature(b)) || a.id.localeCompare(b.id),
      ),
  ).filter((g) => g.length > 0);

  const top = FORGE.h + FORGE.gap;
  const widths = Array.from({ length: 40 }, (_, i) => 400 + i * 70);
  let choices: Packed[][] = [[]];
  let best: { score: number; packed: Packed[] } = { score: -1, packed: [] };
  for (const g of groups) {
    const unique = new Map(widths.map((w) => packGroup(g, w)).map((p) => [`${p.w}x${p.h}`, p]));
    choices = choices.flatMap((c) => [...unique.values()].map((p) => [...c, p]));
  }
  for (const packed of choices) {
    if (packed.length === 0) continue;
    const w = packed.reduce((s, p) => s + p.w + GROUP_PAD * 2 + GROUP_GAP, -GROUP_GAP);
    const h = Math.max(...packed.map((p) => p.h)) + top + GROUP_PAD * 2;
    const score = Math.min(1.7 / w, 1 / h);
    if (score > best.score) best = { score, packed };
  }

  const out: Positions = {};
  let x = 0;
  for (const p of best.packed) {
    for (const [id, pos] of Object.entries(p.at)) out[id] = { x: pos.x + x, y: pos.y + top };
    x += p.w + GROUP_PAD * 2 + GROUP_GAP;
  }

  // 代码平台放在关联仓库最多的主机上方，互不重叠
  const width = new Map(nodes.map((n) => [n.id, n.w]));
  const wanted = nodes
    .filter((n) => n.forge)
    .map((n) => {
      const main = model.links.filter((l) => l.to === n.id).sort((a, b) => b.count - a.count)[0];
      const center = main && out[main.from] ? out[main.from].x + (width.get(main.from) ?? 0) / 2 : 0;
      return { id: n.id, x: center - n.w / 2 };
    })
    .sort((a, b) => a.x - b.x);
  let next = -Infinity;
  for (const f of wanted) {
    const fx = Math.max(f.x, next);
    out[f.id] = { x: fx, y: 0 };
    next = fx + FORGE.w + 70;
  }
  return out;
}

export function bounds(rects: Rect[]): Rect {
  if (rects.length === 0) return { x: 0, y: 0, w: 1, h: 1 };
  const x = Math.min(...rects.map((r) => r.x));
  const y = Math.min(...rects.map((r) => r.y));
  return {
    x,
    y,
    w: Math.max(...rects.map((r) => r.x + r.w)) - x,
    h: Math.max(...rects.map((r) => r.y + r.h)) - y,
  };
}

export function groupFrames(nodes: MapNode[]): (Rect & { scope: Scope })[] {
  return SCOPES.flatMap((scope) => {
    const own = nodes.filter((n) => n.host?.scope === scope);
    if (own.length === 0) return [];
    const b = bounds(own);
    return [{ scope, x: b.x - GROUP_PAD, y: b.y - GROUP_PAD, w: b.w + GROUP_PAD * 2, h: b.h + GROUP_PAD * 2 + 18 }];
  });
}
