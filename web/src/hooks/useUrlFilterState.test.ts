import { describe, expect, it } from 'vitest';
import { readStoredFilters, resolveInitialFilters, writeStoredFilters } from './useUrlFilterState';

function createMemoryStorage() {
  const map = new Map<string, string>();
  return {
    getItem: (k: string) => map.get(k) ?? null,
    setItem: (k: string, v: string) => {
      map.set(k, v);
    },
    removeItem: (k: string) => {
      map.delete(k);
    },
  };
}

describe('useUrlFilterState URL & localStorage persistence rules', () => {
  const schema = {
    defaults: { kind: '', tag: '', q: '', page: '1' },
    validate: {
      page: (v: string) => (/^[1-9]\d*$/.test(v) ? v : null),
    },
    resetOnFilterChange: { page: '1' },
  };

  it('prefers explicit URL query parameters over stale localStorage records', () => {
    const storage = createMemoryStorage();
    writeStoredFilters(storage, 'assetroom.assets.v1', { kind: 'host', tag: 'company', q: '', page: '3' }, schema.defaults);

    const sp = new URLSearchParams('kind=project&page=2');
    const resolved = resolveInitialFilters(sp, storage, 'assetroom.assets.v1', schema);
    expect(resolved.hasUrlParams).toBe(true);
    expect(resolved.shouldReplaceUrl).toBe(false);
    expect(resolved.values).toEqual({ kind: 'project', tag: '', q: '', page: '2' });
  });

  it('restores saved filters via history replace when URL has no parameters', () => {
    const storage = createMemoryStorage();
    writeStoredFilters(storage, 'assetroom.assets.v1', { kind: 'credential', tag: 'personal', q: 'api', page: '2' }, schema.defaults);

    const resolved = resolveInitialFilters(new URLSearchParams(), storage, 'assetroom.assets.v1', schema);
    expect(resolved.shouldReplaceUrl).toBe(true);
    expect(resolved.values).toEqual({ kind: 'credential', tag: 'personal', q: 'api', page: '2' });
  });

  it('cleans up corrupted or incompatible localStorage payloads gracefully', () => {
    const storage = createMemoryStorage();
    storage.setItem('assetroom.assets.v1', '{"v":999,"params":{"kind":"project"}}');
    expect(readStoredFilters(storage, 'assetroom.assets.v1', schema)).toBeNull();
    expect(storage.getItem('assetroom.assets.v1')).toBeNull();
  });
});
