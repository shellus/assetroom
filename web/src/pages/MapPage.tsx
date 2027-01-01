import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { ActionIcon, Button, Loader, Select } from '@mantine/core';
import { Maximize, Minus, Plus, RotateCcw, Search } from 'lucide-react';
import { useLocation, useNavigate, useSearchParams } from 'react-router-dom';
import { adminApi } from '../api/client';
import type { AdminMeta, AssetMapData } from '../api/types';
import { AssetDrawer } from '../components/AssetDrawer';
import { useUrlFilterState } from '../hooks/useUrlFilterState';
import { isHostFilter, matchLegend, parseFilter } from '../map/filter';
import { autoLayout, buildNodes, type MapNode } from '../map/layout';
import { MapCanvas, type MapCanvasHandle } from '../map/MapCanvas';
import { MapLegend } from '../map/MapLegend';
import { buildModel } from '../map/model';
import { ITEM_KINDS, type ItemKind } from '../map/vocab';
import { friendlyError } from '../utils/format';
import '../map/map.css';

interface MapPageProps {
  meta: AdminMeta | null;
  onMetaRefresh: () => void;
}

/** 按自动布局结果缓存已移动的节点对象 */
const placedCache = new WeakMap<MapNode[], Map<string, MapNode>>();

/** 与 .asset-drawer 的宽度一致 */
const DRAWER_WIDTH = 480;

