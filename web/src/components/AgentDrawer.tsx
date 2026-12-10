import React, { useEffect, useRef, useState } from 'react';
import { api } from '../api/client';
import type {
  AgentRole,
  CandidateOperation,
  ChatTurn,
  DraftProposal,
  LLMStatus,
  RoleMessage,
  YearDetailResponse,
} from '../types';
import {
  ASSET_CATEGORIES,
  CASHFLOW_CATEGORIES,
  CURRENCY_OPTIONS,
  formatRateMicro,
  inputStringToMinor,
  makeIdempotencyKey,
  minorToInputString,
} from '../utils/format';
import { IconChevronDown, IconSettings, IconTeam } from './Icons';

interface AgentDrawerProps {
  isOpen?: boolean;
  year: number;
  detail: YearDetailResponse;
  llm: LLMStatus;
  cloudConsentAck: boolean;
  onAckCloudConsent: () => Promise<void>;
  onOpenLLMSettings: () => void;
  onApplied: (detail: YearDetailResponse, appliedCount: number) => void;
  onClose: () => void;
}

const STARTER_PROMPTS = [
  '招行大概 20 万，支付宝共 10 万其中基金 7 万其余是余额，美股 3 万美元，今年存了 8 万。明年想多留点现金。',
  '请团队帮我点评一下今年的资产配置结构，明年应该优先留现金、加大投资还是提前还债？',
];

const formatSec = (ms?: number) => {
  if (!ms || ms <= 0) return '';
  return ms < 1000 ? `${ms}ms` : `${(ms / 1000).toFixed(1)}s`;
};

const apiBadge = (apiType?: string) => (apiType === 'responses' ? 'Responses' : 'Chat');

