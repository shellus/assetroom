export type AssetKind =
  | 'profile'
  | 'host'
  | 'project'
  | 'credential'
  | 'deploy'
  | 'skill'
  | 'file'
  | 'pointer';

export interface AssetRef {
  kind: string;
  slug: string;
}

export interface FileEntry {
  path: string;
  sha256: string;
  size: number;
  mode: number;
}

export interface InlineFile {
  path: string;
  content?: string;
  content_base64?: string;
  mode?: number;
}

export interface AssetSummary {
  kind: AssetKind;
  slug: string;
  title: string;
  summary: string;
  tags: string[];
  /** 仅部署在多台主机的项目返回 */
  hosts?: string[];
  file_count: number;
  total_bytes: number;
  revision: number;
  deleted_at?: number;
  /** 仅已归档项目返回 */
  archived_at?: number;
  updated_at: number;
  updated_by_actor?: string;
}

export interface Asset extends Omit<AssetSummary, 'file_count' | 'total_bytes' | 'archived_at'> {
  spec: Record<string, unknown>;
  files: FileEntry[];
  created_at: number;
  updated_by_env_id?: string;
}

/** 资产地图中的一项资产，spec 只含绘图需要的字段 */
export interface MapAsset {
  slug: string;
  title: string;
  summary: string;
  tags: string[];
  spec: Record<string, unknown>;
}

export interface AssetMapData {
  hosts: MapAsset[];
  projects: MapAsset[];
  pointers: MapAsset[];
  /** 不含任何保密内容 */
  credentials: MapAsset[];
  /** 手动拖动过的节点位置，键为 host/<标识> 或 forge/<域名> */
  positions: Record<string, { x: number; y: number }>;
}

export interface AssetRevision {
  revision: number;
  title: string;
  summary: string;
  tags: string[];
  spec: Record<string, unknown>;
  files: FileEntry[];
  deleted: boolean;
  change_note: string;
  actor: string;
  env_id?: string;
  created_at: number;
}

export interface Template {
  id: string;
  slug: string;
  name: string;
  description: string;
  match_all: boolean;
  project_scoped: boolean;
  include_tags: string[];
  exclude_tags: string[];
  is_builtin: boolean;
  created_at: number;
  updated_at: number;
}

export interface Environment {
  id: string;
  name: string;
  description: string;
  template_id: string;
  template_slug: string;
  template_name: string;
  permission: 'read_write' | 'read_only';
  scoped_projects: string[];
  include_assets: AssetRef[];
  exclude_assets: AssetRef[];
  token_prefix: string;
  expires_at?: number;
  revoked_at?: number;
  last_used_at?: number;
  exposed_credential_count: number;
  created_at: number;
  updated_at: number;
}

export interface ExposedCredential {
  slug: string;
  title: string;
  tags: string[];
  read_count: number;
  first_read_at: number;
  last_read_at: number;
  last_revision: number;
}

export interface AuditEntry {
  id: number;
  ts: number;
  actor_type: string;
  env_id?: string;
  env_name?: string;
  action: string;
  asset_kind?: string;
  asset_slug?: string;
  revision?: number;
  status: number;
  remote_ip?: string;
  detail?: string;
}

export interface AdminMeta {
  kinds: AssetKind[];
  total_assets: number;
  untagged_count: number;
  counts_by_kind: Record<string, number>;
  tags: Array<{ tag: string; count: number }>;
  projects: Array<{ slug: string; title: string }>;
}

export interface EnvironmentPreview {
  template_slug: string;
  template_name: string;
  effective_projects: string[];
  total_visible: number;
  counts_by_kind: Record<string, number>;
  visible_assets: AssetSummary[];
  related_sensitive_assets: AssetSummary[];
  readiness_warnings: string[];
}
