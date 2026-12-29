import { useMemo } from 'react';
import { MultiSelect } from '@mantine/core';
import type { AssetSummary } from '../api/types';
import { ALL_KINDS, KIND_LABELS } from '../utils/format';

interface AssetPickerProps {
  label: string;
  description: string;
  assets: AssetSummary[];
  value: string[];
  onChange: (refs: string[]) => void;
}

/** 按名称搜索资产，取代手工输入 <类型>/<标识> */
export function AssetPicker({ label, description, assets, value, onChange }: AssetPickerProps) {
  const data = useMemo(() => {
    const known = new Set(assets.map((a) => `${a.kind}/${a.slug}`));
    const groups = ALL_KINDS.map((k) => ({
      group: KIND_LABELS[k],
      items: assets
        .filter((a) => a.kind === k)
        .map((a) => ({ value: `${a.kind}/${a.slug}`, label: `${a.title} (${a.slug})` })),
    })).filter((g) => g.items.length > 0);
    // 已选但不在列表中的资产（例如已删除）仍要显示，否则无法移除
    const missing = value.filter((v) => !known.has(v));
    if (missing.length > 0) {
      groups.push({ group: '其他', items: missing.map((v) => ({ value: v, label: v })) });
    }
    return groups;
  }, [assets, value]);

  return (
    <MultiSelect
      label={label}
      description={description}
      placeholder={value.length === 0 ? '按名称搜索' : undefined}
      searchable
      nothingFoundMessage="没有找到"
      limit={60}
      data={data}
      value={value}
      onChange={onChange}
    />
  );
}
