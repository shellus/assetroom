import React, { useCallback, useEffect, useState } from 'react';
import { Button, Select, TextInput } from '@mantine/core';
import { Link, useLocation, useNavigate, useParams } from 'react-router-dom';
import { ArrowLeft, Ban, KeyRound, Save } from 'lucide-react';
import { adminApi } from '../api/client';
import type { AdminMeta, Environment, ExposedCredential, Template } from '../api/types';
import { AccessFields, type AccessValue } from '../components/AccessFields';
import { EnvironmentPreviewPanel } from '../components/EnvironmentPreviewPanel';
import { IssuedTokenModal, type IssuedToken } from '../components/IssuedTokenModal';
import { formatExpiry, formatRelative, formatTime, friendlyError } from '../utils/format';
import { parseAssetRefList } from '../utils/assetRef';
import { envStatusInfo } from './EnvironmentsPage';

interface EnvironmentDetailPageProps {
  meta: AdminMeta | null;
}

export function EnvironmentDetailPage({ meta }: EnvironmentDetailPageProps) {
  const { id = '' } = useParams();
  const navigate = useNavigate();
  const location = useLocation();

  const [env, setEnv] = useState<Environment | null>(null);
  const [templates, setTemplates] = useState<Template[]>([]);
  const [exposed, setExposed] = useState<ExposedCredential[]>([]);
  const [loading, setLoading] = useState(true);
  const [msg, setMsg] = useState<{ type: 'ok' | 'error'; text: string } | null>(null);

  const [name, setName] = useState('');
  const [desc, setDesc] = useState('');
  const [access, setAccess] = useState<AccessValue>({
    templateId: '',
    permission: 'read_write',
    scopedProjects: [],
    includeRefs: [],
    excludeRefs: [],
  });
  const [extendMode, setExtendMode] = useState('keep');
  const [saving, setSaving] = useState(false);

  const [issued, setIssued] = useState<IssuedToken | null>(null);

  const loadDetail = useCallback(async () => {
    setLoading(true);
    try {
      const [e, tmplRes, expRes] = await Promise.all([
        adminApi.getEnvironment(id),
        adminApi.listTemplates(),
        adminApi.listExposedCredentials(id),
      ]);
      setEnv(e);
      setTemplates(tmplRes.templates);
      setExposed(expRes.credentials);
      setName(e.name);
      setDesc(e.description);
      setAccess({
        templateId: e.template_id,
        permission: e.permission,
        scopedProjects: e.scoped_projects,
        includeRefs: e.include_assets.map((r) => `${r.kind}/${r.slug}`),
        excludeRefs: e.exclude_assets.map((r) => `${r.kind}/${r.slug}`),
      });
      setExtendMode('keep');
    } catch (err) {
      setMsg({ type: 'error', text: friendlyError(err, '加载失败') });
    } finally {
      setLoading(false);
    }
  }, [id]);

  useEffect(() => {
    void loadDetail();
  }, [loadDetail]);

  const handleBack = () => {
    const state = location.state as { fromEnvsList?: boolean } | null;
    if (state?.fromEnvsList) {
      navigate(-1);
    } else {
      navigate('/environments');
    }
  };

  const handleSave = async (ev: React.FormEvent) => {
    ev.preventDefault();
    if (!env) return;
    setSaving(true);
    setMsg(null);
    try {
      let expiresAt: number | null = env.expires_at ?? null;
      if (extendMode === 'none') {
        expiresAt = null;
      } else if (extendMode !== 'keep') {
        const hours = Number.parseInt(extendMode, 10) || 0;
        expiresAt = Date.now() + hours * 3600 * 1000;
      }
      const updated = await adminApi.updateEnvironment(env.id, {
        name: name.trim(),
        description: desc.trim(),
        template_id: access.templateId,
        permission: access.permission,
        scoped_projects: access.scopedProjects,
        include_assets: parseAssetRefList(access.includeRefs),
        exclude_assets: parseAssetRefList(access.excludeRefs),
        expires_at: expiresAt,
      });
      setEnv(updated);
      setExtendMode('keep');
      setMsg({ type: 'ok', text: '已保存，立即生效' });
    } catch (err) {
      setMsg({ type: 'error', text: friendlyError(err, '保存失败') });
    } finally {
      setSaving(false);
    }
  };

  const handleRotate = async () => {
    if (!env) return;
    if (!window.confirm(`要给“${env.name}”换一个新的授权码吗？旧授权码会立即失效。`)) return;
    try {
      const res = await adminApi.rotateEnvironmentToken(env.id);
      setEnv(res.environment);
      setIssued({ envName: res.environment.name, token: res.token, prompt: res.onboarding_prompt });
    } catch (err) {
      setMsg({ type: 'error', text: friendlyError(err, '更换失败') });
    }
  };

  const handleRevoke = async () => {
    if (!env) return;
    if (!window.confirm(`要停用“${env.name}”吗？停用后，它不能再读取任何资产。`)) return;
    try {
      const updated = await adminApi.revokeEnvironment(env.id);
      setEnv(updated);
      setMsg({ type: 'ok', text: '已停用。如果不再信任这个环境，请到对应平台更换它读过的凭据。' });
    } catch (err) {
      setMsg({ type: 'error', text: friendlyError(err, '停用失败') });
    }
  };

  if (loading && !env) {
    return <div className="panel panel-empty">正在加载…</div>;
  }

  if (!env) {
    return (
      <div className="page-stack">
        <div>
          <Button variant="subtle" color="gray" leftSection={<ArrowLeft size={16} />} onClick={handleBack}>
            返回
          </Button>
        </div>
        <div className="notice-bar error">{msg?.text || '没有找到这个环境'}</div>
      </div>
    );
  }

  const st = envStatusInfo(env);

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <div style={{ marginBottom: '6px' }}>
            <Button variant="subtle" color="gray" size="xs" leftSection={<ArrowLeft size={15} />} onClick={handleBack}>
              返回
            </Button>
          </div>
          <h1 className="page-title">{env.name}</h1>
          <div className="action-row" style={{ marginTop: '8px' }}>
            <span className={st.cls}>{st.label}</span>
            <span className="text-muted" title={formatTime(env.last_used_at)}>
              {env.last_used_at ? `${formatRelative(env.last_used_at)}使用` : '还没用过'}
            </span>
            {st.key === 'active' && (
              <span className="text-muted" title={env.expires_at ? formatTime(env.expires_at) : undefined}>
                · {formatExpiry(env.expires_at)}
              </span>
            )}
            <span className="text-muted">
              · 授权码 <span className="mono">{env.token_prefix}…</span>
            </span>
          </div>
        </div>

        <div className="action-row">
          <Button variant="default" leftSection={<KeyRound size={15} />} onClick={handleRotate}>
            更换授权码
          </Button>
          {!env.revoked_at && (
            <Button color="red" variant="light" leftSection={<Ban size={15} />} onClick={handleRevoke}>
              停用
            </Button>
          )}
        </div>
      </div>

      {msg && <div className={`notice-bar ${msg.type}`}>{msg.text}</div>}

      <div className="two-col-detail">
        <form onSubmit={handleSave} className="panel">
          <div className="panel-header">
            <h2 className="panel-title">设置</h2>
          </div>
          <div className="panel-body" style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
            <TextInput label="环境名称" required value={name} onChange={(e) => setName(e.currentTarget.value)} />
            <TextInput label="备注" value={desc} onChange={(e) => setDesc(e.currentTarget.value)} />

            <AccessFields
              meta={meta}
              templates={templates}
              value={access}
              onChange={(patch) => setAccess((prev) => ({ ...prev, ...patch }))}
            />

            <Select
              label="有效期"
              allowDeselect={false}
              data={[
                { value: 'keep', label: `不改变（${env.expires_at ? `${formatTime(env.expires_at)} 到期` : '长期有效'}）` },
                { value: '24', label: '从现在起 24 小时' },
                { value: '168', label: '从现在起 7 天' },
                { value: '720', label: '从现在起 30 天' },
                { value: 'none', label: '长期有效' },
              ]}
              value={extendMode}
              onChange={(v) => setExtendMode(v ?? 'keep')}
            />

            <EnvironmentPreviewPanel
              access={access}
              onChange={(patch) => setAccess((prev) => ({ ...prev, ...patch }))}
            />

            <div style={{ display: 'flex', justifyContent: 'flex-end' }}>
              <Button type="submit" leftSection={<Save size={15} />} loading={saving}>
                保存
              </Button>
            </div>
          </div>
        </form>

        <div className="panel">
          <div className="panel-header">
            <h2 className="panel-title">读过的凭据{exposed.length > 0 && ` (${exposed.length})`}</h2>
          </div>
          <div className="panel-body" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
            {exposed.length > 0 && (
              <div className="text-muted">
                停用环境不会收回它已经读到的密码。如果这个环境不再可信，请到对应平台更换下面这些凭据。
              </div>
            )}

            {exposed.length === 0 ? (
              <div className="panel-empty" style={{ padding: '24px 0' }}>
                这个环境还没有读取过任何凭据。
              </div>
            ) : (
              <div className="data-table-wrap">
                <table className="data-table">
                  <thead>
                    <tr>
                      <th>凭据</th>
                      <th>次数</th>
                      <th>最近读取</th>
                    </tr>
                  </thead>
                  <tbody>
                    {exposed.map((c) => (
                      <tr key={c.slug}>
                        <td>
                          <Link to={`/assets/credential/${encodeURIComponent(c.slug)}`} style={{ fontWeight: 600 }}>
                            {c.title}
                          </Link>
                        </td>
                        <td className="tabular-nums">{c.read_count}</td>
                        <td className="text-secondary" title={formatTime(c.last_read_at)}>
                          {formatRelative(c.last_read_at)}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        </div>
      </div>

      <IssuedTokenModal issued={issued} onClose={() => setIssued(null)} />
    </div>
  );
}
