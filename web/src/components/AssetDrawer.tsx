import { useEffect, useRef } from 'react';
import { ActionIcon, Button } from '@mantine/core';
import { ArrowLeft, X } from 'lucide-react';
import type { AdminMeta } from '../api/types';
import { AssetDetail } from './AssetDetail';

interface AssetDrawerProps {
  kind: string;
  slug: string;
  meta: AdminMeta | null;
  onClose: () => void;
  onChanged: () => void;
  linkTo: (kind: string, slug: string) => string;
  backLabel?: string;
}

/** 点到这些元素时由它们自己处理，不当作“点空白处关闭” */
const KEEP_OPEN = '.asset-drawer, .map-canvas, [data-portal], a, button, label, input, select, textarea, [role="option"]';

/** 右侧详情：不遮住列表，可以直接点其他卡片切换；手机上占满全屏 */
export function AssetDrawer({ kind, slug, meta, onClose, onChanged, linkTo, backLabel = '返回列表' }: AssetDrawerProps) {
  const panelRef = useRef<HTMLElement>(null);
  const closeRef = useRef(onClose);
  closeRef.current = onClose;

  useEffect(() => {
    const previous = document.activeElement as HTMLElement | null;
    panelRef.current?.focus({ preventScroll: true });

    const onKey = (e: KeyboardEvent) => {
      // 弹窗打开时，Esc 只关闭弹窗
      if (e.key === 'Escape' && !document.querySelector('[aria-modal="true"]')) closeRef.current();
    };
    const onClick = (e: MouseEvent) => {
      const target = e.target as Element;
      if (target.isConnected && !target.closest(KEEP_OPEN)) closeRef.current();
    };
    window.addEventListener('keydown', onKey, true);
    document.addEventListener('click', onClick);
    return () => {
      window.removeEventListener('keydown', onKey, true);
      document.removeEventListener('click', onClick);
      if (previous?.isConnected) previous.focus({ preventScroll: true });
    };
  }, []);

  return (
    <aside ref={panelRef} className="asset-drawer" role="dialog" aria-label="资产详情" tabIndex={-1}>
      <div className="drawer-bar">
        <Button
          className="drawer-back"
          variant="subtle"
          color="gray"
          size="md"
          leftSection={<ArrowLeft size={20} />}
          onClick={onClose}
        >
          {backLabel}
        </Button>
        <ActionIcon className="drawer-close" variant="subtle" color="gray" size={38} aria-label="关闭" onClick={onClose}>
          <X size={20} />
        </ActionIcon>
      </div>
      <AssetDetail key={`${kind}/${slug}`} kind={kind} slug={slug} meta={meta} onChanged={onChanged} linkTo={linkTo} embedded />
    </aside>
  );
}
