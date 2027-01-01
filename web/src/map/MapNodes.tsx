import { memo, useLayoutEffect, useRef } from 'react';
import { HEADER, NAS_BAYS, STAND, type MapNode, type PlacedBlock, type Rect } from './layout';
import type { Forge, Host } from './model';
import { SHAPES, shapeKey, type ShapeKey } from './shapes';
import { LANGUAGES, type Language, type Machine, type Runtime, type System } from './vocab';

/** 底色纹样对应运行方式；Docker 与未填为纯色 */
const PATTERNS: Partial<Record<Runtime, { size: number; path: string }>> = {
  systemd: { size: 34, path: 'M0 34L34 0H17L0 17zM34 34V17L17 34z' },
  binary: { size: 28, path: 'M0 0H14V28H0z' },
  external: { size: 26, path: 'M0 0H26V13H0z' },
};

export function MapDefs() {
  return (
    <defs>
      {(Object.keys(LANGUAGES) as Language[]).flatMap((lang) => [
        ...Object.entries(PATTERNS).map(([runtime, p]) => (
          <pattern key={`${runtime}-${lang}`} id={`map-${runtime}-${lang}`} className={`lang-${lang}`} width={p.size} height={p.size} patternUnits="userSpaceOnUse">
            <path className="map-band" d={p.path} />
          </pattern>
        )),
        <pattern key={`cron-${lang}`} id={`map-cron-${lang}`} className={`lang-${lang}`} width={1} height={1} patternContentUnits="objectBoundingBox">
          <rect className="map-band half" y={0.5} width={1} height={0.5} />
        </pattern>,
      ])}
      {['repo', 'deploy', 'relation'].map((k) => (
        <marker key={k} id={`map-arrow-${k}`} viewBox="0 0 8 8" refX={7} refY={4} markerWidth={10} markerHeight={10} markerUnits="userSpaceOnUse" orient="auto">
          <path className={`map-arrow ${k}`} d="M0 0L8 4L0 8z" />
        </marker>
      ))}
    </defs>
  );
}

interface ItemShapeProps {
  shape: ShapeKey;
  language: Language;
  runtime: Runtime | null;
  w: number;
  h: number;
}

export function ItemShape({ shape, language, runtime, w, h }: ItemShapeProps) {
  const { outline, detail } = SHAPES[shape](w, h);
  return (
    <>
      <path className="map-fill" d={outline} />
      {runtime && runtime !== 'compose' && <path d={outline} fill={`url(#map-${runtime}-${language})`} />}
      <path className="map-stroke" d={outline} />
      {detail && <path className="map-stroke thin" d={detail} />}
    </>
  );
}

export function CodeBadge() {
  return (
    <>
      <rect className="map-badge" x={-10} y={-7} width={20} height={14} rx={2} />
      <path className="map-badge-mark" d="M-4 -3l-3 3l3 3M4 -3l3 3l-3 3" />
    </>
  );
}

export function SystemIcon({ system }: { system: System }) {
  switch (system) {
    case 'windows':
      return <path className="map-solid" d="M0 2h7v7H0zM9 2h7v7H9zM0 11h7v7H0zM9 11h7v7H9z" />;
    case 'linux':
      return <path className="map-line bold" d="M1 4l6 6-6 6M9 16h7" />;
    case 'macos':
      return (
        <path
          className="map-line"
          d="M6 7H10V13H6zM6 7V4.5A2.5 2.5 0 1 0 3.500 7zM10 7h2.500A2.500 2.500 0 1 0 10 4.500zM10 13v2.500A2.500 2.500 0 1 0 12.500 13zM6 13H3.500A2.500 2.500 0 1 0 6 15.500z"
        />
      );
    case 'android':
      return (
        <>
          <path className="map-solid" d="M1 13a7 7 0 0 1 14 0z" />
          <path className="map-line" d="M4 6L2.500 3M12 6l1.500-3" />
        </>
      );
    case 'ios':
      return <path className="map-line" d="M4.500 1h7a1.500 1.500 0 0 1 1.500 1.500v14a1.500 1.500 0 0 1-1.500 1.500h-7A1.500 1.500 0 0 1 3 16.500v-14A1.500 1.500 0 0 1 4.500 1zM7 3.500h2M6.500 15.500h3" />;
    case 'hosted':
      return <path className="map-line" d="M4.500 15h8a3.500 3.500 0 0 0 .5-6.900A5 5 0 0 0 3.500 8 3.500 3.500 0 0 0 4.500 15z" />;
    default:
      return <path className="map-line bold" d="M4 7a4 4 0 1 1 6 3.500q-2 1-2 3M8 17v.2" />;
  }
}

