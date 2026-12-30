import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  ActionIcon,
  Button,
  Checkbox,
  FileInput,
  Modal,
  Select,
  Switch,
  TagsInput,
  TextInput,
} from '@mantine/core';
import { Link, useLocation, useNavigate, useSearchParams } from 'react-router-dom';
import {
  Archive,
  ChevronDown,
  ChevronUp,
  LayoutGrid,
  ListChecks,
  Lock,
  Plus,
  RefreshCw,
  Search,
  Tag,
  Tags,
  Trash2,
  type LucideIcon,
} from 'lucide-react';
import { adminApi, buildTarGzFromBrowserFiles } from '../api/client';
import type { AdminMeta, AssetKind, AssetSummary } from '../api/types';
import { AssetAvatar } from '../components/AssetAvatar';
import { AssetDrawer } from '../components/AssetDrawer';
import { groupIcon } from '../components/groupIcon';
import { KIND_ICONS } from '../components/KindIcon';
import { SpecEditor } from '../components/SpecEditor';
import { useUrlFilterState } from '../hooks/useUrlFilterState';
import {
  ALL_KINDS,
  friendlyError,
  KIND_HINTS,
  KIND_LABELS,
  TAG_INPUT_HINT,
  tagLabel,
} from '../utils/format';
import { loadAllAssets } from '../utils/assets';
import { assetStatus, groupLabel, groupProjects, matchesKeyword } from '../utils/group';
import { initialSpec, requireSpec, specToText } from '../utils/spec';

/** “全部”里每组先显示的行数 */
const PREVIEW_ROWS = 2;

/** 搜索时另列的非在用资产；下划线开头，不与 system: 标签的分组重名 */
const INACTIVE_SECTIONS = [
  { status: 'archived', key: '_archived', label: '已归档', icon: Archive },
  { status: 'deleted', key: '_deleted', label: '已删除', icon: Trash2 },
] as const;

interface Section {
  id: string;
  label: string;
  icon: LucideIcon;
  items: AssetSummary[];
  filter: { group: string; kind: string };
}

interface AssetsPageProps {
  meta: AdminMeta | null;
  onMetaRefresh: () => void;
}

