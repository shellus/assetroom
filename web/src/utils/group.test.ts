import { describe, expect, it } from 'vitest';
import type { AssetKind, AssetSummary } from '../api/types';
import { assetStatus, groupProjects, matchesKeyword } from './group';

const mk = (slug: string, title: string, tags: string[] = [], kind: AssetKind = 'project'): AssetSummary => ({
  kind, slug, title, tags, summary: '', file_count: 0, total_bytes: 0, revision: 1, updated_at: 0,
});

describe('资产分组', () => {
  it('按 system 标签分组，未归类放最后', () => {
    const g = groupProjects([mk('a', 'A'), mk('b', 'B'), mk('c', 'C', ['system:backup'])]);
    expect(g.map((x) => [x.key, x.items.length])).toEqual([['backup', 1], ['other', 2]]);
  });

  it('关键词匹配名称、标识和标签', () => {
    expect(matchesKeyword(mk('demo', '示例', ['common']), 'COMMON')).toBe(true);
    expect(matchesKeyword(mk('demo-app', '示例'), 'Demo-A')).toBe(true);
    expect(matchesKeyword(mk('demo-app', '示例'), 'project/demo-app')).toBe(true);
    expect(matchesKeyword(mk('demo', '示例'), '没有')).toBe(false);
  });

  it('区分在用、已归档和已删除，删除优先', () => {
    expect(assetStatus(mk('a', 'A'))).toBe('active');
    expect(assetStatus({ archived_at: 1 })).toBe('archived');
    expect(assetStatus({ archived_at: 1, deleted_at: 2 })).toBe('deleted');
  });
});
