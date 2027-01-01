import { readRecords } from './spec';

export interface Relation {
  /** 目标资产，形如 project/<标识> */
  to: string;
  kind: string;
  note: string;
}

const text = (v: unknown) => (typeof v === 'string' ? v.trim() : '');

/** 汇总 relations、credential_refs 与凭据的 target_host；relations 的目标只写标识时指项目 */
export function readRelations(spec: Record<string, unknown>): Relation[] {
  const credentials = Array.isArray(spec.credential_refs) ? spec.credential_refs.map(text).filter(Boolean) : [];
  const target = text(spec.target_host).toLowerCase();
  return [
    ...readRecords(spec, 'relations').flatMap((r) => {
      const to = text(r.to).toLowerCase();
      return to ? [{ to: to.includes('/') ? to : `project/${to}`, kind: text(r.kind), note: text(r.note) }] : [];
    }),
    ...credentials.map((c) => ({ to: `credential/${c.toLowerCase()}`, kind: 'credential', note: '' })),
    ...(target ? [{ to: `host/${target}`, kind: 'accesses', note: '' }] : []),
  ];
}
