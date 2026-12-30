import { adminApi } from '../api/client';
import type { AssetSummary } from '../api/types';

const PAGE = 500;

/** 列表接口单次最多返回 500 条，逐页取完 */
export async function loadAllAssets(archived = false): Promise<AssetSummary[]> {
  const out: AssetSummary[] = [];
  for (;;) {
    const res = await adminApi.listAssets({ archived, limit: PAGE, offset: out.length });
    out.push(...res.assets);
    if (res.assets.length === 0 || out.length >= res.total) return out;
  }
}
