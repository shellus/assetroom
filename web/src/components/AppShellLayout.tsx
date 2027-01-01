import React, { useState } from 'react';
import { ActionIcon, Button, Drawer, Modal, PasswordInput, useMantineColorScheme } from '@mantine/core';
import { Link, NavLink } from 'react-router-dom';
import {
  BookOpen,
  Boxes,
  FileClock,
  Layers,
  LogOut,
  Map as MapIcon,
  Menu as MenuIcon,
  MonitorSmartphone,
  Moon,
  ShieldCheck,
  Sun,
} from 'lucide-react';
import { adminApi } from '../api/client';
import { friendlyError } from '../utils/format';

interface NavItem {
  to: string;
  label: string;
  icon: React.ReactNode;
  badge?: number;
}

interface AppShellLayoutProps {
  totalAssets?: number;
  untaggedCount?: number;
  onLogout: () => void;
  children: React.ReactNode;
}

export function AppShellLayout({
  totalAssets,
  untaggedCount,
  onLogout,
  children,
}: AppShellLayoutProps) {
  const { colorScheme, setColorScheme } = useMantineColorScheme();
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [pwOpen, setPwOpen] = useState(false);
  const [curPw, setCurPw] = useState('');
  const [newPw, setNewPw] = useState('');
  const [pwSaving, setPwSaving] = useState(false);
  const [pwMsg, setPwMsg] = useState<{ type: 'ok' | 'error'; text: string } | null>(null);

  const mainNav: NavItem[] = [
    {
      to: '/assets',
      label: '资产库',
      icon: <Boxes size={17} />,
      badge: totalAssets,
    },
    {
      to: '/map',
      label: '地图',
      icon: <MapIcon size={17} />,
    },
    {
      to: '/environments',
      label: '环境',
      icon: <MonitorSmartphone size={17} />,
    },
  ];

  const advancedNav: NavItem[] = [
    {
      to: '/templates',
      label: '授权模板',
      icon: <Layers size={17} />,
    },
    {
      to: '/audit',
      label: '访问记录',
      icon: <FileClock size={17} />,
    },
  ];

  const handleChangePassword = async (e: React.FormEvent) => {
    e.preventDefault();
    setPwSaving(true);
    setPwMsg(null);
    try {
      await adminApi.changePassword(curPw, newPw);
      setPwMsg({ type: 'ok', text: '密码已更新，其他设备需要重新登录' });
      setCurPw('');
      setNewPw('');
    } catch (err) {
      setPwMsg({ type: 'error', text: friendlyError(err, '修改失败') });
    } finally {
      setPwSaving(false);
    }
  };

  const renderNavItem = (item: NavItem, closeDrawer?: () => void) => (
    <NavLink
      key={item.to}
      to={item.to}
      onClick={closeDrawer}
      className={({ isActive }) => `nav-link${isActive ? ' active' : ''}`}
    >
      {item.icon}
      <span>{item.label}</span>
      {item.badge !== undefined && item.badge > 0 && <span className="nav-badge">{item.badge}</span>}
    </NavLink>
  );

  const renderNav = (closeDrawer?: () => void) => (
    <div>
      <nav aria-label="主导航">
        <div className="nav-list">{mainNav.map((item) => renderNavItem(item, closeDrawer))}</div>
        <div className="nav-section-title" style={{ marginTop: '24px' }}>
          高级
        </div>
        <div className="nav-list">{advancedNav.map((item) => renderNavItem(item, closeDrawer))}</div>
      </nav>

      {untaggedCount !== undefined && untaggedCount > 0 && (
        <div style={{ marginTop: '18px', padding: '0 8px' }}>
          <Link
            to="/assets?untagged=1"
            onClick={closeDrawer}
            className="pill warn"
            style={{ textDecoration: 'none', width: '100%', justifyContent: 'center', padding: '6px 10px' }}
          >
            {untaggedCount} 项资产还没有标签
          </Link>
        </div>
      )}

      <div style={{ marginTop: '24px' }}>
        <div className="nav-section-title">帮助</div>
        <div className="nav-list">
          <a href="/guide" target="_blank" rel="noreferrer" className="nav-link">
            <BookOpen size={17} />
            <span>Agent 接入指南</span>
          </a>
        </div>
      </div>
    </div>
  );

  return (
    <div className="app-shell">
      <header className="app-topbar">
        <div className="topbar-left">
          <ActionIcon
            variant="subtle"
            color="gray"
            aria-label="打开导航菜单"
            onClick={() => setDrawerOpen(true)}
            className="mobile-menu-trigger"
          >
            <MenuIcon size={20} />
          </ActionIcon>

          <Link to="/assets" className="brand-btn">
            <span className="brand-mark" />
            <span>assetroom</span>
          </Link>
        </div>

        <div className="topbar-right">
          <ActionIcon
            variant="subtle"
            color="gray"
            aria-label="修改密码"
            title="修改密码"
            onClick={() => {
              setPwMsg(null);
              setPwOpen(true);
            }}
          >
            <ShieldCheck size={18} />
          </ActionIcon>

          <ActionIcon
            variant="subtle"
            color="gray"
            aria-label={colorScheme === 'dark' ? '切换浅色模式' : '切换深色模式'}
            title={colorScheme === 'dark' ? '切换浅色模式' : '切换深色模式'}
            onClick={() => setColorScheme(colorScheme === 'dark' ? 'light' : 'dark')}
          >
            {colorScheme === 'dark' ? <Sun size={18} /> : <Moon size={18} />}
          </ActionIcon>

          <ActionIcon
            variant="subtle"
            color="gray"
            aria-label="退出登录"
            title="退出登录"
            onClick={onLogout}
          >
            <LogOut size={18} />
          </ActionIcon>
        </div>
      </header>

      <div className="app-body">
        <aside className="app-sidebar">{renderNav()}</aside>
        <main className="app-main">{children}</main>
      </div>

      <Drawer opened={drawerOpen} onClose={() => setDrawerOpen(false)} title="菜单" size="270px">
        {renderNav(() => setDrawerOpen(false))}
      </Drawer>

      <Modal opened={pwOpen} onClose={() => setPwOpen(false)} title="修改密码">
        <form onSubmit={handleChangePassword} style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
          {pwMsg && <div className={`notice-bar ${pwMsg.type}`}>{pwMsg.text}</div>}
          <PasswordInput
            label="当前密码"
            required
            value={curPw}
            onChange={(e) => setCurPw(e.currentTarget.value)}
          />
          <PasswordInput
            label="新密码"
            description="至少 8 个字符。保存后，其他设备需要重新登录。"
            required
            value={newPw}
            onChange={(e) => setNewPw(e.currentTarget.value)}
          />
          <div className="action-row" style={{ justifyContent: 'flex-end', marginTop: '6px' }}>
            <Button variant="default" onClick={() => setPwOpen(false)}>
              取消
            </Button>
            <Button type="submit" loading={pwSaving}>
              保存新密码
            </Button>
          </div>
        </form>
      </Modal>
    </div>
  );
}
