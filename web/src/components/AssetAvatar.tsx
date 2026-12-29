import type { AssetKind } from '../api/types';
import { KindIcon } from './KindIcon';

const HUES = 8;

function hueOf(slug: string): number {
  let h = 0;
  for (const ch of slug) h = (h * 31 + ch.charCodeAt(0)) >>> 0;
  return h % HUES;
}

/** 英文名取前两个字母，中文名取第一个字 */
export function avatarText(title: string): string {
  const latin = title.match(/^[\s\W]*([A-Za-z0-9]{1,2})/);
  if (latin) return latin[1].charAt(0).toUpperCase() + latin[1].slice(1).toLowerCase();
  return Array.from(title.trim())[0] ?? '?';
}

interface AssetAvatarProps {
  kind: AssetKind;
  slug: string;
  title: string;
  size?: 'md' | 'lg';
}

/** 项目用固定颜色的首字母色块区分彼此；其他类型用类型图标 */
export function AssetAvatar({ kind, slug, title, size = 'md' }: AssetAvatarProps) {
  if (kind !== 'project') {
    return (
      <span className={`avatar-kind ${size}`}>
        <KindIcon kind={kind} />
      </span>
    );
  }
  return (
    <span className={`avatar ${size} hue-${hueOf(slug)}`} aria-hidden="true">
      {avatarText(title)}
    </span>
  );
}
