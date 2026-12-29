import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Modal, Select, Stepper, TextInput } from '@mantine/core';
import { Link } from 'react-router-dom';
import { MonitorSmartphone, Plus, RefreshCw, Search, X } from 'lucide-react';
import { adminApi } from '../api/client';
import type { AdminMeta, Environment, Template } from '../api/types';
import { AccessFields, type AccessValue } from '../components/AccessFields';
import { EnvironmentPreviewPanel } from '../components/EnvironmentPreviewPanel';
import { IssuedTokenModal, type IssuedToken } from '../components/IssuedTokenModal';
import { useUrlFilterState } from '../hooks/useUrlFilterState';
import { parseAssetRefList } from '../utils/assetRef';
import { formatExpiry, formatRelative, formatTime, friendlyError } from '../utils/format';

interface EnvironmentsPageProps {
  meta: AdminMeta | null;
}

export function envStatusInfo(env: Environment): { key: 'active' | 'revoked' | 'expired'; label: string; cls: string } {
  if (env.revoked_at) {
    return { key: 'revoked', label: '已停用', cls: 'pill danger' };
  }
  if (env.expires_at && env.expires_at <= Date.now()) {
    return { key: 'expired', label: '已过期', cls: 'pill warn' };
  }
  return { key: 'active', label: '使用中', cls: 'pill ok' };
}

const EMPTY_ACCESS: AccessValue = {
  templateId: 'personal-dev',
  permission: 'read_write',
  scopedProjects: [],
  includeRefs: [],
  excludeRefs: [],
};

const LAST_STEP = 2;

