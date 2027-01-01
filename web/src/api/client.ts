import type {
  AdminMeta,
  Asset,
  AssetMapData,
  AssetRef,
  AssetRevision,
  AssetSummary,
  AuditEntry,
  Environment,
  EnvironmentPreview,
  ExposedCredential,
  InlineFile,
  Template,
} from './types';

export class ApiError extends Error {
  status: number;
  code: string;
  currentRevision?: number;

  constructor(message: string, status: number, code = '', currentRevision?: number) {
    super(message);
    this.status = status;
    this.code = code;
    this.currentRevision = currentRevision;
  }
}

async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  const method = (init.method || 'GET').toUpperCase();
  const headers = new Headers(init.headers || {});
  if (method !== 'GET' && method !== 'HEAD') {
    headers.set('Origin', window.location.origin);
    if (init.body && typeof init.body === 'string' && !headers.has('Content-Type')) {
      headers.set('Content-Type', 'application/json');
    }
  }
  const resp = await fetch(path, {
    ...init,
    method,
    headers,
    credentials: 'same-origin',
  });
  if (resp.status === 204) {
    return undefined as T;
  }
  const text = await resp.text();
  let data: Record<string, unknown> = {};
  if (text) {
    try {
      data = JSON.parse(text) as Record<string, unknown>;
    } catch {
      if (!resp.ok) {
        throw new ApiError(text || `HTTP ${resp.status}`, resp.status);
      }
    }
  }
  if (!resp.ok) {
    const code = typeof data.code === 'string' ? data.code : '';
    const msg = typeof data.message === 'string' ? data.message : `请求失败 (HTTP ${resp.status})`;
    const curRev = typeof data.current_revision === 'number' ? data.current_revision : undefined;
    throw new ApiError(msg, resp.status, code, curRev);
  }
  return data as unknown as T;
}

/** 在浏览器端将选择的单个或多个普通文件按 POSIX USTAR + gzip 打包为 .tar.gz */
export async function buildTarGzFromBrowserFiles(files: File[]): Promise<Blob> {
  const encoder = new TextEncoder();
  const chunks: BlobPart[] = [];

  const writeAscii = (buf: Uint8Array, offset: number, len: number, val: string) => {
    const bytes = encoder.encode(val);
    buf.set(bytes.subarray(0, len), offset);
  };
  const writeOctal = (buf: Uint8Array, offset: number, len: number, num: number) => {
    const oct = num.toString(8).padStart(len - 1, '0');
    writeAscii(buf, offset, len - 1, oct);
    buf[offset + len - 1] = 0;
  };

  for (const file of files) {
    const relRaw = ((file as File & { webkitRelativePath?: string }).webkitRelativePath || file.name).replace(/\\/g, '/');
    const rel = relRaw.replace(/^\/+/, '');
    const content = new Uint8Array(await file.arrayBuffer());
    const header = new Uint8Array(512);

    let namePart = rel;
    let prefixPart = '';
    if (encoder.encode(rel).length > 100) {
      const idx = rel.lastIndexOf('/');
      if (idx > 0) {
        prefixPart = rel.slice(0, idx);
        namePart = rel.slice(idx + 1);
      }
    }
    writeAscii(header, 0, 100, namePart);
    writeOctal(header, 100, 8, 0o644);
    writeOctal(header, 108, 8, 0);
    writeOctal(header, 116, 8, 0);
    writeOctal(header, 124, 12, content.byteLength);
    writeOctal(header, 136, 12, Math.floor((file.lastModified || Date.now()) / 1000));
    header.fill(0x20, 148, 156); // checksum placeholder spaces
    header[156] = 0x30; // '0' regular file
    writeAscii(header, 257, 6, 'ustar\0');
    writeAscii(header, 263, 2, '00');
    if (prefixPart) {
      writeAscii(header, 345, 155, prefixPart);
    }
    let sum = 0;
    for (let i = 0; i < 512; i++) sum += header[i];
    const chk = sum.toString(8).padStart(6, '0');
    writeAscii(header, 148, 6, chk);
    header[154] = 0;
    header[155] = 0x20;

    chunks.push(header);
    chunks.push(content);
    const pad = (512 - (content.byteLength % 512)) % 512;
    if (pad > 0) {
      chunks.push(new Uint8Array(pad));
    }
  }
  chunks.push(new Uint8Array(1024)); // EOF two zero blocks

  const tarBlob = new Blob(chunks, { type: 'application/x-tar' });
  const compressedStream = tarBlob.stream().pipeThrough(new CompressionStream('gzip'));
  return await new Response(compressedStream).blob();
}

