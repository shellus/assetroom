import type { AssetMapData, MapAsset } from '../api/types';
import { readRecords } from '../utils/spec';
import {
  LANGUAGES, MACHINES, PURPOSES, RUNTIMES, pick,
  type Language, type Machine, type Purpose, type Runtime, type System,
} from './vocab';

export interface Instance {
  host: string;
  runtime: Runtime | null;
  deployed: boolean;
  hasCode: boolean;
}

export interface Project {
  slug: string;
  title: string;
  summary: string;
  level: number | null;
  purpose: Purpose;
  language: Language;
  instances: Instance[];
  /** 所在代码平台，每个仓库一项 */
  forges: string[];
  relations: { to: string; kind: string }[];
}

export type Scope = 'personal' | 'company' | 'other';

export interface Host {
  slug: string;
  title: string;
  scope: Scope;
  machine: Machine;
  system: System;
  retired: boolean;
}

export interface Forge {
  id: string;
  label: string;
  type: string;
  repoCount: number;
}

export interface Block {
  id: string;
  host: string;
  project: Project;
  runtime: Runtime | null;
  source: 'deploy' | 'code' | 'both';
}

export interface MapModel {
  hosts: Host[];
  projects: Map<string, Project>;
  forges: Forge[];
  blocks: Block[];
  /** 平时显示的合并连线 */
  links: Link[];
}

export interface Link {
  kind: 'repo' | 'deploy';
  from: string;
  to: string;
  count: number;
}

export const hostNode = (slug: string) => `host/${slug}`;
export const forgeNode = (id: string) => `forge/${id}`;

const text = (v: unknown) => (typeof v === 'string' ? v.trim() : '');

const PUBLIC_FORGES: Record<string, { type: string; label: string }> = {
  'github.com': { type: 'github', label: 'GitHub' },
  'gitlab.com': { type: 'gitlab', label: 'GitLab' },
  'cnb.cool': { type: 'cnb', label: 'CNB' },
};
const FORGE_NAMES: Record<string, string> = { github: 'GitHub', gitlab: 'GitLab', gitea: 'Gitea' };

/** 支持 git@host:path、ssh://git@host:port/path 与 https://host/path */
export function repoDomain(url: string): string {
  const m = /^(?:[a-z+]+:\/\/)?(?:[^@/]+@)?([^/:]+)[:/]/i.exec(url.trim());
  return m ? m[1].toLowerCase() : '';
}

type ForgeInfo = Omit<Forge, 'repoCount'>;

/** 自建代码平台登记在其所在主机的 code_platform 字段，同一平台的多个域名合并为一个节点 */
function forgeResolver(hosts: MapAsset[]): (domain: string) => ForgeInfo {
  const known = new Map<string, ForgeInfo>();
  for (const [domain, f] of Object.entries(PUBLIC_FORGES)) known.set(domain, { id: domain, ...f });
  for (const h of hosts) {
    const p = h.spec.code_platform as { type?: unknown; name?: unknown; domains?: unknown } | null | undefined;
    if (!p || typeof p !== 'object' || !Array.isArray(p.domains)) continue;
    const domains = p.domains.map((d) => text(d).toLowerCase()).filter(Boolean);
    const type = text(p.type).toLowerCase();
    for (const d of domains) known.set(d, { id: domains[0], type, label: text(p.name) || FORGE_NAMES[type] || domains[0] });
  }
  return (domain) => known.get(domain) ?? { id: domain, type: '', label: domain };
}

function readSystem(raw: unknown): System {
  const v = text(raw).toLowerCase();
  if (v.startsWith('win')) return 'windows';
  if (v.startsWith('mac') || v === 'darwin') return 'macos';
  return v ? 'linux' : 'unknown';
}

function readInstances(spec: Record<string, unknown>): Instance[] {
  const listed = readRecords(spec, 'instances');
  const raw = listed.length > 0 ? listed : [spec];
  return raw
    .filter((i) => text(i.host))
    .map((i) => ({
      host: text(i.host).toLowerCase(),
      runtime: pick({ ...RUNTIMES, '': '' }, i.runtime, '') as Runtime || null,
      deployed: Boolean(text(i.deploy)),
      hasCode: Boolean(text(i.code_path)),
    }));
}

