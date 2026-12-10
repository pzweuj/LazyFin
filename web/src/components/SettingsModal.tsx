import React, { useEffect, useState } from 'react';
import { api } from '../api/client';
import type { AgentAPIType, AgentRole, LLMStatus, LLMTestResult } from '../types';

interface SettingsModalProps {
  initialTab?: 'llm' | 'account';
  username: string;
  onClose: () => void;
  onLLMUpdated: (status: LLMStatus) => void;
  onLoggedOut: () => void;
  onToast: (msg: string) => void;
}

interface RoleFormState {
  api_type: AgentAPIType;
  endpoint: string;
  api_key: string;
  model: string;
  prompt_text: string;
  has_saved_key: boolean;
  api_key_masked: string;
  default_prompt: string;
  inherited: boolean;
  effective_model: string;
  configured: boolean;
}

interface RoleSnapshot {
  api_type: AgentAPIType;
  endpoint: string;
  model: string;
  prompt_text: string;
}

interface TeamSnapshot {
  timeoutSec: string;
  roles: Record<AgentRole, RoleSnapshot>;
}

const ROLE_ORDER: { role: AgentRole; short: string; badge: string; desc: string }[] = [
  {
    role: 'decision',
    short: '决策角色',
    badge: '主沟通 · 总结',
    desc: '你直接沟通的对象：汇总正反方发言给出建议，并将账本变动整理为可确认草稿。',
  },
  {
    role: 'pro',
    short: '正方角色',
    badge: '第 1 顺位 · 进取',
    desc: '优先发言：聚焦正面进展、资金效率与配置成长机会（端点留空则默认继承决策角色）。',
  },
  {
    role: 'con',
    short: '反方角色',
    badge: '第 2 顺位 · 审慎',
    desc: '回应正方：聚焦现金安全垫、集中度/汇率风险与估算口径盲点（端点留空则默认继承决策角色）。',
  },
];

const emptyRoleForm = (): RoleFormState => ({
  api_type: 'chat',
  endpoint: '',
  api_key: '',
  model: '',
  prompt_text: '',
  has_saved_key: false,
  api_key_masked: '',
  default_prompt: '',
  inherited: false,
  effective_model: '',
  configured: false,
});

