import { describe, expect, it } from 'vitest';
import type { AssetMapData, MapAsset } from '../api/types';
import { matchLegend, parseFilter } from './filter';
import { autoLayout, buildNodes, type MapNode } from './layout';
import { buildModel, deployPairs, blocksOf, relatedBlocks, repoDomain } from './model';
import { crossings, labelSpot, route, routeLinks, toPath } from './route';
import { SHAPES } from './shapes';
import { PURPOSES } from './vocab';

const asset = (slug: string, spec: Record<string, unknown> = {}, tags = ['personal']): MapAsset => ({ slug, title: slug, summary: '', tags, spec });

const data = (): AssetMapData => ({
  hosts: [
    asset('node-a', { kind: 'nas', platform: 'linux' }),
    asset('node-b', { kind: 'workstation', platform: 'windows' }),
    asset('node-c', { kind: 'unheard-of', platform: 'macos', status: 'retired' }),
    asset('git-node', { kind: 'vm', code_platform: { type: 'gitlab', domains: ['git.example.com', 'git-internal.example.com'] } }, ['company']),
  ],
  projects: [
    asset('app', {
      purpose: 'storage', language: 'go', level: 95, repository: 'git@github.com:owner/app.git',
      instances: [{ host: 'node-b', code_path: '/src/app' }, { host: 'node-a', runtime: 'compose', deploy: '/srv/app' }, { host: 'missing', deploy: '/x' }],
      relations: [{ to: 'lib', kind: 'depends' }, { to: 'lib', kind: 'depends' }, { to: 'gone', kind: 'calls' }],
    }),
    asset('lib', { host: 'node-a', runtime: 'systemd', deploy: '/srv/lib', code_path: '/src/lib', purpose: 'nonsense', repository: 'https://git.example.com/g/lib.git' }),
    asset('sources', { host: 'node-a', code_path: '/src', repositories: [{ repository: 'ssh://git@git-internal.example.com:2222/g/a.git' }, { repository: 'git@other.example.org:b.git' }] }),
  ],
  positions: {},
});

describe('地图数据', () => {
  it('解析各种仓库地址的域名', () => {
    expect(['git@github.com:o/r.git', 'https://u@Git.Example.com/o/r', 'ssh://git@git.example.com:22/o/r', 'github.com/o/r', ''].map(repoDomain))
      .toEqual(['github.com', 'git.example.com', 'git.example.com', 'github.com', '']);
  });

  it('自建平台按登记的域名合并，未登记的用域名显示', () => {
    const forges = buildModel(data()).forges.map((f) => [f.id, f.label, f.repoCount]);
    expect(forges).toEqual([['github.com', 'GitHub', 1], ['git.example.com', 'GitLab', 2], ['other.example.org', 'other.example.org', 1]]);
  });

  it('区分源码与部署，忽略未登记的主机，未知取值回退', () => {
    const m = buildModel(data());
    expect(m.blocks.map((b) => [b.project.slug, b.host, b.source, b.runtime])).toEqual([
      ['app', 'node-b', 'code', null], ['app', 'node-a', 'deploy', 'compose'], ['lib', 'node-a', 'both', 'systemd'], ['sources', 'node-a', 'code', null],
    ]);
    expect(m.projects.get('lib')).toMatchObject({ purpose: 'other', language: 'none', level: null });
    expect(m.hosts.map((h) => [h.machine, h.system, h.retired, h.scope])).toEqual([
      ['nas', 'linux', false, 'personal'], ['workstation', 'windows', false, 'personal'], ['server', 'macos', true, 'personal'], ['vm', 'unknown', false, 'company'],
    ]);
  });

  it('部署线从源码指向其他主机，合并线带数量', () => {
    const m = buildModel(data());
    expect(deployPairs(blocksOf(m.blocks, 'app')).map(([a, b]) => [a.host, b.host])).toEqual([['node-b', 'node-a']]);
    expect(m.links).toContainEqual({ kind: 'deploy', from: 'host/node-b', to: 'host/node-a', count: 1 });
    expect(m.links).toContainEqual({ kind: 'repo', from: 'host/node-a', to: 'forge/git.example.com', count: 2 });
  });

  it('关联项目去重并忽略不存在的目标', () => {
    const m = buildModel(data());
    expect(relatedBlocks(m, 'app').map((r) => [r.from.project.slug, r.to.project.slug, r.kind])).toEqual([['app', 'lib', 'depends']]);
    expect(relatedBlocks(m, 'lib').map((r) => [r.from.project.slug, r.to.project.slug])).toEqual([['app', 'lib']]);
  });
});