export function buildModel(data: AssetMapData): MapModel {
  const resolve = forgeResolver(data.hosts);
  const forges = new Map<string, Forge>();
  const addRepo = (url: unknown): string => {
    const domain = repoDomain(text(url));
    if (!domain) return '';
    const info = resolve(domain);
    const f = forges.get(info.id) ?? { ...info, repoCount: 0 };
    f.repoCount += 1;
    forges.set(f.id, f);
    return f.id;
  };

  const hosts: Host[] = data.hosts.map((h) => ({
    slug: h.slug,
    title: h.title,
    scope: h.tags.includes('company') ? 'company' : h.tags.includes('personal') ? 'personal' : 'other',
    machine: pick(MACHINES, h.spec.kind, 'server'),
    system: readSystem(h.spec.platform),
    retired: text(h.spec.status) === 'retired',
  }));
  const hostSlugs = new Set(hosts.map((h) => h.slug));

  const projects = new Map<string, Project>();
  const blocks: Block[] = [];
  for (const p of data.projects) {
    const project: Project = {
      slug: p.slug,
      title: p.title,
      summary: p.summary,
      level: typeof p.spec.level === 'number' ? p.spec.level : null,
      purpose: pick(PURPOSES, p.spec.purpose, 'other'),
      language: pick(LANGUAGES, p.spec.language, 'none'),
      instances: readInstances(p.spec),
      forges: [p.spec.repository, ...readRecords(p.spec, 'repositories').map((r) => r.repository)].map(addRepo).filter(Boolean),
      relations: readRecords(p.spec, 'relations').map((r) => ({ to: text(r.to), kind: text(r.kind) })),
    };
    projects.set(p.slug, project);
    project.instances.forEach((i, n) => {
      if (!hostSlugs.has(i.host)) return;
      const source = i.hasCode ? (i.deployed ? 'both' : 'code') : 'deploy';
      blocks.push({ id: `${p.slug}@${i.host}#${n}`, host: i.host, project, runtime: i.runtime, source });
    });
  }
  return { hosts, projects, forges: [...forges.values()], blocks, links: mergeLinks(projects, blocks) };
}

export const blocksOf = (blocks: Block[], slug: string) => blocks.filter((b) => b.project.slug === slug);

/** 仓库线的起点：有源码的位置；没有登记源码位置时用部署位置 */
export function repoSources(own: Block[]): Block[] {
  const code = own.filter((b) => b.source !== 'deploy');
  return code.length > 0 ? code : own;
}

/** 部署线：从源码所在位置指向其他主机上的部署 */
export function deployPairs(own: Block[]): [Block, Block][] {
  const from = own.find((b) => b.source === 'code') ?? own.find((b) => b.source === 'both');
  if (!from) return [];
  return own.filter((b) => b.source === 'deploy' && b.host !== from.host).map((b) => [from, b]);
}

function mergeLinks(projects: Map<string, Project>, blocks: Block[]): Link[] {
  const merged = new Map<string, Link>();
  const add = (kind: Link['kind'], from: string, to: string) => {
    const key = `${kind}|${from}|${to}`;
    const l = merged.get(key) ?? { kind, from, to, count: 0 };
    l.count += 1;
    merged.set(key, l);
  };
  for (const p of projects.values()) {
    const own = blocksOf(blocks, p.slug);
    for (const host of new Set(repoSources(own).map((b) => b.host))) {
      for (const f of p.forges) add('repo', hostNode(host), forgeNode(f));
    }
    for (const [a, b] of deployPairs(own)) add('deploy', hostNode(a.host), hostNode(b.host));
  }
  return [...merged.values()];
}

/** 与某个项目直接相关的其他项目；同一对项目的同类关系只保留一条 */
export function relatedBlocks(model: MapModel, slug: string): { from: Block; to: Block; kind: string }[] {
  const own = blocksOf(model.blocks, slug);
  const self = own.find((b) => b.source !== 'code') ?? own[0];
  if (!self) return [];
  const nearest = (other: string) => {
    const all = blocksOf(model.blocks, other);
    const deployed = all.filter((b) => b.source !== 'code');
    return deployed.find((b) => b.host === self.host) ?? deployed[0] ?? all[0];
  };
  const out = new Map<string, { from: Block; to: Block; kind: string }>();
  for (const p of model.projects.values()) {
    for (const r of p.relations) {
      const outgoing = p.slug === slug;
      const other = outgoing ? r.to : p.slug;
      if ((!outgoing && r.to !== slug) || other === slug) continue;
      const block = nearest(other);
      if (block) out.set(`${outgoing}|${other}|${r.kind}`, outgoing ? { from: self, to: block, kind: r.kind } : { from: block, to: self, kind: r.kind });
    }
  }
  return [...out.values()];
}
