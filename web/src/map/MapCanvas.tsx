import { forwardRef, useCallback, useEffect, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { bounds, groupFrames, type MapNode, type Rect } from './layout';
import { blockRect, MapDefs, NodeShape } from './MapNodes';
import { blocksOf, deployPairs, forgeNode, relatedTo, repoSources, type Block, type MapModel, type Scope } from './model';
import { labelSpot, overlapArea, route, routeLinks, toPath, type Point } from './route';
import { ITEM_KINDS, LANGUAGES, MACHINES, PURPOSES, RELATIONS, RUNTIMES, SOURCES, type ItemKind } from './vocab';

interface View {
  x: number;
  y: number;
  k: number;
}

export interface MapCanvasHandle {
  fit: () => void;
  zoom: (factor: number) => void;
  /** 把主机或项目移到详情左侧的画布中央 */
  reveal: (asset: string) => void;
}

interface MapCanvasProps {
  model: MapModel;
  nodes: MapNode[];
  /** 图例筛选命中的节点或图形 */
  matched: Set<string> | null;
  wholeHosts: boolean;
  /** 选中的资产，形如 project/<标识> */
  selected: string;
  /** 选中后右侧详情的宽度，选中的内容会让到它左边 */
  drawerWidth: number;
  onPick: (target: { kind: ItemKind | 'host'; slug: string } | null) => void;
  onMove: (id: string, at: { x: number; y: number }, done: boolean) => void;
}

const SCOPE_LABELS: Record<Scope, string> = { platform: '外部平台', personal: '个人', company: '公司', other: '未标归属' };
const MIN_ZOOM = 0.1;
const MAX_ZOOM = 5;
const DRAG_THRESHOLD = 4;
const clampZoom = (k: number) => Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, k));
const textWidth = (s: string) => [...s].length * 12 + 12;

/** 离开地图再返回时恢复原来的视野 */
let lastView: View | null = null;

interface Wire {
  kind: 'repo' | 'deploy' | 'relation';
  points: Point[];
  label: string;
}

interface Gesture {
  pointers: Map<number, Point>;
  start: Point;
  origin: { x: number; y: number };
  node: MapNode | null;
  block: string | null;
  moved: boolean;
}