export function AssetsPage({ meta, onMetaRefresh }: AssetsPageProps) {
  const navigate = useNavigate();
  const location = useLocation();
  const [searchParams] = useSearchParams();

  const { filters, setFilters } = useUrlFilterState('assetroom.assets.v1', {
    defaults: {
      kind: '',
      tag: '',
      untagged: '',
      archived: '',
      q: '',
      group: '',
    },
    validate: {
      kind: (v) => (ALL_KINDS.includes(v as AssetKind) ? v : null),
      untagged: (v) => (v === '1' ? '1' : null),
      archived: (v) => (v === '1' ? '1' : null),
      group: (v) => (/^[a-z0-9._-]+$/.test(v) ? v : null),
    },
  });

  const [keywordDraft, setKeywordDraft] = useState(filters.q);
  useEffect(() => {
    setKeywordDraft(filters.q);
  }, [filters.q]);

  const [assets, setAssets] = useState<AssetSummary[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const listRef = useRef<HTMLDivElement>(null);

  const [showFilters, setShowFilters] = useState(false);
  const filtersOpen = showFilters || filters.tag !== '' || filters.untagged === '1' || filters.archived === '1';

  // 批量选择与批量打标签
  const [selecting, setSelecting] = useState(false);
  const [selectedKeys, setSelectedKeys] = useState<Record<string, boolean>>({});
  const [batchAddTags, setBatchAddTags] = useState<string[]>([]);
  const [batchRemoveTags, setBatchRemoveTags] = useState<string[]>([]);
  const [batchSaving, setBatchSaving] = useState(false);

  // 新建资产弹窗
  const [createOpen, setCreateOpen] = useState(false);
  const [newKind, setNewKind] = useState<AssetKind>('project');
  const [newSlug, setNewSlug] = useState('');
  const [newTitle, setNewTitle] = useState('');
  const [newSummary, setNewSummary] = useState('');
  const [newTags, setNewTags] = useState<string[]>(['personal']);
  const [newSpecText, setNewSpecText] = useState(() => specToText(initialSpec('project')));
  const [newFiles, setNewFiles] = useState<File[]>([]);
  const [creating, setCreating] = useState(false);
  const [createErr, setCreateErr] = useState('');

  const loadList = useCallback(async () => {
    setLoading(true);
    setError('');
    try {
      const [active, archived] = await Promise.all([
        loadAllAssets({ include_deleted: true }),
        loadAllAssets({ archived: true }),
      ]);
      setAssets([...active, ...archived]);
    } catch (err) {
      setError(friendlyError(err, '资产列表加载失败'));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadList();
  }, [loadList]);

  const applyKeyword = () => {
    const trimmed = keywordDraft.trim();
    if (trimmed !== filters.q) {
      // 搜索范围是全部资产，不受当前分组限制
      setFilters({ q: trimmed, group: '', kind: '' });
    }
  };

  const matched = useMemo(
    () =>
      assets.filter((a) => {
        const status = assetStatus(a);
        // 平时只列在用资产；搜索时连同已归档、已删除的一起找，已删除的不能批量改标签
        const inScope =
          filters.archived === '1'
            ? status === 'archived'
            : status === 'active' || (filters.q !== '' && !(selecting && status === 'deleted'));
        return (
          inScope &&
          (!filters.tag || a.tags.includes(filters.tag)) &&
          (filters.untagged !== '1' || a.tags.length === 0) &&
          matchesKeyword(a, filters.q)
        );
      }),
    [assets, filters.tag, filters.untagged, filters.archived, filters.q, selecting],
  );

  // 每组一个标签：项目按用途分组，其余按类型
  const sections = useMemo<Section[]>(() => {
    const main = filters.archived === '1' ? matched : matched.filter((a) => assetStatus(a) === 'active');
    const inactive = filters.archived === '1' ? [] : INACTIVE_SECTIONS;
    return [
      ...groupProjects(main.filter((a) => a.kind === 'project')).map((g) => ({
        id: `group/${g.key}`,
        label: groupLabel(g.key),
        icon: groupIcon(g.key),
        items: g.items,
        filter: { group: g.key, kind: '' },
      })),
      ...ALL_KINDS.filter((k) => k !== 'project')
        .map((k) => ({
          id: `kind/${k}`,
          label: KIND_LABELS[k],
          icon: KIND_ICONS[k],
          items: main.filter((a) => a.kind === k),
          filter: { group: '', kind: k as string },
        }))
        .filter((s) => s.items.length > 0),
      ...inactive
        .map((s) => ({
          id: `group/${s.key}`,
          label: s.label,
          icon: s.icon,
          items: matched.filter((a) => assetStatus(a) === s.status),
          filter: { group: s.key, kind: '' },
        }))
        .filter((s) => s.items.length > 0),
    ];
  }, [matched, filters.archived]);

  const activeId = filters.group ? `group/${filters.group}` : filters.kind ? `kind/${filters.kind}` : '';
  const showAll = activeId === '';
  const visible = useMemo(
    () =>
      sections.filter(
        (s) => showAll || s.id === activeId || (activeId === 'kind/project' && s.id.startsWith('group/') && !s.id.startsWith('group/_')),
      ),
    [sections, showAll, activeId],
  );
  const items = useMemo(() => visible.flatMap((s) => s.items), [visible]);

  // 右侧面板里打开的资产，记在网址里，刷新和后退都有效
  const openRef = searchParams.get('open') ?? '';
  const [openKind, openSlug] = openRef.split('/');
  const drawerOpen = Boolean(openKind && openSlug) && !selecting;
  const switchTo = (group: string, kind: string) => {
    if (group !== filters.group || kind !== filters.kind) setFilters({ group, kind });
    // 滚动较深时切换分组，从新内容的开头看起
    const top = listRef.current?.getBoundingClientRect().top ?? 0;
    if (top < 0) listRef.current?.scrollIntoView({ block: 'start' });
  };
  const drawerHref = (kind: string, slug: string) => {
    const next = new URLSearchParams(searchParams);
    next.set('open', `${kind}/${slug}`);
    return `/assets?${next}`;
  };
  const closeDrawer = () => {
    if ((location.state as { drawer?: boolean } | null)?.drawer) {
      navigate(-1);
      return;
    }
    const next = new URLSearchParams(searchParams);
    next.delete('open');
    navigate(`/assets?${next}`, { replace: true });
  };

  const tagSuggestions = useMemo(() => {
    const base = new Set(['personal', 'company', 'common', 'sensitive']);
    for (const t of meta?.tags ?? []) {
      base.add(t.tag);
    }
    return Array.from(base);
  }, [meta]);

  const tagSelectOptions = useMemo(() => {
    const opts = [{ value: '', label: '全部标签' }];
    for (const t of meta?.tags ?? []) {
      opts.push({ value: t.tag, label: `${tagLabel(t.tag)} (${t.count})` });
    }
    return opts;
  }, [meta]);

  const selectedRefs = useMemo(() => {
    return Object.entries(selectedKeys)
      .filter(([, v]) => v)
      .map(([k]) => {
        const [kind, slug] = k.split('/');
        return { kind, slug };
      });
  }, [selectedKeys]);

  const allSelected =
    items.length > 0 && items.every((it) => selectedKeys[`${it.kind}/${it.slug}`]);

  const toggleSelectAll = (checked: boolean) => {
    setSelectedKeys((prev) => {
      const next = { ...prev };
      for (const it of items) {
        const key = `${it.kind}/${it.slug}`;
        if (checked) {
          next[key] = true;
        } else {
          delete next[key];
        }
      }
      return next;
    });
  };

  const stopSelecting = () => {
    setSelecting(false);
    setSelectedKeys({});
  };

  const handleBatchApply = async () => {
    if (selectedRefs.length === 0 || (batchAddTags.length === 0 && batchRemoveTags.length === 0)) return;
    setBatchSaving(true);
    setError('');
    try {
      await adminApi.batchTags(selectedRefs, batchAddTags, batchRemoveTags);
      stopSelecting();
      setBatchAddTags([]);
      setBatchRemoveTags([]);
      await loadList();
      onMetaRefresh();
    } catch (err) {
      setError(friendlyError(err, '标签更新失败'));
    } finally {
      setBatchSaving(false);
    }
  };

  const handleOpenCreate = () => {
    const kind = (filters.kind as AssetKind) || 'project';
    setNewKind(kind);
    setNewSlug('');
    setNewTitle('');
    setNewSummary('');
    setNewTags(['personal']);
    setNewSpecText(specToText(initialSpec(kind)));
    setNewFiles([]);
    setCreateErr('');
    setCreateOpen(true);
  };

  const handleCreateSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setCreating(true);
    setCreateErr('');
    try {
      const specObj = requireSpec(newSpecText);
      const slug = newSlug.trim().toLowerCase();
      if (newFiles.length > 0) {
        let archiveBlob: Blob;
        if (
          newFiles.length === 1 &&
          (newFiles[0].name.endsWith('.tar.gz') || newFiles[0].name.endsWith('.tgz')) &&
          newKind !== 'file'
        ) {
          archiveBlob = newFiles[0];
        } else {
          archiveBlob = await buildTarGzFromBrowserFiles(newFiles);
        }
        const created = await adminApi.uploadArchive(newKind, slug, archiveBlob, {
          base_revision: 0,
          title: newTitle.trim() || slug,
          summary: newSummary.trim(),
          tags: newTags,
          note: '在网页上传创建',
        });
        if (Object.keys(specObj).length > 0) {
          await adminApi.putAsset(newKind, slug, {
            base_revision: created.revision,
            title: created.title,
            summary: created.summary,
            tags: created.tags,
            spec: specObj,
            change_note: '补充基本信息',
          });
        }
      } else {
        await adminApi.putAsset(newKind, slug, {
          base_revision: 0,
          title: newTitle.trim() || slug,
          summary: newSummary.trim(),
          tags: newTags,
          spec: specObj,
          change_note: '在网页创建',
        });
      }
      setCreateOpen(false);
      await loadList();
      onMetaRefresh();
      navigate(drawerHref(newKind, slug), { state: { drawer: true } });
    } catch (err) {
      setCreateErr(friendlyError(err, '创建失败'));
    } finally {
      setCreating(false);
    }
  };

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">资产库</h1>
        </div>

        <div className="action-row">
          <ActionIcon
            variant="default"
            size={34}
            aria-label="刷新"
            title="刷新"
            loading={loading && assets.length > 0}
            onClick={() => {
              void loadList();
              onMetaRefresh();
            }}
          >
            <RefreshCw size={16} />
          </ActionIcon>
          <Button leftSection={<Plus size={16} />} onClick={handleOpenCreate}>
            添加资产
          </Button>
        </div>
      </div>

      {error && <div className="notice-bar error">{error}</div>}

      <div style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
        <div className="action-row">
          <TextInput
            aria-label="搜索资产"
            placeholder="搜索名称、标识或标签，按回车"
            leftSection={<Search size={15} />}
            value={keywordDraft}
            onChange={(e) => setKeywordDraft(e.currentTarget.value)}
            onBlur={applyKeyword}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault();
                applyKeyword();
              }
            }}
            style={{ flex: '1 1 260px' }}
          />
          <ActionIcon
            variant={filtersOpen ? 'light' : 'default'}
            size={34}
            aria-label="筛选"
            title="筛选"
            aria-expanded={filtersOpen}
            onClick={() => setShowFilters(!filtersOpen)}
          >
            <Tag size={16} />
          </ActionIcon>
          <ActionIcon
            variant={selecting ? 'light' : 'default'}
            size={34}
            aria-label={selecting ? '退出多选' : '多选'}
            title={selecting ? '退出多选' : '多选'}
            aria-pressed={selecting}
            onClick={() => (selecting ? stopSelecting() : setSelecting(true))}
          >
            <ListChecks size={16} />
          </ActionIcon>
        </div>

        {filtersOpen && (
          <div className="action-row" style={{ gap: '16px' }}>
            <Select
              aria-label="标签"
              searchable
              data={tagSelectOptions}
              value={filters.tag}
              onChange={(val) => setFilters({ tag: val ?? '' })}
              style={{ width: 230 }}
            />
            <Switch
              label="只看没有标签的"
              checked={filters.untagged === '1'}
              onChange={(e) => setFilters({ untagged: e.currentTarget.checked ? '1' : '' })}
            />
            <Switch
              label="只看已归档的项目"
              checked={filters.archived === '1'}
              onChange={(e) => {
                stopSelecting();
                setFilters({ archived: e.currentTarget.checked ? '1' : '', group: '', kind: '' });
              }}
            />
          </div>
        )}
      </div>

      {assets.length > 0 && (
        <nav className="chip-bar" aria-label="分组">
          <GroupChip icon={LayoutGrid} label="全部" count={matched.length} active={showAll} onClick={() => switchTo('', '')} />
          {sections.map((s) => (
            <GroupChip
              key={s.id}
              icon={s.icon}
              label={s.label}
              count={s.items.length}
              active={s.id === activeId}
              onClick={() => switchTo(s.filter.group, s.filter.kind)}
            />
          ))}
        </nav>
      )}

      {selecting && (
        <div className="batch-bar">
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px', fontWeight: 600, fontSize: '14px' }}>
            <Tags size={16} />
            <span>已选 {selectedRefs.length} 项</span>
            <Checkbox
              label="全选"
              checked={allSelected}
              onChange={(e) => toggleSelectAll(e.currentTarget.checked)}
              style={{ marginLeft: '8px', fontWeight: 400 }}
            />
          </div>

          <div className="action-row" style={{ flex: '1 1 460px', justifyContent: 'flex-end' }}>
            <TagsInput
              aria-label="添加标签"
              placeholder="添加标签"
              data={tagSuggestions}
              value={batchAddTags}
              onChange={setBatchAddTags}
              style={{ minWidth: 220 }}
            />
            <TagsInput
              aria-label="移除标签"
              placeholder="移除标签"
              data={tagSuggestions}
              value={batchRemoveTags}
              onChange={setBatchRemoveTags}
              style={{ minWidth: 200 }}
            />
            <Button
              loading={batchSaving}
              disabled={selectedRefs.length === 0 || (batchAddTags.length === 0 && batchRemoveTags.length === 0)}
              onClick={handleBatchApply}
            >
              更新标签
            </Button>
          </div>
        </div>
      )}

      <div ref={listRef} className="section-list">
        {loading && assets.length === 0 ? (
          <div className="panel panel-empty">正在加载…</div>
        ) : visible.length === 0 ? (
          <div className="panel panel-empty">
            {assets.length === 0 ? '这里还是空的，点击右上角“添加资产”开始。' : '没有找到符合条件的资产。'}
          </div>
        ) : (
          visible.map((s) => (
            <AssetSection
              key={s.id}
              section={s}
              preview={showAll && !selecting}
              selecting={selecting}
              openRef={drawerOpen ? openRef : ''}
              drawerHref={drawerHref}
              selectedKeys={selectedKeys}
              onToggle={(key, checked) =>
                setSelectedKeys((prev) => {
                  const next = { ...prev };
                  if (checked) next[key] = true;
                  else delete next[key];
                  return next;
                })
              }
            />
          ))
        )}
      </div>

      {drawerOpen && (
        <AssetDrawer
          kind={openKind}
          slug={openSlug}
          meta={meta}
          linkTo={drawerHref}
          onClose={closeDrawer}
          onChanged={() => {
            void loadList();
            onMetaRefresh();
          }}
        />
      )}

      <Modal opened={createOpen} onClose={() => setCreateOpen(false)} title="添加资产" size="lg">
        <form onSubmit={handleCreateSubmit} style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
          {createErr && <div className="notice-bar error">{createErr}</div>}

          <Select
            label="类型"
            description={KIND_HINTS[newKind]}
            required
            allowDeselect={false}
            data={ALL_KINDS.map((k) => ({ value: k, label: KIND_LABELS[k] }))}
            value={newKind}
            onChange={(v) => {
              const k = (v as AssetKind) || 'project';
              setNewKind(k);
              setNewSpecText(specToText(initialSpec(k)));
            }}
          />

          <TextInput
            label="名称"
            placeholder="例如：示例服务"
            required
            value={newTitle}
            onChange={(e) => setNewTitle(e.currentTarget.value)}
          />

          <TextInput
            label="标识"
            description="给 Agent 使用的英文短名，创建后不能修改"
            placeholder="例如 demo-service"
            required
            value={newSlug}
            onChange={(e) => setNewSlug(e.currentTarget.value)}
          />

          <TextInput
            label="一句话简介"
            placeholder="可选，帮助你和 Agent 快速认出它"
            value={newSummary}
            onChange={(e) => setNewSummary(e.currentTarget.value)}
          />

          <TagsInput
            label="标签"
            description={TAG_INPUT_HINT}
            data={tagSuggestions}
            value={newTags}
            onChange={setNewTags}
          />

          {(newKind === 'deploy' || newKind === 'skill' || newKind === 'file' || newKind === 'credential') && (
            <FileInput
              label={
                newKind === 'file'
                  ? '上传文件（不超过 20 MiB）'
                  : '上传文件（可选，可多选）'
              }
              placeholder="点击选择文件"
              multiple={newKind !== 'file'}
              value={newFiles}
              onChange={(val) => setNewFiles(Array.isArray(val) ? val : val ? [val] : [])}
            />
          )}

          <SpecEditor key={newKind} kind={newKind} text={newSpecText} onChange={setNewSpecText} />

          <div className="action-row" style={{ justifyContent: 'flex-end', marginTop: '4px' }}>
            <Button variant="default" onClick={() => setCreateOpen(false)}>
              取消
            </Button>
            <Button type="submit" loading={creating}>
              添加
            </Button>
          </div>
        </form>
      </Modal>
    </div>
  );
}

