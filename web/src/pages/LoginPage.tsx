import React, { useState } from 'react';
import { ActionIcon, Button, PasswordInput, useMantineColorScheme } from '@mantine/core';
import { BookOpen, Moon, Sun } from 'lucide-react';
import { adminApi } from '../api/client';
import { friendlyError } from '../utils/format';

interface LoginPageProps {
  onSuccess: () => void;
}

export function LoginPage({ onSuccess }: LoginPageProps) {
  const { colorScheme, setColorScheme } = useMantineColorScheme();
  const [password, setPassword] = useState('');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!password) return;
    setLoading(true);
    setError('');
    try {
      await adminApi.login(password);
      onSuccess();
    } catch (err) {
      setError(friendlyError(err, '登录失败'));
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="login-wrap">
      <div className="login-box">
        <div className="panel">
          <div className="panel-header">
            <div style={{ display: 'flex', alignItems: 'center', gap: '8px', fontWeight: 700, fontSize: '18px' }}>
              <span className="brand-mark" />
              <span>assetroom</span>
            </div>
            <ActionIcon
              variant="subtle"
              color="gray"
              aria-label={colorScheme === 'dark' ? '切换浅色模式' : '切换深色模式'}
              onClick={() => setColorScheme(colorScheme === 'dark' ? 'light' : 'dark')}
            >
              {colorScheme === 'dark' ? <Sun size={17} /> : <Moon size={17} />}
            </ActionIcon>
          </div>

          <form onSubmit={handleSubmit} className="panel-body" style={{ display: 'flex', flexDirection: 'column', gap: '16px' }}>
            <div>
              <h1 style={{ margin: 0, fontSize: '20px', fontWeight: 700 }}>欢迎回来</h1>
              <p className="text-muted" style={{ margin: '6px 0 0' }}>
                在这里管理资产，并决定每个环境能看到什么。
              </p>
            </div>

            {error && <div className="notice-bar error">{error}</div>}

            <PasswordInput
              label="管理员密码"
              placeholder="请输入密码"
              autoFocus
              required
              value={password}
              onChange={(e) => setPassword(e.currentTarget.value)}
            />

            <Button type="submit" fullWidth loading={loading}>
              登录
            </Button>

            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', paddingTop: '8px', borderTop: '1px solid var(--border-subtle)' }}>
              <a href="/guide" target="_blank" rel="noreferrer" className="text-muted" style={{ display: 'inline-flex', alignItems: 'center', gap: '5px' }}>
                <BookOpen size={14} />
                <span>Agent 接入指南</span>
              </a>
              <a href="/ar.py" className="text-muted mono">
                下载 ar.py
              </a>
            </div>
          </form>
        </div>
      </div>
    </div>
  );
}