export const SettingsModal: React.FC<SettingsModalProps> = ({
  initialTab = 'llm',
  username,
  onClose,
  onLLMUpdated,
  onLoggedOut,
  onToast,
}) => {
  const [tab, setTab] = useState<'llm' | 'account'>(initialTab);
  const [activeRole, setActiveRole] = useState<AgentRole>('decision');
  const [roles, setRoles] = useState<Record<AgentRole, RoleFormState>>({
    decision: emptyRoleForm(),
    pro: emptyRoleForm(),
    con: emptyRoleForm(),
  });
  const [timeoutSec, setTimeoutSec] = useState('60');
  const [savedSnapshot, setSavedSnapshot] = useState<TeamSnapshot | null>(null);
  const [showPromptEditor, setShowPromptEditor] = useState(false);
  const [showKeyInput, setShowKeyInput] = useState(false);
  const [confirmClose, setConfirmClose] = useState(false);
  const [savingLLM, setSavingLLM] = useState(false);
  const [testingRole, setTestingRole] = useState<AgentRole | null>(null);
  const [testResults, setTestResults] = useState<Partial<Record<AgentRole, LLMTestResult>>>({});

  // Password state
  const [curPwd, setCurPwd] = useState('');
  const [newPwd, setNewPwd] = useState('');
  const [confirmPwd, setConfirmPwd] = useState('');
  const [savingPwd, setSavingPwd] = useState(false);
  const [pwdError, setPwdError] = useState('');

  const hydrateFromStatus = (st: LLMStatus) => {
    const nextTimeout = String(st.timeout_seconds || 60);
    setTimeoutSec(nextTimeout);
    const map: Record<AgentRole, RoleFormState> = {
      decision: emptyRoleForm(),
      pro: emptyRoleForm(),
      con: emptyRoleForm(),
    };
    const snapRoles: Record<AgentRole, RoleSnapshot> = {
      decision: { api_type: 'chat', endpoint: '', model: '', prompt_text: '' },
      pro: { api_type: 'chat', endpoint: '', model: '', prompt_text: '' },
      con: { api_type: 'chat', endpoint: '', model: '', prompt_text: '' },
    };
    for (const a of st.agents || []) {
      const apiType: AgentAPIType = a.api_type === 'responses' ? 'responses' : 'chat';
      const promptText = a.system_prompt || a.default_prompt || '';
      map[a.role] = {
        api_type: apiType,
        endpoint: a.endpoint || '',
        api_key: '',
        model: a.model || '',
        prompt_text: promptText,
        has_saved_key: a.has_api_key,
        api_key_masked: a.api_key_masked || '',
        default_prompt: a.default_prompt || '',
        inherited: a.inherited,
        effective_model: a.effective_model || '',
        configured: a.configured,
      };
      snapRoles[a.role] = {
        api_type: apiType,
        endpoint: (a.endpoint || '').trim(),
        model: (a.model || '').trim(),
        prompt_text: promptText,
      };
    }
    setRoles(map);
    setSavedSnapshot({ timeoutSec: nextTimeout, roles: snapRoles });
    setConfirmClose(false);
  };

  useEffect(() => {
    api
      .getLLMSettings()
      .then((st) => hydrateFromStatus(st))
      .catch(() => {});
  }, []);

  const isRoleDirty = (role: AgentRole): boolean => {
    if (!savedSnapshot) return false;
    const f = roles[role];
    const base = savedSnapshot.roles[role];
    return (
      f.api_type !== base.api_type ||
      f.endpoint.trim() !== base.endpoint ||
      f.model.trim() !== base.model ||
      f.api_key.trim() !== '' ||
      f.prompt_text !== base.prompt_text
    );
  };

  const isLLMDirty =
    savedSnapshot !== null &&
    (timeoutSec.trim() !== savedSnapshot.timeoutSec ||
      isRoleDirty('decision') ||
      isRoleDirty('pro') ||
      isRoleDirty('con'));

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return;
      if (isLLMDirty) {
        setConfirmClose(true);
      } else {
        onClose();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [isLLMDirty, onClose]);

  const requestClose = () => {
    if (isLLMDirty) {
      setConfirmClose(true);
      return;
    }
    onClose();
  };

  const updateRoleField = <K extends keyof RoleFormState>(
    role: AgentRole,
    key: K,
    value: RoleFormState[K]
  ) => {
    setRoles((prev) => ({
      ...prev,
      [role]: { ...prev[role], [key]: value },
    }));
    setConfirmClose(false);
    if (key === 'api_type' || key === 'endpoint' || key === 'model' || key === 'api_key') {
      setTestResults((prev) => ({ ...prev, [role]: undefined }));
    }
  };

  const buildSavePayload = (clearKeyForRole?: AgentRole) => {
    const dec = roles.decision;
    const toInput = (role: AgentRole) => {
      const f = roles[role];
      const trimmedPrompt = f.prompt_text.trim();
      const effectivePrompt =
        trimmedPrompt === '' || trimmedPrompt === f.default_prompt.trim() ? '' : trimmedPrompt;
      const inheritsAll = role !== 'decision' && !f.endpoint.trim() && !f.model.trim();
      return {
        api_type: inheritsAll ? dec.api_type : f.api_type,
        endpoint: f.endpoint.trim(),
        api_key: f.api_key.trim() || undefined,
        clear_api_key: clearKeyForRole === role,
        model: f.model.trim(),
        system_prompt: effectivePrompt,
      };
    };
    return {
      pro: toInput('pro'),
      con: toInput('con'),
      decision: toInput('decision'),
      timeout_seconds: Math.min(300, Math.max(5, Number(timeoutSec) || 60)),
    };
  };

  const handleSaveLLM = async (clearKeyForRole?: AgentRole, closeAfter = false) => {
    setSavingLLM(true);
    try {
      const updated = await api.saveLLMSettings(buildSavePayload(clearKeyForRole));
      hydrateFromStatus(updated);
      onLLMUpdated(updated);
      onToast(clearKeyForRole ? '已清除该角色的 API Key' : 'Agent 团队模型配置已保存并生效');
      if (closeAfter) {
        onClose();
      }
    } catch (err) {
      onToast(err instanceof Error ? err.message : '保存配置失败');
    } finally {
      setSavingLLM(false);
    }
  };

  const handleTestRole = async (role: AgentRole) => {
    setTestingRole(role);
    setTestResults((prev) => ({ ...prev, [role]: undefined }));
    try {
      const updated = await api.saveLLMSettings(buildSavePayload());
      hydrateFromStatus(updated);
      onLLMUpdated(updated);
      const res = await api.testLLMConnection(role);
      setTestResults((prev) => ({ ...prev, [role]: res }));
    } catch (err) {
      setTestResults((prev) => ({
        ...prev,
        [role]: {
          ok: false,
          role,
          api_type: roles[role].api_type,
          latency_ms: 0,
          message: err instanceof Error ? err.message : '连接测试失败',
        },
      }));
    } finally {
      setTestingRole(null);
    }
  };

  const copyDecisionToRole = (target: AgentRole) => {
    const dec = roles.decision;
    setRoles((prev) => ({
      ...prev,
      [target]: {
        ...prev[target],
        api_type: dec.api_type,
        endpoint: dec.endpoint,
        model: dec.model,
        ...(dec.api_key ? { api_key: dec.api_key } : {}),
      },
    }));
    setTestResults((prev) => ({ ...prev, [target]: undefined }));
    setConfirmClose(false);
    onToast('已填入决策角色的端点与协议，可继续修改模型名称');
  };

  const handleChangePassword = async (e: React.FormEvent) => {
    e.preventDefault();
    setPwdError('');
    if (newPwd.length < 6) {
      setPwdError('新密码长度至少 6 位');
      return;
    }
    if (newPwd !== confirmPwd) {
      setPwdError('两次输入的新密码不一致');
      return;
    }
    setSavingPwd(true);
    try {
      await api.changePassword(curPwd, newPwd);
      setCurPwd('');
      setNewPwd('');
      setConfirmPwd('');
      onToast('登录密码已更新');
    } catch (err) {
      setPwdError(err instanceof Error ? err.message : '修改密码失败');
    } finally {
      setSavingPwd(false);
    }
  };

  const handleLogout = async () => {
    try {
      await api.logout();
    } catch {
      // Even if session already expired on server, clear client auth state cleanly
    } finally {
      onLoggedOut();
    }
  };

  const previewRole = (role: AgentRole) => {
    const f = roles[role];
    const dec = roles.decision;
    if (role !== 'decision' && !f.endpoint.trim() && !f.model.trim()) {
      return {
        model: dec.model.trim() || f.effective_model,
        apiType: dec.api_type,
        inheritedAll: true,
        inheritedEndpoint: true,
        configured: dec.configured || (!!dec.endpoint.trim() && !!dec.model.trim()),
      };
    }
    if (role !== 'decision' && !f.endpoint.trim()) {
      return {
        model: f.model.trim(),
        apiType: f.api_type,
        inheritedAll: false,
        inheritedEndpoint: true,
        configured: (!!dec.endpoint.trim() || dec.configured) && !!f.model.trim(),
      };
    }
    return {
      model: f.model.trim(),
      apiType: f.api_type,
      inheritedAll: false,
      inheritedEndpoint: false,
      configured: f.configured || (!!f.endpoint.trim() && !!f.model.trim()),
    };
  };

  const curMeta = ROLE_ORDER.find((r) => r.role === activeRole)!;
  const curForm = roles[activeRole];
  const curPreview = previewRole(activeRole);
  const curTest = testResults[activeRole];
  const isPromptEmpty = curForm.prompt_text.trim() === '';
  const isPromptCustomized =
    !isPromptEmpty && curForm.prompt_text.trim() !== curForm.default_prompt.trim();
  const hasEndpointWarning =
    curForm.endpoint.trim() !== '' && !/^https?:\/\//i.test(curForm.endpoint.trim());
  const savedEndpoint = savedSnapshot?.roles[activeRole]?.endpoint || '';
  const endpointHostChangedWithSavedKey =
    curForm.has_saved_key &&
    curForm.api_key.trim() === '' &&
    savedEndpoint !== '' &&
    curForm.endpoint.trim() !== '' &&
    curForm.endpoint.trim().replace(/\/+$/, '').toLowerCase() !==
      savedEndpoint.replace(/\/+$/, '').toLowerCase();

  return (
    <div className="modal-backdrop">
      <div className="modal-card modal-card-wide" role="dialog" aria-modal="true" aria-label="系统设置">
        <div className="inspector-head modal-sticky-head">
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
            <h3 style={{ margin: 0, fontSize: 17 }}>系统设置</h3>
            {isLLMDirty && <span className="tag tag-warn">有未保存修改</span>}
          </div>
          <button type="button" className="btn btn-ghost btn-sm" onClick={requestClose}>
            关闭
          </button>
        </div>

        {confirmClose && (
          <div className="notice-strip warn" style={{ marginBottom: 14 }}>
            <div className="notice-text" style={{ fontSize: 12.5 }}>
              <strong>Agent 配置有未保存的修改</strong>，直接关闭会丢失当前编辑内容。
            </div>
            <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => setConfirmClose(false)}
              >
                继续编辑
              </button>
              <button type="button" className="btn btn-danger-ghost btn-sm" onClick={onClose}>
                放弃并关闭
              </button>
              <button
                type="button"
                className="btn btn-primary btn-sm"
                disabled={savingLLM}
                onClick={() => handleSaveLLM(undefined, true)}
              >
                {savingLLM ? '保存中...' : '保存并关闭'}
              </button>
            </div>
          </div>
        )}

        <div className="modal-tabs">
          <button
            type="button"
            className={`modal-tab ${tab === 'llm' ? 'active' : ''}`}
            onClick={() => setTab('llm')}
          >
            Agent 团队配置
          </button>
          <button
            type="button"
            className={`modal-tab ${tab === 'account' ? 'active' : ''}`}
            onClick={() => setTab('account')}
          >
            账户与安全
          </button>
        </div>

        {tab === 'llm' && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
            <div className="secondary" style={{ fontSize: 12.5, lineHeight: 1.6 }}>
              支持为<strong>正方</strong>、<strong>反方</strong>、<strong>决策角色</strong>分别接入不同的模型与端点，仅使用标准 OpenAI 兼容的{' '}
              <code>/chat/completions</code> 或 <code>/responses</code> 接口。密钥仅存本地 SQLite，导出备份时自动脱敏剥离。
            </div>

            {/* 3-Role Switcher Cards */}
            <div className="role-switcher-grid">
              {ROLE_ORDER.map((r) => {
                const pv = previewRole(r.role);
                const dirty = isRoleDirty(r.role);
                const isSelected = activeRole === r.role;
                return (
                  <button
                    key={r.role}
                    type="button"
                    className={`role-tab-card role-${r.role} ${isSelected ? 'active' : ''}`}
                    onClick={() => {
                      setActiveRole(r.role);
                      setShowKeyInput(false);
                    }}
                  >
                    <div className="role-tab-top">
                      <span className="role-tab-name">
                        {r.short}
                        {dirty && (
                          <span className="muted" style={{ fontSize: 11, fontWeight: 500, marginLeft: 5 }}>
                            · 未保存
                          </span>
                        )}
                      </span>
                      <span
                        className={`status-dot ${pv.configured ? 'online' : 'warn'}`}
                        title={pv.configured ? '已就绪' : '待配置'}
                      />
                    </div>
                    <div className="role-tab-badge">{r.badge}</div>
                    <div className="role-tab-model">
                      {pv.model
                        ? `${pv.model} · ${pv.apiType === 'responses' ? 'Responses' : 'Chat'}${pv.inheritedAll ? '（继承）' : ''}`
                        : r.role === 'decision'
                          ? '未配置'
                          : '默认继承决策'}
                    </div>
                  </button>
                );
              })}
            </div>

            {/* Active Role Config Panel */}
            <div className="role-config-panel">
              <div className="role-config-head">
                <div>
                  <div style={{ fontWeight: 600, fontSize: 14 }}>
                    {curMeta.short}
                    <span className="tag tag-neutral" style={{ marginLeft: 8, fontSize: 11 }}>
                      {curMeta.badge}
                    </span>
                  </div>
                  <div className="muted" style={{ fontSize: 12, marginTop: 3 }}>
                    {curMeta.desc}
                  </div>
                </div>
                {activeRole !== 'decision' && (
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    onClick={() => copyDecisionToRole(activeRole)}
                  >
                    复制决策端点
                  </button>
                )}
              </div>

              {/* OpenAI Protocol Toggle: chat vs responses only */}
              <div className="field">
                <label>
                  接口协议（OpenAI 兼容）
                  {curPreview.inheritedAll && (
                    <span className="muted" style={{ marginLeft: 6 }}>
                      当前全量继承决策角色协议（{roles.decision.api_type === 'responses' ? 'Responses' : 'Chat'}）
                    </span>
                  )}
                </label>
                <div className="pill-group">
                  <button
                    type="button"
                    className={`pill-btn ${curPreview.apiType === 'chat' ? 'active' : ''}`}
                    onClick={() => updateRoleField(activeRole, 'api_type', 'chat')}
                    disabled={curPreview.inheritedAll}
                    title={curPreview.inheritedAll ? '当前端点与模型均留空，默认跟随决策角色协议；填入独立模型或端点后可单独指定' : undefined}
                  >
                    Chat Completions (/chat/completions)
                  </button>
                  <button
                    type="button"
                    className={`pill-btn ${curPreview.apiType === 'responses' ? 'active' : ''}`}
                    onClick={() => updateRoleField(activeRole, 'api_type', 'responses')}
                    disabled={curPreview.inheritedAll}
                    title={curPreview.inheritedAll ? '当前端点与模型均留空，默认跟随决策角色协议；填入独立模型或端点后可单独指定' : undefined}
                  >
                    Responses (/responses)
                  </button>
                </div>
              </div>

              <div className="field">
                <label>
                  接口端点 (Endpoint)
                  {activeRole !== 'decision' && !curForm.endpoint.trim() && (
                    <span className="muted" style={{ marginLeft: 6 }}>
                      当前继承决策角色端点{roles.decision.endpoint.trim() ? `（${roles.decision.endpoint.trim()}）` : ''}
                    </span>
                  )}
                </label>
                <input
                  className="input"
                  value={curForm.endpoint}
                  onChange={(e) => updateRoleField(activeRole, 'endpoint', e.target.value)}
                  placeholder={
                    activeRole === 'decision'
                      ? 'https://api.openai.com/v1'
                      : '留空继承决策端点，或填独立端点'
                  }
                />
                {hasEndpointWarning && (
                  <span className="muted" style={{ fontSize: 11.5, color: 'var(--tv-amber)' }}>
                    端点通常需要包含协议头，如 https://...
                  </span>
                )}
                {endpointHostChangedWithSavedKey && (
                  <span className="muted" style={{ fontSize: 11.5, color: 'var(--tv-amber)' }}>
                    已变更端点地址：为防跨站点密钥泄露，保存后原 API Key 将自动清空，请填写新端点对应密钥。
                  </span>
                )}
              </div>

              <div className="inspector-grid">
                <div className="field">
                  <label>模型名称 (Model)</label>
                  <input
                    className="input"
                    value={curForm.model}
                    onChange={(e) => updateRoleField(activeRole, 'model', e.target.value)}
                    placeholder={
                      activeRole === 'decision'
                        ? '如 gpt-4o-mini / gpt-5-mini'
                        : '留空继承决策模型，或填专属模型'
                    }
                  />
                </div>
                <div className="field">
                  <label style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                    <span>
                      API Key{' '}
                      {curForm.has_saved_key ? `（已保存：${curForm.api_key_masked}）` : '（本地端点可留空）'}
                    </span>
                    <span style={{ display: 'inline-flex', gap: 6, alignItems: 'center' }}>
                      {curForm.api_key && (
                        <button
                          type="button"
                          className="btn btn-ghost btn-sm"
                          style={{ padding: '0 4px', fontSize: 11.5 }}
                          onClick={() => setShowKeyInput((v) => !v)}
                        >
                          {showKeyInput ? '隐藏' : '显示'}
                        </button>
                      )}
                      {curForm.has_saved_key && (
                        <button
                          type="button"
                          className="btn btn-danger-ghost btn-sm"
                          style={{ padding: '0 4px', fontSize: 11.5 }}
                          onClick={() => handleSaveLLM(activeRole)}
                        >
                          清除
                        </button>
                      )}
                    </span>
                  </label>
                  <input
                    type={showKeyInput ? 'text' : 'password'}
                    className="input"
                    value={curForm.api_key}
                    onChange={(e) => updateRoleField(activeRole, 'api_key', e.target.value)}
                    placeholder={
                      curForm.has_saved_key
                        ? '留空保持已存密钥，或粘贴新密钥覆盖'
                        : activeRole === 'decision'
                          ? 'sk-...'
                          : '同端点可留空继承，不同端点请单独填写'
                    }
                  />
                </div>
              </div>

              {/* Built-in Prompt Viewer / Customizer */}
              <div className="prompt-collapse">
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  style={{ padding: '4px 0', fontSize: 12 }}
                  onClick={() => setShowPromptEditor((v) => !v)}
                >
                  {showPromptEditor ? '▾ 收起角色内置提示词' : '▸ 查看 / 微调该角色提示词（已内置默认提示词）'}
                  {isPromptCustomized ? ' · 已自定义' : ''}
                </button>
                {showPromptEditor && (
                  <div style={{ marginTop: 8, display: 'flex', flexDirection: 'column', gap: 6 }}>
                    <textarea
                      className="textarea prompt-textarea"
                      rows={8}
                      value={curForm.prompt_text}
                      onChange={(e) => updateRoleField(activeRole, 'prompt_text', e.target.value)}
                      placeholder="输入自定义角色提示词；若留空，保存后将自动使用系统内置提示词"
                    />
                    <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                      <span className="muted" style={{ fontSize: 11.5 }}>
                        {isPromptEmpty
                          ? '当前已清空，保存后将恢复使用系统内置默认提示词。'
                          : activeRole === 'decision'
                            ? '系统会自动附带结构化账本提取契约，微调语气不会影响草稿解析。'
                            : '可直接修改或清空后粘贴；恢复默认将使用系统内置的角色提示词。'}
                      </span>
                      {(isPromptCustomized || isPromptEmpty) && curForm.default_prompt && (
                        <button
                          type="button"
                          className="btn btn-ghost btn-sm"
                          onClick={() => updateRoleField(activeRole, 'prompt_text', curForm.default_prompt)}
                        >
                          {isPromptEmpty ? '填入内置提示词' : '恢复内置提示词'}
                        </button>
                      )}
                    </div>
                  </div>
                )}
              </div>
            </div>

            {/* Shared Timeout */}
            <div className="inspector-grid">
              <div className="field">
                <label>单角色请求超时（秒，5–300）</label>
                <input
                  type="number"
                  min={5}
                  max={300}
                  className="input input-num"
                  value={timeoutSec}
                  onChange={(e) => {
                    setTimeoutSec(e.target.value);
                    setConfirmClose(false);
                  }}
                />
              </div>
              <div className="field" style={{ justifyContent: 'flex-end' }}>
                <span className="muted" style={{ fontSize: 11.5, lineHeight: 1.5 }}>
                  发言顺序固定为：正方 → 反方 → 决策角色总结。若使用推理模型，建议设置 60–120 秒。
                </span>
              </div>
            </div>

            {curTest && (
              <div
                className={`notice-strip ${curTest.ok ? '' : 'warn'}`}
                style={{
                  margin: 0,
                  borderColor: curTest.ok ? 'var(--tag-cash-border)' : undefined,
                  background: curTest.ok ? 'var(--tag-cash-bg)' : undefined,
                }}
              >
                <div className="notice-text" style={{ fontSize: 12.5 }}>
                  <strong>
                    {curMeta.short}
                    {curTest.ok ? '测试通过：' : '测试失败：'}
                  </strong>
                  {curTest.message}
                </div>
              </div>
            )}

            <div className="modal-foot-actions">
              <button
                type="button"
                className="btn"
                disabled={testingRole !== null || savingLLM}
                onClick={() => handleTestRole(activeRole)}
              >
                {testingRole === activeRole ? '测试连接中...' : `保存并测试${curMeta.short}`}
              </button>
              <div className="modal-foot-right">
                <button
                  type="button"
                  className="btn"
                  disabled={savingLLM || testingRole !== null}
                  onClick={() => handleSaveLLM()}
                >
                  {savingLLM ? '保存中...' : '保存配置'}
                </button>
                <button
                  type="button"
                  className="btn btn-primary"
                  disabled={savingLLM || testingRole !== null}
                  onClick={() => handleSaveLLM(undefined, true)}
                >
                  {savingLLM ? '保存中...' : '保存并关闭'}
                </button>
              </div>
            </div>
          </div>
        )}

        {tab === 'account' && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
            <div
              style={{
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'space-between',
                gap: 10,
                flexWrap: 'wrap',
                padding: '12px 14px',
                borderRadius: 8,
                background: 'var(--bg-subtle)',
                border: '1px solid var(--line-hairline)',
              }}
            >
              <div>
                <div className="muted" style={{ fontSize: 11.5 }}>
                  当前登录账户（本地单用户）
                </div>
                <div style={{ fontWeight: 600, fontSize: 15, marginTop: 2 }}>{username}</div>
              </div>
              <button type="button" className="btn btn-danger-ghost btn-sm" onClick={handleLogout}>
                退出登录
              </button>
            </div>

            <form onSubmit={handleChangePassword} style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
              <div style={{ fontWeight: 600, fontSize: 13.5 }}>修改登录密码</div>
              <div className="field">
                <label>当前密码</label>
                <input
                  type="password"
                  className="input"
                  value={curPwd}
                  onChange={(e) => setCurPwd(e.target.value)}
                  required
                />
              </div>
              <div className="inspector-grid">
                <div className="field">
                  <label>新密码（至少 6 位）</label>
                  <input
                    type="password"
                    className="input"
                    value={newPwd}
                    onChange={(e) => setNewPwd(e.target.value)}
                    required
                  />
                </div>
                <div className="field">
                  <label>确认新密码</label>
                  <input
                    type="password"
                    className="input"
                    value={confirmPwd}
                    onChange={(e) => setConfirmPwd(e.target.value)}
                    required
                  />
                </div>
              </div>

              {pwdError && (
                <div className="notice-strip warn" style={{ margin: 0, padding: '8px 12px' }}>
                  <div className="notice-text" style={{ fontSize: 12.5 }}>
                    {pwdError}
                  </div>
                </div>
              )}

              <div style={{ display: 'flex', justifyContent: 'flex-end' }}>
                <button type="submit" className="btn btn-primary btn-sm" disabled={savingPwd}>
                  {savingPwd ? '更新中...' : '更新密码'}
                </button>
              </div>
            </form>
          </div>
        )}
      </div>
    </div>
  );
};