function HostDots({ hosts }: { hosts: string[] }) {
  return (
    <span className="host-dots" title={hosts.join('、')}>
      {hosts.slice(0, 12).map((h) => (
        <span key={h} className="host-dot" />
      ))}
      <span className="sr-only">部署在 {hosts.join('、')}</span>
    </span>
  );
}

function GroupChip({
  icon: Icon,
  label,
  count,
  active,
  onClick,
}: {
  icon: LucideIcon;
  label: string;
  count: number;
  active: boolean;
  onClick: () => void;
}) {
  return (
    <button type="button" className={active ? 'chip active' : 'chip'} aria-pressed={active} onClick={onClick}>
      <Icon size={17} aria-hidden="true" />
      <span>{label}</span>
      <span className="chip-count tabular-nums">{count}</span>
    </button>
  );
}

/** 卡片网格当前的列数，用来按整行截取 */
function useColumns(ref: React.RefObject<HTMLElement>): number {
  const [columns, setColumns] = useState(4);
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const measure = () => setColumns(getComputedStyle(el).gridTemplateColumns.split(' ').length);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, [ref]);
  return columns;
}

interface AssetSectionProps {
  section: Section;
  /** 只先显示前几行 */
  preview: boolean;
  selecting: boolean;
  openRef: string;
  drawerHref: (kind: string, slug: string) => string;
  selectedKeys: Record<string, boolean>;
  onToggle: (key: string, checked: boolean) => void;
}