const overlaps = (nodes: MapNode[]) =>
  nodes.flatMap((a, i) => nodes.slice(i + 1).filter((b) => a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h).map((b) => `${a.id}/${b.id}`));

describe('地图布局与连线', () => {
  it('没有资产时不报错', () => {
    const m = buildModel({ hosts: [], projects: [], positions: {} });
    expect(autoLayout(buildNodes(m), m)).toEqual({});
  });

  it('较大规模下节点与图形不重叠，合并线不穿过其他节点', () => {
    const big: AssetMapData = { hosts: [], projects: [], positions: {} };
    for (let h = 0; h < 30; h++) big.hosts.push(asset(`h${h}`, { kind: ['server', 'vm', 'nas', 'workstation'][h % 4] }, [h < 16 ? 'personal' : 'company']));
    for (let p = 0; p < 90; p++) {
      const host = p < 38 ? 0 : p % 20;
      big.projects.push(asset(`p${p}`, {
        level: [100, 70, 40, undefined][p % 4], repository: `git@${p % 5 ? 'github.com' : 'git.example.com'}:o/p${p}.git`,
        instances: [{ host: `h${host}`, code_path: '/s' }, { host: `h${(p * 7) % 20}`, deploy: '/d' }],
      }));
    }
    const m = buildModel(big);
    const nodes = buildNodes(m);
    const at = autoLayout(nodes, m);
    const placed = nodes.map((n) => ({ ...n, ...at[n.id] }));
    expect(Object.keys(at)).toHaveLength(nodes.length);
    expect(overlaps(placed)).toEqual([]);
    for (const n of placed) {
      for (const b of n.blocks) {
        expect(b.x).toBeGreaterThan(0);
        expect(b.x + b.w).toBeLessThan(n.w);
        expect(b.y + b.h).toBeLessThan(n.h);
      }
    }
    const routed = routeLinks(m.links, placed);
    const bad = routed.filter((r) => crossings(r.points, placed.filter((n) => n.id !== r.link.from && n.id !== r.link.to)) > 0);
    expect(bad.length / routed.length).toBeLessThan(0.05);
  });

  it('中间有障碍时绕行', () => {
    const wall = { x: -50, y: 200, w: 300, h: 100 };
    const points = route({ x: 0, y: 0, w: 100, h: 50 }, { x: 0, y: 500, w: 100, h: 50 }, [wall]);
    expect(crossings(points, [wall])).toBe(0);
    expect(points[0]).toEqual([50, 50]);
    expect(points[points.length - 1]).toEqual([50, 500]);
    expect(toPath(points)).toMatch(/^M50 50L/);
  });

  it('标签避开已占用的位置', () => {
    const spot = labelSpot([[0, 0], [1000, 0]], 60, 20, [{ x: 450, y: -20, w: 100, h: 40 }]);
    expect(spot.overlap).toBe(0);
  });

  it('每种用途都有图形', () => {
    for (const p of Object.keys(PURPOSES) as (keyof typeof PURPOSES)[]) expect(SHAPES[p](100, 50).outline).not.toContain('NaN');
  });
});

describe('地图筛选', () => {
  it('只接受已知的分类与取值', () => {
    expect(parseFilter('language:go')).toEqual({ key: 'language', value: 'go' });
    for (const bad of ['', 'language', 'language:x', 'x:go', 'toString:go', 'language:toString']) expect(parseFilter(bad)).toBeNull();
  });

  it('运行方式不含只有源码的位置，机器与系统按主机匹配', () => {
    const m = buildModel(data());
    const slugs = (key: Parameters<typeof matchLegend>[1], value: string) => [...matchLegend(m, key, value)];
    expect(slugs('runtime', 'compose')).toEqual(['app@node-a#1']);
    expect(slugs('source', 'code')).toEqual(['app@node-b#0', 'sources@node-a#0']);
    expect(slugs('language', 'go')).toHaveLength(2);
    expect(slugs('system', 'windows')).toEqual(['host/node-b']);
  });
});
