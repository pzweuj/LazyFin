import React, { useRef, useState } from 'react';
import { api } from '../api/client';
import type { AuthState } from '../types';

interface BackupModalProps {
  onClose: () => void;
  onRestored: (auth?: AuthState) => Promise<void>;
  onToast: (msg: string) => void;
}

export const BackupModal: React.FC<BackupModalProps> = ({ onClose, onRestored, onToast }) => {
  const fileRef = useRef<HTMLInputElement | null>(null);
  const backdropDownRef = useRef(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  const handleExport = async () => {
    setBusy(true);
    setError('');
    try {
      await api.exportBackup();
      onToast('已下载一致性 SQLite 备份文件');
    } catch (err) {
      setError(err instanceof Error ? err.message : '备份下载失败');
    } finally {
      setBusy(false);
    }
  };

  const handleRestore = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;
    setBusy(true);
    setError('');
    try {
      const res = await api.restoreBackup(file);
      await onRestored(res.auth);
      onToast(
        res.auth && res.auth.needs_setup
          ? '已恢复历史档案，请设置新账户密码以继续使用'
          : '已从备份恢复全部年度档案'
      );
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : '恢复备份失败');
    } finally {
      setBusy(false);
      if (fileRef.current) fileRef.current.value = '';
    }
  };

  return (
    <div
      className="modal-backdrop"
      onMouseDown={(e) => {
        backdropDownRef.current = e.target === e.currentTarget;
      }}
      onClick={(e) => {
        if (backdropDownRef.current && e.target === e.currentTarget) {
          onClose();
        }
        backdropDownRef.current = false;
      }}
    >
      <div className="modal-card" onClick={(e) => e.stopPropagation()}>
        <div className="inspector-head">
          <h3 style={{ margin: 0, fontSize: 17 }}>数据备份与恢复</h3>
          <button type="button" className="btn btn-ghost btn-sm" onClick={onClose}>
            关闭
          </button>
        </div>

        <p className="secondary" style={{ margin: '0 0 16px', fontSize: 13 }}>
          CSV 导出适合在 Excel 中做透视分析；整库 SQLite 备份包含活动日志中的所有已提交数据、历史归档版本与明年计划，用于换机或来年恢复。
        </p>

        <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
          <div
            style={{
              padding: 14,
              border: '1px solid var(--line-hairline)',
              borderRadius: 7,
              background: 'var(--bg-elevated)',
            }}
          >
            <div style={{ fontWeight: 600, marginBottom: 4 }}>导出一致性整库备份 (.db)</div>
            <div className="muted" style={{ fontSize: 12.5, marginBottom: 10 }}>
              通过 SQLite VACUUM INTO 生成完整快照，安全覆盖 WAL 活动日志；为防密钥泄露，导出副本会自动剥离大模型 API Key 与当前登录会话。
            </div>
            <button type="button" className="btn btn-primary btn-sm" disabled={busy} onClick={handleExport}>
              {busy ? '处理中...' : '下载备份文件'}
            </button>
          </div>

          <div
            style={{
              padding: 14,
              border: '1px solid var(--line-hairline)',
              borderRadius: 7,
              background: 'var(--bg-elevated)',
            }}
          >
            <div style={{ fontWeight: 600, marginBottom: 4 }}>从备份文件恢复</div>
            <div className="muted" style={{ fontSize: 12.5, marginBottom: 10 }}>
              恢复前会自动校验文件完整性并在数据目录留存当前数据库副本。
            </div>
            <input
              ref={fileRef}
              type="file"
              accept=".db,.sqlite,.sqlite3"
              onChange={handleRestore}
              disabled={busy}
              style={{ fontSize: 12.5 }}
            />
          </div>
        </div>

        {error && (
          <div className="notice-strip warn" style={{ marginTop: 14, marginBottom: 0 }}>
            <div className="notice-text" style={{ fontSize: 12.5 }}>
              {error}
            </div>
          </div>
        )}
      </div>
    </div>
  );
};
