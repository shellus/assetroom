import { useEffect, useRef, useState } from 'react';
import { ActionIcon, Button, PasswordInput, Select, Textarea, TextInput } from '@mantine/core';
import { Plus, Trash2 } from 'lucide-react';
import type { AssetKind } from '../api/types';
import {
  editableFields,
  hiddenKeys,
  parseSpec,
  readEnvMap,
  setSpecField,
  specToText,
} from '../utils/spec';
import { Disclosure } from './Disclosure';

interface SpecEditorProps {
  kind: AssetKind;
  /** 原始 JSON 文本是唯一数据来源，表单只是它的一种编辑方式 */
  text: string;
  onChange: (text: string) => void;
}

export function SpecEditor({ kind, text, onChange }: SpecEditorProps) {
  const spec = parseSpec(text);
  const env = spec && kind === 'credential' ? readEnvMap(spec) : null;
  const hidden = spec ? hiddenKeys(kind, spec) : [];

  return (
    <>
      {spec === null ? (
        <div className="notice-bar warn">下方原始数据的格式有误，修正后才能继续用表单填写。</div>
      ) : (
        <>
          {env && <EnvEditor env={env} onChange={(next) => onChange(specToText({ ...spec, env: next }))} />}
          {editableFields(kind, spec).map((f) => {
            const value = (spec[f.key] as string | undefined) ?? '';
            const update = (v: string) => onChange(specToText(setSpecField(spec, f.key, v)));
            if (f.secret) {
              return (
                <PasswordInput
                  key={f.key}
                  label={f.label}
                  autoComplete="new-password"
                  value={value}
                  onChange={(e) => update(e.currentTarget.value)}
                />
              );
            }
            if (f.options) {
              const data = Object.entries(f.options).map(([v, label]) => ({ value: v, label }));
              // 保留选项之外的已有取值，避免打开表单就像没填过
              if (value && !(value in f.options)) data.push({ value, label: value });
              return (
                <Select
                  key={f.key}
                  label={f.label}
                  placeholder="不填写"
                  clearable
                  data={data}
                  value={value || null}
                  onChange={(v) => update(v ?? '')}
                />
              );
            }
            if (f.multiline || value.includes('\n')) {
              return (
                <Textarea
                  key={f.key}
                  label={f.label}
                  placeholder={f.placeholder}
                  autosize
                  minRows={2}
                  maxRows={16}
                  value={value}
                  onChange={(e) => update(e.currentTarget.value)}
                />
              );
            }
            return (
              <TextInput
                key={f.key}
                label={f.label}
                placeholder={f.placeholder}
                value={value}
                onChange={(e) => update(e.currentTarget.value)}
              />
            );
          })}
        </>
      )}

      <Disclosure
        label="高级：原始数据"
        hint={hidden.length > 0 ? `另有 ${hidden.length} 项只在这里显示` : undefined}
      >
        <Textarea
          aria-label="原始数据（JSON）"
          description="JSON 格式，与上面的表单同步。不熟悉的话不用改。"
          autosize
          minRows={6}
          maxRows={24}
          styles={{ input: { fontFamily: 'var(--font-mono)', fontSize: '13px' } }}
          value={text}
          onChange={(e) => onChange(e.currentTarget.value)}
        />
      </Disclosure>
    </>
  );
}

interface EnvRow {
  id: number;
  name: string;
  value: string;
}

function EnvEditor({ env, onChange }: { env: Record<string, string>; onChange: (env: Record<string, string>) => void }) {
  const nextId = useRef(0);
  const toRows = (src: Record<string, string>): EnvRow[] =>
    Object.entries(src).map(([name, value]) => ({ id: nextId.current++, name, value }));

  const [rows, setRows] = useState<EnvRow[]>(() => toRows(env));
  const envKey = JSON.stringify(env);
  const emitted = useRef(envKey);

  // 原始数据被直接修改或重新加载时，用新内容重建表单行
  useEffect(() => {
    if (envKey !== emitted.current) {
      emitted.current = envKey;
      setRows(toRows(JSON.parse(envKey) as Record<string, string>));
    }
  }, [envKey]);

  const commit = (next: EnvRow[]) => {
    setRows(next);
    const out: Record<string, string> = {};
    for (const r of next) {
      const name = r.name.trim();
      if (name) out[name] = r.value;
    }
    emitted.current = JSON.stringify(out);
    onChange(out);
  };

  const patch = (id: number, p: Partial<EnvRow>) => commit(rows.map((r) => (r.id === id ? { ...r, ...p } : r)));
  const isDuplicate = (row: EnvRow) =>
    row.name.trim() !== '' && rows.some((r) => r.id !== row.id && r.name.trim() === row.name.trim());

  return (
    <div>
      <div className="field-label">保密内容</div>
      <div className="field-hint">每行一项：左边是名称，右边是密码或令牌。</div>
      <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
        {rows.map((r) => (
          <div key={r.id} className="env-row">
            <TextInput
              aria-label="名称"
              placeholder="例如 API_KEY"
              value={r.name}
              error={
                isDuplicate(r)
                  ? '名称重复，只会保留最后一项'
                  : !r.name.trim() && r.value
                    ? '请填写名称，否则不会保存'
                    : undefined
              }
              onChange={(e) => patch(r.id, { name: e.currentTarget.value })}
            />
            {r.value.includes('\n') ? (
              <TextInput aria-label={`${r.name} 的内容`} disabled value="多行内容，请在“高级：原始数据”中查看和修改" />
            ) : (
              <PasswordInput
                aria-label={`${r.name || '新项'} 的内容`}
                placeholder="密码或令牌"
                autoComplete="new-password"
                value={r.value}
                onChange={(e) => patch(r.id, { value: e.currentTarget.value })}
              />
            )}
            <ActionIcon
              variant="subtle"
              color="gray"
              aria-label={`移除 ${r.name || '这一项'}`}
              onClick={() => commit(rows.filter((x) => x.id !== r.id))}
              style={{ marginTop: '4px' }}
            >
              <Trash2 size={16} />
            </ActionIcon>
          </div>
        ))}
        <div>
          <Button
            size="xs"
            variant="default"
            leftSection={<Plus size={14} />}
            onClick={() => setRows([...rows, { id: nextId.current++, name: '', value: '' }])}
          >
            添加一项
          </Button>
        </div>
      </div>
    </div>
  );
}
