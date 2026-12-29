import { Archive, Boxes, Globe, Layers, Users, type LucideIcon } from 'lucide-react';
import { OTHER_GROUP } from '../utils/group';

const ICONS: Record<string, LucideIcon> = {
  backup: Archive,
  'public-ingress': Globe,
  'account-supply': Users,
  [OTHER_GROUP]: Boxes,
};

export function groupIcon(group: string): LucideIcon {
  return ICONS[group] ?? Layers;
}
