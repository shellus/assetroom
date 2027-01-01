import {
  Code,
  Cpu,
  FileText,
  FolderOpen,
  GitBranch,
  HardDrive,
  KeyRound,
  Monitor,
  Server,
  Shapes,
  FolderGit2,
  type LucideIcon,
} from 'lucide-react';
import { Link, useLocation } from 'react-router-dom';
import type { Asset, AssetKind } from '../api/types';
import { formatRelative, formatTime, tagLabel, tagPillClass } from '../utils/format';
import { editableFields, fieldText, readArchive, readEnvMap, readRecords } from '../utils/spec';
import { Disclosure } from './Disclosure';
import { RelationList } from './RelationList';

const FIELD_ICONS: Record<string, LucideIcon> = {
  repository: GitBranch,
  host: Server,
  target_host: Server,
  parent_host: Server,
  project_slug: FolderGit2,
  deploy: FolderOpen,
  deploy_path: FolderOpen,
  platform: Monitor,
  kind: Server,
  purpose: Shapes,
  language: Code,
  hardware: Cpu,
  uri: HardDrive,
  storage_type: HardDrive,
};

/** 值是另一项资产的标识时，点击可直接跳转 */
const FIELD_LINKS: Record<string, AssetKind> = { host: 'host', target_host: 'host', parent_host: 'host', project_slug: 'project' };

interface SpecViewProps {
  asset: Asset;
  linkTo?: (kind: string, slug: string) => string;
}

const detailPath = (kind: string, slug: string) => `/assets/${kind}/${encodeURIComponent(slug)}`;

/** 只读概览：短字段用图标卡片，长文本默认收起；密码只显示名称，不显示内容 */
export function SpecView({ asset, linkTo }: SpecViewProps) {
  const location = useLocation();
  const fields = editableFields(asset.kind, asset.spec).filter((f) => !f.secret && asset.spec[f.key]);
  const facts = fields.filter((f) => !f.multiline);
  const intro = fields.find((f) => f.key === 'description');
  const docs = fields.filter((f) => f.multiline && f.key !== 'description');
  const env = asset.kind === 'credential' ? readEnvMap(asset.spec) : null;
  const secretNames = [
    ...Object.keys(env ?? {}),
    ...(asset.kind === 'credential' ? ['token', 'private_key'].filter((k) => asset.spec[k]) : []),
  ];
  const instances = readRecords(asset.spec, 'instances');
  const repositories = asset.kind === 'project' ? readRecords(asset.spec, 'repositories') : [];
  const archive = asset.kind === 'project' ? readArchive(asset.spec) : null;
  const introText = (intro && String(asset.spec[intro.key])) || asset.summary;

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '18px' }}>
      {archive && (
        <div className="notice-bar warn">
          <div>
            <div>
              {formatTime(archive.archived_at)} 归档：{archive.reason}
            </div>
            {archive.location && <div>存放位置：{archive.location}</div>}
            {archive.restore && <div>恢复要点：{archive.restore}</div>}
          </div>
        </div>
      )}

      {introText && <p className="lead">{introText}</p>}

      {(facts.length > 0 || secretNames.length > 0) && (
        <div className="fact-grid">
          {facts.map((f) => {
            const Icon = FIELD_ICONS[f.key] ?? FileText;
            const value = fieldText(f, String(asset.spec[f.key]));
            const target = FIELD_LINKS[f.key];
            const body = (
              <>
                <span className="kind-icon" aria-hidden="true">
                  <Icon size={18} />
                </span>
                <span className="fact-text">
                  <span className="text-muted">{f.shortLabel ?? f.label}</span>
                  <span className="fact-value">{value}</span>
                </span>
              </>
            );
            return target ? (
              <Link key={f.key} className="fact" to={(linkTo ?? detailPath)(target, value)} replace={Boolean(linkTo)} state={linkTo ? location.state : undefined}>
                {body}
              </Link>
            ) : (
              <div key={f.key} className="fact">
                {body}
              </div>
            );
          })}
          {secretNames.map((name) => (
            <div key={name} className="fact">
              <span className="kind-icon" aria-hidden="true">
                <KeyRound size={18} />
              </span>
              <span className="fact-text">
                <span className="fact-value mono">{name}</span>
                <span className="text-muted">••••••••</span>
              </span>
            </div>
          ))}
        </div>
      )}

      {instances.length > 0 && (
        <Disclosure label={`${asset.kind === 'project' ? '部署' : '存放'}在 ${instances.length} 个位置`}>
          <ul className="record-list">
            {instances.map((inst, i) => {
              const host = String(inst.host ?? '');
              return (
                <li key={i}>
                  <Link to={(linkTo ?? detailPath)('host', host)} replace={Boolean(linkTo)} state={linkTo ? location.state : undefined}>
                    {host}
                  </Link>
                  {['deploy', 'code_path', 'path'].map((k) => inst[k] ? <span key={k} className="mono">{String(inst[k])}</span> : null)}
                  {inst.note ? <span className="text-muted">{String(inst.note)}</span> : null}
                </li>
              );
            })}
          </ul>
        </Disclosure>
      )}

      {repositories.length > 0 && (
        <Disclosure label={`包含 ${repositories.length} 个仓库`}>
          <ul className="record-list">
            {repositories.map((repo, i) => (
              <li key={i}>
                <strong>{String(repo.name ?? '')}</strong>
                {['repository', 'code_path'].map((k) => repo[k] ? <span key={k} className="mono">{String(repo[k])}</span> : null)}
                {repo.description ? <span className="text-muted">{String(repo.description)}</span> : null}
              </li>
            ))}
          </ul>
        </Disclosure>
      )}

      <RelationList asset={asset} linkTo={linkTo ?? detailPath} />

      {docs.map((f) => (
        <Disclosure key={f.key} label={f.label}>
          <div className="doc-text">{String(asset.spec[f.key])}</div>
        </Disclosure>
      ))}

      <Disclosure label="更多信息">
        <div className="action-row">
          {asset.tags.map((t) => (
            <span key={t} className={tagPillClass(t)}>
              {tagLabel(t)}
            </span>
          ))}
          <span className="text-muted">
            标识 <span className="mono">{asset.slug}</span>
          </span>
          <span className="text-muted" title={formatTime(asset.updated_at)}>
            {formatRelative(asset.updated_at)}更新
          </span>
        </div>
      </Disclosure>
    </div>
  );
}