function AssetSection({
  section,
  preview,
  selecting,
  openRef,
  drawerHref,
  selectedKeys,
  onToggle,
}: AssetSectionProps) {
  const gridRef = useRef<HTMLUListElement>(null);
  const columns = useColumns(gridRef);
  const refOf = (a: AssetSummary) => `${a.kind}/${a.slug}`;

  const openIndex = section.items.findIndex((a) => refOf(a) === openRef);
  const limit = columns * PREVIEW_ROWS;

  // 从编辑页返回或刷新后，让正在查看的卡片保持可见
  const [expanded, setExpanded] = useState(openIndex >= PREVIEW_ROWS);

  const collapsible = preview && section.items.length > limit;
  const shown = collapsible && !expanded ? section.items.slice(0, limit) : section.items;

  const Icon = section.icon;
  return (
    <section>
      <h2 className="section-title">
        <Icon size={18} aria-hidden="true" />
        {section.label}
        <span className="text-muted tabular-nums">{section.items.length}</span>
      </h2>
      <ul className="tile-grid" ref={gridRef}>
        {shown.map((asset) => (
          <li key={refOf(asset)}>
            <AssetTile
              asset={asset}
              href={drawerHref(asset.kind, asset.slug)}
              switching={openRef !== ''}
              active={refOf(asset) === openRef}
              selecting={selecting}
              selected={Boolean(selectedKeys[refOf(asset)])}
              onToggle={(checked) => onToggle(refOf(asset), checked)}
            />
          </li>
        ))}
      </ul>
      {collapsible && (
        <button type="button" className="more-btn" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
          {expanded ? <ChevronUp size={16} aria-hidden="true" /> : <ChevronDown size={16} aria-hidden="true" />}
          {expanded ? '收起' : `展开其余 ${section.items.length - limit} 项`}
        </button>
      )}
    </section>
  );
}