/** 电脑带显示器底座、NAS 有硬盘位、服务器两侧有机架耳、虚拟机为虚线叠框、手机有底部横条、托管平台为大圆角 */
function HostFrame({ machine, w, h }: { machine: Machine; w: number; h: number }) {
  if (machine === 'workstation') {
    const [b, c] = [h - STAND, w / 2];
    return (
      <>
        <path className="map-head" d={`M${c - 16} ${b}h32l5 18h-42zM${c - 46} ${b + 18}h92v7h-92z`} />
        <rect className="map-body" width={w} height={b} rx={8} />
        <path className="map-head" d={`M0 ${HEADER}V8a8 8 0 0 1 8-8H${w - 8}a8 8 0 0 1 8 8V${HEADER}z`} />
      </>
    );
  }
  if (machine === 'nas') {
    const bay = (w - 28 - 30) / 4;
    const y = h - NAS_BAYS - 6;
    return (
      <>
        <path className="map-head" d={`M34 ${h - 9}h44v9h-44zM${w - 78} ${h - 9}h44v9h-44z`} />
        <rect className="map-body" width={w} height={h - 8} rx={10} />
        <path className="map-head" d={`M0 ${HEADER}V10a10 10 0 0 1 10-10H${w - 10}a10 10 0 0 1 10 10V${HEADER}z`} />
        {[0, 1, 2, 3].map((i) => (
          <g key={i} transform={`translate(${14 + i * (bay + 10)} ${y})`}>
            <rect className="map-head" width={bay} height={28} rx={4} />
            <path className="map-line slot" d={`M12 14h${bay * 0.34}`} />
            <circle className="map-solid" cx={bay - 13} cy={14} r={3.5} />
          </g>
        ))}
      </>
    );
  }
  if (machine === 'phone') {
    return (
      <>
        <rect className="map-body" width={w} height={h} rx={16} />
        <path className="map-head" d={`M0 ${HEADER}V16a16 16 0 0 1 16-16H${w - 16}a16 16 0 0 1 16 16V${HEADER}z`} />
        <path className="map-line slot" d={`M${w / 2 - 22} ${h - 10}h44`} />
      </>
    );
  }
  if (machine === 'platform') {
    return (
      <>
        <rect className="map-body" width={w} height={h} rx={24} />
        <path className="map-head" d={`M0 ${HEADER}V24a24 24 0 0 1 24-24H${w - 24}a24 24 0 0 1 24 24V${HEADER}z`} />
      </>
    );
  }
  if (machine === 'vm') {
    return (
      <g className="map-dashed">
        <rect className="map-body" x={9} y={-9} width={w} height={h} />
        <rect className="map-body" width={w} height={h} />
        <path className="map-head" d={`M0 0H${w}V${HEADER}H0z`} />
      </g>
    );
  }
  return (
    <>
      <rect className="map-head" width={w} height={h} rx={3} />
      <rect className="map-body" x={13} width={w - 26} height={h} />
      <path className="map-head" d={`M13 0H${w - 13}V${HEADER}H13z`} />
      {[6.5, w - 6.5].map((x) => (
        <path key={x} className="map-line slot" d={`M${x} 12v10M${x} ${h - 22}v10`} />
      ))}
    </>
  );
}

/** 按估算宽度截断，中文按全角计算 */
function truncate(text: string, width: number, full: number): string {
  let used = 0;
  const chars = [...text];
  for (let i = 0; i < chars.length; i++) {
    used += /[ -~]/.test(chars[i]) ? full * 0.58 : full;
    if (used > width) return `${chars.slice(0, Math.max(1, i - 1)).join('')}…`;
  }
  return text;
}

const FONT_SIZES = [14, 13, 12, 11, 10, 9];

/** 在图形的文字区内选用放得下的最大字号 */
function FittedName({ name }: { name: string }) {
  const ref = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const box = ref.current;
    const label = box?.firstElementChild as HTMLElement | null;
    if (!box || !label) return;
    for (const size of FONT_SIZES) {
      box.style.fontSize = `${size}px`;
      if (label.offsetHeight <= box.clientHeight + 1 && box.scrollWidth <= box.clientWidth + 1) break;
    }
  }, [name]);
  return (
    <div ref={ref} className="map-name">
      <span>{name}</span>
    </div>
  );
}

const shortName = (title: string) => title.replace(/（.*?）|\(.*?\)/g, '').trim() || title;

function BlockShape({ placed, active, selected }: { placed: PlacedBlock; active: Set<string> | null; selected: string }) {
  const { block, x, y, w, h } = placed;
  const { item } = block;
  const shape = shapeKey(item);
  const look = item.kind === 'project' ? item.language : item.kind;
  const [left, top, right, bottom] = SHAPES[shape](w, h).inset;
  const state = `${active && !active.has(block.id) ? ' dim' : ''}${selected === item.ref ? ' selected' : ''}`;
  return (
    <g
      className={`map-block lang-${look} ${block.source}${state}`}
      transform={`translate(${x} ${y})`}
      data-block={block.id}
      tabIndex={0}
      role="button"
      aria-label={`${item.title}，位于 ${block.host}`}
    >
      <ItemShape shape={shape} language={item.language} runtime={block.source === 'code' ? null : block.runtime} w={w} h={h} />
      <foreignObject x={w * left} y={h * top} width={w * (1 - left - right)} height={h * (1 - top - bottom)}>
        <FittedName name={shortName(item.title)} />
      </foreignObject>
      {block.source === 'both' && (
        <g transform={`translate(${w - 8} 1)`}>
          <CodeBadge />
        </g>
      )}
    </g>
  );
}

