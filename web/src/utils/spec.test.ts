import { describe, expect, it } from 'vitest';
import {
  editableFields,
  hiddenKeys,
  initialSpec,
  parseSpec,
  readArchive,
  readEnvMap,
  requireSpec,
  setSpecField,
  withArchive,
} from './spec';

describe('spec 表单转换', () => {
  it('修改一个字段时保留表单未覆盖的内容', () => {
    const spec = { description: '旧', level: 60, relations: [{ target: 'demo' }] };
    expect(setSpecField(spec, 'description', '新')).toEqual({ ...spec, description: '新' });
    expect(hiddenKeys('project', spec)).toEqual(['level', 'relations']);
  });

  it('归档只增减 archive 字段，空的可选项不保存', () => {
    const spec = { description: '示例', relations: [{ to: 'demo' }] };
    const archived = withArchive(spec, { archived_at: 1, reason: ' 停用 ', location: '', restore: '重新部署' });
    expect(archived).toEqual({ ...spec, archive: { archived_at: 1, reason: '停用', restore: '重新部署' } });
    expect(readArchive(archived)?.reason).toBe('停用');
    expect(withArchive(archived, null)).toEqual(spec);
    expect(readArchive(spec)).toBeNull();
  });

  it('清空字段时移除该键', () => {
    expect(setSpecField({ host: 'node-1' }, 'host', '')).toEqual({});
  });

  it('非对象或无效 JSON 不会被当作有效内容保存', () => {
    expect(parseSpec('[1]')).toBeNull();
    expect(parseSpec('null')).toBeNull();
    expect(() => requireSpec('{')).toThrow('原始数据');
    expect(requireSpec('  ')).toEqual({});
  });

  it('多行密钥和非文本值不进入会破坏内容的表单控件', () => {
    const spec = { token: 'line1\nline2', usage_md: 3 };
    expect(editableFields('credential', spec).map((f) => f.key)).toEqual(['target_host']);
    expect(hiddenKeys('credential', spec)).toEqual(['token', 'usage_md']);
    expect(readEnvMap({ env: { PORT: 1 } })).toBeNull();
    expect(hiddenKeys('credential', { env: { PORT: 1 } })).toEqual(['env']);
  });

  it('新建内容不包含示例值', () => {
    expect(initialSpec('project')).toEqual({});
    expect(initialSpec('credential')).toEqual({ credential_type: 'env', env: {} });
  });
});
