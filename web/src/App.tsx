import React, { useCallback, useEffect, useRef, useState } from 'react';
import { api, setUnauthorizedHandler } from './api/client';
import { AgentDrawer } from './components/AgentDrawer';
import { AnnualReviewPage } from './components/AnnualReviewPage';
import { AuthScreen } from './components/AuthScreen';
import { BackupModal } from './components/BackupModal';
import {
  BrandLogo,
  IconDatabase,
  IconLedger,
  IconMoon,
  IconPanelLeft,
  IconPivot,
  IconPlan,
  IconRefresh,
  IconSettings,
  IconSun,
  IconTeam,
  IconUser,
} from './components/Icons';
import { PivotPage } from './components/PivotPage';
import { PlanPage } from './components/PlanPage';
import { SettingsModal } from './components/SettingsModal';
import type { AuthState, LLMStatus, OverviewResponse, ViewTab, YearDetailResponse } from './types';
import {
  CURRENCY_OPTIONS,
  formatMoney,
  formatRateMicro,
  formatVersionLabel,
} from './utils/format';

export const App: React.FC = () => {
  const [theme, setTheme] = useState<'dark' | 'light'>(() => {
    const saved = localStorage.getItem('lazyfin_theme');
    return saved === 'light' ? 'light' : 'dark';
  });

  const [auth, setAuth] = useState<AuthState | null>(null);
  const [overview, setOverview] = useState<OverviewResponse | null>(null);
  const [activeTab, setActiveTab] = useState<ViewTab>('review');
  const [activeYear, setActiveYear] = useState<number | null>(null);
  const [yearDetail, setYearDetail] = useState<YearDetailResponse | null>(null);
  const [loadingYear, setLoadingYear] = useState(false);
  const yearReqSeqRef = useRef(0);
  const skipNextLoadYearRef = useRef<number | null>(null);

  const [sidebarCollapsed, setSidebarCollapsed] = useState<boolean>(() => {
    return localStorage.getItem('lazyfin_sidebar_collapsed') === 'true';
  });
  const [chatOpen, setChatOpen] = useState<boolean>(() => {
    const saved = localStorage.getItem('lazyfin_chat_open');
    if (saved === 'true') return true;
    if (saved === 'false') return false;
    return typeof window !== 'undefined' ? window.innerWidth > 959 : true;
  });
  const [chatSessionKey, setChatSessionKey] = useState(0);
  const [selectedRowId, setSelectedRowId] = useState<string | null>(null);
  const [syncingFX, setSyncingFX] = useState(false);

  // First-time blank page year selector
  const [welcomeYear, setWelcomeYear] = useState<number>(new Date().getFullYear());
  const [welcomeCurrency, setWelcomeCurrency] = useState<string>('CNY');

  // Modals
  const [showNewYearModal, setShowNewYearModal] = useState(false);
  const newYearBackdropDownRef = useRef(false);
  const [newYearInput, setNewYearInput] = useState<string>(String(new Date().getFullYear()));
  const [newYearCurr, setNewYearCurr] = useState<string>('CNY');
  const [showBackupModal, setShowBackupModal] = useState(false);
  const [settingsTab, setSettingsTab] = useState<'llm' | 'account' | null>(null);

  // Toast
  const [toast, setToast] = useState<string>('');

  const showToast = useCallback((msg: string) => {
    setToast(msg);
  }, []);

  useEffect(() => {
    document.documentElement.setAttribute('data-theme', theme);
    localStorage.setItem('lazyfin_theme', theme);
    const metaTheme = document.querySelector('meta[name="theme-color"]');
    if (metaTheme) {
      metaTheme.setAttribute('content', theme === 'dark' ? '#131722' : '#fcfbf8');
    }
  }, [theme]);

  useEffect(() => {
    localStorage.setItem('lazyfin_sidebar_collapsed', String(sidebarCollapsed));
  }, [sidebarCollapsed]);

  useEffect(() => {
    localStorage.setItem('lazyfin_chat_open', String(chatOpen));
  }, [chatOpen]);

  useEffect(() => {
    if (!toast) return;
    const t = setTimeout(() => setToast(''), 3400);
    return () => clearTimeout(t);
  }, [toast]);

  // Check authentication status first & register global 401 handler
  useEffect(() => {
    setUnauthorizedHandler(() => {
      api
        .getAuthMe()
        .then((st) => setAuth(st))
        .catch(() => setAuth({ authenticated: false, needs_setup: false }));
    });
    api
      .getAuthMe()
      .then((st) => setAuth(st))
      .catch(() => setAuth({ authenticated: false, needs_setup: false }));
    return () => setUnauthorizedHandler(null);
  }, []);

  const loadOverview = useCallback(
    async (preferYear?: number) => {
      try {
        const ov = await api.getOverview();
        setOverview(ov);
        setWelcomeYear(ov.current_year);
        if (ov.years.length > 0) {
          const target =
            preferYear && ov.years.some((y) => y.year === preferYear)
              ? preferYear
              : activeYear && ov.years.some((y) => y.year === activeYear)
                ? activeYear
                : ov.years[0].year;
          setActiveYear(target);
        } else {
          setActiveYear(null);
          setYearDetail(null);
        }
      } catch (err) {
        if (err instanceof Error && err.message.includes('登录')) {
          api
            .getAuthMe()
            .then((st) => setAuth(st))
            .catch(() => setAuth({ authenticated: false, needs_setup: false }));
          return;
        }
        showToast(err instanceof Error ? err.message : '加载概览失败');
      }
    },
    [activeYear, showToast]
  );

  useEffect(() => {
    if (auth?.authenticated) {
      loadOverview();
    }
  }, [auth?.authenticated]);

  const loadYearDetail = useCallback(
    async (year: number, versionId?: string) => {
      const seq = ++yearReqSeqRef.current;
      setLoadingYear(true);
      try {
        const d = await api.getYear(year, versionId);
        if (seq !== yearReqSeqRef.current) return;
        setYearDetail(d);
      } catch (err) {
        if (seq !== yearReqSeqRef.current) return;
        showToast(err instanceof Error ? err.message : '加载年度档案失败');
      } finally {
        if (seq === yearReqSeqRef.current) {
          setLoadingYear(false);
        }
      }
    },
    [showToast]
  );

  useEffect(() => {
    if (auth?.authenticated && activeYear !== null) {
      if (skipNextLoadYearRef.current === activeYear) {
        skipNextLoadYearRef.current = null;
        return;
      }
      loadYearDetail(activeYear);
    }
  }, [auth?.authenticated, activeYear, loadYearDetail]);

  const handleStartYear = async (year: number, reportCurrency = 'CNY', openChatAfter = false) => {
    try {
      const detail = await api.createYear(year, reportCurrency);
      yearReqSeqRef.current++;
      skipNextLoadYearRef.current = year;
      setYearDetail(detail);
      setActiveYear(year);
      setActiveTab('review');
      await loadOverview(year);
      if (openChatAfter && overview?.llm.configured) {
        setChatOpen(true);
      }
      showToast(`已开启 ${year} 年度复盘`);
    } catch (err) {
      showToast(err instanceof Error ? err.message : '创建年度档案失败');
    }
  };

  const handleDetailChange = (updated: YearDetailResponse) => {
    setYearDetail(updated);
    api
      .getOverview()
      .then((ov) => setOverview(ov))
      .catch(() => {});
  };

  const handleYearDeleted = async (deletedYear: number) => {
    setSelectedRowId(null);
    setYearDetail(null);
    setActiveYear(null);
    setChatSessionKey((k) => k + 1);
    await loadOverview();
    showToast(`已删除 ${deletedYear} 年度档案`);
  };

  const handleSyncLiveFX = async (currencies?: string[]) => {
    if (activeYear === null) return;
    setSyncingFX(true);
    try {
      const res = await api.syncLiveFX(activeYear, currencies);
      handleDetailChange(res.detail);
      const count = res.updated?.length || 0;
      const missingNote =
        res.missing && res.missing.length > 0 ? `；${res.missing.join('、')} 需手工填报` : '';
      if (count > 0) {
        const sample = res.updated
          .slice(0, 2)
          .map((r) => `${r.from_currency}/${r.to_currency} ${formatRateMicro(r.rate_micro)}`)
          .join('，');
        const kindLabel = res.historical ? `${activeYear} 年末历史汇率` : '实时汇率';
        showToast(`已同步 ${count} 项${kindLabel}（${sample}）${missingNote}`);
      } else {
        showToast(missingNote ? `未拉取到对应汇率${missingNote}` : '未发现需要同步的外币汇率');
      }
    } catch (err) {
      showToast(err instanceof Error ? err.message : '汇率同步失败，可手工设定');
    } finally {
      setSyncingFX(false);
    }
  };

  const handleAckCloudConsent = async () => {
    try {
      await api.ackCloudConsent();
      setOverview((prev) => (prev ? { ...prev, cloud_llm_consent_ack: true } : prev));
    } catch {
      showToast('保存确认状态失败');
    }
  };

  const handleLLMUpdated = (llm: LLMStatus) => {
    setOverview((prev) => (prev ? { ...prev, llm } : prev));
  };

  const toggleTheme = () => setTheme((t) => (t === 'dark' ? 'light' : 'dark'));

  // Auth loading / gate
  if (!auth) {
    return (
      <div className="auth-screen">
        <div className="muted">正在载入工作台……</div>
      </div>
    );
  }

  if (!auth.authenticated) {
    return (
      <AuthScreen
        needsSetup={auth.needs_setup}
        theme={theme}
        onToggleTheme={toggleTheme}
        onAuthenticated={(st) => setAuth(st)}
      />
    );
  }

  const years = overview?.years || [];
  const currentYear = overview?.current_year || new Date().getFullYear();
  const fxRates = yearDetail?.fx_rates || [];
  const activeReportCurr = yearDetail?.summary.report_currency || 'CNY';
  const hasForeignContext =
    activeYear !== null &&
    (fxRates.length > 0 ||
      (yearDetail?.balances || []).some((b) => b.currency !== activeReportCurr) ||
      (yearDetail?.cashflows || []).some((c) => c.currency !== activeReportCurr) ||
      (yearDetail?.version.self_reported_savings_minor !== undefined &&
        Boolean(yearDetail.version.self_reported_savings_currency) &&
        yearDetail.version.self_reported_savings_currency !== activeReportCurr));
  const detailRefreshKey = `${yearDetail?.version.id ?? ''}:${yearDetail?.version.revision ?? 0}`;
  const isEditableDraft =
    yearDetail !== null &&
    yearDetail.version.status === 'draft' &&
    yearDetail.version.id === yearDetail.archive.current_version_id;

  const openNewYearModal = () => {
    const suggested =
      years.length === 0
        ? currentYear
        : !years.some((y) => y.year === currentYear)
          ? currentYear
          : years[0].year + 1;
    setNewYearInput(String(suggested));
    setShowNewYearModal(true);
  };

  return (
    <div className="app-shell">
      {/* Desktop Watchlist-Style Collapsible Sidebar */}
      <aside className={`sidebar${sidebarCollapsed ? ' collapsed' : ''}`} aria-label="主导航" aria-hidden={sidebarCollapsed}>
        <div className="brand">
          <div className="brand-main">
            <div className="brand-mark">
              <BrandLogo size={26} />
            </div>
            <div>
              <div className="brand-name">LazyFin</div>
              <div className="brand-sub">年度个人财务工作台</div>
            </div>
          </div>
          <button
            type="button"
            className="icon-btn sidebar-collapse-btn"
            onClick={() => setSidebarCollapsed(true)}
            title="收起左侧边栏"
            aria-label="收起左侧边栏"
          >
            <IconPanelLeft size={15} />
          </button>
        </div>

        <nav className="nav-section">
          <div className="nav-label">工作区</div>
          <button
            type="button"
            className={`nav-btn ${activeTab === 'review' ? 'active' : ''}`}
            onClick={() => setActiveTab('review')}
          >
            <span className="nav-btn-left">
              <IconLedger />
              <span>年度复盘</span>
            </span>
          </button>
          <button
            type="button"
            className={`nav-btn ${activeTab === 'pivot' ? 'active' : ''}`}
            onClick={() => setActiveTab('pivot')}
            disabled={years.length === 0}
          >
            <span className="nav-btn-left">
              <IconPivot />
              <span>资产透视</span>
            </span>
          </button>
          <button
            type="button"
            className={`nav-btn ${activeTab === 'plan' ? 'active' : ''}`}
            onClick={() => setActiveTab('plan')}
            disabled={activeYear === null}
          >
            <span className="nav-btn-left">
              <IconPlan />
              <span>明年计划</span>
            </span>
          </button>
        </nav>

        <div className="nav-section">
          <div
            style={{
              display: 'flex',
              justifyContent: 'space-between',
              alignItems: 'center',
              padding: '0 10px 4px',
            }}
          >
            <span className="nav-label" style={{ padding: 0 }}>
              年份档案
            </span>
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              style={{ padding: '2px 7px', fontSize: 11.5 }}
              onClick={openNewYearModal}
            >
              + 新年份
            </button>
          </div>

          {years.length === 0 && (
            <div className="muted" style={{ fontSize: 12, padding: '6px 10px' }}>
              尚无档案
            </div>
          )}

          {years.map((y) => {
            const verLabel = formatVersionLabel(y);
            return (
              <button
                key={y.year}
                type="button"
                className={`year-item ${activeYear === y.year ? 'active' : ''}`}
                title={`${y.year} 年 · ${verLabel}（${y.status === 'archived' ? '已归档' : '未归档'}）`}
                onClick={() => {
                  setActiveYear(y.year);
                  setSelectedRowId(null);
                }}
              >
                <div className="year-item-main">
                  <div className="year-item-top">
                    <span className={`year-dot ${y.status}`} />
                    <span style={{ fontWeight: 600 }}>{y.year}</span>
                  </div>
                  <span className="year-sub-ver">{verLabel}</span>
                </div>
                {y.has_balances && y.net_worth_minor !== undefined ? (
                  <span className="year-sub-nw">
                    {formatMoney(y.net_worth_minor, y.report_currency)}
                  </span>
                ) : (
                  <span className="muted" style={{ fontSize: 11.5 }}>
                    空白
                  </span>
                )}
              </button>
            );
          })}
        </div>

        <div className="sidebar-footer">
          <button
            type="button"
            className="nav-btn"
            style={{ fontSize: 13 }}
            onClick={() => setSettingsTab('llm')}
          >
            <span className="nav-btn-left">
              <IconSettings />
              <span>Agent 团队与账户</span>
            </span>
            <span
              className={`status-dot ${overview?.llm.configured ? 'online' : 'warn'}`}
              title={overview?.llm.configured ? 'Agent 团队已就绪' : '未配置 Agent 模型'}
            />
          </button>
          <button
            type="button"
            className="nav-btn"
            style={{ fontSize: 13 }}
            onClick={() => setShowBackupModal(true)}
          >
            <span className="nav-btn-left">
              <IconDatabase />
              <span>备份与恢复</span>
            </span>
          </button>
        </div>
      </aside>

      {/* Mobile Topbar */}
      <div className="mobile-bar">
        <div className="mobile-bar-top">
          <div className="mobile-brand-group">
            <div className="brand-mark mobile-brand-mark">
              <BrandLogo size={22} />
            </div>
            <strong className="mobile-brand-title">LazyFin</strong>
            {years.length > 0 && (
              <select
                className="select mobile-year-select"
                value={activeYear ?? ''}
                onChange={(e) => {
                  const v = Number(e.target.value);
                  if (v) {
                    setActiveYear(v);
                    setSelectedRowId(null);
                  }
                }}
                aria-label="选择复盘年份"
              >
                {years.map((y) => (
                  <option key={y.year} value={y.year}>
                    {y.year} 年
                  </option>
                ))}
              </select>
            )}
          </div>
          <div className="mobile-actions-group">
            <button
              type="button"
              className="btn btn-ghost btn-sm mobile-add-year-btn"
              onClick={openNewYearModal}
              title="新建年度档案"
            >
              + 年份
            </button>
            <button
              type="button"
              className="icon-btn"
              onClick={() => setShowBackupModal(true)}
              title="数据备份与恢复"
              aria-label="数据备份与恢复"
            >
              <IconDatabase />
            </button>
            <button
              type="button"
              className="icon-btn"
              onClick={toggleTheme}
              title="切换明暗主题"
              aria-label="切换明暗主题"
            >
              {theme === 'dark' ? <IconSun /> : <IconMoon />}
            </button>
            <button
              type="button"
              className="icon-btn mobile-settings-btn"
              onClick={() => setSettingsTab('llm')}
              title="Agent 配置与账户"
              aria-label="Agent 配置与账户"
            >
              <IconSettings />
              <span className={`mobile-btn-dot ${overview?.llm.configured ? 'online' : 'warn'}`} />
            </button>
          </div>
        </div>

        {/* Mobile FX Quick Strip when foreign currencies exist */}
        {activeYear !== null && hasForeignContext && (
          <div className="mobile-fx-strip">
            <div className="mobile-fx-chips">
              <span className="muted" style={{ fontSize: 11.5, fontWeight: 600 }}>
                {activeYear} FX
              </span>
              {fxRates.length > 0 ? (
                fxRates.slice(0, 3).map((r) => (
                  <span key={r.id} className="ticker-chip" style={{ padding: '2px 7px', fontSize: 11.5 }}>
                    <span className="ticker-pair">
                      {r.from_currency}/{r.to_currency}
                    </span>
                    <span className="ticker-rate">{formatRateMicro(r.rate_micro)}</span>
                  </span>
                ))
              ) : (
                <span className="tag tag-warn" style={{ fontSize: 11 }}>
                  待补外币汇率
                </span>
              )}
            </div>
            {isEditableDraft && (
              <button
                type="button"
                className="status-pill"
                style={{ padding: '3px 8px', fontSize: 11.5 }}
                disabled={syncingFX}
                onClick={() => handleSyncLiveFX()}
              >
                <IconRefresh size={11} className={syncingFX ? 'spin' : ''} />
                <span>{syncingFX ? '同步中' : '同步汇率'}</span>
              </button>
            )}
          </div>
        )}
      </div>

      {/* Main Column: Top Ticker Bar + Workspace */}
      <div className="app-body">
        <header className="topbar">
          <div className="topbar-left">
            {sidebarCollapsed && (
              <button
                type="button"
                className="icon-btn"
                style={{ flexShrink: 0 }}
                onClick={() => setSidebarCollapsed(false)}
                title="展开左侧边栏"
                aria-label="展开左侧边栏"
              >
                <IconPanelLeft size={15} />
              </button>
            )}
            {activeYear !== null && hasForeignContext ? (
              <>
                <span className="muted" style={{ fontSize: 12, fontWeight: 600 }}>
                  {activeYear} FX
                </span>
                {fxRates.length > 0 ? (
                  fxRates.slice(0, 4).map((r) => (
                    <span key={r.id} className="ticker-chip" title={`${r.rate_date} · ${r.source}`}>
                      <span className="ticker-pair">
                        {r.from_currency}/{r.to_currency}
                      </span>
                      <span className="ticker-rate">{formatRateMicro(r.rate_micro)}</span>
                    </span>
                  ))
                ) : (
                  <span className="tag tag-warn" style={{ fontSize: 11.5 }}>
                    存在待补汇率外币
                  </span>
                )}
                {isEditableDraft && (
                  <button
                    type="button"
                    className="status-pill"
                    disabled={syncingFX}
                    onClick={() => handleSyncLiveFX()}
                    title={
                      activeYear < currentYear
                        ? `拉取 ${activeYear}-12-31 历史收盘汇率（Frankfurter/ECB）`
                        : '通过公共免费 API（Frankfurter/ECB + open.er-api）拉取最新汇率'
                    }
                  >
                    <IconRefresh size={12} className={syncingFX ? 'spin' : ''} />
                    <span>
                      {syncingFX
                        ? '同步中...'
                        : activeYear < currentYear
                          ? `拉取 ${activeYear} 年末汇率`
                          : '同步实时汇率'}
                    </span>
                  </button>
                )}
              </>
            ) : activeYear !== null ? (
              <span className="muted" style={{ fontSize: 12.5 }}>
                {activeTab === 'review' &&
                  `${activeYear} 年度复盘 · ${
                    yearDetail?.version.status === 'archived'
                      ? `${formatVersionLabel(yearDetail.version)} 已归档`
                      : formatVersionLabel(yearDetail?.version)
                  }`}
                {activeTab === 'pivot' && '多维资产与收支透视'}
                {activeTab === 'plan' && `${activeYear + 1} 明年资金规划`}
              </span>
            ) : (
              <span className="muted" style={{ fontSize: 12.5 }}>
                个人年度财务复盘工作台
              </span>
            )}
          </div>

          <div className="topbar-right">
            {activeYear !== null && yearDetail && (
              <button
                type="button"
                className={`status-pill ${chatOpen ? 'active' : ''}`}
                onClick={() => setChatOpen((v) => !v)}
                title="打开/收起 Agent 对话区"
              >
                <IconTeam size={13} />
                <span>{chatOpen ? '收起对话' : 'Agent 对话'}</span>
              </button>
            )}

            <button
              type="button"
              className="status-pill"
              onClick={() => setSettingsTab('llm')}
              title="点击配置正方、反方与决策角色模型"
            >
              <span className={`status-dot ${overview?.llm.configured ? 'online' : 'warn'}`} />
              <span>
                {overview?.llm.configured ? overview.llm.model || '团队已就绪' : '配置 Agent'}
              </span>
            </button>

            <button
              type="button"
              className="icon-btn"
              onClick={toggleTheme}
              title={theme === 'dark' ? '切换浅色主题' : '切换 TradingView 深色主题'}
            >
              {theme === 'dark' ? <IconSun /> : <IconMoon />}
            </button>

            <button
              type="button"
              className="status-pill"
              onClick={() => setSettingsTab('account')}
              title="账户安全与退出登录"
            >
              <IconUser size={13} />
              <span>{auth.username || '账户'}</span>
            </button>
          </div>
        </header>

        <div className={`workspace-area ${chatOpen && activeYear !== null && yearDetail ? 'drawer-open' : ''}`}>
          {/* Middle: Agent Dialogue Panel (50% when open) */}
          {activeYear !== null && yearDetail && overview && (
            <>
              {chatOpen && <div className="drawer-backdrop" aria-hidden="true" />}
              <AgentDrawer
                key={`${activeYear}-${chatSessionKey}`}
                isOpen={chatOpen}
                year={activeYear}
                detail={yearDetail}
                llm={overview.llm}
                cloudConsentAck={overview.cloud_llm_consent_ack}
                onAckCloudConsent={handleAckCloudConsent}
                onOpenLLMSettings={() => setSettingsTab('llm')}
                onApplied={(detail, count) => {
                  handleDetailChange(detail);
                  showToast(`已确认写入 ${count} 项修改到草稿`);
                }}
                onClose={() => setChatOpen(false)}
              />
            </>
          )}

          {/* Far Right: Financial Data Workspace (50% when Agent open) */}
          <main className="main-doc">
            {/* Blank First-Time Welcome */}
            {overview && years.length === 0 && (
              <div className="welcome-paper">
                <div className="muted" style={{ fontSize: 12.5, marginBottom: 6 }}>
                  年度个人财务复盘工作台
                </div>
                <h1 className="doc-title" style={{ marginBottom: 12 }}>
                  开启你的 {welcomeYear} 年度复盘
                </h1>
                <p className="secondary" style={{ margin: '0 0 22px', lineHeight: 1.7 }}>
                  不需要日常记账或导入银行流水。年底花十来分钟，用自己的话讲讲各账户大概有多少钱、今年存下多少、明年有什么打算——即可生成年度摘要、资产分布图表、可透视底表与明年资金方案。
                </p>

                <div
                  style={{
                    display: 'flex',
                    gap: 12,
                    alignItems: 'flex-end',
                    flexWrap: 'wrap',
                    marginBottom: 22,
                  }}
                >
                  <div className="field" style={{ width: 145 }}>
                    <label>复盘年份</label>
                    <select
                      className="select"
                      value={welcomeYear}
                      onChange={(e) => setWelcomeYear(Number(e.target.value))}
                    >
                      {[currentYear, currentYear - 1, currentYear - 2, currentYear + 1].map((y) => (
                        <option key={y} value={y}>
                          {y} 年{y === currentYear - 1 ? '（补录上年）' : ''}
                        </option>
                      ))}
                    </select>
                  </div>
                  <div className="field" style={{ width: 120 }}>
                    <label>默认报告币种</label>
                    <select
                      className="select"
                      value={welcomeCurrency}
                      onChange={(e) => setWelcomeCurrency(e.target.value)}
                    >
                      {CURRENCY_OPTIONS.map((c) => (
                        <option key={c} value={c}>
                          {c}
                        </option>
                      ))}
                    </select>
                  </div>
                  <button
                    type="button"
                    className="btn btn-primary"
                    onClick={() => handleStartYear(welcomeYear, welcomeCurrency, true)}
                  >
                    开始复盘
                  </button>
                </div>

                <div
                  style={{
                    display: 'flex',
                    gap: 12,
                    flexWrap: 'wrap',
                    paddingTop: 14,
                    borderTop: '1px solid var(--line-hairline)',
                    fontSize: 12.5,
                  }}
                  className="muted"
                >
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    onClick={() => setSettingsTab('llm')}
                  >
                    配置大模型接口
                  </button>
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    onClick={() => setShowBackupModal(true)}
                  >
                    从 SQLite 备份恢复往年档案
                  </button>
                </div>
              </div>
            )}

            {/* Active Views */}
            {activeTab === 'review' && activeYear !== null && (
              <>
                {loadingYear && !yearDetail && (
                  <div className="muted">正在加载 {activeYear} 年度档案……</div>
                )}
                {yearDetail && (
                  <AnnualReviewPage
                    detail={yearDetail}
                    years={years}
                    currentYear={currentYear}
                    selectedRowId={selectedRowId}
                    syncingFX={syncingFX}
                    onSyncFX={handleSyncLiveFX}
                    onSelectRow={setSelectedRowId}
                    onDetailChange={handleDetailChange}
                    onSelectVersion={(vid) => loadYearDetail(activeYear, vid)}
                    onStartNewYear={(y) =>
                      handleStartYear(y, yearDetail.version.report_currency, false)
                    }
                    onYearDeleted={handleYearDeleted}
                    onOpenChat={() => setChatOpen(true)}
                    onToast={showToast}
                  />
                )}
              </>
            )}

            {activeTab === 'pivot' && years.length > 0 && (
              <PivotPage
                years={years}
                activeYear={activeYear}
                refreshKey={detailRefreshKey}
                onToast={showToast}
              />
            )}

            {activeTab === 'plan' && activeYear !== null && (
              <PlanPage
                baseYear={activeYear}
                refreshKey={detailRefreshKey}
                onToast={showToast}
              />
            )}
          </main>
        </div>
      </div>

      {/* Mobile Bottom Navigation Bar */}
      <nav className="mobile-bottom-nav" aria-label="移动端主导航">
        <button
          type="button"
          className={`mobile-nav-item ${activeTab === 'review' && !chatOpen ? 'active' : ''}`}
          onClick={() => {
            setActiveTab('review');
            setChatOpen(false);
          }}
        >
          <IconLedger size={18} />
          <span>复盘</span>
        </button>
        <button
          type="button"
          className={`mobile-nav-item ${activeTab === 'pivot' && !chatOpen ? 'active' : ''}`}
          onClick={() => {
            setActiveTab('pivot');
            setChatOpen(false);
          }}
          disabled={years.length === 0}
        >
          <IconPivot size={18} />
          <span>透视</span>
        </button>
        <button
          type="button"
          className={`mobile-nav-item ${activeTab === 'plan' && !chatOpen ? 'active' : ''}`}
          onClick={() => {
            setActiveTab('plan');
            setChatOpen(false);
          }}
          disabled={activeYear === null}
        >
          <IconPlan size={18} />
          <span>计划</span>
        </button>
        <button
          type="button"
          className={`mobile-nav-item ${chatOpen ? 'active' : ''}`}
          onClick={() => setChatOpen((v) => !v)}
          disabled={activeYear === null || !yearDetail}
        >
          <span className="mobile-nav-icon-wrap">
            <IconTeam size={18} />
            <span className={`mobile-nav-dot ${overview?.llm.configured ? 'online' : 'warn'}`} />
          </span>
          <span>决策团队</span>
        </button>
      </nav>

      {/* Create New Year Modal */}
      {showNewYearModal && (
        <div
          className="modal-backdrop"
          onMouseDown={(e) => {
            newYearBackdropDownRef.current = e.target === e.currentTarget;
          }}
          onClick={(e) => {
            if (newYearBackdropDownRef.current && e.target === e.currentTarget) {
              setShowNewYearModal(false);
            }
            newYearBackdropDownRef.current = false;
          }}
        >
          <div className="modal-card" onClick={(e) => e.stopPropagation()}>
            <div className="inspector-head">
              <h3 style={{ margin: 0, fontSize: 17 }}>建立年度档案</h3>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => setShowNewYearModal(false)}
              >
                关闭
              </button>
            </div>
            <p className="secondary" style={{ margin: '0 0 14px', fontSize: 13 }}>
              支持补录往年或跳过中间年份直接创建目标年份。已有最近上一份档案的账户将自动列为参考，供你更新或一键沿用。
            </p>
            <form
              onSubmit={(e) => {
                e.preventDefault();
                const y = Number(newYearInput);
                if (y >= 1990 && y <= 2100) {
                  setShowNewYearModal(false);
                  handleStartYear(y, newYearCurr, false);
                }
              }}
              style={{ display: 'flex', flexDirection: 'column', gap: 12 }}
            >
              <div className="field">
                <label>目标年份</label>
                <input
                  type="number"
                  min={1990}
                  max={2100}
                  className="input input-num"
                  value={newYearInput}
                  onChange={(e) => setNewYearInput(e.target.value)}
                  required
                />
              </div>
              <div className="field">
                <label>报告币种</label>
                <select
                  className="select"
                  value={newYearCurr}
                  onChange={(e) => setNewYearCurr(e.target.value)}
                >
                  {CURRENCY_OPTIONS.map((c) => (
                    <option key={c} value={c}>
                      {c}
                    </option>
                  ))}
                </select>
              </div>
              <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8, marginTop: 6 }}>
                <button
                  type="button"
                  className="btn btn-ghost"
                  onClick={() => setShowNewYearModal(false)}
                >
                  取消
                </button>
                <button type="submit" className="btn btn-primary">
                  创建并打开
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {showBackupModal && (
        <BackupModal
          onClose={() => setShowBackupModal(false)}
          onRestored={async (nextAuth) => {
            setSelectedRowId(null);
            setChatSessionKey((k) => k + 1);
            if (nextAuth) {
              setAuth(nextAuth);
              if (!nextAuth.authenticated) {
                setOverview(null);
                setYearDetail(null);
                setActiveYear(null);
                return;
              }
            }
            await loadOverview();
          }}
          onToast={showToast}
        />
      )}

      {settingsTab && (
        <SettingsModal
          initialTab={settingsTab}
          username={auth.username || 'admin'}
          onClose={() => setSettingsTab(null)}
          onLLMUpdated={handleLLMUpdated}
          onLoggedOut={() => {
            setSettingsTab(null);
            setChatOpen(false);
            setOverview(null);
            setYearDetail(null);
            setAuth({ authenticated: false, needs_setup: false });
          }}
          onToast={showToast}
        />
      )}

      {toast && (
        <div className="toast" role="status" aria-live="polite">
          {toast}
        </div>
      )}
    </div>
  );
};
