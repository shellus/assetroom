import type { Rect } from './layout';
import type { Link } from './model';

export type Point = [number, number];

const CLEARANCE = 5;

/** 水平或垂直线段是否不经过任何障碍 */
export function isClear(p: Point, q: Point, obstacles: Rect[]): boolean {
  return !obstacles.some(
    (n) =>
      Math.max(p[0], q[0]) > n.x - CLEARANCE &&
      Math.min(p[0], q[0]) < n.x + n.w + CLEARANCE &&
      Math.max(p[1], q[1]) > n.y - CLEARANCE &&
      Math.min(p[1], q[1]) < n.y + n.h + CLEARANCE,
  );
}

export const crossings = (path: Point[], obstacles: Rect[]) =>
  path.slice(1).filter((q, i) => !isClear(path[i], q, obstacles)).length;

interface Offsets {
  /** 端点在边上的偏移，避免多条线重合 */
  from?: number;
  to?: number;
  /** 转折位置的错开量 */
  lane?: number;
}

/** 直角连线；有障碍时从其他节点旁边的空隙绕行 */
export function route(a: Rect, b: Rect, obstacles: Rect[] = [], { from = 0, to = 0, lane = 0 }: Offsets = {}): Point[] {
  const vertical = b.y + b.h + 16 < a.y || a.y + a.h + 16 < b.y;
  // 左右走向时交换坐标轴，与上下走向共用同一套计算
  const flip = (r: Rect): Rect => (vertical ? r : { x: r.y, y: r.x, w: r.h, h: r.w });
  const [s, t] = [flip(a), flip(b)];
  const walls = obstacles.map(flip);
  const shrink = vertical ? 1 : 0.5;
  const ax = s.x + s.w / 2 + from * shrink;
  const bx = t.x + t.w / 2 + to * shrink;
  const back = t.y + t.h / 2 < s.y + s.h / 2;
  const dir = back ? -1 : 1;
  const ay = back ? s.y : s.y + s.h;
  const by = back ? t.y + t.h : t.y;
  const gap = Math.max(0, (by - ay) * dir);
  // 上下走向时转折统一放在下方节点的上沿，避免穿过同一行的其他节点
  const near = Math.min(22 + lane, Math.max(8, gap - 8));
  const mid = vertical && back ? ay - near : by - dir * near;
  let path: Point[] = [[ax, ay], [ax, mid], [bx, mid], [bx, by]];

  if (crossings(path, walls) > 0) {
    const ya = ay + dir * (12 + lane * 0.5);
    const yb = by - dir * (18 + lane * 0.5);
    let best = Infinity;
    for (const n of [s, t, ...walls]) {
      for (const x of [n.x - 14 - lane * 0.5, n.x + n.w + 14 + lane * 0.5]) {
        const detour: Point[] = [[ax, ay], [ax, ya], [x, ya], [x, yb], [bx, yb], [bx, by]];
        const cost = crossings(detour, walls) * 1e5 + Math.abs(x - ax) + Math.abs(x - bx);
        if (cost < best) {
          best = cost;
          path = detour;
        }
      }
    }
  }
  return vertical ? path : path.map(([x, y]): Point => [y, x]);
}

/** 把折线画成圆角路径 */
export function toPath(points: Point[], radius = 9): string {
  const toward = (c: Point, e: Point): Point => {
    const len = Math.hypot(e[0] - c[0], e[1] - c[1]) || 1;
    const r = Math.min(radius, len / 2);
    return [c[0] + ((e[0] - c[0]) / len) * r, c[1] + ((e[1] - c[1]) / len) * r];
  };
  const fmt = (p: Point) => p.map((v) => Math.round(v * 10) / 10).join(' ');
  let d = `M${fmt(points[0])}`;
  for (let i = 1; i < points.length - 1; i++) {
    d += `L${fmt(toward(points[i], points[i - 1]))}Q${fmt(points[i])} ${fmt(toward(points[i], points[i + 1]))}`;
  }
  return `${d}L${fmt(points[points.length - 1])}`;
}

/** 折线上按长度比例 t（0～1）取点 */
export function pointAt(points: Point[], t: number): Point {
  const lengths = points.slice(1).map((q, i) => Math.hypot(q[0] - points[i][0], q[1] - points[i][1]));
  let rest = t * lengths.reduce((a, b) => a + b, 0);
  for (let i = 0; i < lengths.length; i++) {
    if (rest <= lengths[i] || i === lengths.length - 1) {
      const k = lengths[i] ? Math.min(1, rest / lengths[i]) : 0;
      return [points[i][0] + (points[i + 1][0] - points[i][0]) * k, points[i][1] + (points[i + 1][1] - points[i][1]) * k];
    }
    rest -= lengths[i];
  }
  return points[0];
}

export const overlapArea = (a: Rect, b: Rect) =>
  Math.max(0, Math.min(a.x + a.w, b.x + b.w) - Math.max(a.x, b.x)) *
  Math.max(0, Math.min(a.y + a.h, b.y + b.h) - Math.max(a.y, b.y));

/** 沿连线找遮挡最少的标签位置（返回标签中心），越靠近中点越优先 */
export function labelSpot(points: Point[], w: number, h: number, avoid: Rect[]): { at: Point; overlap: number } {
  let best = { at: pointAt(points, 0.5), overlap: Infinity };
  for (let i = 0; i <= 38; i++) {
    const t = 0.5 + (i % 2 ? 1 : -1) * Math.ceil(i / 2) * 0.025;
    const at = pointAt(points, t);
    const box = { x: at[0] - w / 2, y: at[1] - h / 2, w, h };
    const overlap = avoid.reduce((s, r) => s + overlapArea(box, r), 0);
    if (overlap < best.overlap - 0.5) best = { at, overlap };
    if (best.overlap === 0) break;
  }
  return best;
}

export interface RoutedLink {
  link: Link;
  points: Point[];
}

/** 合并连线整体布线：同一节点上的多条线按对端位置依次错开 */
export function routeLinks(links: Link[], nodes: (Rect & { id: string })[]): RoutedLink[] {
  const byId = new Map(nodes.map((n) => [n.id, n]));
  const valid = links.filter((l) => byId.has(l.from) && byId.has(l.to));
  const ports = new Map<string, Link[]>();
  for (const l of valid) for (const id of [l.from, l.to]) ports.set(id, [...(ports.get(id) ?? []), l]);
  for (const [id, list] of ports) {
    const otherX = (l: Link) => byId.get(l.from === id ? l.to : l.from)!.x;
    list.sort((a, b) => otherX(a) - otherX(b));
  }
  const offset = (id: string, l: Link) => {
    const list = ports.get(id)!;
    return (list.indexOf(l) - (list.length - 1) / 2) * Math.min(16, (byId.get(id)!.w - 50) / list.length);
  };
  return valid.map((link, i) => {
    const [a, b] = [byId.get(link.from)!, byId.get(link.to)!];
    const walls = nodes.filter((n) => n !== a && n !== b);
    return { link, points: route(a, b, walls, { from: offset(a.id, link), to: offset(b.id, link), lane: (i % 5) * 6 }) };
  });
}
