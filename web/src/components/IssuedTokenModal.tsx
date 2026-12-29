import { Button, CopyButton, Modal } from '@mantine/core';
import { Check, Copy } from 'lucide-react';
import { Disclosure } from './Disclosure';

export interface IssuedToken {
  envName: string;
  token: string;
  prompt: string;
}

export function IssuedTokenModal({ issued, onClose }: { issued: IssuedToken | null; onClose: () => void }) {
  return (
    <Modal
      opened={issued !== null}
      onClose={onClose}
      closeOnClickOutside={false}
      title={issued ? `“${issued.envName}”可以使用了` : ''}
      size="lg"
    >
      {issued && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: '16px' }}>
          <div className="notice-bar warn">请现在就复制保存。关闭后不能再次查看，忘记了只能更换新的授权码。</div>

          <CopyBlock title="授权码" value={issued.token} primary />
          <Disclosure label="发给 Agent 的开工提示词" hint="可直接粘贴到对话里" defaultOpen>
            <CopyBlock title="提示词" value={issued.prompt} />
          </Disclosure>

          <div className="action-row" style={{ justifyContent: 'flex-end' }}>
            <Button variant="default" onClick={onClose}>
              我已保存，关闭
            </Button>
          </div>
        </div>
      )}
    </Modal>
  );
}

function CopyBlock({ title, value, primary = false }: { title: string; value: string; primary?: boolean }) {
  return (
    <div>
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '6px' }}>
        <span style={{ fontWeight: 600, fontSize: '14px' }}>{title}</span>
        <CopyButton value={value}>
          {({ copied, copy }) => (
            <Button
              size="xs"
              variant={primary ? 'filled' : 'light'}
              leftSection={copied ? <Check size={14} /> : <Copy size={14} />}
              onClick={copy}
            >
              {copied ? '已复制' : `复制${title}`}
            </Button>
          )}
        </CopyButton>
      </div>
      <pre className="code-block">{value}</pre>
    </div>
  );
}
