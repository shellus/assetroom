import React, { useCallback, useEffect, useState } from 'react';
import { ActionIcon, Button, FileInput, Modal, TagsInput, Textarea, TextInput } from '@mantine/core';
import { useLocation, useNavigate } from 'react-router-dom';
import { Archive, ArchiveRestore, ArrowLeft, Download, FileText, Lock, Pencil, RotateCcw, Save, Trash2, Undo2, Upload } from 'lucide-react';
import { adminApi, buildTarGzFromBrowserFiles } from '../api/client';
import type { AdminMeta, Asset, AssetKind, AssetRevision } from '../api/types';
import { Disclosure } from './Disclosure';
import { AssetAvatar } from './AssetAvatar';
import { SpecView } from './SpecView';
import { SpecEditor } from './SpecEditor';
import {
  formatBytes,
  formatRelative,
  formatTime,
  friendlyError,
  KIND_LABELS,
  TAG_INPUT_HINT,
  tagLabel,
  tagPillClass,
} from '../utils/format';
import { setFlash, takeFlash } from '../utils/flash';
import { type ProjectArchive, readArchive, requireSpec, specToText, withArchive } from '../utils/spec';

interface AssetDetailProps {
  kind: string;
  slug: string;
  meta: AdminMeta | null;
  onChanged: () => void;
  /** 在资产库右侧面板中显示：只读，编辑时转到完整页面 */
  embedded?: boolean;
  linkTo?: (kind: string, slug: string) => string;
}

interface DetailState {
  /** 从资产库打开，返回时退回上一条历史 */
  fromAssetsList?: boolean;
  /** 从右侧面板点“编辑”进入，保存或取消后直接回到面板 */
  editFrom?: string;
}

