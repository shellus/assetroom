import React, { useCallback, useEffect, useState } from 'react';
import { Button, Modal, Switch, TagsInput, TextInput } from '@mantine/core';
import { Edit3, Plus, Trash2 } from 'lucide-react';
import { adminApi } from '../api/client';
import type { AdminMeta, Template } from '../api/types';
import { friendlyError, TAG_INPUT_HINT, tagLabel, tagPillClass } from '../utils/format';

interface TemplatesPageProps {
  meta: AdminMeta | null;
}

export function TemplatesPage({ meta }: TemplatesPageProps) {
  const [templates, setTemplates] = useState<Template[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');

  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<Template | null>(null);
  const [slug, setSlug] = useState('');
  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [matchAll, setMatchAll] = useState(false);
  const [projectScoped, setProjectScoped] = useState(false);
  const [includeTags, setIncludeTags] = useState<string[]>([]);
  const [excludeTags, setExcludeTags] = useState<string[]>([]);
  const [saving, setSaving] = useState(false);
  const [formErr, setFormErr] = useState('');

  const loadTemplates = useCallback(async () => {
    setLoading(true);
    setError('');
    try {
      const res = await adminApi.listTemplates();
      setTemplates(res.templates);
    } catch (err) {
      setError(friendlyError(err, '加载失败'));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadTemplates();
  }, [loadTemplates]);

  const tagSuggestions = Array.from(
    new Set(['personal', 'company', 'common', 'sensitive', ...(meta?.tags.map((t) => t.tag) ?? [])]),
  );

  const openCreate = () => {
    setEditing(null);
    setSlug('');
    setName('');
    setDescription('');
    setMatchAll(false);
    setProjectScoped(false);
    setIncludeTags(['common']);
    setExcludeTags(['sensitive']);
    setFormErr('');
    setModalOpen(true);
  };

  const openEdit = (t: Template) => {
    setEditing(t);
    setSlug(t.slug);
    setName(t.name);
    setDescription(t.description);
    setMatchAll(t.match_all);
    setProjectScoped(t.project_scoped);
    setIncludeTags(t.include_tags);
    setExcludeTags(t.exclude_tags);
    setFormErr('');
    setModalOpen(true);
  };

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    setSaving(true);
    setFormErr('');
    try {
      const payload = {
        slug: slug.trim().toLowerCase(),
        name: name.trim(),
        description: description.trim(),
        match_all: matchAll,
        project_scoped: projectScoped,
        include_tags: includeTags,
        exclude_tags: excludeTags,
      };
      if (editing) {
        await adminApi.updateTemplate(editing.id, payload);
      } else {
        await adminApi.createTemplate(payload);
      }
      setModalOpen(false);
      await loadTemplates();
    } catch (err) {
      setFormErr(friendlyError(err, '保存失败'));
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async (t: Template) => {
    if (!window.confirm(`要删除模板“${t.name}”吗？`)) return;
    try {
      await adminApi.deleteTemplate(t.id);
      await loadTemplates();
    } catch (err) {
      setError(friendlyError(err, '删除失败'));
    }
  };

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">授权模板</h1>
          <p className="page-subtitle">
            预先设定好“能看到哪些资产”，添加环境时直接选用。大多数情况下，自带的几个就够了。
          </p>
        </div>

        <Button leftSection={<Plus size={16} />} onClick={openCreate}>
          新建模板
        </Button>
      </div>

      {error && <div className="notice-bar error">{error}</div>}

      <div className="panel">
        <div className="data-table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>模板名称</th>
                <th>能看到</th>
                <th>看不到</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              {loading ? (
                <tr>
                  <td colSpan={4} className="panel-empty">
                    正在加载…
                  </td>
                </tr>
              ) : (
                templates.map((t) => (
                  <tr key={t.id}>
                    <td>
                      <div style={{ fontWeight: 600 }}>
                        {t.name} {t.is_builtin && <span className="pill">自带</span>}
                      </div>
                      <div className="text-muted" style={{ maxWidth: '52ch' }}>
                        {t.description}
                      </div>
                    </td>
                    <td>
                      {t.match_all ? (
                        <span className="pill warn">全部资产</span>
                      ) : t.include_tags.length === 0 && !t.project_scoped ? (
                        <span className="text-muted">—</span>
                      ) : (
                        <div className="action-row" style={{ gap: '5px' }}>
                          {t.project_scoped && <span className="pill accent">所选项目的资料</span>}
                          {t.include_tags.map((tag) => (
                            <span key={tag} className={tagPillClass(tag)}>
                              {tagLabel(tag)}
                            </span>
                          ))}
                        </div>
                      )}
                    </td>
                    <td>
                      {t.exclude_tags.length === 0 ? (
                        <span className="text-muted">—</span>
                      ) : (
                        <div className="action-row" style={{ gap: '5px' }}>
                          {t.exclude_tags.map((tag) => (
                            <span key={tag} className={tagPillClass(tag)}>
                              {tagLabel(tag)}
                            </span>
                          ))}
                        </div>
                      )}
                    </td>
                    <td>
                      <div className="action-row">
                        <Button
                          size="xs"
                          variant="default"
                          leftSection={<Edit3 size={13} />}
                          onClick={() => openEdit(t)}
                        >
                          编辑
                        </Button>
                        {!t.is_builtin && (
                          <Button
                            size="xs"
                            color="red"
                            variant="subtle"
                            leftSection={<Trash2 size={13} />}
                            onClick={() => handleDelete(t)}
                          >
                            删除
                          </Button>
                        )}
                      </div>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </div>

      <Modal
        opened={modalOpen}
        onClose={() => setModalOpen(false)}
        title={editing ? `编辑“${editing.name}”` : '新建模板'}
        size="md"
      >
        <form onSubmit={handleSave} style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
          {formErr && <div className="notice-bar error">{formErr}</div>}

          <TextInput
            label="标识"
            description="英文短名"
            placeholder="例如 ops-readonly"
            disabled={Boolean(editing?.is_builtin)}
            required
            value={slug}
            onChange={(e) => setSlug(e.currentTarget.value)}
          />
          <TextInput label="名称" required value={name} onChange={(e) => setName(e.currentTarget.value)} />
          <TextInput label="说明" value={description} onChange={(e) => setDescription(e.currentTarget.value)} />

          <Switch
            label="可以看到全部资产"
            description="包括没有标签的资产，只给完全信任的环境使用"
            checked={matchAll}
            onChange={(e) => setMatchAll(e.currentTarget.checked)}
          />

          {!matchAll && (
            <Switch
              label="只开放指定的项目"
              description="添加环境时再选择具体项目"
              checked={projectScoped}
              onChange={(e) => setProjectScoped(e.currentTarget.checked)}
            />
          )}

          {!matchAll && (
            <TagsInput
              label="能看到带这些标签的资产"
              description={TAG_INPUT_HINT}
              data={tagSuggestions}
              value={includeTags}
              onChange={setIncludeTags}
            />
          )}

          <TagsInput
            label="看不到带这些标签的资产"
            description="同时符合两边时，以这里为准"
            data={tagSuggestions}
            value={excludeTags}
            onChange={setExcludeTags}
          />

          <div className="action-row" style={{ justifyContent: 'flex-end', marginTop: '4px' }}>
            <Button variant="default" onClick={() => setModalOpen(false)}>
              取消
            </Button>
            <Button type="submit" loading={saving}>
              保存
            </Button>
          </div>
        </form>
      </Modal>
    </div>
  );
}
