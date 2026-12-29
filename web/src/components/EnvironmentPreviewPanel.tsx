import { useEffect, useState } from 'react';
import { Button } from '@mantine/core';
import { X } from 'lucide-react';
import { adminApi } from '../api/client';
import type { EnvironmentPreview } from '../api/types';
import { ALL_KINDS, KIND_LABELS } from '../utils/format';
import { parseAssetRefList } from '../utils/assetRef';
import type { AccessValue } from './AccessFields';
import { Disclosure } from './Disclosure';

interface EnvironmentPreviewPanelProps {
  access: AccessValue;
  onChange: (patch: Partial<AccessValue>) => void;
}

export function EnvironmentPreviewPanel({ access, onChange }: EnvironmentPreviewPanelProps) {
  const [preview, setPreview] = useState<EnvironmentPreview | null>(null);
  const [loading, setLoading] = useState(false);
  const [failed, setFailed] = useState(false);

  const reqKey = JSON.stringify(access);

  useEffect(() => {
    const req = JSON.parse(reqKey) as AccessValue;
    if (!req.templateId) return;
    let cancelled = false;
    setLoading(true);
    const timer = window.setTimeout(async () => {
      try {
        const res = await adminApi.previewEnvironment({
          template_id: req.templateId,
          permission: req.permission,
          scoped_projects: req.scopedProjects,
          include_assets: parseAssetRefList(req.includeRefs),
          exclude_assets: parseAssetRefList(req.excludeRefs),
        });
        if (!cancelled) {
          setPreview(res);
          setFailed(false);
        }
      } catch {
        if (!cancelled) setFailed(true);
      } finally {
        if (!cancelled) setLoading(false);
      }
    }, 150);

    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [reqKey]);

  const grant = (ref: string) => {
    if (!access.includeRefs.includes(ref)) onChange({ includeRefs: [...access.includeRefs, ref] });
  };
  const autoProjects = preview?.effective_projects.filter((p) => !access.scopedProjects.includes(p)) ?? [];

  if (failed) {
    return <div className="notice-bar warn">暂时无法预览可见范围，不影响保存。</div>;
  }

  if (!preview) {
    return <div className="text-muted">正在计算可以看到哪些资产…</div>;
  }

  return (
    <div className="panel" style={{ background: 'var(--bg-inset)', display: 'flex', flexDirection: 'column', gap: '14px', padding: '16px' }}>
      <div>
        <div style={{ fontWeight: 600 }}>
          这个环境能看到 {preview.total_visible} 项资产
          {loading && <span className="text-muted">（更新中…）</span>}
        </div>
        <div className="text-muted">
          {ALL_KINDS.filter((k) => preview.counts_by_kind[k])
            .map((k) => `${KIND_LABELS[k]} ${preview.counts_by_kind[k]}`)
            .join(' · ')}
        </div>
        {access.scopedProjects.length > 0 && autoProjects.length > 0 && (
          <div className="text-muted">还会带上相关项目：{autoProjects.join('、')}</div>
        )}
      </div>

      {preview.readiness_warnings.length > 0 && (
        <div className="notice-bar warn" style={{ flexDirection: 'column', gap: '6px' }}>
          <div style={{ fontWeight: 600 }}>可能需要留意</div>
          <ul style={{ margin: 0, paddingLeft: '20px', fontSize: '13px' }}>
            {preview.readiness_warnings.map((w) => (
              <li key={w}>{w}</li>
            ))}
          </ul>
        </div>
      )}

      {preview.related_sensitive_assets.length > 0 && (
        <div>
          <div className="field-label">可能会用到的敏感资产</div>
          <div className="field-hint">默认不开放。确实需要时再允许。</div>
          <div style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
            {preview.related_sensitive_assets.map((item) => {
              const refStr = `${item.kind}/${item.slug}`;
              return (
                <div key={refStr} className="grant-row">
                  <div style={{ minWidth: 0 }}>
                    <div style={{ fontWeight: 600, fontSize: '13px' }} title={refStr}>
                      {item.title} <span className="pill">{KIND_LABELS[item.kind] ?? item.kind}</span>
                    </div>
                    {item.summary && <div className="text-muted">{item.summary}</div>}
                  </div>
                  <Button type="button" size="xs" variant="light" onClick={() => grant(refStr)}>
                    允许
                  </Button>
                </div>
              );
            })}
          </div>
        </div>
      )}

      {access.includeRefs.length > 0 && (
        <div>
          <div className="field-label">额外允许的资产</div>
          <div className="action-row" style={{ gap: '6px' }}>
            {access.includeRefs.map((refStr) => (
              <span key={refStr} className="pill ok">
                <span>{preview.visible_assets.find((a) => `${a.kind}/${a.slug}` === refStr)?.title ?? refStr}</span>
                <button
                  type="button"
                  className="pill-remove"
                  aria-label={`不再允许 ${refStr}`}
                  onClick={() => onChange({ includeRefs: access.includeRefs.filter((x) => x !== refStr) })}
                >
                  <X size={13} />
                </button>
              </span>
            ))}
          </div>
        </div>
      )}

      <Disclosure label="查看全部可见资产">
        <ul className="visible-list">
          {preview.visible_assets.map((a) => (
            <li key={`${a.kind}/${a.slug}`} title={`${a.kind}/${a.slug}`}>
              {a.title} <span className="text-muted">{KIND_LABELS[a.kind] ?? a.kind}</span>
            </li>
          ))}
        </ul>
      </Disclosure>
    </div>
  );
}
