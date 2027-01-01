import type { AssetKind } from '../api/types';
import { LANGUAGES, MACHINES, PURPOSES } from '../map/vocab';

export interface SpecField {
  key: string;
  label: string;
  /** 只读概览里使用的短名称 */
  shortLabel?: string;
  placeholder?: string;
  multiline?: boolean;
  /** 保密内容，输入框默认遮挡 */
  secret?: boolean;
  /** 仅当内容里已有该字段时才显示 */
  onlyIfPresent?: boolean;
  /** 固定选项：取值到显示名称 */
  options?: Record<string, string>;
}

// “未分类”“未填”以不填写表示，不作为选项
const { other: _other, ...PURPOSE_OPTIONS } = PURPOSES;
const { none: _none, ...LANGUAGE_OPTIONS } = LANGUAGES;

export const fieldText = (field: SpecField, value: string) => field.options?.[value] ?? value;

export const SPEC_FIELDS: Record<AssetKind, SpecField[]> = {
  project: [
    { key: 'description', label: '这个项目是做什么的', multiline: true },
    { key: 'purpose', label: '用途', options: PURPOSE_OPTIONS },
    { key: 'language', label: '主要语言', options: LANGUAGE_OPTIONS },
    { key: 'repository', label: '代码仓库地址', shortLabel: '代码仓库', placeholder: 'git@example.com:owner/demo-service.git' },
    { key: 'host', label: '运行在哪台主机', shortLabel: '主机', placeholder: '主机标识，例如 prod-node-1' },
    { key: 'deploy', label: '部署目录', placeholder: '/data/compose/demo-service' },
    { key: 'runbook_md', label: '开工说明', placeholder: '如何安装、运行和测试（支持 Markdown）', multiline: true },
  ],
  host: [
    { key: 'description', label: '这台主机用来做什么', multiline: true },
    { key: 'kind', label: '机器类型', options: MACHINES },
    { key: 'platform', label: '系统', placeholder: '例如 linux' },
    { key: 'parent_host', label: '所属主机或平台', shortLabel: '所属', placeholder: '虚拟机填宿主机标识，云主机填云平台标识' },
    { key: 'hardware', label: '配置', placeholder: '例如 4 核 4 GB' },
    { key: 'runbook_md', label: '维护说明', placeholder: '端口、服务和配置细节（支持 Markdown）', multiline: true },
  ],
  credential: [
    { key: 'token', label: '令牌', secret: true, onlyIfPresent: true },
    { key: 'target_host', label: '用于访问哪个平台或主机', shortLabel: '用于访问', placeholder: '主机标识' },
    { key: 'usage_md', label: '使用说明', placeholder: '什么时候用、怎么用', multiline: true },
  ],
  deploy: [
    { key: 'project_slug', label: '所属项目', placeholder: '项目标识，例如 demo-service' },
    { key: 'target_host', label: '部署到哪台主机', shortLabel: '主机', placeholder: '主机标识，例如 prod-node-1' },
    { key: 'deploy_path', label: '部署目录', placeholder: '/data/compose/demo-service' },
    { key: 'notes_md', label: '备注', multiline: true },
  ],
  skill: [{ key: 'description', label: '什么时候使用', multiline: true }],
  file: [{ key: 'notes_md', label: '备注', placeholder: '这个文件的用途', multiline: true }],
  pointer: [
    { key: 'uri', label: '存放位置', placeholder: 'rclone://backup-remote/path/to/archive' },
    { key: 'host', label: '所在主机或平台', shortLabel: '所在', placeholder: '主机标识' },
    { key: 'storage_type', label: '存储方式', placeholder: '例如 restic' },
    { key: 'restore_md', label: '如何恢复', multiline: true },
  ],
  profile: [{ key: 'conventions_md', label: '约定内容', placeholder: '支持 Markdown', multiline: true }],
};

/** 读取对象数组字段（如多主机部署、仓库清单），非对象元素忽略 */
export function readRecords(spec: Record<string, unknown>, key: string): Record<string, unknown>[] {
  const v = spec[key];
  if (!Array.isArray(v)) return [];
  return v.filter((x): x is Record<string, unknown> => x !== null && typeof x === 'object' && !Array.isArray(x));
}

export interface ProjectArchive {
  archived_at: number;
  reason: string;
  location?: string;
  restore?: string;
}

export function readArchive(spec: Record<string, unknown>): ProjectArchive | null {
  const v = spec.archive;
  return v !== null && typeof v === 'object' && !Array.isArray(v) ? (v as ProjectArchive) : null;
}

/** 写入归档信息（空的可选项不保存），传 null 则恢复为在用 */
export function withArchive(spec: Record<string, unknown>, archive: ProjectArchive | null): Record<string, unknown> {
  const next = { ...spec };
  delete next.archive;
  if (!archive) return next;
  const { archived_at, reason, location, restore } = archive;
  next.archive = {
    archived_at,
    reason: reason.trim(),
    ...(location?.trim() ? { location: location.trim() } : {}),
    ...(restore?.trim() ? { restore: restore.trim() } : {}),
  };
  return next;
}

/** 新建时只写入结构必需的字段，不带示例值，避免示例内容被误存 */
export function initialSpec(kind: AssetKind): Record<string, unknown> {
  if (kind === 'credential') return { credential_type: 'env', env: {} };
  if (kind === 'skill') return { entry: 'SKILL.md' };
  return {};
}

export function specToText(spec: Record<string, unknown> | undefined): string {
  return JSON.stringify(spec ?? {}, null, 2);
}

export function parseSpec(text: string): Record<string, unknown> | null {
  if (!text.trim()) return {};
  try {
    const v: unknown = JSON.parse(text);
    return v !== null && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : null;
  } catch {
    return null;
  }
}

export function requireSpec(text: string): Record<string, unknown> {
  const spec = parseSpec(text);
  if (!spec) throw new Error('“高级：原始数据”不是有效的 JSON 对象，请检查后再保存。');
  return spec;
}

/** 修改单个文本字段；原本没有且仍为空的字段不写入 */
export function setSpecField(spec: Record<string, unknown>, key: string, value: string): Record<string, unknown> {
  const next = { ...spec };
  if (value === '') delete next[key];
  else next[key] = value;
  return next;
}

/** 只有全部为文本的键值对才能用表单编辑，否则返回 null 交给原始数据处理 */
export function readEnvMap(spec: Record<string, unknown>): Record<string, string> | null {
  const env = spec.env ?? {};
  if (typeof env !== 'object' || env === null || Array.isArray(env)) return null;
  const entries = Object.entries(env as Record<string, unknown>);
  return entries.every(([, v]) => typeof v === 'string') ? (env as Record<string, string>) : null;
}

export function editableFields(kind: AssetKind, spec: Record<string, unknown>): SpecField[] {
  return (SPEC_FIELDS[kind] ?? []).filter((f) => {
    const v = spec[f.key];
    if (v === undefined) return !f.onlyIfPresent;
    // 单行保密输入框会丢掉换行，多行密钥只允许在原始数据里改
    return typeof v === 'string' && !(f.secret && v.includes('\n'));
  });
}

/** 表单没有覆盖、只能在原始数据里看到的字段 */
export function hiddenKeys(kind: AssetKind, spec: Record<string, unknown>): string[] {
  const shown = new Set(editableFields(kind, spec).map((f) => f.key));
  if (kind === 'credential' && readEnvMap(spec)) shown.add('env');
  const structural = new Set(Object.keys(initialSpec(kind)).filter((k) => k !== 'env'));
  return Object.keys(spec).filter((k) => !shown.has(k) && !structural.has(k));
}
