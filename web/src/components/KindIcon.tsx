import {
  FileText,
  FolderGit2,
  HardDrive,
  KeyRound,
  Package,
  ScrollText,
  Server,
  Sparkles,
  type LucideIcon,
} from 'lucide-react';
import type { AssetKind } from '../api/types';

export const KIND_ICONS: Record<AssetKind, LucideIcon> = {
  project: FolderGit2,
  host: Server,
  credential: KeyRound,
  deploy: Package,
  skill: Sparkles,
  file: FileText,
  pointer: HardDrive,
  profile: ScrollText,
};

export function KindIcon({ kind }: { kind: AssetKind }) {
  const Icon = KIND_ICONS[kind] ?? FileText;
  return (
    <span className="kind-icon" aria-hidden="true">
      <Icon size={18} />
    </span>
  );
}
