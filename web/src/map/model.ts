import type { AssetMapData, MapAsset } from '../api/types';
import { readRelations } from '../utils/relations';
import { readRecords } from '../utils/spec';
import {
  LANGUAGES, MACHINES, PURPOSES, RUNTIMES, pick,
  type ItemKind, type Language, type Machine, type Purpose, type Runtime, type System,
} from './vocab';

export interface Instance {
  host: string;
  runtime: Runtime | null;
  deployed: boolean;
  hasCode: boolean;
}

/** 放在主机里的一项资产：项目、数据指针、凭据，或运行在该主机上的虚拟机 */
export interface Item {
  /** 形如 project/<标识> */
  ref: string;
  kind: ItemKind | 'host';
  slug: string;
  title: string;
  summary: string;
  level: number | null;
  purpose: Purpose;
  language: Language;
  instances: Instance[];
  /** 所在代码平台，每个仓库一项 */
  forges: string[];
  /** 目标形如 project/<标识> 或 host/<标识> */
  relations: { to: string; kind: string }[];
}

export type Scope = 'platform' | 'personal' | 'company' | 'other';

export interface Host {
  slug: string;
  title: string;
  scope: Scope;
  machine: Machine;
  system: System;
  retired: boolean;
  /** 所在的宿主机或云平台 */
  parent: string;
  /** 画在宿主机框内，不单独成为节点 */
  nested: boolean;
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
  item: Item;
  runtime: Runtime | null;
  source: 'deploy' | 'code' | 'both';
}

export interface MapModel {
  hosts: Host[];
  items: Map<string, Item>;
  forges: Forge[];
  blocks: Block[];
  /** 平时显示的合并连线 */
  links: Link[];
}

export interface Link {
  kind: 'repo' | 'deploy' | 'relation';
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
  if (v === 'android' || v === 'ios') return v;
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

  const hosts: Host[] = data.hosts.map((h) => {
    const machine = pick(MACHINES, h.spec.kind, 'server');
    const owner = h.tags.includes('company') ? 'company' : h.tags.includes('personal') ? 'personal' : 'other';
    return {
      slug: h.slug,
      title: h.title,
      scope: machine === 'platform' ? 'platform' : owner,
      machine,
      system: machine === 'platform' ? 'hosted' : readSystem(h.spec.platform),
      retired: text(h.spec.status) === 'retired',
      parent: text(h.spec.parent_host).toLowerCase(),
      nested: false,
    };
  });
  const hostSlugs = new Set(hosts.map((h) => h.slug));

  const items = new Map<string, Item>();
  const blocks: Block[] = [];
  const add = (kind: ItemKind, a: MapAsset) => {
    const item: Item = {
      ref: `${kind}/${a.slug}`,
      kind,
      slug: a.slug,
      title: a.title,
      summary: a.summary,
      level: typeof a.spec.level === 'number' ? a.spec.level : null,
      purpose: pick(PURPOSES, a.spec.purpose, 'other'),
      language: pick(LANGUAGES, a.spec.language, 'none'),
      instances: readInstances(a.spec),
      forges: [a.spec.repository, ...readRecords(a.spec, 'repositories').map((r) => r.repository)].map(addRepo).filter(Boolean),
      relations: readRelations(a.spec),
    };
    items.set(item.ref, item);
    item.instances.forEach((i, n) => {
      if (!hostSlugs.has(i.host)) return;
      const source = i.hasCode ? (i.deployed ? 'both' : 'code') : 'deploy';
      blocks.push({ id: `${item.ref}@${i.host}#${n}`, host: i.host, item, runtime: i.runtime, source });
    });
  };
  data.projects.forEach((a) => add('project', a));
  data.pointers.forEach((a) => add('pointer', a));
  data.credentials.forEach((a) => add('credential', a));
  nestGuests(data.hosts, hosts, blocks);
  return { hosts, items, forges: [...forges.values()], blocks, links: mergeLinks(items, blocks, hosts) };
}

