import { ApiError } from '../api/client';
import type { AssetKind } from '../api/types';

export const KIND_LABELS: Record<AssetKind, string> = {
  project: '项目',
  host: '主机',
  credential: '凭据',
  deploy: '部署包',
  skill: 'Skill',
  file: '小文件',
  pointer: '资产指针',
  profile: '通用规范',
};

/** 新建资产时用一句话说明每种类型适合放什么 */
export const KIND_HINTS: Record<AssetKind, string> = {
  project: '一个项目的用途、代码仓库和开工说明',
  host: '一台服务器或电脑的基本情况',
  credential: '密码、令牌、密钥等需要保密的内容',
  deploy: '项目上线时用到的配置文件',
  skill: '教 Agent 完成某类工作的说明书',
  file: '单个小文件（不超过 20 MiB）',
  pointer: '放在别处的大文件或备份，只记录存放位置',
  profile: '所有项目都要遵守的习惯和约定',
};

export const ALL_KINDS: AssetKind[] = [
  'project',
  'host',
  'credential',
  'deploy',
  'skill',
  'file',
  'pointer',
  'profile',
];

export function formatTime(ms?: number | null): string {
  if (!ms || ms <= 0) return '—';
  const d = new Date(ms);
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

export function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 B';
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MiB`;
}

export function tagPillClass(tag: string): string {
  const t = tag.toLowerCase();
  if (t === 'sensitive') return 'pill danger';
  if (t === 'company') return 'pill company';
  if (t === 'personal') return 'pill accent';
  if (t === 'common') return 'pill ok';
  return 'pill';
}

const TAG_LABELS: Record<string, string> = {
  personal: '个人',
  company: '公司',
  common: '通用',
  sensitive: '敏感',
};

export const TAG_INPUT_HINT = '常用：personal 个人、company 公司、common 通用、sensitive 敏感（单项目环境默认看不到）';

export function tagLabel(tag: string): string {
  if (TAG_LABELS[tag]) return TAG_LABELS[tag];
  if (tag.startsWith('project:')) return `项目 ${tag.slice('project:'.length)}`;
  return tag;
}

/** 近期时间用相对说法，超过 30 天显示日期；完整时间由调用方放进 title */
export function formatRelative(ms?: number | null, now = Date.now()): string {
  if (!ms || ms <= 0) return '从未';
  const diff = now - ms;
  if (diff < 60_000) return '刚刚';
  const minutes = Math.floor(diff / 60_000);
  if (minutes < 60) return `${minutes} 分钟前`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return `${hours} 小时前`;
  const days = Math.floor(hours / 24);
  if (days <= 30) return `${days} 天前`;
  return formatTime(ms).slice(0, 10);
}

export function formatExpiry(ms?: number | null, now = Date.now()): string {
  if (!ms) return '长期有效';
  const diff = ms - now;
  if (diff <= 0) return '已过期';
  const hours = Math.ceil(diff / 3_600_000);
  if (hours <= 48) return `${hours} 小时后到期`;
  return `${Math.ceil(hours / 24)} 天后到期`;
}

/** 把常见接口错误换成能直接照做的提示，其余保留服务端原文 */
export function friendlyError(err: unknown, fallback: string): string {
  if (err instanceof ApiError) {
    if (err.code === 'revision_conflict') {
      return '这项内容刚刚在别处被更新过。请先复制你的修改，刷新页面后再保存。';
    }
    if (err.code === 'already_exists') return '这个标识已经被使用，请换一个。';
    if (err.code === 'payload_too_large') return '文件太大了。大文件请存到别处，再用“资产指针”记录位置。';
  }
  return err instanceof Error ? err.message : fallback;
}
