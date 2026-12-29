import { describe, expect, it } from 'vitest';
import { ApiError } from '../api/client';
import { formatExpiry, formatRelative, friendlyError, tagLabel } from './format';

const NOW = Date.UTC(2030, 0, 31, 12);
const HOUR = 3_600_000;

describe('界面文案', () => {
  it('相对时间与到期时间', () => {
    expect(formatRelative(undefined, NOW)).toBe('从未');
    expect(formatRelative(NOW - 5 * 60_000, NOW)).toBe('5 分钟前');
    expect(formatRelative(NOW - 3 * 24 * HOUR, NOW)).toBe('3 天前');
    expect(formatExpiry(undefined, NOW)).toBe('长期有效');
    expect(formatExpiry(NOW - 1, NOW)).toBe('已过期');
    expect(formatExpiry(NOW + 24 * HOUR, NOW)).toBe('24 小时后到期');
    expect(formatExpiry(NOW + 168 * HOUR, NOW)).toBe('7 天后到期');
  });

  it('标签显示中文，未知标签保持原样', () => {
    expect(tagLabel('sensitive')).toBe('敏感');
    expect(tagLabel('project:demo')).toBe('项目 demo');
    expect(tagLabel('other')).toBe('other');
  });

  it('版本冲突给出可操作提示，其他错误保留原文', () => {
    expect(friendlyError(new ApiError('x', 409, 'revision_conflict'), '失败')).toContain('刷新页面');
    expect(friendlyError(new ApiError('原始说明', 400, 'bad_request'), '失败')).toBe('原始说明');
    expect(friendlyError(null, '失败')).toBe('失败');
  });
});
