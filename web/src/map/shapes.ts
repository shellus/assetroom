import type { Item } from './model';
import type { Purpose } from './vocab';

/** 项目按用途区分外形，其余各类内容各用一种 */
export type ShapeKey = Purpose | Exclude<Item['kind'], 'project'>;

export const shapeKey = (item: Pick<Item, 'kind' | 'purpose'>): ShapeKey => (item.kind === 'project' ? item.purpose : item.kind);

export interface Shape {
  /** 轮廓 */
  outline: string;
  /** 图形内部的附加线条 */
  detail?: string;
  /** 文字区相对边距：左、上、右、下 */
  inset: [number, number, number, number];
}

/** 流程图式的基础图形 */
export const SHAPES: Record<ShapeKey, (w: number, h: number) => Shape> = {
  proxy: (w, h) => ({
    outline: `M${h * 0.28} 0H${w - h * 0.28}L${w} ${h / 2}L${w - h * 0.28} ${h}H${h * 0.28}L0 ${h / 2}z`,
    inset: [0.14, 0.06, 0.14, 0.06],
  }),
  ingress: (w, h) => ({
    outline: `M0 0H${w - h * 0.36}L${w} ${h / 2}L${w - h * 0.36} ${h}H0L${h * 0.26} ${h / 2}z`,
    inset: [0.17, 0.06, 0.14, 0.06],
  }),
  storage: (w, h) => {
    const r = h * 0.13;
    return {
      outline: `M0 ${r}A${w / 2} ${r} 0 0 1 ${w} ${r}V${h - r}A${w / 2} ${r} 0 0 1 0 ${h - r}z`,
      detail: `M0 ${r}A${w / 2} ${r} 0 0 0 ${w} ${r}`,
      inset: [0.05, 0.24, 0.05, 0.08],
    };
  },
  account: (w, h) => {
    const c = h * 0.26;
    const octagon = (d: number, e: number) =>
      `M${c + e} ${d}H${w - c - e}L${w - d} ${c + e}V${h - c - e}L${w - c - e} ${h - d}H${c + e}L${d} ${h - c - e}V${c + e}z`;
    return { outline: octagon(0, 0), detail: octagon(4, 2), inset: [0.09, 0.1, 0.09, 0.1] };
  },
  ai: (w, h) => ({
    outline: `M0 ${h / 2}A${w / 2} ${h / 2} 0 0 1 ${w} ${h / 2}A${w / 2} ${h / 2} 0 0 1 0 ${h / 2}z`,
    inset: [0.13, 0.12, 0.13, 0.12],
  }),
  devops: (w, h) => ({
    outline: `M0 0H${w}V${h}H0z`,
    detail: `M${w * 0.085} 0V${h}M${w * 0.915} 0V${h}`,
    inset: [0.1, 0.04, 0.1, 0.04],
  }),
  monitor: (w, h) => ({
    outline: `M0 ${h / 2}L${h * 0.32} 0H${w - h * 0.32}Q${w} 0 ${w} ${h / 2}T${w - h * 0.32} ${h}H${h * 0.32}z`,
    inset: [0.14, 0.06, 0.1, 0.06],
  }),
  messaging: (w, h) => ({
    outline: `M0 0H${w}V${h}H0z`,
    detail: `M0 0L${w / 2} ${h * 0.36}L${w} 0`,
    inset: [0.05, 0.34, 0.05, 0.03],
  }),
  docs: (w, h) => ({
    outline: `M0 0H${w}V${h * 0.84}Q${w * 0.75} ${h * 0.66} ${w / 2} ${h * 0.84}T0 ${h * 0.84}z`,
    inset: [0.05, 0.03, 0.05, 0.22],
  }),
  media: (w, h) => ({
    outline: `M0 ${h * 0.13}Q${w * 0.25} ${h * 0.3} ${w / 2} ${h * 0.13}T${w} ${h * 0.13}V${h * 0.87}Q${w * 0.75} ${h * 0.7} ${w / 2} ${h * 0.87}T0 ${h * 0.87}z`,
    inset: [0.05, 0.2, 0.05, 0.2],
  }),
  business: (w, h) => {
    const t = h * 0.17;
    const tab = (y: number) => `M7 ${y - t / 2}H14V${y + t / 2}H7`;
    const [a, b] = [h * 0.28, h * 0.72];
    return {
      outline: `M7 0H${w}V${h}H7V${b + t / 2}H0V${b - t / 2}H7V${a + t / 2}H0V${a - t / 2}H7z`,
      detail: tab(a) + tab(b),
      inset: [0.18, 0.04, 0.04, 0.04],
    };
  },
  // 表格：左侧与顶部各一条分隔线
  pointer: (w, h) => ({
    outline: `M0 0H${w}V${h}H0z`,
    detail: `M0 ${h * 0.17}H${w}M${w * 0.085} 0V${h}`,
    inset: [0.11, 0.2, 0.03, 0.03],
  }),
  // 吊牌：左侧收窄并带穿绳孔
  credential: (w, h) => {
    const r = h * 0.09;
    const x = h * 0.3;
    return {
      outline: `M${h * 0.32} 0H${w}V${h}H${h * 0.32}L0 ${h * 0.7}V${h * 0.3}z`,
      detail: `M${x - r} ${h / 2}a${r} ${r} 0 1 0 ${r * 2} 0a${r} ${r} 0 1 0 ${-r * 2} 0z`,
      inset: [0.2, 0.05, 0.04, 0.05],
    };
  },
  // 虚拟机：带标题栏的窗口，右下叠一层
  host: (w, h) => ({
    outline: `M0 0H${w - 5}V${h - 5}H0z`,
    detail: `M0 ${h * 0.17}H${w - 5}M5 ${h - 5}V${h}H${w}V5H${w - 5}`,
    inset: [0.04, 0.2, 0.08, 0.12],
  }),
  other: (w, h) => ({
    outline: `M6 0H${w - 6}Q${w} 0 ${w} 6V${h - 6}Q${w} ${h} ${w - 6} ${h}H6Q0 ${h} 0 ${h - 6}V6Q0 0 6 0z`,
    inset: [0.05, 0.05, 0.05, 0.05],
  }),
};
