import { Archive, Boxes, Globe, Layers, Network, Users, type LucideIcon } from 'lucide-react';
import { OTHER_GROUP } from '../utils/group';

const ICONS: Record<string, LucideIcon> = {
  backup: Archive,
  'public-ingress': Globe,
  'account-management': Users,
  proxy: Network,
  [OTHER_GROUP]: Boxes,
};

export function groupIcon(group: string): LucideIcon {
  return ICONS[group] ?? Layers;
}