export function MapPage({ meta, onMetaRefresh }: MapPageProps) {
  const navigate = useNavigate();
  const location = useLocation();
  const [searchParams] = useSearchParams();
  const canvasRef = useRef<MapCanvasHandle>(null);

  const { filters, setFilters } = useUrlFilterState('assetroom.map.v1', {
    defaults: { show: '' },
    validate: { show: (v) => (parseFilter(v) ? v : null) },
  });

  const [data, setData] = useState<{ assets: AssetMapData; positions: AssetMapData['positions'] } | null>(null);
  const [error, setError] = useState('');

  const load = useCallback(async () => {
    try {
      const assets = await adminApi.getMap();
      setData({ assets, positions: assets.positions });
      setError('');
    } catch (err) {
      setError(friendlyError(err, '地图加载失败'));
    }
  }, []);
  useEffect(() => {
    void load();
  }, [load]);

  // 拖动只改变 positions，资产内容不变时不重新计算布局
  const assets = data?.assets;
  const model = useMemo(() => (assets ? buildModel(assets) : null), [assets]);
  const base = useMemo(() => {
    if (!model) return [];
    const nodes = buildNodes(model);
    const at = autoLayout(nodes, model);
    return nodes.map((n) => ({ ...n, ...at[n.id] }));
  }, [model]);
  const positions = data?.positions;
  // 没有移动的节点保持同一对象，拖动时只重绘被拖的那个
  const nodes = useMemo(() => {
    const cache = placedCache.get(base) ?? new Map<string, MapNode>();
    placedCache.set(base, cache);
    return base.map((n) => {
      const p = positions?.[n.id];
      if (!p) return n;
      const old = cache.get(n.id);
      if (old && old.x === p.x && old.y === p.y) return old;
      const next = { ...n, ...p };
      cache.set(n.id, next);
      return next;
    });
  }, [base, positions]);

  const filter = parseFilter(filters.show);
  const matched = useMemo(() => {
    const f = parseFilter(filters.show);
    return f && model ? matchLegend(model, f.key, f.value) : null;
  }, [filters.show, model]);

  const open = searchParams.get('open') ?? '';
  const slash = open.indexOf('/');
  const openKind = open.slice(0, Math.max(0, slash));
  const openSlug = open.slice(slash + 1);
  const inDrawer = Boolean((location.state as { drawer?: boolean } | null)?.drawer);

  const drawerHref = (kind: string, slug: string) => {
    const next = new URLSearchParams(searchParams);
    next.set('open', `${kind}/${slug}`);
    return `/map?${next}`;
  };
  const pick = (target: { kind: string; slug: string } | null) => {
    if (target) {
      if (open === `${target.kind}/${target.slug}`) return;
      navigate(drawerHref(target.kind, target.slug), { replace: Boolean(open), state: { drawer: open ? inDrawer : true } });
    } else if (open) {
      if (inDrawer) navigate(-1);
      else {
        const next = new URLSearchParams(searchParams);
        next.delete('open');
        navigate(`/map?${next}`, { replace: true });
      }
    }
  };

  const move = (id: string, at: { x: number; y: number }, done: boolean) => {
    setData((d) => d && { ...d, positions: { ...d.positions, [id]: at } });
    if (!done) return;
    adminApi.saveMapPositions({ [id]: at }).then(
      () => setError(''),
      (err) => setError(friendlyError(err, '位置没有保存')),
    );
  };

  const reset = async () => {
    if (!window.confirm('要恢复自动排列吗？所有手动拖动过的位置都会清除。')) return;
    try {
      await adminApi.resetMapPositions();
      setData((d) => d && { ...d, positions: {} });
      setError('');
    } catch (err) {
      setError(friendlyError(err, '重置失败'));
    }
  };

  const options = useMemo(
    () =>
      model
        ? [
            // 没有登记位置的数据指针和凭据不在图上，不列出
            ...(Object.keys(ITEM_KINDS) as ItemKind[]).map((kind) => ({
              group: ITEM_KINDS[kind],
              items: [...model.items.values()]
                .filter((i) => i.kind === kind && (kind === 'project' || i.instances.length > 0))
                .map((i) => ({ value: i.ref, label: i.title })),
            })),
            { group: '主机', items: model.hosts.map((h) => ({ value: `host/${h.slug}`, label: h.title })) },
          ]
        : [],
    [model],
  );

  const search = (value: string | null) => {
    if (!value) return;
    const at = value.indexOf('/');
    canvasRef.current?.reveal(value);
    pick({ kind: value.slice(0, at), slug: value.slice(at + 1) });
  };

  return (
    <div className="map-page">
      <h1 className="map-title">资产地图</h1>
      <div className="map-toolbar">
        <Select
          className="map-search"
          aria-label="搜索主机、项目或凭据"
          placeholder="搜索主机、项目或凭据"
          leftSection={<Search size={16} />}
          searchable
          selectFirstOptionOnChange
          nothingFoundMessage="没有找到"
          data={options}
          value={null}
          filter={({ options: groups, search: q }) => {
            const word = q.trim().toLowerCase();
            return groups.flatMap((g) => {
              if (!('group' in g)) return [];
              const items = g.items.filter((i) => `${i.label} ${i.value}`.toLowerCase().includes(word));
              return items.length > 0 ? [{ ...g, items }] : [];
            });
          }}
          onChange={search}
        />
        <div className="map-zoom">
          <ActionIcon variant="default" size={36} aria-label="缩小" title="缩小" onClick={() => canvasRef.current?.zoom(1 / 1.3)}>
            <Minus size={16} />
          </ActionIcon>
          <ActionIcon variant="default" size={36} aria-label="放大" title="放大" onClick={() => canvasRef.current?.zoom(1.3)}>
            <Plus size={16} />
          </ActionIcon>
          <Button variant="default" leftSection={<Maximize size={15} />} onClick={() => canvasRef.current?.fit()}>
            看全图
          </Button>
          {positions && Object.keys(positions).length > 0 && (
            <Button variant="default" leftSection={<RotateCcw size={15} />} onClick={() => void reset()}>
              重置位置
            </Button>
          )}
        </div>
      </div>
      {error && (
        <div className="notice-bar error map-error" role="alert">
          {error}
          {!data && (
            <Button size="compact-sm" variant="default" onClick={() => void load()}>
              重试
            </Button>
          )}
        </div>
      )}
      <div className="map-stage">
        {model && model.hosts.length > 0 && (
          <MapCanvas
            ref={canvasRef}
            model={model}
            nodes={nodes}
            matched={matched}
            wholeHosts={filter !== null && isHostFilter(filter.key)}
            selected={openKind === 'host' || model.items.has(open) ? open : ''}
            drawerWidth={DRAWER_WIDTH}
            onPick={pick}
            onMove={move}
          />
        )}
        {model && model.hosts.length === 0 && <p className="map-empty">还没有登记主机。在资产库新建主机和项目后，这里会显示它们的关系。</p>}
        {!model && !error && (
          <div className="map-empty">
            <Loader size="sm" />
          </div>
        )}
      </div>
      {model && model.hosts.length > 0 && (
        <MapLegend
          model={model}
          filter={filters.show}
          onFilter={(show) => setFilters({ show }, { replace: true })}
        />
      )}
      {openKind && openSlug && (
        <AssetDrawer
          kind={openKind}
          slug={openSlug}
          meta={meta}
          backLabel="返回地图"
          linkTo={drawerHref}
          onClose={() => pick(null)}
          onChanged={() => {
            void load();
            onMetaRefresh();
          }}
        />
      )}
    </div>
  );
}