export const MapCanvas = forwardRef<MapCanvasHandle, MapCanvasProps>(function MapCanvas(
  { model, nodes, matched, wholeHosts, selected, drawerWidth, onPick, onMove },
  ref,
) {
  const svgRef = useRef<SVGSVGElement>(null);
  const gesture = useRef<Gesture | null>(null);
  const [view, setView] = useState<View>(lastView ?? { x: 0, y: 0, k: 1 });
  const [panning, setPanning] = useState(false);
  const [tip, setTip] = useState<{ block: Block; x: number; y: number } | null>(null);
  lastView = view;

  const rects = useMemo(() => {
    const out = new Map<string, Rect>();
    for (const n of nodes) {
      out.set(n.id, n);
      for (const b of n.blocks) out.set(b.block.id, blockRect(n, b));
    }
    return out;
  }, [nodes]);
  const frames = useMemo(() => groupFrames(nodes), [nodes]);

  const links = useMemo(() => {
    const taken: Rect[] = [];
    return routeLinks(model.links, nodes).map((r) => {
      if (r.link.count < 2) return { ...r, spot: null };
      const { at, overlap } = labelSpot(r.points, 24, 18, [...nodes, ...taken]);
      if (overlap > 0) return { ...r, spot: null };
      taken.push({ x: at[0] - 14, y: at[1] - 11, w: 28, h: 22 });
      return { ...r, spot: at };
    });
  }, [model.links, nodes]);

  const wires = useMemo((): { list: Wire[]; touched: Set<string> } => {
    const list: Wire[] = [];
    const touched = new Set<string>();
    const connect = (kind: Wire['kind'], from: string, to: string, label = '', ports = {}) => {
      const [a, b] = [rects.get(from), rects.get(to)];
      if (!a || !b) return;
      touched.add(from).add(to);
      list.push({ kind, label, points: route(a, b, [], { lane: (list.length % 4) * 6, ...ports }) });
    };
    if (!selected) return { list, touched };
    const own = blocksOf(model.blocks, selected);
    const related = relatedTo(model, selected);
    const isOwn = (id: string) => id === selected || own.some((b) => b.id === id);
    own.forEach((b) => touched.add(b.id));
    for (const f of new Set(model.items.get(selected)?.forges)) {
      for (const b of repoSources(own)) connect('repo', b.id, forgeNode(f));
    }
    const pairs = deployPairs(own);
    for (const [a, b] of pairs) connect('deploy', a.id, b.id, pairs.length < 4 ? '部署' : '');
    // 关系较多时在所选资产的边上依次错开，避免多条线重合
    related.forEach((r, i) => {
      const at = (i - (related.length - 1) / 2) * Math.min(12, 84 / related.length);
      const port = isOwn(r.from) ? { from: at } : { to: at };
      connect('relation', r.from, r.to, RELATIONS[r.kind] ?? r.kind, port);
    });
    return { list, touched };
  }, [model, rects, selected]);

  // 标签字号随缩放保持可读，并避开突出显示的图形与其他标签
  const labelScale = Math.min(1.7, Math.max(0.6, 1 / view.k));
  const labels = useMemo(() => {
    const shapes = [...wires.touched].flatMap((id) => rects.get(id) ?? []);
    const own = blocksOf(model.blocks, selected).map((b) => rects.get(b.id)!);
    const length = (w: Wire) => w.points.slice(1).reduce((s, p, i) => s + Math.hypot(p[0] - w.points[i][0], p[1] - w.points[i][1]), 0);
    const taken: Rect[] = [];
    return wires.list
      .filter((w) => w.label)
      // 短线可选位置少，先放
      .sort((a, b) => length(a) - length(b))
      .flatMap((w) => {
        const width = textWidth(w.label);
        const size = { w: (width + 4) * labelScale, h: 24 * labelScale };
        // 所选项目的名字与其他标签最不能被压住，因此权重更高
        const vital = [...own, ...taken];
        const { at } = labelSpot(w.points, size.w, size.h, [...shapes, ...vital, ...vital, ...vital]);
        const box = { x: at[0] - size.w / 2, y: at[1] - size.h / 2, ...size };
        // 缩得太小放不下时不显示，放大后会再出现
        if (vital.some((r) => overlapArea(box, r) > size.w * size.h * 0.25)) return [];
        taken.push(box);
        return [{ text: w.label, width, at }];
      });
  }, [wires, rects, labelScale, model.blocks, selected]);

  // 只选中主机且没有连线时不变淡其他内容
  const focused = wires.list.length > 0 || model.items.has(selected);
  const active = focused ? wires.touched : matched;

  const canvasSize = () => svgRef.current!.getBoundingClientRect();
  /** 详情打开后仍可见的宽度；窄屏上详情占满全屏，不作避让 */
  const uncovered = useCallback((width: number) => (width - drawerWidth > 240 ? width - drawerWidth : width), [drawerWidth]);

  const fit = useCallback(() => {
    const box = canvasSize();
    const all = bounds([...nodes, ...groupFrames(nodes)]);
    const k = clampZoom(Math.min((box.width - 32) / all.w, (box.height - 32) / all.h));
    setView({ k, x: (box.width - all.w * k) / 2 - all.x * k, y: (box.height - all.h * k) / 2 - all.y * k });
  }, [nodes]);

  const zoomAt = useCallback((factor: number, px: number, py: number) => {
    setView((v) => {
      const k = clampZoom(v.k * factor);
      const r = k / v.k;
      return { k, x: px - (px - v.x) * r, y: py - (py - v.y) * r };
    });
  }, []);

  useImperativeHandle(
    ref,
    () => ({
      fit,
      zoom: (factor) => {
        const box = canvasSize();
        zoomAt(factor, box.width / 2, box.height / 2);
      },
      reveal: (asset) => {
        const r = rects.get(asset) ?? rects.get(blocksOf(model.blocks, asset)[0]?.id);
        if (!r) return;
        const box = canvasSize();
        const width = uncovered(box.width);
        setView((v) => {
          const k = clampZoom(Math.min(Math.max(v.k, 1.1), (width * 0.9) / r.w, (box.height * 0.9) / r.h));
          return { k, x: width / 2 - (r.x + r.w / 2) * k, y: box.height / 2 - (r.y + r.h / 2) * k };
        });
      },
    }),
    [fit, model.blocks, rects, uncovered, zoomAt],
  );

  const ready = useRef(lastView.k !== 1 || lastView.x !== 0);
  useLayoutEffect(() => {
    if (ready.current) return;
    ready.current = true;
    fit();
  }, [fit]);

  // React 的滚轮监听是被动的，无法阻止页面滚动
  useEffect(() => {
    const svg = svgRef.current!;
    const onWheel = (e: WheelEvent) => {
      e.preventDefault();
      const box = svg.getBoundingClientRect();
      const delta = e.deltaMode === 1 ? e.deltaY * 30 : e.deltaY;
      zoomAt(Math.exp(-delta * 0.0015), e.clientX - box.left, e.clientY - box.top);
    };
    svg.addEventListener('wheel', onWheel, { passive: false });
    return () => svg.removeEventListener('wheel', onWheel);
  }, [zoomAt]);

  const blockById = useMemo(() => new Map(model.blocks.map((b) => [b.id, b])), [model.blocks]);
  const closestId = (e: React.SyntheticEvent, attr: 'block' | 'node') =>
    (e.target as Element).closest<SVGElement>(`[data-${attr}]`)?.dataset[attr] ?? null;

  const onPointerDown = (e: React.PointerEvent<SVGSVGElement>) => {
    if (e.button !== 0) return;
    setTip(null);
    e.currentTarget.setPointerCapture(e.pointerId);
    const at: Point = [e.clientX, e.clientY];
    if (gesture.current) {
      // 第二根手指：改为双指缩放，已拖动的节点就地保存
      const g = gesture.current;
      if (g.node && g.moved) finishMove(g);
      g.pointers.set(e.pointerId, at);
      g.node = null;
      g.moved = true;
      return;
    }
    const id = closestId(e, 'node');
    const node = nodes.find((n) => n.id === id) ?? null;
    gesture.current = {
      pointers: new Map([[e.pointerId, at]]),
      start: at,
      origin: node ? { x: node.x, y: node.y } : { x: view.x, y: view.y },
      node,
      block: closestId(e, 'block'),
      moved: false,
    };
  };

  const nodeAt = (g: Gesture) => {
    const [p] = [...g.pointers.values()];
    return { x: g.origin.x + (p[0] - g.start[0]) / view.k, y: g.origin.y + (p[1] - g.start[1]) / view.k };
  };
  const finishMove = (g: Gesture) => onMove(g.node!.id, nodeAt(g), true);

  const onPointerMove = (e: React.PointerEvent<SVGSVGElement>) => {
    const g = gesture.current;
    if (!g) {
      const block = blockById.get(closestId(e, 'block') ?? '');
      setTip(block && e.pointerType === 'mouse' ? { block, x: e.clientX, y: e.clientY } : null);
      return;
    }
    const before = g.pointers.get(e.pointerId);
    if (!before) return;
    const now: Point = [e.clientX, e.clientY];
    if (g.pointers.size >= 2) {
      const other = [...g.pointers].find(([id]) => id !== e.pointerId)![1];
      g.pointers.set(e.pointerId, now);
      const span = (p: Point) => Math.hypot(p[0] - other[0], p[1] - other[1]) || 1;
      const box = canvasSize();
      zoomAt(span(now) / span(before), (now[0] + other[0]) / 2 - box.left, (now[1] + other[1]) / 2 - box.top);
      return;
    }
    if (!g.moved && Math.hypot(now[0] - g.start[0], now[1] - g.start[1]) < DRAG_THRESHOLD) return;
    g.moved = true;
    g.pointers.set(e.pointerId, now);
    if (g.node) {
      onMove(g.node.id, nodeAt(g), false);
    } else {
      setPanning(true);
      setView((v) => ({ ...v, x: v.x + now[0] - before[0], y: v.y + now[1] - before[1] }));
    }
  };

  const onPointerEnd = (e: React.PointerEvent<SVGSVGElement>) => {
    const g = gesture.current;
    if (!g) return;
    if (g.pointers.size > 1) {
      g.pointers.delete(e.pointerId);
      return;
    }
    gesture.current = null;
    setPanning(false);
    if (g.moved) {
      if (g.node) finishMove(g);
      return;
    }
    if (e.type === 'pointercancel') return;
    const block = blockById.get(g.block ?? '');
    const r = rects.get(block?.id ?? g.node?.id ?? '');
    if (r && (block || g.node?.host)) {
      const hidden = view.x + (r.x + r.w) * view.k - uncovered(canvasSize().width) + 24;
      if (hidden > 0 && uncovered(canvasSize().width) < canvasSize().width) setView((v) => ({ ...v, x: v.x - hidden }));
    }
    if (block) onPick({ kind: block.item.kind, slug: block.item.slug });
    else if (g.node?.host) onPick({ kind: 'host', slug: g.node.host.slug });
    else onPick(null);
  };

  const onKeyDown = (e: React.KeyboardEvent) => {
    const block = blockById.get(closestId(e, 'block') ?? '');
    if (!block || (e.key !== 'Enter' && e.key !== ' ')) return;
    e.preventDefault();
    onPick({ kind: block.item.kind, slug: block.item.slug });
  };

  return (
    <>
      <svg
        ref={svgRef}
        className={`map-canvas${panning ? ' panning' : ''}`}
        role="group"
        aria-label="资产地图"
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={onPointerEnd}
        onPointerCancel={onPointerEnd}
        onPointerLeave={() => setTip(null)}
        onKeyDown={onKeyDown}
      >
        <MapDefs />
        <g transform={`translate(${view.x} ${view.y}) scale(${view.k})`}>
          {frames.map((f) => (
            <g key={f.scope}>
              <rect className="map-group" x={f.x} y={f.y} width={f.w} height={f.h} rx={14} />
              <text className="map-group-name" x={f.x + 18} y={f.y + f.h - 14}>
                {SCOPE_LABELS[f.scope]}
              </text>
            </g>
          ))}
          <g className={active ? 'map-links faded' : 'map-links'}>
            {links.map(({ link, points }) => (
              <path
                key={`${link.kind}${link.from}${link.to}`}
                className={`map-wire ${link.kind}`}
                d={toPath(points)}
                strokeWidth={1.5 + Math.log2(link.count) * 0.6}
                markerEnd={`url(#map-arrow-${link.kind})`}
              />
            ))}
          </g>
          {nodes.map((n) => (
            <NodeShape key={n.id} node={n} active={active} wholeHosts={wholeHosts && !focused} selected={selected} />
          ))}
          <g className={active ? 'map-links faded' : 'map-links'}>
            {links.map(
              ({ link, spot }) =>
                spot && (
                  <g key={`${link.kind}${link.from}${link.to}`} className={`map-count ${link.kind}`} transform={`translate(${spot[0]} ${spot[1]})`}>
                    <rect x={-11} y={-9} width={22} height={18} />
                    <text y={5}>{link.count}</text>
                  </g>
                ),
            )}
          </g>
          <g className="map-overlay">
            {wires.list.map((w, i) => (
              <path key={i} className={`map-wire strong ${w.kind}`} d={toPath(w.points)} markerEnd={`url(#map-arrow-${w.kind})`} />
            ))}
            {labels.map((l, i) => (
              <g key={i} className="map-label" transform={`translate(${l.at[0]} ${l.at[1]}) scale(${labelScale})`}>
                <rect x={-l.width / 2} y={-10} width={l.width} height={20} rx={3} />
                <text y={4}>{l.text}</text>
              </g>
            ))}
          </g>
        </g>
      </svg>
      {tip && (
        <div
          className="map-tip"
          style={{ left: Math.min(tip.x + 14, window.innerWidth - 300), top: Math.min(tip.y + 14, window.innerHeight - 130) }}
        >
          <strong>{tip.block.item.title}</strong>
          <div>{describe(tip.block)}</div>
          {tip.block.item.summary && <div className="map-tip-summary">{tip.block.item.summary}</div>}
        </div>
      )}
    </>
  );
});

function describe({ item, runtime, source }: Block): string {
  if (item.kind === 'host') return MACHINES.vm;
  if (item.kind !== 'project') return ITEM_KINDS[item.kind];
  const running = source === 'code' ? SOURCES.code : `${runtime ? RUNTIMES[runtime] : '已部署'}${source === 'both' ? '，含源码' : ''}`;
  return [PURPOSES[item.purpose], item.language === 'none' ? '' : LANGUAGES[item.language], running].filter(Boolean).join(' · ');
}
