import React, { useState } from 'react';
import { api } from '../api/client';
import type { AuthState } from '../types';
import { BrandLogo, IconLock, IconMoon, IconSun } from './Icons';

interface AuthScreenProps {
  needsSetup: boolean;
  theme: 'dark' | 'light';
  onToggleTheme: () => void;
  onAuthenticated: (state: AuthState) => void;
}

export const AuthScreen: React.FC<AuthScreenProps> = ({
  needsSetup,
  theme,
  onToggleTheme,
  onAuthenticated,
}) => {
  const [username, setUsername] = useState(needsSetup ? 'admin' : '');
  const [password, setPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [showPwd, setShowPwd] = useState(false);
  const [showResetHelp, setShowResetHelp] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    if (!username.trim() || !password) {
      setError('请输入用户名和密码');
      return;
    }
    if (needsSetup) {
      if (password.length < 6) {
        setError('密码长度至少为 6 位');
        return;
      }
      if (password !== confirmPassword) {
        setError('两次输入的密码不一致');
        return;
      }
    }

    setBusy(true);
    try {
      const state = needsSetup
        ? await api.setupAuth(username.trim(), password)
        : await api.login(username.trim(), password);
      onAuthenticated(state);
    } catch (err) {
      setError(err instanceof Error ? err.message : '认证失败');
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="auth-screen">
      <div style={{ position: 'fixed', top: 18, right: 20 }}>
        <button
          type="button"
          className="icon-btn"
          onClick={onToggleTheme}
          title={theme === 'dark' ? '切换浅色主题' : '切换深色主题'}
        >
          {theme === 'dark' ? <IconSun /> : <IconMoon />}
        </button>
      </div>

      <div className="auth-card">
        <div style={{ display: 'flex', alignItems: 'center', gap: 12, marginBottom: 20 }}>
          <div className="brand-mark" style={{ width: 44, height: 44, borderRadius: 12 }}>
            <BrandLogo size={34} />
          </div>
          <div>
            <div style={{ fontSize: 20, fontWeight: 700, letterSpacing: '-0.02em' }}>LazyFin</div>
            <div className="muted" style={{ fontSize: 12 }}>
              个人年度财务复盘与资产工作台
            </div>
          </div>
        </div>

        <h2 style={{ margin: '0 0 6px', fontSize: 18, fontWeight: 600 }}>
          {needsSetup ? '初始化本地专属账户' : '欢迎回来'}
        </h2>
        <p className="secondary" style={{ margin: '0 0 20px', fontSize: 13 }}>
          {needsSetup
            ? '首次使用请设置单用户账户与密码，保护你本机的年度财务档案与模型密钥。'
            : '输入你的账户密码以解锁年度财务档案。'}
        </p>

        <form onSubmit={handleSubmit} style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
          <div className="field">
            <label>用户名</label>
            <input
              className="input"
              autoFocus
              autoComplete="username"
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              placeholder="例如 admin"
              required
            />
          </div>

          <div className="field">
            <label style={{ display: 'flex', justifyContent: 'space-between' }}>
              <span>密码</span>
              <button
                type="button"
                style={{
                  border: 'none',
                  background: 'transparent',
                  color: 'var(--accent-primary)',
                  fontSize: 11.5,
                  cursor: 'pointer',
                  padding: 0,
                }}
                onClick={() => setShowPwd((v) => !v)}
              >
                {showPwd ? '隐藏' : '显示'}
              </button>
            </label>
            <input
              type={showPwd ? 'text' : 'password'}
              className="input"
              autoComplete={needsSetup ? 'new-password' : 'current-password'}
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              placeholder={needsSetup ? '至少 6 位字符' : '请输入密码'}
              required
            />
          </div>

          {needsSetup && (
            <div className="field">
              <label>确认密码</label>
              <input
                type={showPwd ? 'text' : 'password'}
                className="input"
                autoComplete="new-password"
                value={confirmPassword}
                onChange={(e) => setConfirmPassword(e.target.value)}
                placeholder="再次输入密码"
                required
              />
            </div>
          )}

          {error && (
            <div className="notice-strip warn" style={{ margin: 0, padding: '9px 12px' }}>
              <div className="notice-text" style={{ fontSize: 12.5 }}>
                {error}
              </div>
            </div>
          )}

          <button
            type="submit"
            className="btn btn-primary"
            style={{ width: '100%', padding: '10px 14px', marginTop: 4 }}
            disabled={busy}
          >
            <IconLock size={14} />
            {busy ? '处理中...' : needsSetup ? '创建账户并进入工作台' : '登录工作台'}
          </button>
        </form>

        {!needsSetup && (
          <div style={{ marginTop: 14 }}>
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              style={{ padding: '2px 0', fontSize: 12 }}
              onClick={() => setShowResetHelp((v) => !v)}
            >
              {showResetHelp ? '收起重置说明' : '忘记一年前设的密码？查看宿主机重置命令'}
            </button>
            {showResetHelp && (
              <div
                style={{
                  marginTop: 8,
                  padding: '10px 12px',
                  borderRadius: 8,
                  background: 'var(--bg-subtle)',
                  border: '1px solid var(--line-hairline)',
                  fontSize: 12,
                }}
              >
                <div className="secondary">
                  在宿主机或 NAS 终端执行以下命令即可重设密码或清空登录凭据（财务数据完全保留）：
                </div>
                <code className="code-block-inline">
                  docker compose exec lazyfin /lazyfin --reset-auth
                </code>
                <code className="code-block-inline">
                  docker compose exec lazyfin /lazyfin --reset-password &quot;你的新密码&quot;
                </code>
              </div>
            )}
          </div>
        )}

        <div
          className="muted"
          style={{
            marginTop: 18,
            paddingTop: 14,
            borderTop: '1px solid var(--line-hairline)',
            fontSize: 11.5,
            display: 'flex',
            justifyContent: 'space-between',
            flexWrap: 'wrap',
            gap: 6,
          }}
        >
          <span>PBKDF2-SHA256 本地加盐哈希</span>
          <span>数据仅存于本机 SQLite</span>
        </div>
      </div>
    </div>
  );
};
