import { useParams } from 'react-router-dom';
import type { AdminMeta } from '../api/types';
import { AssetDetail } from '../components/AssetDetail';

interface AssetDetailPageProps {
  meta: AdminMeta | null;
  onMetaRefresh: () => void;
}

export function AssetDetailPage({ meta, onMetaRefresh }: AssetDetailPageProps) {
  const { kind = '', slug = '' } = useParams();
  return <AssetDetail key={`${kind}/${slug}`} kind={kind} slug={slug} meta={meta} onChanged={onMetaRefresh} />;
}
