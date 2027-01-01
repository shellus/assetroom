import { useEffect, useState } from 'react';
import { Link, useLocation } from 'react-router-dom';
import type { Asset } from '../api/types';
import { RELATIONS } from '../map/vocab';
import { loadAllAssets } from '../utils/assets';
import { readRelations } from '../utils/relations';
import { Disclosure } from './Disclosure';

interface RelationListProps {
  asset: Asset;
  linkTo: (kind: string, slug: string) => string;
}

/** 只读列出依赖；关系由 Agent 维护，这里负责让人看到并发现指向不存在资产的关系 */
export function RelationList({ asset, linkTo }: RelationListProps) {
  const location = useLocation();
  const relations = readRelations(asset.spec);
  const count = relations.length;
  const [titles, setTitles] = useState<Map<string, string> | null>(null);

  useEffect(() => {
    if (count === 0) return;
    let active = true;
    Promise.all([loadAllAssets(), loadAllAssets({ archived: true })]).then(
      ([current, archived]) => {
        if (!active) return;
        setTitles(new Map([
          ...archived.map((a) => [`${a.kind}/${a.slug}`, `${a.title}（已归档）`] as const),
          ...current.map((a) => [`${a.kind}/${a.slug}`, a.title] as const),
        ]));
      },
      // 名称加载失败时仍按标识显示，不误报为不存在
      () => undefined,
    );
    return () => {
      active = false;
    };
  }, [count]);

  if (count === 0) return null;
  const missing = titles ? relations.filter((r) => !titles.has(r.to)).length : 0;
  const embedded = location.pathname !== `/assets/${asset.kind}/${encodeURIComponent(asset.slug)}`;

  return (
    <Disclosure label={`依赖与关联 ${count} 项`} hint={missing > 0 ? `${missing} 项指向不存在的资产` : undefined}>
      <ul className="record-list">
        {relations.map((r, i) => {
          const slash = r.to.indexOf('/');
          const lost = titles !== null && !titles.has(r.to);
          return (
            <li key={i}>
              <span>
                {RELATIONS[r.kind] ?? r.kind}{' '}
                {lost ? (
                  <span className="pill warn">{r.to} 不存在</span>
                ) : (
                  <Link to={linkTo(r.to.slice(0, slash), r.to.slice(slash + 1))} replace={embedded} state={embedded ? location.state : undefined}>
                    {titles?.get(r.to) ?? r.to}
                  </Link>
                )}
              </span>
              {r.note && <span className="text-muted">{r.note}</span>}
            </li>
          );
        })}
      </ul>
    </Disclosure>
  );
}