export function EnvironmentsPage({ meta }: EnvironmentsPageProps) {
  const { filters, setFilters, clearFilters, hasActiveFilters } = useUrlFilterState('assetroom.envs.v1', {
    defaults: {
      status: '',
      template: '',
      q: '',
    },
    validate: {
      status: (v) => (['active', 'revoked', 'expired'].includes(v) ? v : null),
    },
  });

  const [qDraft, setQDraft] = useState(filters.q);
  useEffect(() => {
    setQDraft(filters.q);
  }, [filters.q]);

  const [envs, setEnvs] = useState<Environment[]>([]);
  const [templates, setTemplates] = useState<Template[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');

  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState('');
  const [desc, setDesc] = useState('');
  const [step, setStep] = useState(0);
  const [access, setAccess] = useState<AccessValue>(EMPTY_ACCESS);
  const [ttlHours, setTtlHours] = useState('0');
  const [creating, setCreating] = useState(false);
  const [createErr, setCreateErr] = useState('');

  const [issued, setIssued] = useState<IssuedToken | null>(null);

  const loadAll = useCallback(async () => {
    setLoading(true);
    setError('');
    try {
      const [envRes, tmplRes] = await Promise.all([
        adminApi.listEnvironments(),
        adminApi.listTemplates(),
      ]);
      setEnvs(envRes.environments);
      setTemplates(tmplRes.templates);
    } catch (err) {
      setError(friendlyError(err, '环境列表加载失败'));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const applyKeyword = () => {
    const t = qDraft.trim();
    if (t !== filters.q) {
      setFilters({ q: t });
    }
  };

  const filteredEnvs = useMemo(() => {
    const kw = filters.q.toLowerCase();
    return envs.filter((e) => {
      const st = envStatusInfo(e);
      if (filters.status && st.key !== filters.status) return false;
      if (filters.template && e.template_slug !== filters.template) return false;
      if (
        kw &&
        !e.name.toLowerCase().includes(kw) &&
        !e.description.toLowerCase().includes(kw) &&
        !e.scoped_projects.some((p) => p.toLowerCase().includes(kw))
      ) {
        return false;
      }
      return true;
    });
  }, [envs, filters.status, filters.template, filters.q]);

  const handleOpenCreate = () => {
    setName('');
    setDesc('');
    setStep(0);
    setAccess({ ...EMPTY_ACCESS, templateId: templates[1]?.id || EMPTY_ACCESS.templateId });
    setTtlHours('168');
    setCreateErr('');
    setCreateOpen(true);
  };

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault();
    // 前两步按回车或点“下一步”只前进，不提交
    if (step < LAST_STEP) {
      setStep(step + 1);
      return;
    }
    setCreating(true);
    setCreateErr('');
    try {
      const hours = Number.parseInt(ttlHours, 10) || 0;
      const expiresAt = hours > 0 ? Date.now() + hours * 3600 * 1000 : null;
      const res = await adminApi.createEnvironment({
        name: name.trim(),
        description: desc.trim(),
        template_id: access.templateId,
        permission: access.permission,
        scoped_projects: access.scopedProjects,
        include_assets: parseAssetRefList(access.includeRefs),
        exclude_assets: parseAssetRefList(access.excludeRefs),
        expires_at: expiresAt,
      });
      setCreateOpen(false);
      await loadAll();
      setIssued({
        envName: res.environment.name,
        token: res.token,
        prompt: res.onboarding_prompt,
      });
    } catch (err) {
      setCreateErr(friendlyError(err, '添加失败'));
    } finally {
      setCreating(false);
    }
  };

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">环境</h1>
          <p className="page-subtitle">每个环境是一处运行 Agent 的地方。给它一个授权码，它就能读取你允许的资产。</p>
        </div>

        <div className="action-row">
          <Button variant="default" leftSection={<RefreshCw size={15} />} onClick={() => void loadAll()}>
            刷新
          </Button>
          <Button leftSection={<Plus size={16} />} onClick={handleOpenCreate}>
            添加环境
          </Button>
        </div>
      </div>

      {error && <div className="notice-bar error">{error}</div>}

      <div className="action-row">
        <TextInput
          aria-label="搜索环境"
          placeholder="搜索名称、备注或项目，按回车"
          leftSection={<Search size={15} />}
          value={qDraft}
          onChange={(e) => setQDraft(e.currentTarget.value)}
          onBlur={applyKeyword}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault();
              applyKeyword();
            }
          }}
          style={{ flex: '1 1 260px' }}
        />
        <Select
          aria-label="状态"
          data={[
            { value: '', label: '全部状态' },
            { value: 'active', label: '使用中' },
            { value: 'expired', label: '已过期' },
            { value: 'revoked', label: '已停用' },
          ]}
          value={filters.status}
          onChange={(v) => setFilters({ status: v ?? '' })}
          style={{ width: 140 }}
        />
        <Select
          aria-label="授权模板"
          data={[{ value: '', label: '全部范围' }, ...templates.map((t) => ({ value: t.slug, label: t.name }))]}
          value={filters.template}
          onChange={(v) => setFilters({ template: v ?? '' })}
          style={{ width: 160 }}
        />
        {hasActiveFilters && (
          <Button variant="subtle" color="gray" leftSection={<X size={15} />} onClick={clearFilters}>
            清除筛选
          </Button>
        )}
      </div>

      <div className="panel">
        {loading && envs.length === 0 ? (
          <div className="panel-empty">正在加载…</div>
        ) : filteredEnvs.length === 0 ? (
          <div className="panel-empty">
            {hasActiveFilters ? '没有找到符合条件的环境。' : '还没有环境，点击右上角“添加环境”开始。'}
          </div>
        ) : (
          <ul className="item-list" aria-busy={loading} style={{ opacity: loading ? 0.6 : 1 }}>
            {filteredEnvs.map((env) => {
              const st = envStatusInfo(env);
              return (
                <li key={env.id} className="item-row">
                  <Link
                    to={`/environments/${encodeURIComponent(env.id)}`}
                    state={{ fromEnvsList: true }}
                    className="item-link"
                  >
                    <span className="kind-icon" aria-hidden="true">
                      <MonitorSmartphone size={18} />
                    </span>
                    <span className="item-main">
                      <span className="item-title">
                        <span>{env.name}</span>
                        <span className={st.cls}>{st.label}</span>
                        {env.permission === 'read_only' && <span className="pill">只能查看</span>}
                      </span>
                      <span className="item-summary" style={{ display: 'block' }}>
                        {[
                          `范围：${env.template_name}`,
                          env.scoped_projects.length > 0 && `项目 ${env.scoped_projects.join('、')}`,
                          env.exposed_credential_count > 0 && `读过 ${env.exposed_credential_count} 个凭据`,
                          env.description,
                        ]
                          .filter(Boolean)
                          .join(' · ')}
                      </span>
                    </span>
                    <span className="item-meta">
                      <span style={{ display: 'block' }} title={formatTime(env.last_used_at)}>
                        {env.last_used_at ? `${formatRelative(env.last_used_at)}使用` : '还没用过'}
                      </span>
                      {st.key === 'active' && (
                        <span style={{ display: 'block' }} title={env.expires_at ? formatTime(env.expires_at) : undefined}>
                          {formatExpiry(env.expires_at)}
                        </span>
                      )}
                    </span>
                  </Link>
                </li>
              );
            })}
          </ul>
        )}
      </div>

      <Modal
        opened={createOpen}
        onClose={() => setCreateOpen(false)}
        closeOnClickOutside={false}
        title="添加环境"
        size="lg"
      >
        <form onSubmit={handleCreate} style={{ display: 'flex', flexDirection: 'column', gap: '18px' }}>
          <Stepper active={step} onStepClick={setStep} allowNextStepsSelect={false} size="xs">
            <Stepper.Step label="起个名字" />
            <Stepper.Step label="选择范围" />
            <Stepper.Step label="确认" />
          </Stepper>

          {createErr && <div className="notice-bar error">{createErr}</div>}

          {step === 0 && (
            <>
              <TextInput
                label="环境名称"
                description="写清楚在哪里用，方便以后辨认"
                placeholder="例如：Claude 云端"
                required
                data-autofocus
                value={name}
                onChange={(e) => setName(e.currentTarget.value)}
              />
              <TextInput
                label="备注"
                placeholder="可选"
                value={desc}
                onChange={(e) => setDesc(e.currentTarget.value)}
              />
            </>
          )}

          {step === 1 && (
            <AccessFields
              meta={meta}
              templates={templates}
              value={access}
              onChange={(patch) => setAccess((prev) => ({ ...prev, ...patch }))}
            />
          )}

          {step === LAST_STEP && (
            <>
              <Select
                label="授权码用多久"
                description="到期后自动失效，也可以随时手动停用"
                allowDeselect={false}
                data={[
                  { value: '24', label: '24 小时，适合临时任务' },
                  { value: '168', label: '7 天（推荐）' },
                  { value: '720', label: '30 天' },
                  { value: '0', label: '长期有效' },
                ]}
                value={ttlHours}
                onChange={(v) => setTtlHours(v ?? '168')}
              />
              <EnvironmentPreviewPanel
                access={access}
                onChange={(patch) => setAccess((prev) => ({ ...prev, ...patch }))}
              />
            </>
          )}

          <div className="action-row" style={{ justifyContent: 'space-between' }}>
            <Button variant="default" onClick={() => (step === 0 ? setCreateOpen(false) : setStep(step - 1))}>
              {step === 0 ? '取消' : '上一步'}
            </Button>
            <Button type="submit" loading={creating}>
              {step < LAST_STEP ? '下一步' : '生成授权码'}
            </Button>
          </div>
        </form>
      </Modal>

      <IssuedTokenModal issued={issued} onClose={() => setIssued(null)} />
    </div>
  );
}