export const AgentDrawer: React.FC<AgentDrawerProps> = ({
  isOpen = true,
  year,
  detail,
  llm,
  cloudConsentAck,
  onAckCloudConsent,
  onOpenLLMSettings,
  onApplied,
  onClose,
}) => {
  const [turns, setTurns] = useState<ChatTurn[]>([]);
  const [input, setInput] = useState('');
  const [loading, setLoading] = useState(false);
  const [errorMsg, setErrorMsg] = useState('');

  // Live streaming turn-by-turn state
  const [pendingUserMsg, setPendingUserMsg] = useState<string>('');
  const [speakingRole, setSpeakingRole] = useState<{
    role: AgentRole;
    name: string;
    model?: string;
  } | null>(null);
  const [liveMessages, setLiveMessages] = useState<RoleMessage[]>([]);

  // Expand/collapse Pro & Con debate cards per historical & live turn
  const [expandedDebates, setExpandedDebates] = useState<Record<string, boolean>>({});
  const [expandedRoles, setExpandedRoles] = useState<Record<string, boolean>>({});
  const [liveDebateOpen, setLiveDebateOpen] = useState(true);

  const [activeProposal, setActiveProposal] = useState<{
    turnId: string;
    proposal: DraftProposal;
    idempotencyKey: string;
  } | null>(null);
  const [numDrafts, setNumDrafts] = useState<Record<string, string>>({});
  const [confirming, setConfirming] = useState(false);
  const [dismissing, setDismissing] = useState(false);
  const [dismissedQuestions, setDismissedQuestions] = useState<Set<string>>(new Set());

  const bodyRef = useRef<HTMLDivElement | null>(null);

  const scrollToBottom = () => {
    requestAnimationFrame(() => {
      if (bodyRef.current) {
        bodyRef.current.scrollTop = bodyRef.current.scrollHeight;
      }
    });
  };

  const initDraftMap = (proposal: DraftProposal): Record<string, string> => {
    const map: Record<string, string> = {};
    for (const op of proposal.operations || []) {
      if (op.kind === 'upsert_balance' && op.balance) {
        map[op.op_id] = minorToInputString(op.balance.amount_minor, op.balance.currency);
        op.balance.children?.forEach((ch, idx) => {
          map[`${op.op_id}:ch:${idx}`] = minorToInputString(ch.amount_minor, ch.currency);
        });
      } else if (op.kind === 'set_savings' && op.savings) {
        map[op.op_id] = minorToInputString(
          op.savings.amount_minor,
          op.savings.currency || detail.version.report_currency
        );
      } else if (op.kind === 'upsert_cashflow' && op.cashflow) {
        map[op.op_id] = minorToInputString(op.cashflow.amount_minor, op.cashflow.currency);
      } else if (op.kind === 'upsert_fx_rate' && op.fx_rate) {
        map[op.op_id] = formatRateMicro(op.fx_rate.rate_micro);
      }
    }
    return map;
  };

  useEffect(() => {
    let mounted = true;
    api
      .listChat(year)
      .then((res) => {
        if (!mounted) return;
        const list = res.turns || [];
        setTurns(list);
        const lastTurn = list[list.length - 1];
        if (lastTurn) {
          setExpandedDebates({ [lastTurn.id]: true });
        }
        const lastPending = [...list]
          .reverse()
          .find((t) => t.status === 'pending' && t.proposal?.operations?.length > 0);
        if (lastPending) {
          setActiveProposal({
            turnId: lastPending.id,
            proposal: lastPending.proposal,
            idempotencyKey: makeIdempotencyKey(),
          });
          setNumDrafts(initDraftMap(lastPending.proposal));
        } else {
          setActiveProposal(null);
          setNumDrafts({});
        }
        scrollToBottom();
      })
      .catch(() => {});
    return () => {
      mounted = false;
    };
  }, [year]);

  const needsCloudDisclosure = llm.configured && llm.is_cloud && !cloudConsentAck;

  const handleSend = async (overrideMsg?: string) => {
    const text = (overrideMsg ?? input).trim();
    if (!text || loading) return;
    setLoading(true);
    setErrorMsg('');
    setPendingUserMsg(text);
    setLiveMessages([]);
    setLiveDebateOpen(true);
    setSpeakingRole({ role: 'pro', name: '正方 · 进取视角' });
    scrollToBottom();

    try {
      const res = await api.streamChat(year, text, {
        onRoleStart: (ev) => {
          if (ev.role) {
            setSpeakingRole({
              role: ev.role,
              name: ev.name || ev.role,
              model: ev.model,
            });
            scrollToBottom();
          }
        },
        onRoleMessage: (msg) => {
          setLiveMessages((prev) => [...prev, msg]);
          scrollToBottom();
        },
      });

      setTurns((prev) => [...prev, res.turn]);
      setExpandedDebates((prev) => ({ ...prev, [res.turn.id]: true }));
      if ((res.proposal.operations?.length || 0) > 0 || (res.proposal.questions?.length || 0) > 0) {
        setActiveProposal({
          turnId: res.turn.id,
          proposal: res.proposal,
          idempotencyKey: makeIdempotencyKey(),
        });
        setNumDrafts(initDraftMap(res.proposal));
      } else {
        setActiveProposal(null);
        setNumDrafts({});
      }
      setDismissedQuestions(new Set());
      if (overrideMsg === undefined) {
        setInput('');
      }
      scrollToBottom();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : '团队讨论失败，输入已保留');
    } finally {
      setLoading(false);
      setPendingUserMsg('');
      setSpeakingRole(null);
      setLiveMessages([]);
    }
  };

  const updateOp = (opId: string, updater: (op: CandidateOperation) => CandidateOperation) => {
    setActiveProposal((prev) => {
      if (!prev) return prev;
      return {
        ...prev,
        proposal: {
          ...prev.proposal,
          operations: prev.proposal.operations.map((op) => (op.op_id === opId ? updater(op) : op)),
        },
      };
    });
  };

  const handleDismiss = async () => {
    if (!activeProposal) return;
    setDismissing(true);
    try {
      await api.dismissChatTurn(year, activeProposal.turnId);
      setTurns((prev) =>
        prev.map((t) => (t.id === activeProposal.turnId ? { ...t, status: 'dismissed' } : t))
      );
      setActiveProposal(null);
      setNumDrafts({});
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : '放弃草稿失败');
    } finally {
      setDismissing(false);
    }
  };

  const handleConfirm = async () => {
    if (!activeProposal) return;
    const selectedOps = activeProposal.proposal.operations.filter((o) => o.selected);
    if (selectedOps.length === 0) return;

    setConfirming(true);
    setErrorMsg('');
    try {
      const res = await api.confirmProposal(year, {
        version_id: detail.version.id,
        expected_revision: detail.version.revision,
        idempotency_key: activeProposal.idempotencyKey,
        turn_id: activeProposal.turnId,
        operations: selectedOps,
      });
      setTurns((prev) =>
        prev.map((t) => (t.id === activeProposal.turnId ? { ...t, status: 'confirmed' } : t))
      );
      setActiveProposal(null);
      setNumDrafts({});
      onApplied(res.detail, res.applied_count);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : '确认提交失败，可重试');
    } finally {
      setConfirming(false);
    }
  };

  const renderRoleCard = (msg: RoleMessage, key: string) => {
    const isCardOpen = expandedRoles[key] ?? true;
    const toggleCard = () =>
      setExpandedRoles((prev) => ({ ...prev, [key]: !(prev[key] ?? true) }));

    return (
      <div key={key} className={`team-msg-card team-role-${msg.role}${isCardOpen ? '' : ' is-collapsed'}`}>
        <button
          type="button"
          className="team-msg-head-btn"
          onClick={toggleCard}
          aria-expanded={isCardOpen}
          title={isCardOpen ? `折叠${msg.stance}观点` : `展开${msg.stance}观点`}
        >
          <div className="team-msg-title">
            <span className={`role-pill role-pill-${msg.role}`}>{msg.stance}</span>
            <span className="team-msg-name">{msg.name}</span>
          </div>
          <div className="team-msg-meta">
            {msg.model && <span className="team-model-chip">{msg.model}</span>}
            <span className="team-proto-chip">{apiBadge(msg.api_type)}</span>
            {msg.duration_ms > 0 && <span className="muted">{formatSec(msg.duration_ms)}</span>}
            <IconChevronDown
              size={13}
              className={isCardOpen ? 'chevron-rotated' : ''}
            />
          </div>
        </button>
        {isCardOpen ? (
          msg.error ? (
            <div className="team-msg-error">{msg.error}</div>
          ) : (
            <div className="team-msg-content">{msg.content}</div>
          )
        ) : (
          <div className="team-msg-collapsed-preview">
            {msg.error ? msg.error : msg.content}
          </div>
        )}
      </div>
    );
  };

  const selectedCount =
    activeProposal?.proposal.operations.filter((o) => o.selected).length || 0;

  const roster = llm.agents || [];

  return (
    <aside className={`chat-drawer${isOpen ? '' : ' is-hidden'}`} aria-label="Agent 决策团队对话" aria-hidden={!isOpen}>
      <div className="chat-drawer-head">
        <div style={{ display: 'flex', alignItems: 'center', gap: 9, minWidth: 0 }}>
          <div className="drawer-team-icon">
            <IconTeam size={16} />
          </div>
          <div style={{ minWidth: 0 }}>
            <div style={{ fontWeight: 600, fontSize: 14.5 }}>Agent 决策团队 · {year}</div>
            <div style={{ fontSize: 11.5, color: 'var(--ink-muted)' }}>
              正方 → 反方 轮流发言 · 决策角色向你总结
            </div>
          </div>
        </div>
        <div style={{ display: 'flex', gap: 4, alignItems: 'center', flexShrink: 0 }}>
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            onClick={onOpenLLMSettings}
            title="配置各角色模型与提示词"
          >
            <IconSettings size={14} />
          </button>
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            onClick={onClose}
            title="收起对话区（保留当前输入与未提交草稿）"
          >
            收起
          </button>
        </div>
      </div>

      {/* Team Model Roster Strip */}
      {roster.length > 0 && (
        <div className="team-roster-bar">
          {roster.map((ag) => (
            <button
              key={ag.role}
              type="button"
              className="roster-chip"
              onClick={onOpenLLMSettings}
              title={`${ag.name}：${ag.effective_model || '未配置'} (${apiBadge(ag.api_type)})，点击修改`}
            >
              <span className={`role-dot role-dot-${ag.role}`} />
              <span className="roster-chip-stance">{ag.stance}</span>
              <span className="roster-chip-model">
                {ag.effective_model || '未配置'}
              </span>
            </button>
          ))}
        </div>
      )}

      <div className="chat-drawer-body" ref={bodyRef}>
        {!llm.configured && (
          <div className="notice-strip" style={{ flexDirection: 'column', alignItems: 'flex-start' }}>
            <div className="notice-text">
              <div style={{ fontWeight: 600, marginBottom: 4 }}>尚未配置 Agent 团队模型</div>
              <div className="secondary" style={{ fontSize: 12.5, marginBottom: 10 }}>
                手工复盘、汇率同步、资产透视与明年计划均可直接使用。配置正方、反方与决策角色的 OpenAI 兼容端点（Chat / Responses）后，即可开启团队轮流讨论与草稿整理。
              </div>
              <button type="button" className="btn btn-primary btn-sm" onClick={onOpenLLMSettings}>
                <IconSettings size={13} />
                配置 Agent 团队模型
              </button>
            </div>
          </div>
        )}

        {needsCloudDisclosure && (
          <div className="notice-strip warn">
            <div className="notice-text">
              <div style={{ fontWeight: 600, marginBottom: 4 }}>云端模型数据发送范围说明</div>
              <div style={{ fontSize: 12.5, marginBottom: 8 }}>
                当前团队将连接 <strong>{llm.endpoint_host}</strong>。每轮讨论仅发送以下本年度必要上下文：
              </div>
              <ul style={{ margin: '0 0 10px 18px', padding: 0, fontSize: 12 }}>
                {llm.data_scope_summary.map((item) => (
                  <li key={item}>{item}</li>
                ))}
              </ul>
              <button type="button" className="btn btn-primary btn-sm" onClick={onAckCloudConsent}>
                了解并启用团队讨论
              </button>
            </div>
          </div>
        )}

        {turns.length === 0 && !loading && llm.configured && !needsCloudDisclosure && (
          <div className="team-welcome-box">
            <div style={{ fontWeight: 600, fontSize: 13.5, marginBottom: 6 }}>
              直接和「决策角色」聊聊你的 {year} 年财务
            </div>
            <div className="secondary" style={{ fontSize: 12.5, lineHeight: 1.65, marginBottom: 12 }}>
              每次发送消息后，<strong>正方（进取）</strong>与<strong>反方（审慎）</strong>会轮流分析发言，再由<strong>决策角色</strong>向你综合总结并整理可确认的账本草稿。点下方示例试试：
            </div>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
              {STARTER_PROMPTS.map((prompt, idx) => (
                <button
                  key={idx}
                  type="button"
                  className="starter-chip"
                  onClick={() => setInput(prompt)}
                >
                  “{prompt}”
                </button>
              ))}
            </div>
          </div>
        )}

        {/* Persisted Dialogue Turns */}
        {turns.map((turn) => {
          const teamMsgs = turn.proposal?.team_messages || [];
          const debateMsgs = teamMsgs.filter((m) => m.role === 'pro' || m.role === 'con');
          const decMsg = teamMsgs.find((m) => m.role === 'decision');
          const isDebateOpen = !!expandedDebates[turn.id];

          return (
            <div key={turn.id} className="chat-turn-group">
              <div className="chat-bubble-user">{turn.user_message}</div>

              {debateMsgs.length > 0 && (
                <div className="team-debate-block">
                  <button
                    type="button"
                    className="team-debate-toggle"
                    onClick={() =>
                      setExpandedDebates((prev) => ({ ...prev, [turn.id]: !prev[turn.id] }))
                    }
                  >
                    <span>
                      正反方轮流讨论（{debateMsgs.map((m) => m.stance).join(' → ')}）
                    </span>
                    <IconChevronDown
                      size={14}
                      className={isDebateOpen ? 'chevron-rotated' : ''}
                    />
                  </button>
                  {isDebateOpen && (
                    <div className="team-debate-list">
                      {debateMsgs.map((m, idx) => renderRoleCard(m, `${turn.id}-${m.role}-${idx}`))}
                    </div>
                  )}
                </div>
              )}

              <div className="chat-bubble-decision">
                <div className="team-msg-head" style={{ marginBottom: 7 }}>
                  <div className="team-msg-title">
                    <span className="role-pill role-pill-decision">决策总结</span>
                    <span className="team-msg-name">首席决策官</span>
                  </div>
                  {decMsg && (
                    <div className="team-msg-meta">
                      {decMsg.model && <span className="team-model-chip">{decMsg.model}</span>}
                      <span className="team-proto-chip">{apiBadge(decMsg.api_type)}</span>
                      {decMsg.duration_ms > 0 && (
                        <span className="muted">{formatSec(decMsg.duration_ms)}</span>
                      )}
                    </div>
                  )}
                </div>
                <div className="decision-reply-text">{turn.assistant_reply}</div>
                {turn.status === 'confirmed' && (
                  <div style={{ marginTop: 8 }}>
                    <span className="tag tag-cash">已确认写入草稿</span>
                  </div>
                )}
                {turn.status === 'dismissed' && (
                  <div style={{ marginTop: 8 }}>
                    <span className="tag tag-neutral">已放弃该轮草稿</span>
                  </div>
                )}
              </div>
            </div>
          );
        })}

        {/* Live Turn-by-Turn Streaming Progress */}
        {loading && pendingUserMsg && (
          <div className="chat-turn-group">
            <div className="chat-bubble-user">{pendingUserMsg}</div>

            {liveMessages.some((m) => m.role !== 'decision') && (
              <div className="team-debate-block">
                <button
                  type="button"
                  className="team-debate-toggle"
                  onClick={() => setLiveDebateOpen((v) => !v)}
                >
                  <span>
                    正反方轮流讨论（
                    {liveMessages
                      .filter((m) => m.role !== 'decision')
                      .map((m) => m.stance)
                      .join(' → ')}
                    ）
                  </span>
                  <IconChevronDown
                    size={14}
                    className={liveDebateOpen ? 'chevron-rotated' : ''}
                  />
                </button>
                {liveDebateOpen && (
                  <div className="team-debate-list">
                    {liveMessages
                      .filter((m) => m.role !== 'decision')
                      .map((m, idx) => renderRoleCard(m, `live-${m.role}-${idx}`))}
                  </div>
                )}
              </div>
            )}

            {speakingRole && (
              <div className={`speaking-indicator speaking-${speakingRole.role}`}>
                <span className="speaking-pulse" />
                <div>
                  <div style={{ fontWeight: 600, fontSize: 12.5 }}>
                    {speakingRole.name} 正在发言
                    {speakingRole.role === 'decision' ? '并综合总结…' : '…'}
                  </div>
                  {speakingRole.model && (
                    <div className="muted" style={{ fontSize: 11 }}>
                      模型：{speakingRole.model}
                    </div>
                  )}
                </div>
              </div>
            )}
          </div>
        )}

        {/* Active Editable Candidate Proposal */}
        {activeProposal && !loading && (
          <div className="proposal-card">
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
              <strong style={{ fontSize: 13.5 }}>决策角色整理的候选修改</strong>
              <span className="muted" style={{ fontSize: 12 }}>
                确认前可直接编辑任意项目
              </span>
            </div>

            {activeProposal.proposal.warnings?.map((w, idx) => (
              <div key={idx} className="tag tag-warn" style={{ whiteSpace: 'normal' }}>
                {w}
              </div>
            ))}

            {activeProposal.proposal.operations.map((op) => (
              <div key={op.op_id} className="proposal-op">
                <div style={{ display: 'flex', alignItems: 'flex-start', gap: 8 }}>
                  <input
                    type="checkbox"
                    checked={op.selected}
                    onChange={(e) =>
                      updateOp(op.op_id, (cur) => ({ ...cur, selected: e.target.checked }))
                    }
                    style={{ marginTop: 3 }}
                  />
                  <div style={{ flex: 1, minWidth: 0 }}>
                    <div style={{ fontWeight: 500, fontSize: 13 }}>{op.summary}</div>
                    {op.source_quote && (
                      <div className="quote-snippet" style={{ marginTop: 4 }}>
                        “{op.source_quote}”
                      </div>
                    )}
                    {op.needs_fx_currency && (
                      <div style={{ marginTop: 5 }}>
                        <span className="tag tag-warn">
                          缺少 {op.needs_fx_currency} 汇率（可先确认其余数字，稍后补汇率）
                        </span>
                      </div>
                    )}

                    {/* 1. upsert_balance */}
                    {op.kind === 'upsert_balance' && op.balance && (
                      <>
                        <div className="op-edit-grid">
                          <input
                            className="input op-edit-name"
                            value={op.balance.display_name}
                            onChange={(e) =>
                              updateOp(op.op_id, (cur) => ({
                                ...cur,
                                balance: cur.balance
                                  ? { ...cur.balance, display_name: e.target.value }
                                  : undefined,
                              }))
                            }
                            aria-label="账户名称"
                          />
                          <input
                            className="input input-num"
                            value={numDrafts[op.op_id] ?? ''}
                            onChange={(e) => {
                              const raw = e.target.value;
                              setNumDrafts((d) => ({ ...d, [op.op_id]: raw }));
                              const m = inputStringToMinor(raw, op.balance?.currency);
                              if (m !== null) {
                                updateOp(op.op_id, (cur) => ({
                                  ...cur,
                                  balance: cur.balance ? { ...cur.balance, amount_minor: m } : undefined,
                                }));
                              }
                            }}
                            aria-label="金额"
                          />
                          <select
                            className="select"
                            value={op.balance.currency}
                            onChange={(e) => {
                              const nextCurr = e.target.value;
                              const raw = numDrafts[op.op_id] ?? '';
                              const m = inputStringToMinor(raw, nextCurr);
                              updateOp(op.op_id, (cur) => ({
                                ...cur,
                                balance: cur.balance
                                  ? {
                                      ...cur.balance,
                                      currency: nextCurr,
                                      ...(m !== null ? { amount_minor: m } : {}),
                                    }
                                  : undefined,
                              }));
                            }}
                            aria-label="币种"
                          >
                            {CURRENCY_OPTIONS.map((c) => (
                              <option key={c} value={c}>
                                {c}
                              </option>
                            ))}
                          </select>
                          <select
                            className="select"
                            value={op.balance.category}
                            onChange={(e) =>
                              updateOp(op.op_id, (cur) => ({
                                ...cur,
                                balance: cur.balance
                                  ? {
                                      ...cur.balance,
                                      category: e.target.value,
                                      item_type: e.target.value === 'debt' ? 'liability' : 'asset',
                                    }
                                  : undefined,
                              }))
                            }
                            aria-label="类别"
                          >
                            {ASSET_CATEGORIES.map((c) => (
                              <option key={c.value} value={c.value}>
                                {c.label}
                              </option>
                            ))}
                          </select>
                          <label className="checkbox-label op-edit-check">
                            <input
                              type="checkbox"
                              checked={op.balance.is_estimated}
                              onChange={(e) =>
                                updateOp(op.op_id, (cur) => ({
                                  ...cur,
                                  balance: cur.balance
                                    ? { ...cur.balance, is_estimated: e.target.checked }
                                    : undefined,
                                }))
                              }
                            />
                            估算值
                          </label>
                        </div>

                        {op.balance.children && op.balance.children.length > 0 && (
                          <div className="op-children-wrap">
                            {op.balance.children.map((ch, idx) => {
                              const chKey = `${op.op_id}:ch:${idx}`;
                              return (
                                <div key={chKey} className="op-child-grid">
                                  <input
                                    className="input op-edit-name"
                                    value={ch.display_name}
                                    onChange={(e) =>
                                      updateOp(op.op_id, (cur) => ({
                                        ...cur,
                                        balance: cur.balance
                                          ? {
                                              ...cur.balance,
                                              children: cur.balance.children?.map((c, i) =>
                                                i === idx ? { ...c, display_name: e.target.value } : c
                                              ),
                                            }
                                          : undefined,
                                      }))
                                    }
                                    aria-label="子项名称"
                                  />
                                  <input
                                    className="input input-num"
                                    value={numDrafts[chKey] ?? ''}
                                    onChange={(e) => {
                                      const raw = e.target.value;
                                      setNumDrafts((d) => ({ ...d, [chKey]: raw }));
                                      const m = inputStringToMinor(raw, ch.currency);
                                      if (m !== null) {
                                        updateOp(op.op_id, (cur) => ({
                                          ...cur,
                                          balance: cur.balance
                                            ? {
                                                ...cur.balance,
                                                children: cur.balance.children?.map((c, i) =>
                                                  i === idx ? { ...c, amount_minor: m } : c
                                                ),
                                              }
                                            : undefined,
                                        }));
                                      }
                                    }}
                                    aria-label="子项金额"
                                  />
                                  <select
                                    className="select"
                                    value={ch.category}
                                    onChange={(e) =>
                                      updateOp(op.op_id, (cur) => ({
                                        ...cur,
                                        balance: cur.balance
                                          ? {
                                              ...cur.balance,
                                              children: cur.balance.children?.map((c, i) =>
                                                i === idx ? { ...c, category: e.target.value } : c
                                              ),
                                            }
                                          : undefined,
                                      }))
                                    }
                                    aria-label="子项类别"
                                  >
                                    {ASSET_CATEGORIES.map((c) => (
                                      <option key={c.value} value={c.value}>
                                        {c.label}
                                      </option>
                                    ))}
                                  </select>
                                </div>
                              );
                            })}
                          </div>
                        )}
                      </>
                    )}

                    {/* 2. set_savings */}
                    {op.kind === 'set_savings' && op.savings && (
                      <div className="op-savings-grid">
                        <input
                          className="input input-num"
                          value={numDrafts[op.op_id] ?? ''}
                          onChange={(e) => {
                            const raw = e.target.value;
                            setNumDrafts((d) => ({ ...d, [op.op_id]: raw }));
                            const m = inputStringToMinor(
                              raw,
                              op.savings?.currency || detail.version.report_currency
                            );
                            if (m !== null) {
                              updateOp(op.op_id, (cur) => ({
                                ...cur,
                                savings: cur.savings ? { ...cur.savings, amount_minor: m } : undefined,
                              }));
                            }
                          }}
                          aria-label="自报结余金额"
                        />
                        <select
                          className="select"
                          value={op.savings.currency || detail.version.report_currency}
                          onChange={(e) =>
                            updateOp(op.op_id, (cur) => ({
                              ...cur,
                              savings: cur.savings
                                ? { ...cur.savings, currency: e.target.value }
                                : undefined,
                            }))
                          }
                          aria-label="结余币种"
                        >
                          {CURRENCY_OPTIONS.map((c) => (
                            <option key={c} value={c}>
                              {c}
                            </option>
                          ))}
                        </select>
                        <label className="checkbox-label" style={{ fontSize: 12 }}>
                          <input
                            type="checkbox"
                            checked={op.savings.is_estimated}
                            onChange={(e) =>
                              updateOp(op.op_id, (cur) => ({
                                ...cur,
                                savings: cur.savings
                                  ? { ...cur.savings, is_estimated: e.target.checked }
                                  : undefined,
                              }))
                            }
                          />
                          估算
                        </label>
                      </div>
                    )}

                    {/* 3. upsert_cashflow */}
                    {op.kind === 'upsert_cashflow' && op.cashflow && (
                      <div className="op-edit-grid">
                        <input
                          className="input op-edit-name"
                          value={op.cashflow.name}
                          onChange={(e) =>
                            updateOp(op.op_id, (cur) => ({
                              ...cur,
                              cashflow: cur.cashflow
                                ? { ...cur.cashflow, name: e.target.value }
                                : undefined,
                            }))
                          }
                          aria-label="收支名称"
                        />
                        <input
                          className="input input-num"
                          value={numDrafts[op.op_id] ?? ''}
                          onChange={(e) => {
                            const raw = e.target.value;
                            setNumDrafts((d) => ({ ...d, [op.op_id]: raw }));
                            const m = inputStringToMinor(raw, op.cashflow?.currency);
                            if (m !== null) {
                              updateOp(op.op_id, (cur) => ({
                                ...cur,
                                cashflow: cur.cashflow
                                  ? {
                                      ...cur.cashflow,
                                      amount_minor: m,
                                      monthly_amount_minor: undefined,
                                      months_covered: undefined,
                                    }
                                  : undefined,
                              }));
                            }
                          }}
                          aria-label="收支金额"
                        />
                        <select
                          className="select"
                          value={op.cashflow.currency}
                          onChange={(e) => {
                            const nextCurr = e.target.value;
                            const raw = numDrafts[op.op_id] ?? '';
                            const m = inputStringToMinor(raw, nextCurr);
                            updateOp(op.op_id, (cur) => ({
                              ...cur,
                              cashflow: cur.cashflow
                                ? {
                                    ...cur.cashflow,
                                    currency: nextCurr,
                                    ...(m !== null ? { amount_minor: m } : {}),
                                  }
                                : undefined,
                            }));
                          }}
                          aria-label="收支币种"
                        >
                          {CURRENCY_OPTIONS.map((c) => (
                            <option key={c} value={c}>
                              {c}
                            </option>
                          ))}
                        </select>
                        <select
                          className="select"
                          value={op.cashflow.direction}
                          onChange={(e) => {
                            const d = e.target.value as 'income' | 'expense' | 'allocation';
                            updateOp(op.op_id, (cur) => ({
                              ...cur,
                              cashflow: cur.cashflow
                                ? {
                                    ...cur.cashflow,
                                    direction: d,
                                    category: CASHFLOW_CATEGORIES[d][0].value,
                                  }
                                : undefined,
                            }));
                          }}
                          aria-label="收支方向"
                        >
                          <option value="income">收入</option>
                          <option value="expense">支出</option>
                          <option value="allocation">调配</option>
                        </select>
                        <select
                          className="select op-edit-check"
                          value={op.cashflow.category}
                          onChange={(e) =>
                            updateOp(op.op_id, (cur) => ({
                              ...cur,
                              cashflow: cur.cashflow
                                ? { ...cur.cashflow, category: e.target.value }
                                : undefined,
                            }))
                          }
                          aria-label="收支分类"
                        >
                          {(CASHFLOW_CATEGORIES[op.cashflow.direction] || []).map((c) => (
                            <option key={c.value} value={c.value}>
                              {c.label}
                            </option>
                          ))}
                        </select>
                      </div>
                    )}

                    {/* 4. upsert_fx_rate */}
                    {op.kind === 'upsert_fx_rate' && op.fx_rate && (
                      <div className="op-fx-grid">
                        <input
                          className="input input-num"
                          value={numDrafts[op.op_id] ?? ''}
                          onChange={(e) => {
                            const raw = e.target.value;
                            setNumDrafts((d) => ({ ...d, [op.op_id]: raw }));
                            const num = Number(raw);
                            if (Number.isFinite(num) && num > 0) {
                              updateOp(op.op_id, (cur) => ({
                                ...cur,
                                fx_rate: cur.fx_rate
                                  ? { ...cur.fx_rate, rate_micro: Math.round(num * 1_000_000) }
                                  : undefined,
                              }));
                            }
                          }}
                          aria-label="汇率数值"
                        />
                        <input
                          className="input"
                          value={op.fx_rate.source}
                          onChange={(e) =>
                            updateOp(op.op_id, (cur) => ({
                              ...cur,
                              fx_rate: cur.fx_rate
                                ? { ...cur.fx_rate, source: e.target.value }
                                : undefined,
                            }))
                          }
                          placeholder="来源说明"
                          aria-label="汇率来源"
                        />
                      </div>
                    )}

                    {/* 5. set_plan_preference */}
                    {op.kind === 'set_plan_preference' && op.plan_preference && (
                      <div style={{ marginTop: 8 }}>
                        <input
                          className="input"
                          style={{ padding: '4px 7px', fontSize: 12 }}
                          value={op.plan_preference.note}
                          onChange={(e) =>
                            updateOp(op.op_id, (cur) => ({
                              ...cur,
                              plan_preference: cur.plan_preference
                                ? { ...cur.plan_preference, note: e.target.value }
                                : undefined,
                            }))
                          }
                          placeholder="明年计划偏好说明"
                          aria-label="明年计划偏好"
                        />
                      </div>
                    )}
                  </div>
                </div>
              </div>
            ))}

            {activeProposal.proposal.questions
              ?.filter((q) => !dismissedQuestions.has(q.id))
              .map((q) => (
                <div key={q.id} className="clarify-card">
                  <div style={{ fontWeight: 600, marginBottom: 6 }}>决策角色待确认：{q.prompt}</div>
                  <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                    {q.options?.map((opt) => (
                      <button
                        key={opt}
                        type="button"
                        className="btn btn-sm"
                        onClick={() => handleSend(opt)}
                        disabled={loading}
                      >
                        {opt}
                      </button>
                    ))}
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm"
                      onClick={() =>
                        setDismissedQuestions((prev) => new Set(prev).add(q.id))
                      }
                    >
                      先跳过
                    </button>
                  </div>
                </div>
              ))}

            {activeProposal.proposal.operations.length > 0 && (
              <div style={{ display: 'flex', gap: 8, justifyContent: 'flex-end', marginTop: 4, flexWrap: 'wrap' }}>
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  disabled={dismissing || confirming}
                  onClick={handleDismiss}
                >
                  {dismissing ? '处理中...' : '放弃草稿'}
                </button>
                <button
                  type="button"
                  className="btn btn-primary btn-sm"
                  disabled={confirming || selectedCount === 0}
                  onClick={handleConfirm}
                >
                  {confirming ? '提交中...' : `确认所选修改（${selectedCount} 项）`}
                </button>
              </div>
            )}
          </div>
        )}

        {errorMsg && (
          <div className="notice-strip warn" style={{ marginBottom: 0 }}>
            <div className="notice-text" style={{ fontSize: 12.5 }}>
              {errorMsg}
            </div>
            {input.trim() && llm.configured && (
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => handleSend()}
                disabled={loading}
              >
                重试
              </button>
            )}
          </div>
        )}
      </div>

      <div className="chat-drawer-foot">
        <textarea
          className="textarea"
          rows={3}
          placeholder={
            llm.configured
              ? '向决策角色提问、报余额或聊明年计划……（Ctrl+Enter 发送）'
              : '尚未配置 Agent 模型，可先在工作台手工编辑'
          }
          value={input}
          disabled={!llm.configured || needsCloudDisclosure || loading}
          onChange={(e) => setInput(e.target.value)}
          onKeyDown={(e) => {
            if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
              e.preventDefault();
              handleSend();
            }
          }}
        />
        <div className="chat-foot-bar">
          <span className="muted" style={{ fontSize: 11.5 }}>
            正方 → 反方 → 决策总结 · 草稿经确认后入账
          </span>
          <button
            type="button"
            className="btn btn-primary btn-sm"
            disabled={!llm.configured || needsCloudDisclosure || loading || !input.trim()}
            onClick={() => handleSend()}
          >
            {loading ? '团队讨论中...' : '发送'}
          </button>
        </div>
      </div>
    </aside>
  );
};
