import { useEffect, useMemo, useState } from 'react';
import { MultiSelect, Radio, SegmentedControl } from '@mantine/core';
import type { AdminMeta, AssetSummary, Template } from '../api/types';
import { loadAllAssets } from '../utils/assets';
import { AssetPicker } from './AssetPicker';
import { Disclosure } from './Disclosure';

export interface AccessValue {
  templateId: string;
  permission: 'read_write' | 'read_only';
  scopedProjects: string[];
  includeRefs: string[];
  excludeRefs: string[];
}

interface AccessFieldsProps {
  meta: AdminMeta | null;
  templates: Template[];
  value: AccessValue;
  onChange: (patch: Partial<AccessValue>) => void;
}

export function AccessFields({ meta, templates, value, onChange }: AccessFieldsProps) {
  const [assets, setAssets] = useState<AssetSummary[]>([]);

  useEffect(() => {
    let cancelled = false;
    loadAllAssets()
      .then((list) => {
        if (!cancelled) setAssets(list);
      })
      .catch(() => {
        // 名称加载失败时选择器仍显示已选项
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const selected = templates.find((t) => t.id === value.templateId || t.slug === value.templateId);
  const projectOptions = useMemo(
    () => (meta?.projects ?? []).map((p) => ({ value: p.slug, label: `${p.title} (${p.slug})` })),
    [meta],
  );
  const extraCount = value.includeRefs.length + value.excludeRefs.length;

  return (
    <>
      <Radio.Group
        label="可以看到什么"
        value={selected?.id ?? value.templateId}
        onChange={(v) => onChange({ templateId: v })}
      >
        <div className="choice-list">
          {templates.map((t) => (
            <Radio.Card key={t.id} value={t.id} className="choice-card">
              <Radio.Indicator />
              <div>
                <div style={{ fontWeight: 600, fontSize: '14px' }}>{t.name}</div>
                {t.description && <div className="text-muted">{t.description}</div>}
              </div>
            </Radio.Card>
          ))}
        </div>
      </Radio.Group>

      {selected?.project_scoped && (
        <MultiSelect
          label="选择项目"
          description="会同时开放这些项目用到的主机和资料"
          searchable
          placeholder={value.scopedProjects.length === 0 ? '搜索项目' : undefined}
          nothingFoundMessage="没有找到"
          data={projectOptions}
          value={value.scopedProjects}
          onChange={(v) => onChange({ scopedProjects: v })}
        />
      )}

      <div>
        <div className="field-label">可以做什么</div>
        <SegmentedControl
          fullWidth
          data={[
            { value: 'read_write', label: '查看和修改' },
            { value: 'read_only', label: '只能查看' },
          ]}
          value={value.permission}
          onChange={(v) => onChange({ permission: v as AccessValue['permission'] })}
        />
      </div>

      <Disclosure label="单独允许或禁止某些资产" hint={extraCount > 0 ? `已设置 ${extraCount} 项` : '可选'}>
        <AssetPicker
          label="额外允许"
          description="上面的范围没有包含、但需要开放的资产"
          assets={assets}
          value={value.includeRefs}
          onChange={(v) => onChange({ includeRefs: v })}
        />
        <AssetPicker
          label="额外禁止"
          description="无论如何都不让这个环境看到"
          assets={assets}
          value={value.excludeRefs}
          onChange={(v) => onChange({ excludeRefs: v })}
        />
      </Disclosure>
    </>
  );
}
