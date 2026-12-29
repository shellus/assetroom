import type { AssetRef } from '../api/types';

export function parseAssetRefList(list: string[]): AssetRef[] {
  const out: AssetRef[] = [];
  for (const item of list) {
    const [k, s] = item.trim().toLowerCase().split('/', 2);
    if (k && s) {
      out.push({ kind: k, slug: s });
    }
  }
  return out;
}