function AssetTile({
  asset,
  href,
  switching,
  active,
  selecting,
  selected,
  onToggle,
}: {
  asset: AssetSummary;
  href: string;
  /** 面板已打开：切换内容时替换历史，后退一次即可关闭面板 */
  switching: boolean;
  active: boolean;
  selecting: boolean;
  selected: boolean;
  onToggle: (checked: boolean) => void;
}) {
  const location = useLocation();
  const linkRef = useRef<HTMLAnchorElement>(null);
  useEffect(() => {
    if (active) linkRef.current?.scrollIntoView({ block: 'nearest' });
  }, [active]);

  const body = (
    <>
      <AssetAvatar kind={asset.kind} slug={asset.slug} title={asset.title} />
      <span className="tile-main">
        <span className="tile-name">{asset.title}</span>
        <span className="tile-slug mono">{asset.slug}</span>
        {asset.hosts && <HostDots hosts={asset.hosts} />}
      </span>
      {asset.tags.includes('sensitive') && (
        <span className="tile-mark danger" title="敏感">
          <Lock size={15} aria-label="敏感" />
        </span>
      )}
      {asset.tags.length === 0 && (
        <span className="tile-mark warn" title="没有标签">
          <Tag size={15} aria-label="没有标签" />
        </span>
      )}
    </>
  );
  if (selecting) {
    return (
      <label className={selected ? 'tile selected' : 'tile'}>
        <Checkbox
          aria-label={`选择 ${asset.title}`}
          checked={selected}
          onChange={(e) => onToggle(e.currentTarget.checked)}
        />
        {body}
      </label>
    );
  }
  return (
    <Link
      ref={linkRef}
      to={href}
      replace={switching}
      state={switching ? location.state : { drawer: true }}
      className={active ? 'tile active' : 'tile'}
      aria-current={active || undefined}
      title={[asset.slug, asset.summary].filter(Boolean).join('\n')}
    >
      {body}
    </Link>
  );
}
