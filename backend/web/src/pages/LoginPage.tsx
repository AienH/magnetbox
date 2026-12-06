import { useState, type FormEvent } from 'react';
import { api, describeError } from '../api';
import type { Me } from '../types';
import { Icon } from '../components/Icon';
import { Button, Field } from '../components/ui';

interface Props {
  onLogin: (me: Me) => void;
}

export function LoginPage({ onLogin }: Props) {
  const [username, setUsername] = useState('admin');
  const [password, setPassword] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError('');
    try {
      const res = await api.login(username.trim(), password);
      onLogin({ authenticated: true, username: res.username, noAuth: false });
    } catch (err) {
      setError(describeError(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="login-page">
      <form className="login-card" onSubmit={(e) => void submit(e)}>
        <div className="brand login-brand">
          <span className="brand-mark large">
            <Icon name="magnet" size={28} />
          </span>
          <span className="brand-name">MagnetBox</span>
        </div>
        <p className="muted login-sub">登录以管理下载任务</p>
        {error && (
          <div className="alert alert-error" role="alert">
            <Icon name="alert" size={16} />
            <span>{error}</span>
          </div>
        )}
        <Field label="用户名">
          <input className="input" value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" autoCapitalize="none" spellCheck={false} required data-testid="username" />
        </Field>
        <Field label="密码">
          <input
            className="input"
            type="password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            autoComplete="current-password"
            required
            data-testid="password"
          />
        </Field>
        <Button variant="primary" type="submit" disabled={busy || !password} className="login-submit" data-testid="login">
          {busy ? '登录中…' : '登录'}
        </Button>
        <p className="muted small login-hint">账号由服务端环境变量 MB_USERNAME / MB_PASSWORD 配置。</p>
      </form>
    </div>
  );
}
