import React, { useId, useState } from 'react';
import { ChevronRight } from 'lucide-react';

interface DisclosureProps {
  label: string;
  hint?: string;
  defaultOpen?: boolean;
  children: React.ReactNode;
}

/** 默认收起的次要内容；收起时不渲染子内容，避免凭据明文提前进入页面 */
export function Disclosure({ label, hint, defaultOpen = false, children }: DisclosureProps) {
  const [open, setOpen] = useState(defaultOpen);
  const id = useId();
  return (
    <div className="disclosure">
      <button
        type="button"
        className="disclosure-btn"
        aria-expanded={open}
        aria-controls={id}
        onClick={() => setOpen((v) => !v)}
      >
        <ChevronRight size={16} className={open ? 'disclosure-icon open' : 'disclosure-icon'} />
        <span>{label}</span>
        {hint && <span className="text-muted">{hint}</span>}
      </button>
      {open && (
        <div id={id} className="disclosure-body">
          {children}
        </div>
      )}
    </div>
  );
}