export function AssetDetail({ kind, slug, meta, onChanged, embedded = false, linkTo }: AssetDetailProps) {
  const navigate = useNavigate();
  const location = useLocation();
  const state = location.state as DetailState | null;
  const editFrom = embedded ? undefined : state?.editFrom;

  const [asset, setAsset] = useState<Asset | null>(null);
  const [revisions, setRevisions] = useState<AssetRevision[]>([]);
  const [loading, setLoading] = useState(true);
  const [msg, setMsg] = useState<{ type: 'ok' | 'error'; text: string } | null>(() => {
    const text = takeFlash();
    return text ? { type: 'ok', text } : null;
  });

  const [title, setTitle] = useState('');
  const [summary, setSummary] = useState('');
  const [tags, setTags] = useState<string[]>([]);
  const [specText, setSpecText] = useState('{}');
  const [changeNote, setChangeNote] = useState('');
  const [saving, setSaving] = useState(false);
  const [editing, setEditing] = useState(editFrom !== undefined);

  const [uploadFiles, setUploadFiles] = useState<File[]>([]);
  const [uploadNote, setUploadNote] = useState('');
  const [uploading, setUploading] = useState(false);

  const [archiveOpen, setArchiveOpen] = useState(false);
  const [archiveForm, setArchiveForm] = useState({ reason: '', location: '', restore: '' });
  const [archiving, setArchiving] = useState(false);
  const [archiveErr, setArchiveErr] = useState('');

  const [inspectRev, setInspectRev] = useState<AssetRevision | null>(null);

  const resetForm = (a: Asset) => {
    setTitle(a.title);
    setSummary(a.summary);
    setTags(a.tags);
    setSpecText(specToText(a.spec));
    setChangeNote('');
  };

  const loadDetail = useCallback(async () => {
    setLoading(true);
    try {
      const [a, revRes] = await Promise.all([
        adminApi.getAsset(kind, slug),
        adminApi.listRevisions(kind, slug),
      ]);
      setAsset(a);
      setRevisions(revRes.revisions);
      resetForm(a);
    } catch (err) {
      setMsg({ type: 'error', text: friendlyError(err, '加载失败') });
    } finally {
      setLoading(false);
    }
  }, [kind, slug]);

  useEffect(() => {
    void loadDetail();
  }, [loadDetail]);

  const handleBack = () => {
    if (state?.fromAssetsList || editFrom !== undefined) {
      navigate(-1);
    } else {
      navigate('/assets');
    }
  };

  const handleSaveMetaAndSpec = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!asset) return;
    setSaving(true);
    setMsg(null);
    try {
      const parsedSpec = requireSpec(specText);
      const updated = await adminApi.putAsset(kind, slug, {
        base_revision: asset.revision,
        title: title.trim() || asset.slug,
        summary: summary.trim(),
        tags,
        spec: parsedSpec,
        change_note: changeNote.trim() || '在网页修改',
      });
      if (editFrom !== undefined) {
        onChanged();
        setFlash('已保存');
        navigate(-1);
        return;
      }
      setAsset(updated);
      const revRes = await adminApi.listRevisions(kind, slug);
      setRevisions(revRes.revisions);
      setChangeNote('');
      setEditing(false);
      setMsg({ type: 'ok', text: '已保存' });
      onChanged();
    } catch (err) {
      setMsg({ type: 'error', text: friendlyError(err, '保存失败') });
    } finally {
      setSaving(false);
    }
  };

  const handleUploadArchive = async () => {
    if (!asset || uploadFiles.length === 0) return;
    setUploading(true);
    setMsg(null);
    try {
      let archiveBlob: Blob;
      if (
        uploadFiles.length === 1 &&
        (uploadFiles[0].name.endsWith('.tar.gz') || uploadFiles[0].name.endsWith('.tgz')) &&
        asset.kind !== 'file'
      ) {
        archiveBlob = uploadFiles[0];
      } else {
        archiveBlob = await buildTarGzFromBrowserFiles(uploadFiles);
      }
      const updated = await adminApi.uploadArchive(kind, slug, archiveBlob, {
        base_revision: asset.revision,
        note: uploadNote.trim() || '在网页上传文件',
      });
      setAsset(updated);
      setUploadFiles([]);
      setUploadNote('');
      const revRes = await adminApi.listRevisions(kind, slug);
      setRevisions(revRes.revisions);
      setMsg({ type: 'ok', text: '文件已更新' });
      onChanged();
    } catch (err) {
      setMsg({ type: 'error', text: friendlyError(err, '文件上传失败') });
    } finally {
      setUploading(false);
    }
  };

  const [undeleting, setUndeleting] = useState(false);

  const handleRollback = async (targetRev: number) => {
    if (!window.confirm(`要退回第 ${targetRev} 版的内容吗？现在的内容会保留在历史记录里。`)) return;
    setMsg(null);
    try {
      await adminApi.rollbackAsset(kind, slug, targetRev);
      await loadDetail();
      onChanged();
      setMsg({ type: 'ok', text: `已退回第 ${targetRev} 版的内容` });
    } catch (err) {
      setMsg({ type: 'error', text: friendlyError(err, '退回失败') });
    }
  };

  const handleUndelete = async () => {
    if (!asset) return;
    setMsg(null);
    setUndeleting(true);
    try {
      await adminApi.undeleteAsset(kind, slug, asset.revision);
      await loadDetail();
      onChanged();
      setMsg({ type: 'ok', text: '已撤销删除，内容与删除前一致' });
    } catch (err) {
      setMsg({ type: 'error', text: friendlyError(err, '撤销删除失败') });
    } finally {
      setUndeleting(false);
    }
  };

  const saveArchive = async (archive: ProjectArchive | null) => {
    if (!asset) return;
    setArchiving(true);
    setArchiveErr('');
    setMsg(null);
    try {
      await adminApi.putAsset(kind, slug, {
        base_revision: asset.revision,
        title: asset.title,
        summary: asset.summary,
        tags: asset.tags,
        spec: withArchive(asset.spec, archive),
        change_note: archive ? `归档：${archive.reason.trim()}` : '恢复为在用',
      });
      setArchiveOpen(false);
      setEditing(false);
      await loadDetail();
      onChanged();
      setMsg({ type: 'ok', text: archive ? '已归档' : '已恢复为在用' });
    } catch (err) {
      const text = friendlyError(err, archive ? '归档失败' : '恢复失败');
      if (archive) setArchiveErr(text);
      else setMsg({ type: 'error', text });
    } finally {
      setArchiving(false);
    }
  };

  const handleDelete = async () => {
    if (!asset) return;
    if (!window.confirm(`要删除“${asset.title}”吗？删除后，所有环境都不能再读取它。`)) return;
    try {
      await adminApi.deleteAsset(kind, slug, asset.revision, '在网页删除');
      onChanged();
      if (editFrom !== undefined) navigate(editFrom, { replace: true });
      else handleBack();
    } catch (err) {
      setMsg({ type: 'error', text: friendlyError(err, '删除失败') });
    }
  };

  const tagSuggestions = Array.from(
    new Set(['personal', 'company', 'common', 'sensitive', `project:${slug}`, ...(meta?.tags.map((t) => t.tag) ?? [])]),
  );

  if (loading && !asset) {
    return <div className="panel panel-empty">正在加载…</div>;
  }

  if (!asset) {
    return (
      <div className="page-stack">
        {!embedded && (
          <div>
            <Button variant="subtle" color="gray" leftSection={<ArrowLeft size={16} />} onClick={handleBack}>
              返回
            </Button>
          </div>
        )}
        <div className="notice-bar error">{msg?.text || '没有找到这项资产'}</div>
      </div>
    );
  }

  const archive = asset.kind === 'project' ? readArchive(asset.spec) : null;

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          {!embedded && (
            <div style={{ marginBottom: '6px' }}>
              <Button variant="subtle" color="gray" leftSection={<ArrowLeft size={18} />} onClick={handleBack}>
                返回
              </Button>
            </div>
          )}
          <div style={{ display: 'flex', alignItems: 'center', gap: '12px' }}>
            <AssetAvatar kind={asset.kind} slug={asset.slug} title={asset.title} size="lg" />
            <div style={{ minWidth: 0 }}>
              <h1 className="page-title">{asset.title}</h1>
              <span className="mono text-muted" style={{ overflowWrap: 'anywhere' }}>
                {asset.slug}
              </span>
            </div>
          </div>
          <div className="action-row" style={{ marginTop: '8px' }}>
            <span className="text-muted">{KIND_LABELS[asset.kind as AssetKind] ?? asset.kind}</span>
            {asset.deleted_at && <span className="pill danger">已删除</span>}
            {archive && (
              <span className="pill" title={formatTime(archive.archived_at)}>
                已归档
              </span>
            )}
            {asset.tags.includes('sensitive') && (
              <span className="pill danger">
                <Lock size={12} /> 敏感
              </span>
            )}
          </div>
        </div>

        <div className="action-row">
          {asset.deleted_at && (
            <Button leftSection={<Undo2 size={15} />} loading={undeleting} onClick={() => void handleUndelete()}>
              撤销删除
            </Button>
          )}
          {!asset.deleted_at && !editing && (
            <Button
              leftSection={<Pencil size={15} />}
              onClick={() => {
                if (embedded) {
                  const params = new URLSearchParams(location.search);
                  params.delete('open');
                  navigate(`/assets/${encodeURIComponent(kind)}/${encodeURIComponent(slug)}`, {
                    state: { editFrom: `/assets?${params}` },
                  });
                  return;
                }
                resetForm(asset);
                setMsg(null);
                setEditing(true);
              }}
            >
              编辑
            </Button>
          )}
          {!asset.deleted_at && !editing && archive && (
            <Button
              variant="default"
              leftSection={<ArchiveRestore size={15} />}
              loading={archiving}
              onClick={() => void saveArchive(null)}
            >
              恢复为在用
            </Button>
          )}
          {!asset.deleted_at && editing && asset.kind === 'project' && !archive && (
            <Button
              variant="default"
              leftSection={<Archive size={15} />}
              onClick={() => {
                setArchiveForm({ reason: '', location: '', restore: '' });
                setArchiveErr('');
                setArchiveOpen(true);
              }}
            >
              归档
            </Button>
          )}
          {!asset.deleted_at && editing && (
            <Button color="red" variant="light" leftSection={<Trash2 size={15} />} onClick={handleDelete}>
              删除
            </Button>
          )}
        </div>
      </div>

      {msg && <div className={`notice-bar ${msg.type}`}>{msg.text}</div>}

      {!editing && <SpecView asset={asset} linkTo={linkTo} />}

      {editing && (
        <form onSubmit={handleSaveMetaAndSpec} className="panel">
          <div className="panel-header">
            <h2 className="panel-title">内容</h2>
          </div>
          <div className="panel-body" style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
            <TextInput label="名称" required value={title} onChange={(e) => setTitle(e.currentTarget.value)} />
            <TextInput
              label="一句话简介"
              placeholder="帮助你和 Agent 快速认出它"
              value={summary}
              onChange={(e) => setSummary(e.currentTarget.value)}
            />
            <TagsInput
              label="标签"
              description={TAG_INPUT_HINT}
              data={tagSuggestions}
              value={tags}
              onChange={setTags}
            />
            <SpecEditor kind={asset.kind} text={specText} onChange={setSpecText} />
            <TextInput
              label="这次改了什么"
              placeholder="可选，方便以后查找"
              value={changeNote}
              onChange={(e) => setChangeNote(e.currentTarget.value)}
            />
            <div className="action-row" style={{ justifyContent: 'flex-end' }}>
              <Button variant="default" onClick={() => (editFrom !== undefined ? navigate(-1) : setEditing(false))}>
                取消
              </Button>
              <Button type="submit" leftSection={<Save size={15} />} loading={saving}>
                保存
              </Button>
            </div>
          </div>
        </form>
      )}

      {(asset.files.length > 0 || editing) && (
        <section className="panel">
          <div className="panel-header">
            <h2 className="panel-title">文件</h2>
            {asset.files.length > 0 && (
              <ActionIcon
                component="a"
                href={`/api/v1/admin/assets/${encodeURIComponent(asset.kind)}/${encodeURIComponent(asset.slug)}/archive.tar.gz`}
                variant="subtle"
                color="gray"
                aria-label="下载全部文件"
                title="下载全部文件"
              >
                <Download size={17} />
              </ActionIcon>
            )}
          </div>
          <div className="panel-body" style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
            {asset.files.length > 0 && (
              <div className="file-grid">
                {asset.files.map((f) => (
                  <a
                    key={f.path}
                    className="file-chip"
                    href={`/api/v1/admin/assets/${encodeURIComponent(asset.kind)}/${encodeURIComponent(asset.slug)}/raw/${f.path}`}
                    target="_blank"
                    rel="noreferrer"
                    title={`${f.path}，${formatBytes(f.size)}`}
                  >
                    <FileText size={17} />
                    <span>{f.path}</span>
                  </a>
                ))}
              </div>
            )}
            {editing && (
              <>
                <FileInput
                  label={asset.files.length > 0 ? '重新上传（会替换现有的全部文件）' : '上传文件'}
                  description="单个文件不超过 20 MiB。文件单独上传，不随上面的“保存”提交"
                  placeholder="选择文件"
                  multiple={asset.kind !== 'file'}
                  value={uploadFiles}
                  onChange={(val) => setUploadFiles(Array.isArray(val) ? val : val ? [val] : [])}
                />
                {uploadFiles.length > 0 && (
                  <>
                    <TextInput
                      aria-label="文件改动说明"
                      placeholder="这次改了什么（可选）"
                      value={uploadNote}
                      onChange={(e) => setUploadNote(e.currentTarget.value)}
                    />
                    <Button leftSection={<Upload size={15} />} loading={uploading} onClick={handleUploadArchive}>
                      上传
                    </Button>
                  </>
                )}
              </>
            )}
          </div>
        </section>
      )}

      {!editing && (
        <Disclosure label="历史记录" hint={`${revisions.length} 个版本`}>
          <ol className="timeline">
            {revisions.map((r) => (
              <li key={r.revision} className={r.revision === asset.revision ? 'current' : undefined}>
                <div className="timeline-main">
                  <span>{r.change_note || (r.deleted ? '删除' : '修改')}</span>
                  <span className="text-muted" title={formatTime(r.created_at)}>
                    {formatRelative(r.created_at)}
                  </span>
                </div>
                <div className="action-row">
                  <Button size="xs" variant="subtle" onClick={() => setInspectRev(r)}>
                    查看
                  </Button>
                  {!asset.deleted_at && !r.deleted && r.revision !== asset.revision && (
                    <Button
                      size="xs"
                      variant="default"
                      leftSection={<RotateCcw size={13} />}
                      onClick={() => handleRollback(r.revision)}
                    >
                      退回这一版
                    </Button>
                  )}
                </div>
              </li>
            ))}
          </ol>
        </Disclosure>
      )}

      <Modal opened={archiveOpen} onClose={() => setArchiveOpen(false)} title={`归档“${asset.title}”`}>
        <form
          onSubmit={(e) => {
            e.preventDefault();
            void saveArchive({ archived_at: Date.now(), ...archiveForm });
          }}
          style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}
        >
          {archiveErr && <div className="notice-bar error">{archiveErr}</div>}
          <div className="text-secondary">
            归档后资料保留，但不再出现在资产库和各环境的默认清单里。没有保存的修改不会一起提交。
          </div>
          <TextInput
            label="为什么停用"
            required
            value={archiveForm.reason}
            onChange={(e) => {
              const reason = e.currentTarget.value;
              setArchiveForm((f) => ({ ...f, reason }));
            }}
          />
          <Textarea
            label="源码和数据放在哪里"
            autosize
            minRows={2}
            value={archiveForm.location}
            onChange={(e) => {
              const location = e.currentTarget.value;
              setArchiveForm((f) => ({ ...f, location }));
            }}
          />
          <Textarea
            label="以后怎么恢复"
            autosize
            minRows={2}
            value={archiveForm.restore}
            onChange={(e) => {
              const restore = e.currentTarget.value;
              setArchiveForm((f) => ({ ...f, restore }));
            }}
          />
          <div className="action-row" style={{ justifyContent: 'flex-end' }}>
            <Button variant="default" onClick={() => setArchiveOpen(false)}>
              取消
            </Button>
            <Button type="submit" loading={archiving} disabled={!archiveForm.reason.trim()}>
              归档
            </Button>
          </div>
        </form>
      </Modal>

      <Modal
        opened={inspectRev !== null}
        onClose={() => setInspectRev(null)}
        title={inspectRev ? `第 ${inspectRev.revision} 版` : ''}
        size="lg"
      >
        {inspectRev && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
            <div className="text-secondary">
              {formatTime(inspectRev.created_at)}，由 {inspectRev.actor || '未知'} 修改
              {inspectRev.change_note && `：${inspectRev.change_note}`}
            </div>
            <div className="action-row">
              {inspectRev.tags.map((t) => (
                <span key={t} className={tagPillClass(t)}>
                  {tagLabel(t)}
                </span>
              ))}
            </div>
            <div>
              <div style={{ fontWeight: 600 }}>{inspectRev.title}</div>
              {inspectRev.summary && <div className="text-secondary">{inspectRev.summary}</div>}
            </div>
            {inspectRev.files.length > 0 && (
              <div>
                <div style={{ fontWeight: 600, fontSize: '13px', marginBottom: '6px' }}>文件</div>
                <pre className="code-block">
                  {inspectRev.files.map((f) => `${f.path} (${formatBytes(f.size)})`).join('\n')}
                </pre>
              </div>
            )}
            <Disclosure
              key={inspectRev.revision}
              label="查看完整内容"
              hint={asset.kind === 'credential' ? '会显示密码明文' : undefined}
            >
              <pre className="code-block">{specToText(inspectRev.spec)}</pre>
            </Disclosure>
          </div>
        )}
      </Modal>
    </div>
  );
}