export const adminApi = {
  getSession: () =>
    request<{ authenticated: boolean; limits?: { max_file_bytes: number; max_archive_bytes: number } }>(
      '/api/v1/admin/session',
    ),

  login: (password: string) =>
    request<{ authenticated: boolean }>('/api/v1/admin/session', {
      method: 'POST',
      body: JSON.stringify({ password }),
    }),

  logout: () => request<void>('/api/v1/admin/session', { method: 'DELETE' }),

  changePassword: (currentPassword: string, newPassword: string) =>
    request<{ updated: boolean }>('/api/v1/admin/password', {
      method: 'PUT',
      body: JSON.stringify({ current_password: currentPassword, new_password: newPassword }),
    }),

  getMeta: () => request<AdminMeta>('/api/v1/admin/meta'),

  listAssets: (params: {
    kind?: string;
    tag?: string;
    untagged?: boolean;
    include_deleted?: boolean;
    /** 只返回已归档项目；默认不含归档项目 */
    archived?: boolean;
    q?: string;
    limit?: number;
    offset?: number;
  }) => {
    const sp = new URLSearchParams();
    if (params.kind) sp.set('kind', params.kind);
    if (params.tag) sp.set('tag', params.tag);
    if (params.untagged) sp.set('untagged', '1');
    if (params.include_deleted) sp.set('include_deleted', '1');
    if (params.archived) sp.set('archived', '1');
    if (params.q) sp.set('q', params.q);
    if (params.limit) sp.set('limit', String(params.limit));
    if (params.offset) sp.set('offset', String(params.offset));
    const qs = sp.toString();
    return request<{ total: number; limit: number; offset: number; assets: AssetSummary[] }>(
      `/api/v1/admin/assets${qs ? `?${qs}` : ''}`,
    );
  },

  getAsset: (kind: string, slug: string) =>
    request<Asset>(`/api/v1/admin/assets/${encodeURIComponent(kind)}/${encodeURIComponent(slug)}`),

  putAsset: (
    kind: string,
    slug: string,
    payload: {
      base_revision: number;
      title: string;
      summary?: string;
      tags: string[];
      spec: Record<string, unknown>;
      inline_files?: InlineFile[];
      change_note?: string;
    },
  ) =>
    request<Asset>(`/api/v1/admin/assets/${encodeURIComponent(kind)}/${encodeURIComponent(slug)}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),

  deleteAsset: (kind: string, slug: string, baseRevision: number, note = '') =>
    request<{ deleted: boolean; revision: number }>(
      `/api/v1/admin/assets/${encodeURIComponent(kind)}/${encodeURIComponent(slug)}?base_revision=${baseRevision}&note=${encodeURIComponent(note)}`,
      { method: 'DELETE' },
    ),

  uploadArchive: (
    kind: string,
    slug: string,
    archiveBlob: Blob,
    params: { base_revision: number; title?: string; summary?: string; tags?: string[]; note?: string },
  ) => {
    const sp = new URLSearchParams();
    sp.set('base_revision', String(params.base_revision));
    if (params.title) sp.set('title', params.title);
    if (params.summary !== undefined) sp.set('summary', params.summary);
    if (params.tags && params.tags.length > 0) sp.set('tags', params.tags.join(','));
    if (params.note) sp.set('note', params.note);
    return request<Asset>(
      `/api/v1/admin/assets/${encodeURIComponent(kind)}/${encodeURIComponent(slug)}/archive.tar.gz?${sp.toString()}`,
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/gzip' },
        body: archiveBlob,
      },
    );
  },

  listRevisions: (kind: string, slug: string) =>
    request<{ revisions: AssetRevision[] }>(
      `/api/v1/admin/assets/${encodeURIComponent(kind)}/${encodeURIComponent(slug)}/revisions`,
    ),

  undeleteAsset: (kind: string, slug: string, baseRevision: number) =>
    request<Asset>(`/api/v1/admin/assets/${encodeURIComponent(kind)}/${encodeURIComponent(slug)}/undelete`, {
      method: 'POST',
      body: JSON.stringify({ base_revision: baseRevision }),
    }),

  rollbackAsset: (kind: string, slug: string, targetRevision: number, note = '') =>
    request<Asset>(`/api/v1/admin/assets/${encodeURIComponent(kind)}/${encodeURIComponent(slug)}/rollback`, {
      method: 'POST',
      body: JSON.stringify({ target_revision: targetRevision, change_note: note }),
    }),

  batchTags: (assets: AssetRef[], addTags: string[], removeTags: string[]) =>
    request<{ updated_count: number }>('/api/v1/admin/assets/batch-tags', {
      method: 'POST',
      body: JSON.stringify({ assets, add_tags: addTags, remove_tags: removeTags }),
    }),

  getMap: () => request<AssetMapData>('/api/v1/admin/map'),

  saveMapPositions: (positions: AssetMapData['positions']) =>
    request<void>('/api/v1/admin/map/positions', { method: 'PUT', body: JSON.stringify({ positions }) }),

  resetMapPositions: () => request<void>('/api/v1/admin/map/positions', { method: 'DELETE' }),

  listTemplates: () => request<{ templates: Template[] }>('/api/v1/admin/templates'),

  createTemplate: (payload: Omit<Template, 'id' | 'is_builtin' | 'created_at' | 'updated_at'>) =>
    request<Template>('/api/v1/admin/templates', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  updateTemplate: (id: string, payload: Omit<Template, 'id' | 'is_builtin' | 'created_at' | 'updated_at'>) =>
    request<Template>(`/api/v1/admin/templates/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),

  deleteTemplate: (id: string) =>
    request<void>(`/api/v1/admin/templates/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  listEnvironments: () => request<{ environments: Environment[] }>('/api/v1/admin/environments'),

  previewEnvironment: (payload: {
    name?: string;
    template_id: string;
    permission: 'read_write' | 'read_only';
    scoped_projects: string[];
    include_assets: AssetRef[];
    exclude_assets: AssetRef[];
  }) =>
    request<EnvironmentPreview>('/api/v1/admin/environments/preview', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  getEnvironment: (id: string) =>
    request<Environment>(`/api/v1/admin/environments/${encodeURIComponent(id)}`),

  createEnvironment: (payload: {
    name: string;
    description: string;
    template_id: string;
    permission: 'read_write' | 'read_only';
    scoped_projects: string[];
    include_assets: AssetRef[];
    exclude_assets: AssetRef[];
    expires_at: number | null;
  }) =>
    request<{ environment: Environment; token: string; onboarding_prompt: string }>('/api/v1/admin/environments', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  updateEnvironment: (
    id: string,
    payload: {
      name: string;
      description: string;
      template_id: string;
      permission: 'read_write' | 'read_only';
      scoped_projects: string[];
      include_assets: AssetRef[];
      exclude_assets: AssetRef[];
      expires_at: number | null;
    },
  ) =>
    request<Environment>(`/api/v1/admin/environments/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),

  rotateEnvironmentToken: (id: string) =>
    request<{ environment: Environment; token: string; onboarding_prompt: string }>(
      `/api/v1/admin/environments/${encodeURIComponent(id)}/rotate-token`,
      { method: 'POST' },
    ),

  revokeEnvironment: (id: string) =>
    request<Environment>(`/api/v1/admin/environments/${encodeURIComponent(id)}/revoke`, {
      method: 'POST' },
    ),

  listExposedCredentials: (id: string) =>
    request<{ credentials: ExposedCredential[] }>(
      `/api/v1/admin/environments/${encodeURIComponent(id)}/exposed-credentials`,
    ),

  listAudit: (params: {
    env_id?: string;
    asset_kind?: string;
    asset_slug?: string;
    action?: string;
    limit?: number;
    offset?: number;
  }) => {
    const sp = new URLSearchParams();
    if (params.env_id) sp.set('env_id', params.env_id);
    if (params.asset_kind) sp.set('asset_kind', params.asset_kind);
    if (params.asset_slug) sp.set('asset_slug', params.asset_slug);
    if (params.action) sp.set('action', params.action);
    if (params.limit) sp.set('limit', String(params.limit));
    if (params.offset) sp.set('offset', String(params.offset));
    const qs = sp.toString();
    return request<{ total: number; limit: number; offset: number; logs: AuditEntry[] }>(
      `/api/v1/admin/audit${qs ? `?${qs}` : ''}`,
    );
  },
};
