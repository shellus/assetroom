import { useCallback, useEffect, useMemo, useRef } from 'react';
import { useSearchParams } from 'react-router-dom';

const STORAGE_VERSION = 1;

interface StoredFilterRecord {
  v: number;
  params: Record<string, string>;
}

export type FilterValueMap = Record<string, string>;

export interface FilterSchema<T extends FilterValueMap> {
  defaults: T;
  validate?: Partial<{ [K in keyof T]: (raw: string) => string | null }>;
  resetOnFilterChange?: Partial<T>;
}

export function readStoredFilters<T extends FilterValueMap>(
  storage: Pick<Storage, 'getItem' | 'removeItem'> | null,
  storageKey: string,
  schema: FilterSchema<T>,
): Partial<T> | null {
  if (!storage) return null;
  try {
    const raw = storage.getItem(storageKey);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as Partial<StoredFilterRecord>;
    if (!parsed || parsed.v !== STORAGE_VERSION || typeof parsed.params !== 'object' || !parsed.params) {
      storage.removeItem(storageKey);
      return null;
    }
    const valid: Partial<T> = {};
    let hasAny = false;
    for (const key of Object.keys(schema.defaults) as Array<keyof T>) {
      const val = parsed.params[key as string];
      if (typeof val !== 'string' || val === '') continue;
      const validator = schema.validate?.[key];
      const normalized = validator ? validator(val) : val;
      if (normalized !== null && normalized !== undefined && normalized !== '') {
        valid[key] = normalized as T[keyof T];
        hasAny = true;
      }
    }
    if (!hasAny) {
      storage.removeItem(storageKey);
      return null;
    }
    return valid;
  } catch {
    try {
      storage.removeItem(storageKey);
    } catch {
      // ignore storage errors
    }
    return null;
  }
}

export function writeStoredFilters<T extends FilterValueMap>(
  storage: Pick<Storage, 'setItem' | 'removeItem'> | null,
  storageKey: string,
  values: T,
  defaults: T,
): void {
  if (!storage) return;
  try {
    const toStore: Record<string, string> = {};
    let hasNonDefault = false;
    for (const key of Object.keys(defaults)) {
      const val = values[key];
      if (val !== undefined && val !== '' && val !== defaults[key]) {
        toStore[key] = val;
        hasNonDefault = true;
      }
    }
    if (!hasNonDefault) {
      storage.removeItem(storageKey);
    } else {
      const payload: StoredFilterRecord = { v: STORAGE_VERSION, params: toStore };
      storage.setItem(storageKey, JSON.stringify(payload));
    }
  } catch {
    // localStorage 不可用时静默回退
  }
}

export function resolveInitialFilters<T extends FilterValueMap>(
  searchParams: URLSearchParams,
  storage: Pick<Storage, 'getItem' | 'setItem' | 'removeItem'> | null,
  storageKey: string,
  schema: FilterSchema<T>,
): { values: T; shouldReplaceUrl: boolean; hasUrlParams: boolean } {
  const keys = Object.keys(schema.defaults) as Array<keyof T>;
  let hasUrlParams = false;
  const fromUrl: Partial<T> = {};

  for (const key of keys) {
    if (!searchParams.has(key as string)) continue;
    hasUrlParams = true;
    const raw = searchParams.get(key as string) ?? '';
    const validator = schema.validate?.[key];
    const normalized = validator ? validator(raw) : raw;
    if (normalized !== null && normalized !== undefined && normalized !== '') {
      fromUrl[key] = normalized as T[keyof T];
    }
  }

  if (hasUrlParams) {
    const merged = { ...schema.defaults, ...fromUrl };
    return { values: merged, shouldReplaceUrl: false, hasUrlParams: true };
  }

  const stored = readStoredFilters(storage, storageKey, schema);
  if (stored) {
    const merged = { ...schema.defaults, ...stored };
    return { values: merged, shouldReplaceUrl: true, hasUrlParams: false };
  }

  return { values: { ...schema.defaults }, shouldReplaceUrl: false, hasUrlParams: false };
}

function getSafeLocalStorage(): Storage | null {
  try {
    return window.localStorage;
  } catch {
    return null;
  }
}

export function useUrlFilterState<T extends FilterValueMap>(
  storageKey: string,
  schema: FilterSchema<T>,
) {
  const [searchParams, setSearchParams] = useSearchParams();
  const schemaRef = useRef(schema);
  schemaRef.current = schema;
  // 保存的筛选只在进入页面时恢复一次；之后以网址为准，否则浏览器后退会被带回原来的筛选
  const mountedRef = useRef(false);
  const restoreFrom = () => (mountedRef.current ? null : getSafeLocalStorage());

  const resolution = useMemo(
    () => resolveInitialFilters(searchParams, restoreFrom(), storageKey, schemaRef.current),
    [searchParams, storageKey],
  );

  useEffect(() => {
    mountedRef.current = true;
    const storage = getSafeLocalStorage();
    if (resolution.shouldReplaceUrl) {
      const next = new URLSearchParams(searchParams);
      for (const [k, v] of Object.entries(resolution.values)) {
        if (v !== '' && v !== schemaRef.current.defaults[k]) {
          next.set(k, v);
        } else {
          next.delete(k);
        }
      }
      setSearchParams(next, { replace: true });
    } else {
      writeStoredFilters(storage, storageKey, resolution.values, schemaRef.current.defaults);
    }
  }, [resolution, searchParams, setSearchParams, storageKey]);

  const setFilters = useCallback(
    (patch: Partial<T>, opts?: { replace?: boolean; skipReset?: boolean }) => {
      const current = resolveInitialFilters(
        searchParams,
        null,
        storageKey,
        schemaRef.current,
      ).values;

      const merged: T = { ...current, ...patch };
      if (!opts?.skipReset && schemaRef.current.resetOnFilterChange) {
        for (const [rk, rv] of Object.entries(schemaRef.current.resetOnFilterChange)) {
          if (!(rk in patch) && rv !== undefined) {
            (merged as Record<string, string>)[rk] = rv;
          }
        }
      }

      const next = new URLSearchParams(searchParams);
      for (const key of Object.keys(schemaRef.current.defaults)) {
        const val = merged[key];
        if (val !== undefined && val !== '' && val !== schemaRef.current.defaults[key]) {
          next.set(key, val);
        } else {
          next.delete(key);
        }
      }

      writeStoredFilters(getSafeLocalStorage(), storageKey, merged, schemaRef.current.defaults);
      setSearchParams(next, { replace: opts?.replace ?? false });
    },
    [searchParams, setSearchParams, storageKey],
  );

  const clearFilters = useCallback(() => {
    const next = new URLSearchParams(searchParams);
    for (const key of Object.keys(schemaRef.current.defaults)) {
      next.delete(key);
    }
    const storage = getSafeLocalStorage();
    if (storage) {
      try {
        storage.removeItem(storageKey);
      } catch {
        // ignore
      }
    }
    setSearchParams(next, { replace: false });
  }, [searchParams, setSearchParams, storageKey]);

  const hasActiveFilters = useMemo(() => {
    for (const key of Object.keys(schemaRef.current.defaults)) {
      if (resolution.values[key] !== schemaRef.current.defaults[key]) {
        return true;
      }
    }
    return false;
  }, [resolution.values]);

  return {
    filters: resolution.values,
    setFilters,
    clearFilters,
    hasActiveFilters,
  };
}
