import { useCallback, useEffect, useState } from 'react';
import { Button, Pagination, Select, TextInput } from '@mantine/core';
import { RefreshCw, Search, X } from 'lucide-react';
import { adminApi } from '../api/client';
import type { AssetKind, AuditEntry, Environment } from '../api/types';
import { useUrlFilterState } from '../hooks/useUrlFilterState';
import { auditActionLabel } from '../utils/audit';
import { ALL_KINDS, formatRelative, formatTime, friendlyError, KIND_LABELS } from '../utils/format';

const PAGE_SIZE = 80;

export function AuditPage() {
  const { filters, setFilters, clearFilters, hasActiveFilters } = useUrlFilterState('assetroom.audit.v1', {
    defaults: {
      env_id: '',
      asset_kind: '',
      asset_slug: '',
      page: '1',
    },
    validate: {
      asset_kind: (v) => (ALL_KINDS.includes(v as AssetKind) ? v : null),
      page: (v) => {
        const n = Number.parseInt(v, 10);
        return Number.isFinite(n) && n >= 1 ? String(n) : null;
      },
    },
    resetOnFilterChange: { page: '1' },
  });

  const [slugDraft, setSlugDraft] = useState(filters.asset_slug);
  useEffect(() => {
    setSlugDraft(filters.asset_slug);
  }, [filters.asset_slug]);

  const [logs, setLogs] = useState<AuditEntry[]>([]);
  const [envs, setEnvs] = useState<Environment[]>([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');

  const pageNum = Math.max(1, Number.parseInt(filters.page, 10) || 1);

  const loadAudit = useCallback(async () => {
    setLoading(true);
    setError('');
    try {
      const [auditRes, envRes] = await Promise.all([
        adminApi.listAudit({
          env_id: filters.env_id || undefined,
          asset_kind: filters.asset_kind || undefined,
          asset_slug: filters.asset_slug || undefined,
          limit: PAGE_SIZE,
          offset: (pageNum - 1) * PAGE_SIZE,
        }),
        adminApi.listEnvironments(),
      ]);
      setLogs(auditRes.logs);
      setTotal(auditRes.total);
      setEnvs(envRes.environments);
    } catch (err) {
      setError(friendlyError(err, '加载失败'));
    } finally {
      setLoading(false);
    }
  }, [filters.env_id, filters.asset_kind, filters.asset_slug, pageNum]);

  useEffect(() => {
    void loadAudit();
  }, [loadAudit]);

  const applySlug = () => {
    const t = slugDraft.trim().toLowerCase();
    if (t !== filters.asset_slug) {
      setFilters({ asset_slug: t });
    }
  };

  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE));

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">访问记录</h1>
          <p className="page-subtitle">
            谁在什么时候看过或改过哪些资产，都记在这里。
          </p>
        </div>

        <Button variant="default" leftSection={<RefreshCw size={15} />} onClick={() => void loadAudit()}>
          刷新
        </Button>
      </div>

      {error && <div className="notice-bar error">{error}</div>}

      <div className="action-row">
        <Select
          aria-label="谁"
          searchable
          data={[
            { value: '', label: '所有环境和管理员' },
            ...envs.map((e) => ({ value: e.id, label: e.name })),
          ]}
          value={filters.env_id}
          onChange={(v) => setFilters({ env_id: v ?? '' })}
          style={{ width: 220 }}
        />

        <Select
          aria-label="资产类型"
          data={[
            { value: '', label: '全部类型' },
            ...ALL_KINDS.map((k) => ({ value: k, label: KIND_LABELS[k] })),
          ]}
          value={filters.asset_kind}
          onChange={(v) => setFilters({ asset_kind: v ?? '' })}
          style={{ width: 170 }}
        />

        <TextInput
          aria-label="资产标识"
          placeholder="输入完整的资产标识，按回车"
          leftSection={<Search size={15} />}
          value={slugDraft}
          onChange={(e) => setSlugDraft(e.currentTarget.value)}
          onBlur={applySlug}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault();
              applySlug();
            }
          }}
          style={{ flex: '1 1 220px', minWidth: 200 }}
        />

        {hasActiveFilters && (
          <Button variant="subtle" color="gray" leftSection={<X size={15} />} onClick={clearFilters}>
            清除筛选
          </Button>
        )}
      </div>

      <div className="panel">
        <div className="data-table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>时间</th>
                <th>谁</th>
                <th>做了什么</th>
                <th>结果</th>
                <th>来源</th>
              </tr>
            </thead>
            <tbody>
              {loading ? (
                <tr>
                  <td colSpan={5} className="panel-empty">
                    正在加载…
                  </td>
                </tr>
              ) : logs.length === 0 ? (
                <tr>
                  <td colSpan={5} className="panel-empty">
                    没有找到记录。
                  </td>
                </tr>
              ) : (
                logs.map((row) => (
                  <tr key={row.id}>
                    <td className="text-secondary" style={{ whiteSpace: 'nowrap' }} title={formatTime(row.ts)}>
                      {formatRelative(row.ts)}
                    </td>
                    <td>
                      {row.actor_type === 'admin' ? (
                        <span className="pill accent">管理员</span>
                      ) : row.env_name ? (
                        <span>{row.env_name}</span>
                      ) : (
                        <span className="text-muted">未登录</span>
                      )}
                    </td>
                    <td title={row.action}>
                      {auditActionLabel(row.action)}
                      {row.asset_kind && row.asset_slug && (
                        <span className="text-muted">
                          {' '}
                          {KIND_LABELS[row.asset_kind as AssetKind] ?? row.asset_kind}{' '}
                          <span className="mono">{row.asset_slug}</span>
                          {row.revision ? `，第 ${row.revision} 版` : ''}
                        </span>
                      )}
                    </td>
                    <td>
                      <span className={row.status < 400 ? 'pill ok' : 'pill danger'} title={`状态码 ${row.status}`}>
                        {row.status < 400 ? '成功' : '未成功'}
                      </span>
                    </td>
                    <td className="text-muted">
                      <span className="mono">{row.remote_ip || '—'}</span>
                      {row.detail ? ` · ${row.detail}` : ''}
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>

        <div className="table-pagination-bar">
          <span className="text-muted tabular-nums">
            共 {total} 条{totalPages > 1 && `，第 ${pageNum} / ${totalPages} 页`}
          </span>
          {totalPages > 1 && (
            <Pagination
              total={totalPages}
              value={pageNum}
              onChange={(p) => setFilters({ page: String(p) }, { skipReset: true })}
            />
          )}
        </div>
      </div>
    </div>
  );
}