const CLOUD = 'M42 76C4 80 -6 42 26 36C22 4 66 -6 82 16C104 -8 142 8 136 34C176 36 172 78 132 74C116 92 62 92 42 76z';

function ForgeShape({ forge, w, h }: { forge: Forge; w: number; h: number }) {
  const outline =
    forge.type === 'gitlab'
      ? `M26 0H${w}L${w - 26} ${h}H0z`
      : forge.type === 'cnb'
        ? CLOUD
        : `M0 ${h / 2}A${w / 2} ${h / 2} 0 0 1 ${w} ${h / 2}A${w / 2} ${h / 2} 0 0 1 0 ${h / 2}z`;
  const fontSize = Math.min(20, ((w - 36) / forge.label.length) * 1.7);
  return (
    <>
      <path className="map-fill" d={outline} />
      <path className="map-stroke" d={outline} />
      <text className="map-forge-name" x={w / 2} y={h / 2 + 2} style={{ fontSize }}>
        {forge.label}
      </text>
      <text className="map-forge-count" x={w / 2} y={h / 2 + 20}>
        {forge.repoCount} 个仓库
      </text>
    </>
  );
}

function HostShape({ host, w, h }: { host: Host; w: number; h: number }) {
  const side = host.machine === 'server' ? 22 : 14;
  const room = w - side * 2 - 26;
  return (
    <>
      <HostFrame machine={host.machine} w={w} h={h} />
      <g transform={`translate(${side} 14)`}>
        <SystemIcon system={host.system} />
      </g>
      <text className="map-host-name" x={side + 25} y={21}>
        {truncate(`${host.slug}${host.retired ? '（停用）' : ''}`, room, 17)}
      </text>
      <text className="map-host-title" x={side + 25} y={38}>
        {truncate(host.title, room, 12)}
      </text>
    </>
  );
}

interface NodeShapeProps {
  node: MapNode;
  /** 需要突出的节点与图形；为 null 时全部正常显示 */
  active: Set<string> | null;
  /** 按主机筛选时，主机内的图形随主机一起变淡 */
  wholeHosts: boolean;
  /** 选中的资产，形如 project/<标识> */
  selected: string;
}

export const NodeShape = memo(function NodeShape({ node, active, wholeHosts, selected }: NodeShapeProps) {
  // 按主机筛选命中框内的虚拟机时，宿主机外框保持可见，只变淡其余内容
  const guestOnly = wholeHosts && active && !active.has(node.id) && node.blocks.some((b) => active.has(b.block.id));
  const dim = active && !active.has(node.id) && ((wholeHosts && !guestOnly) || node.forge) ? ' dim' : '';
  const look = node.forge
    ? `map-forge forge-${node.forge.type || 'other'}`
    : `map-host ${node.host!.retired ? 'sys-retired' : `sys-${node.host!.system}`}`;
  return (
    <g className={`${look}${dim}${selected === node.id ? ' selected' : ''}`} data-node={node.id} transform={`translate(${node.x} ${node.y})`}>
      {node.forge && <ForgeShape forge={node.forge} w={node.w} h={node.h} />}
      {node.host && <HostShape host={node.host} w={node.w} h={node.h} />}
      {node.blocks.map((b) => (
        <BlockShape key={b.block.id} placed={b} active={wholeHosts && !guestOnly ? null : active} selected={selected} />
      ))}
    </g>
  );
});

export const blockRect = (node: MapNode, b: PlacedBlock): Rect => ({ x: node.x + b.x, y: node.y + b.y, w: b.w, h: b.h });

/** 图例用的缩小图 */
export function MiniHost({ machine }: { machine: Machine }) {
  switch (machine) {
    case 'workstation':
      return (
        <>
          <path className="map-head" d="M15 20h10l2 6h-14z" />
          <rect className="map-body" width={40} height={20} rx={2} />
        </>
      );
    case 'nas':
      return (
        <>
          <rect className="map-body" width={40} height={26} rx={3} />
          <path className="map-head" d="M4 14h7v8h-7zM12.500 14h7v8h-7zM21 14h7v8h-7zM29.500 14h7v8h-7z" />
          <path className="map-line" d="M5 7h16" />
        </>
      );
    case 'phone':
      return (
        <>
          <rect className="map-body" x={12} width={16} height={26} rx={3} />
          <path className="map-line" d="M17 22h6" />
        </>
      );
    case 'platform':
      return (
        <>
          <rect className="map-body" width={40} height={26} rx={10} />
          <path className="map-head" d="M0 10a10 10 0 0 1 10-10h20a10 10 0 0 1 10 10z" />
        </>
      );
    case 'vm':
      return (
        <g className="map-dashed">
          <rect className="map-body" x={5} width={35} height={21} />
          <rect className="map-body" y={5} width={35} height={21} />
        </g>
      );
    default:
      return (
        <>
          <rect className="map-head" width={40} height={26} />
          <rect className="map-body" x={7} width={26} height={26} />
          <path className="map-line slot" d="M3.500 5v4M3.500 17v4M36.500 5v4M36.500 17v4" />
        </>
      );
  }
}
