import { useCallback, useEffect, useState } from 'react';
import { Navigate, Route, Routes } from 'react-router-dom';
import { adminApi } from './api/client';
import type { AdminMeta } from './api/types';
import { AppShellLayout } from './components/AppShellLayout';
import { AssetDetailPage } from './pages/AssetDetailPage';
import { AssetsPage } from './pages/AssetsPage';
import { AuditPage } from './pages/AuditPage';
import { EnvironmentDetailPage } from './pages/EnvironmentDetailPage';
import { EnvironmentsPage } from './pages/EnvironmentsPage';
import { LoginPage } from './pages/LoginPage';
import { MapPage } from './pages/MapPage';
import { TemplatesPage } from './pages/TemplatesPage';

export function App() {
  const [authState, setAuthState] = useState<'checking' | 'authed' | 'guest'>('checking');
  const [meta, setMeta] = useState<AdminMeta | null>(null);

  const loadMeta = useCallback(async () => {
    try {
      const m = await adminApi.getMeta();
      setMeta(m);
    } catch {
      // ignore if session expired
    }
  }, []);

  const checkSession = useCallback(async () => {
    try {
      const sess = await adminApi.getSession();
      if (sess.authenticated) {
        setAuthState('authed');
        void loadMeta();
      } else {
        setAuthState('guest');
      }
    } catch {
      setAuthState('guest');
    }
  }, [loadMeta]);

  useEffect(() => {
    void checkSession();
  }, [checkSession]);

  const handleLogout = async () => {
    try {
      await adminApi.logout();
    } finally {
      setAuthState('guest');
      setMeta(null);
    }
  };

  if (authState === 'checking') {
    return (
      <div className="login-wrap">
        <span className="text-muted">正在打开…</span>
      </div>
    );
  }

  if (authState === 'guest') {
    return <LoginPage onSuccess={() => void checkSession()} />;
  }

  return (
    <AppShellLayout
      totalAssets={meta?.total_assets}
      untaggedCount={meta?.untagged_count}
      onLogout={() => void handleLogout()}
    >
      <Routes>
        <Route path="/" element={<Navigate to="/assets" replace />} />
        <Route path="/login" element={<Navigate to="/assets" replace />} />
        <Route path="/assets" element={<AssetsPage meta={meta} onMetaRefresh={() => void loadMeta()} />} />
        <Route
          path="/assets/:kind/:slug"
          element={<AssetDetailPage meta={meta} onMetaRefresh={() => void loadMeta()} />}
        />
        <Route path="/map" element={<MapPage meta={meta} onMetaRefresh={() => void loadMeta()} />} />
        <Route path="/environments" element={<EnvironmentsPage meta={meta} />} />
        <Route path="/environments/:id" element={<EnvironmentDetailPage meta={meta} />} />
        <Route path="/templates" element={<TemplatesPage meta={meta} />} />
        <Route path="/audit" element={<AuditPage />} />
        <Route path="*" element={<Navigate to="/assets" replace />} />
      </Routes>
    </AppShellLayout>
  );
}
