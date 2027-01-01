import { useMemo, useState } from 'react';
import { Button } from '@mantine/core';
import { ChevronDown, ChevronUp } from 'lucide-react';
import { LEGEND, matchLegend, type LegendKey } from './filter';
import { CodeBadge, ItemShape, MiniHost, SystemIcon } from './MapNodes';
import type { MapModel } from './model';
import { shapeKey } from './shapes';
import type { ItemKind, Language, Machine, Purpose, Runtime, System } from './vocab';

function Sample({ kind, value }: { kind: LegendKey; value: string }) {
  const size = { w: 40, h: 26 };
  switch (kind) {
    case 'kind':
      return (
        <g className={value === 'project' ? 'lang-typescript' : `lang-${value}`}>
          <ItemShape {...size} shape={shapeKey({ kind: value as ItemKind, purpose: 'other' })} language="none" runtime={null} />
        </g>
      );
    case 'purpose':
      return <g className="lang-none"><ItemShape {...size} shape={value as Purpose} language="none" runtime={null} /></g>;
    case 'language':
      return <g className={`lang-${value}`}><ItemShape {...size} shape="other" language={value as Language} runtime={null} /></g>;
    case 'runtime':
      return <g className="lang-typescript"><ItemShape {...size} shape="other" language="typescript" runtime={value as Runtime} /></g>;
    case 'source':
      return (
        <g className={`map-block lang-typescript ${value}`}>
          {value === 'code' ? (
            <ItemShape {...size} shape="other" language="typescript" runtime={null} />
          ) : (
            <g transform="translate(20 13) scale(1.5)"><CodeBadge /></g>
          )}
        </g>
      );
    case 'machine':
      return <g className="sys-retired"><MiniHost machine={value as Machine} /></g>;
    case 'system':
      return (
        <g className={`sys-${value}`}>
          <rect className="map-head" width={40} height={26} />
          <g transform="translate(12 3)"><SystemIcon system={value as System} /></g>
        </g>
      );
  }
}

interface MapLegendProps {
  model: MapModel;
  filter: string;
  onFilter: (filter: string) => void;
}

/** 图例同时是筛选按钮；地图中没有用到的取值不列出 */
export function MapLegend({ model, filter, onFilter }: MapLegendProps) {
  const [open, setOpen] = useState(() => window.innerWidth > 860);
  const groups = useMemo(
    () =>
      (Object.keys(LEGEND) as LegendKey[])
        .map((key) => ({
          key,
          label: LEGEND[key].label,
          items: Object.entries(LEGEND[key].items)
            .map(([value, label]) => ({ value, label, count: matchLegend(model, key, value).size }))
            .filter((i) => i.count > 0),
        }))
        .filter((g) => g.items.length > 0),
    [model],
  );

  return (
    <section className="map-legend" aria-label="图例与筛选">
      <Button
        className="map-legend-toggle"
        size="compact-sm"
        variant="subtle"
        color="gray"
        aria-expanded={open}
        rightSection={open ? <ChevronDown size={14} /> : <ChevronUp size={14} />}
        onClick={() => setOpen(!open)}
      >
        图例
      </Button>
      {open && (
        <div className="map-legend-groups">
          {groups.map((g) => (
            <div key={g.key} className="map-legend-group" role="group" aria-label={g.label}>
              <strong>{g.label}</strong>
              {g.items.map((i) => {
                const id = `${g.key}:${i.value}`;
                return (
                  <button key={id} type="button" aria-pressed={filter === id} title={`${i.count} 处`} onClick={() => onFilter(filter === id ? '' : id)}>
                    <svg viewBox="-2 -2 44 30" aria-hidden="true">
                      <Sample kind={g.key} value={i.value} />
                    </svg>
                    {i.label}
                  </button>
                );
              })}
            </div>
          ))}
        </div>
      )}
    </section>
  );
}