/** 内部没有登记内容的虚拟机画在宿主机框内；云主机属于平台，仍单独显示 */
function nestGuests(assets: MapAsset[], hosts: Host[], blocks: Block[]) {
  const occupied = new Set(blocks.map((b) => b.host));
  const bySlug = new Map(hosts.map((h) => [h.slug, h]));
  hosts.forEach((h, i) => {
    const parent = bySlug.get(h.parent);
    if (h.machine !== 'vm' || occupied.has(h.slug) || !parent || parent.machine === 'platform' || parent.machine === 'vm') return;
    h.nested = true;
    blocks.push({
      // 与主机节点同名，选中、筛选与连线可直接定位到它
      id: hostNode(h.slug), host: parent.slug, runtime: null, source: 'deploy',
      item: {
        ref: hostNode(h.slug), kind: 'host', slug: h.slug, title: h.title, summary: assets[i].summary,
        level: null, purpose: 'other', language: 'none', instances: [], forges: [], relations: [],
      },
    });
  });
}

export const blocksOf = (blocks: Block[], ref: string) => blocks.filter((b) => b.item.ref === ref);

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

function mergeLinks(items: Map<string, Item>, blocks: Block[], hosts: Host[]): Link[] {
  // 画在宿主机框内的虚拟机没有自己的节点，连线接到宿主机
  const nodeOf = new Map(hosts.map((h) => [hostNode(h.slug), hostNode(h.nested ? h.parent : h.slug)]));
  const merged = new Map<string, Link>();
  const add = (kind: Link['kind'], from: string, to: string) => {
    const key = `${kind}|${from}|${to}`;
    const l = merged.get(key) ?? { kind, from, to, count: 0 };
    l.count += 1;
    merged.set(key, l);
  };
  for (const item of items.values()) {
    const own = blocksOf(blocks, item.ref);
    for (const host of new Set(repoSources(own).map((b) => b.host))) {
      for (const f of item.forges) add('repo', hostNode(host), forgeNode(f));
    }
    for (const [a, b] of deployPairs(own)) add('deploy', hostNode(a.host), hostNode(b.host));
    // 凭据从存放它的主机指向所访问的平台
    for (const r of item.relations) {
      const target = nodeOf.get(r.to);
      if (r.kind !== 'accesses' || !target) continue;
      for (const host of new Set(own.map((b) => hostNode(b.host)))) if (host !== target) add('relation', host, target);
    }
  }
  return [...merged.values()];
}

/** 两端为图形或主机节点的标识 */
export interface Related {
  from: string;
  to: string;
  kind: string;
}

/** 与所选资产直接相关的连线；同一对资产的同类关系只保留一条 */
export function relatedTo(model: MapModel, ref: string): Related[] {
  const out = new Map<string, Related>();
  const add = (from: string, to: string, kind: string) => out.set(`${from}|${to}|${kind}`, { from, to, kind });
  const deployedFirst = (r: string) => blocksOf(model.blocks, r).sort((a, b) => Number(a.source === 'code') - Number(b.source === 'code'));

  if (ref.startsWith('host/')) {
    const exists = new Set(model.hosts.map((h) => hostNode(h.slug)));
    for (const h of model.hosts) {
      const [child, parent] = [hostNode(h.slug), hostNode(h.parent)];
      if (h.parent && !h.nested && exists.has(parent) && (child === ref || parent === ref)) add(child, parent, 'parent');
    }
  }
  const self = deployedFirst(ref)[0];
  for (const item of model.items.values()) {
    for (const r of item.relations) {
      if ((item.ref !== ref && r.to !== ref) || item.ref === r.to) continue;
      if (r.to.startsWith('host/')) {
        for (const b of blocksOf(model.blocks, item.ref)) add(b.id, r.to, r.kind);
        continue;
      }
      if (!self) continue;
      const outgoing = item.ref === ref;
      const others = deployedFirst(outgoing ? r.to : item.ref);
      const other = others.find((b) => b.host === self.host) ?? others[0];
      if (other) add(...(outgoing ? [self.id, other.id] as const : [other.id, self.id] as const), r.kind);
    }
  }
  return [...out.values()];
}
