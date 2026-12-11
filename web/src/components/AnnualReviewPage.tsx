import React, { useEffect, useRef, useState } from 'react';
import { api } from '../api/client';
import type { YearDetailResponse, YearOverviewItem } from '../types';
import {
  buildCurrencyOptions,
  formatDateTimeShort,
  formatMoney,
  formatVersionLabel,
  nextArchiveLabelPreview,
} from '../utils/format';
import { BalanceSection } from './BalanceSection';
import { CashflowSection } from './CashflowSection';
import { AssetAllocationDonut, NetWorthTrajectoryChart } from './Charts';
import { IconRefresh, IconTeam } from './Icons';
import { ReviewSummarySection } from './ReviewSummarySection';

interface AnnualReviewPageProps {
  detail: YearDetailResponse;
  years: YearOverviewItem[];
  currentYear: number;
  selectedRowId: string | null;
  syncingFX: boolean;
  onSyncFX: (currencies?: string[]) => Promise<void>;
  onSelectRow: (id: string | null) => void;
  onDetailChange: (detail: YearDetailResponse) => void;
  onSelectVersion: (versionId: string) => void;
  onStartNewYear: (year: number) => void;
  onYearDeleted: (year: number) => Promise<void>;
  onOpenChat: () => void;
  onToast: (msg: string) => void;
}

export const AnnualReviewPage: React.FC<AnnualReviewPageProps> = ({
  detail,
  years,
  currentYear,
  selectedRowId,
  syncingFX,
  onSyncFX,
  onSelectRow,
  onDetailChange,
  onSelectVersion,
  onStartNewYear,
  onYearDeleted,
  onOpenChat,
  onToast,
}) => {
  const { version, summary, prior_plan_comparison } = detail;
  const versions = detail.versions || [];
  const categories = summary.categories || [];
  const year = version.year;
  const reportCurr = summary.report_currency || 'CNY';
  const isViewingOldVersion = version.id !== detail.archive.current_version_id;
  const hasCurrentYearArchive = years.some((y) => y.year === currentYear);
  const canDiscardDraft =
    !isViewingOldVersion &&
    version.status === 'draft' &&
    Boolean(detail.archive.latest_archived_version_id) &&
    detail.archive.latest_archived_version_id !== version.id;
  const isHistoricalYear = year < currentYear;

  const [notes, setNotes] = useState(version.notes || '');
  const [notesStatus, setNotesStatus] = useState<'idle' | 'saving' | 'saved' | 'error'>('idle');
  const [archiving, setArchiving] = useState(false);
  const [confirmArchiveIncomplete, setConfirmArchiveIncomplete] = useState(false);
  const [unarchiving, setUnarchiving] = useState(false);
  const [busyAction, setBusyAction] = useState(false);
  const [confirmDeleteYear, setConfirmDeleteYear] = useState(false);
  const deleteBackdropDownRef = useRef(false);
  const [quickFXRequest, setQuickFXRequest] = useState<{ currency: string; seq: number } | null>(
    null
  );
  // Lightweight version diff viewer against previous version
  const [diffOpen, setDiffOpen] = useState(false);
  const [diffLoading, setDiffLoading] = useState(false);
  const [prevVersionDetail, setPrevVersionDetail] = useState<YearDetailResponse | null>(null);

  const curVerIdx = versions.findIndex((v) => v.id === version.id);
  const prevVersion = curVerIdx >= 0 && curVerIdx + 1 < versions.length ? versions[curVerIdx + 1] : null;
  const hasPriorYear = years.some((y) => y.year < year);

  useEffect(() => {
    setNotes(version.notes || '');
    setNotesStatus('idle');
    setConfirmDeleteYear(false);
    setConfirmArchiveIncomplete(false);
    setDiffOpen(false);
    setPrevVersionDetail(null);
  }, [version.id, version.notes, year]);

  const toggleVersionDiff = async () => {
    if (!prevVersion) return;
    if (diffOpen) {
      setDiffOpen(false);
      return;
    }
    setDiffOpen(true);
    if (prevVersionDetail && prevVersionDetail.version.id === prevVersion.id) return;
    setDiffLoading(true);
    try {
      const prevDet = await api.getYear(year, prevVersion.id);
      setPrevVersionDetail(prevDet);
    } catch (err) {
      onToast(err instanceof Error ? err.message : '加载上一版本失败');
      setDiffOpen(false);
    } finally {
      setDiffLoading(false);
    }
  };

  const versionDiffItems = React.useMemo(() => {
    if (!prevVersionDetail) return null;
    const prevByAcc = new Map<string, { label: string; minor: number; currency: string }>();
    for (const b of prevVersionDetail.balances) {
      if (!b.include_in_total) continue;
      const sign = b.item_type === 'liability' ? -1 : 1;
      const key = `${b.account_id}:${b.display_name}`;
      prevByAcc.set(key, {
        label: b.display_name,
        minor: (b.converted_minor ?? b.amount_minor) * sign,
        currency: b.converted_minor !== undefined ? prevVersionDetail.summary.report_currency : b.currency,
      });
    }
    const currByAcc = new Map<string, { label: string; minor: number; currency: string }>();
    for (const b of detail.balances) {
      if (!b.include_in_total) continue;
      const sign = b.item_type === 'liability' ? -1 : 1;
      const key = `${b.account_id}:${b.display_name}`;
      currByAcc.set(key, {
        label: b.display_name,
        minor: (b.converted_minor ?? b.amount_minor) * sign,
        currency: b.converted_minor !== undefined ? reportCurr : b.currency,
      });
    }
    const changes: { kind: 'added' | 'removed' | 'changed'; label: string; detailText: string }[] = [];
    for (const [k, cur] of currByAcc) {
      const prev = prevByAcc.get(k);
      if (!prev) {
        changes.push({
          kind: 'added',
          label: cur.label,
          detailText: `新增 ${formatMoney(cur.minor, cur.currency)} ${cur.currency}`,
        });
      } else if (prev.minor !== cur.minor || prev.currency !== cur.currency) {
        changes.push({
          kind: 'changed',
          label: cur.label,
          detailText: `${formatMoney(prev.minor, prev.currency)} → ${formatMoney(cur.minor, cur.currency)} ${cur.currency}`,
        });
      }
    }
    for (const [k, prev] of prevByAcc) {
      if (!currByAcc.has(k)) {
        changes.push({
          kind: 'removed',
          label: prev.label,
          detailText: `移除（原 ${formatMoney(prev.minor, prev.currency)} ${prev.currency}）`,
        });
      }
    }
    const sameCurr = prevVersionDetail.summary.report_currency === reportCurr;
    const nwDelta = sameCurr
      ? summary.net_worth_minor - prevVersionDetail.summary.net_worth_minor
      : null;
    return { changes, nwDelta, prevCurr: prevVersionDetail.summary.report_currency };
  }, [prevVersionDetail, detail.balances, reportCurr, summary.net_worth_minor]);

  const handleConfirmCarryOverAll = async () => {
    try {
      const updated = await api.confirmCarryOver(year, []);
      onDetailChange(updated);
      onToast('已确认沿用全部剩余上年账户');
    } catch (err) {
      onToast(err instanceof Error ? err.message : '沿用确认失败');
    }
  };

  const doArchiveNow = async () => {
    setConfirmArchiveIncomplete(false);
    setArchiving(true);
    try {
      const updated = await api.archiveYear(year);
      onDetailChange(updated);
      onToast(`${year} 年度报告（${formatVersionLabel(updated.version)}）已归档固化`);
    } catch (err) {
      onToast(err instanceof Error ? err.message : '归档失败');
    } finally {
      setArchiving(false);
    }
  };

  const handleArchive = () => {
    const hasPendingIssues =
      summary.unconfirmed_carry_over_count > 0 || (summary.missing_fx_currencies?.length || 0) > 0;
    if (hasPendingIssues && !confirmArchiveIncomplete) {
      setConfirmArchiveIncomplete(true);
      return;
    }
    void doArchiveNow();
  };

  const handleExportLedger = async () => {
    try {
      await api.exportLedgerCSV([year]);
      onToast('已导出年度底表 CSV');
    } catch (err) {
      onToast(err instanceof Error ? err.message : '导出表格失败');
    }
  };

  const handleUnarchive = async () => {
    setUnarchiving(true);
    try {
      const updated = await api.unarchiveYear(year);
      onDetailChange(updated);
      onToast(`${year} 年度报告已取消归档，恢复为可编辑草稿`);
    } catch (err) {
      onToast(err instanceof Error ? err.message : '取消归档失败');
    } finally {
      setUnarchiving(false);
    }
  };

  const handleDiscardDraft = async () => {
    setBusyAction(true);
    try {
      const reverted = await api.discardDraft(year);
      onDetailChange(reverted);
      onToast(`已放弃未归档草稿，回到归档版本 ${formatVersionLabel(reverted.version)}`);
    } catch (err) {
      onToast(err instanceof Error ? err.message : '放弃草稿失败');
    } finally {
      setBusyAction(false);
    }
  };

  const handleChangeCurrency = async (nextCurr: string) => {
    if (nextCurr === reportCurr || isViewingOldVersion) return;
    setBusyAction(true);
    try {
      const updated = await api.updateYearCurrency(year, nextCurr);
      onDetailChange(updated);
      onToast(`已将 ${year} 年报告币种切换为 ${nextCurr}`);
    } catch (err) {
      onToast(err instanceof Error ? err.message : '修改报告币种失败');
    } finally {
      setBusyAction(false);
    }
  };

  const handleDeleteYear = async () => {
    setBusyAction(true);
    try {
      await api.deleteYear(year);
      setConfirmDeleteYear(false);
      await onYearDeleted(year);
    } catch (err) {
      onToast(err instanceof Error ? err.message : '删除年度档案失败');
    } finally {
      setBusyAction(false);
    }
  };

  const handleNotesBlur = async () => {
    if (notes === (version.notes || '') || isViewingOldVersion) return;
    setNotesStatus('saving');
    try {
      const wasArchived = version.status === 'archived';
      const updated = await api.updateNotes(year, notes);
      onDetailChange(updated);
      setNotesStatus('saved');
      if (wasArchived && updated.version.status === 'draft') {
        onToast('备忘已保存（已自动派生修订草稿，原归档版保留）');
      }
    } catch (err) {
      setNotesStatus('error');
      onToast(err instanceof Error ? err.message : '备忘保存失败，请点击重试');
    }
  };

  return (
    <div>
      {/* Returning next-year prompt banner */}
      {!hasCurrentYearArchive && year < currentYear && (
        <div className="notice-strip">
          <div className="notice-text">
            当前正在查看 <strong>{year} 年档案</strong>
            {summary.has_balances
              ? (summary.long_term_liabilities_minor ?? 0) > 0
                ? `（金融净值 ${formatMoney(summary.liquid_net_worth_minor ?? summary.net_worth_minor, reportCurr)} ${reportCurr}）`
                : `（期末净资产 ${formatMoney(summary.net_worth_minor, reportCurr)} ${reportCurr}）`
              : ''}
            。准备好做今年的年度复盘了吗？已确认账户将作为参考自动带入。
          </div>
          <button
            type="button"
            className="btn btn-primary btn-sm"
            onClick={() => onStartNewYear(currentYear)}
          >
            开始 {currentYear} 今年复盘
          </button>
        </div>
      )}

      {/* Document Header */}
      <header className="doc-header">
        <div>
          <div className="doc-title-row">
            <h1 className="doc-title">{year} 年度复盘</h1>
            <span className={`tag ${version.status === 'archived' ? 'tag-cash' : 'tag-warn'}`}>
              {version.status === 'archived'
                ? `${formatVersionLabel(version)} · 已归档`
                : formatVersionLabel(version)}
            </span>
            {versions.length > 1 && (
              <>
                <select
                  className="select"
                  style={{ width: 'auto', padding: '3px 8px', fontSize: 12 }}
                  value={version.id}
                  onChange={(e) => onSelectVersion(e.target.value)}
                  aria-label="切换历史版本"
                >
                  {versions.map((v) => (
                    <option key={v.id} value={v.id}>
                      {v.status === 'archived'
                        ? `${formatVersionLabel(v)}（已归档）`
                        : `${formatVersionLabel(v)}（未归档）`}
                    </option>
                  ))}
                </select>
                {prevVersion && (
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    style={{ fontSize: 12, padding: '3px 8px' }}
                    onClick={toggleVersionDiff}
                  >
                    {diffOpen ? '收起版本差异' : `对比 ${formatVersionLabel(prevVersion)}`}
                  </button>
                )}
              </>
            )}
          </div>
          <div
            className="doc-subtitle"
            style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}
          >
            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}>
              报告币种：
              {!isViewingOldVersion && version.status === 'draft' ? (
                <select
                  className="select"
                  style={{ width: 'auto', padding: '1px 6px', fontSize: 12 }}
                  value={reportCurr}
                  disabled={busyAction}
                  onChange={(e) => handleChangeCurrency(e.target.value)}
                  aria-label="修改报告币种"
                >
                  {buildCurrencyOptions(reportCurr).map((c) => (
                    <option key={c} value={c}>
                      {c}
                    </option>
                  ))}
                </select>
              ) : (
                <strong>{reportCurr}</strong>
              )}
            </span>
            <span>草稿自动保存，允许带着估算值与未知项归档</span>
            {version.archived_at && <span>归档于 {formatDateTimeShort(version.archived_at)}</span>}
          </div>
        </div>

        <div className="header-actions">
          <button type="button" className="btn" onClick={handleExportLedger}>
            导出表格
          </button>
          {canDiscardDraft && (
            <button
              type="button"
              className="btn btn-ghost"
              disabled={busyAction}
              onClick={handleDiscardDraft}
              title="丢弃未归档的修订草稿并恢复到上一已归档版本"
            >
              放弃草稿
            </button>
          )}
          {!isViewingOldVersion && version.status === 'draft' && (
            <button type="button" className="btn" disabled={archiving} onClick={handleArchive}>
              {archiving ? '归档中...' : '保存年度报告'}
            </button>
          )}
          {!isViewingOldVersion && version.status === 'archived' && (
            <button
              type="button"
              className="btn"
              disabled={unarchiving}
              onClick={handleUnarchive}
              title="将当前已归档报告恢复为可编辑草稿"
            >
              {unarchiving ? '处理中...' : '取消归档'}
            </button>
          )}
          {!isViewingOldVersion && (
            <button type="button" className="btn btn-primary" onClick={onOpenChat}>
              <IconTeam size={15} />
              Agent 对话
            </button>
          )}
        </div>
      </header>

      {isViewingOldVersion && (
        <div className="notice-strip">
          <div className="notice-text">
            你正在只读查看历史版本 <strong>{formatVersionLabel(version)}</strong>。
          </div>
          <button
            type="button"
            className="btn btn-sm"
            onClick={() => onSelectVersion(detail.archive.current_version_id)}
          >
            返回最新版本
          </button>
        </div>
      )}

      {diffOpen && prevVersion && (
        <div className="inspector-box-standalone" style={{ marginBottom: 14 }}>
          <div className="inspector-head">
            <strong>
              版本变动对比：{formatVersionLabel(prevVersion)} → {formatVersionLabel(version)}
            </strong>
            <button type="button" className="btn btn-ghost btn-sm" onClick={() => setDiffOpen(false)}>
              收起
            </button>
          </div>
          {diffLoading ? (
            <div className="muted" style={{ fontSize: 12.5 }}>
              正在对比历史版本明细……
            </div>
          ) : versionDiffItems ? (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8, fontSize: 12.5 }}>
              <div>
                净资产变动：
                {versionDiffItems.nwDelta !== null ? (
                  <strong className={`num-inline ${versionDiffItems.nwDelta < 0 ? 'neg' : 'pos'}`}>
                    {formatMoney(versionDiffItems.nwDelta, reportCurr, { showSign: true })} {reportCurr}
                  </strong>
                ) : (
                  <span className="tag tag-warn">
                    报告币种由 {versionDiffItems.prevCurr} 变更为 {reportCurr}
                  </span>
                )}
              </div>
              {versionDiffItems.changes.length === 0 ? (
                <div className="muted">资产与负债计入项金额无变化（可能仅调整了收支、汇率或备忘）。</div>
              ) : (
                <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                  {versionDiffItems.changes.map((ch, idx) => (
                    <div key={idx} style={{ display: 'flex', gap: 8, alignItems: 'center', flexWrap: 'wrap' }}>
                      <span
                        className={`tag ${
                          ch.kind === 'added'
                            ? 'tag-cash'
                            : ch.kind === 'removed'
                              ? 'tag-debt'
                              : 'tag-stock'
                        }`}
                        style={{ fontSize: 11 }}
                      >
                        {ch.kind === 'added' ? '新增' : ch.kind === 'removed' ? '移除' : '变动'}
                      </span>
                      <strong>{ch.label}</strong>
                      <span className="secondary num-inline">{ch.detailText}</span>
                    </div>
                  ))}
                </div>
              )}
            </div>
          ) : null}
        </div>
      )}

      {confirmArchiveIncomplete && (
        <div className="notice-strip warn" style={{ marginBottom: 14 }}>
          <div className="notice-text">
            当前档案仍有{' '}
            {[
              summary.unconfirmed_carry_over_count > 0
                ? `${summary.unconfirmed_carry_over_count} 项沿用上年账户未确认`
                : '',
              (summary.missing_fx_currencies?.length || 0) > 0
                ? `${summary.missing_fx_currencies!.join('、')} 缺少汇率`
                : '',
            ]
              .filter(Boolean)
              .join('、')}
            。LazyFin 允许带着待补充项归档，确认直接固化为 {nextArchiveLabelPreview(versions)} 吗？
          </div>
          <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              onClick={() => setConfirmArchiveIncomplete(false)}
            >
              先去补充
            </button>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={archiving}
              onClick={doArchiveNow}
            >
              {archiving ? '归档中...' : '仍直接归档'}
            </button>
          </div>
        </div>
      )}

      {/* Hero KPI Summary + Provenance Inspector */}
      <ReviewSummarySection
        detail={detail}
        isViewingOldVersion={isViewingOldVersion}
        onDetailChange={onDetailChange}
        onToast={onToast}
      />

      {/* Visual Analytics Row: Asset Allocation Donut + Net Worth Trajectory / Health */}
      <section className="charts-grid" aria-label="资产图表">
        <AssetAllocationDonut
          categories={categories}
          totalAssetsMinor={summary.total_assets_minor}
          reportCurrency={reportCurr}
        />
        <NetWorthTrajectoryChart
          years={years}
          activeYear={year}
          totalAssetsMinor={summary.total_assets_minor}
          totalLiabilitiesMinor={summary.total_liabilities_minor}
          shortTermLiabilitiesMinor={summary.short_term_liabilities_minor}
          longTermLiabilitiesMinor={summary.long_term_liabilities_minor}
          liquidNetWorthMinor={summary.liquid_net_worth_minor}
          reportCurrency={reportCurr}
        />
      </section>

      {/* Warnings & One-click Resolution Strips */}
      {summary.warnings?.map((w, idx) => (
        <div key={idx} className={`notice-strip ${w.severity === 'warning' ? 'warn' : ''}`}>
          <div className="notice-text">{w.message}</div>
          {!isViewingOldVersion && w.code === 'missing_fx' && w.details?.[0] && (
            <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
              <button
                type="button"
                className="btn btn-primary btn-sm"
                disabled={syncingFX}
                onClick={() => onSyncFX(w.details)}
              >
                <IconRefresh size={13} className={syncingFX ? 'spin' : ''} />
                {syncingFX ? '获取中...' : isHistoricalYear ? `获取 ${year} 年末汇率` : '实时获取汇率'}
              </button>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() =>
                  setQuickFXRequest({ currency: w.details![0], seq: Date.now() })
                }
              >
                手工设定 {w.details[0]}
              </button>
            </div>
          )}
          {!isViewingOldVersion && w.code === 'unconfirmed_carry_over' && (
            <button type="button" className="btn btn-sm" onClick={handleConfirmCarryOverAll}>
              一键确认沿用全部
            </button>
          )}
        </div>
      ))}

      {/* Prior Year Plan Comparison */}
      {prior_plan_comparison && (
        <div className="notice-strip" style={{ flexDirection: 'column', gap: 8 }}>
          <div style={{ display: 'flex', justifyContent: 'space-between', width: '100%', gap: 10, flexWrap: 'wrap' }}>
            <strong>
              回看 {prior_plan_comparison.plan_year} 年为 {prior_plan_comparison.target_year}{' '}
              年制定的计划：{prior_plan_comparison.selected_scenario_name}
            </strong>
            <span className="muted" style={{ fontSize: 12 }}>
              当时基准计划 vs 本年实际
            </span>
          </div>
          {prior_plan_comparison.currency_mismatch && (
            <span className="tag tag-warn">
              注意：当时计划采用 {prior_plan_comparison.plan_currency}，本年报告币种为{' '}
              {prior_plan_comparison.report_currency}，金额已分别标明币种。
            </span>
          )}
          {prior_plan_comparison.decision_reason && (
            <div className="secondary" style={{ fontSize: 12.5 }}>
              当时选择理由：“{prior_plan_comparison.decision_reason}”
            </div>
          )}
          <div style={{ display: 'flex', gap: 22, flexWrap: 'wrap', fontSize: 12.5 }}>
            <span>
              计划期末现金：
              <strong className="num-inline">
                {formatMoney(
                  prior_plan_comparison.planned_ending_cash_minor,
                  prior_plan_comparison.plan_currency || reportCurr
                )}{' '}
                {prior_plan_comparison.plan_currency || reportCurr}
              </strong>
              {prior_plan_comparison.planned_stress_drop_minor > 0 &&
                prior_plan_comparison.planned_stressed_ending_cash_minor !== undefined && (
                  <span className="muted">
                    （压力测试{' '}
                    {formatMoney(
                      prior_plan_comparison.planned_stressed_ending_cash_minor,
                      prior_plan_comparison.plan_currency || reportCurr
                    )}
                    ）
                  </span>
                )}
              {' / '}本年实际现金：
              <strong className="num-inline">
                {formatMoney(prior_plan_comparison.actual_ending_cash_minor, reportCurr)}{' '}
                {reportCurr}
              </strong>
            </span>
            {prior_plan_comparison.planned_total_expense_minor !== undefined && (
              <span>
                计划总支出：
                <strong className="num-inline">
                  {formatMoney(
                    prior_plan_comparison.planned_total_expense_minor,
                    prior_plan_comparison.plan_currency || reportCurr
                  )}
                </strong>
                {' / '}本年已录支出：
                <strong className="num-inline">
                  {formatMoney(prior_plan_comparison.actual_expense_minor, reportCurr)}
                </strong>
              </span>
            )}
            <span>
              计划新增投资：
              <strong className="num-inline">
                {formatMoney(
                  prior_plan_comparison.planned_new_investment_minor,
                  prior_plan_comparison.plan_currency || reportCurr
                )}
              </strong>
              {' / '}本年投资调配：
              <strong className="num-inline">
                {formatMoney(prior_plan_comparison.actual_allocation_minor, reportCurr)}
              </strong>
            </span>
          </div>
        </div>
      )}

      {/* SECTION 1: Assets & Liabilities */}
      <BalanceSection
        detail={detail}
        currentYear={currentYear}
        isViewingOldVersion={isViewingOldVersion}
        selectedRowId={selectedRowId}
        syncingFX={syncingFX}
        quickFXRequest={quickFXRequest}
        onSyncFX={onSyncFX}
        onSelectRow={onSelectRow}
        onDetailChange={onDetailChange}
        onToast={onToast}
      />

      {/* SECTION 2: Annual Cashflows */}
      <CashflowSection
        detail={detail}
        hasPriorYear={hasPriorYear}
        isViewingOldVersion={isViewingOldVersion}
        onDetailChange={onDetailChange}
        onToast={onToast}
      />

      {/* SECTION 3: Notes, Archive & Year Management Footer */}
      <section className="doc-section section-card">
        <div className="section-head">
          <h2 className="section-title">年度复盘备忘</h2>
          <span className="section-meta" style={{ display: 'inline-flex', alignItems: 'center', gap: 8 }}>
            {notesStatus === 'saving' && '正在保存...'}
            {notesStatus === 'saved' && '已自动保存'}
            {notesStatus === 'error' && (
              <>
                <span style={{ color: 'var(--tv-red)' }}>保存失败</span>
                <button type="button" className="btn btn-ghost btn-sm" onClick={handleNotesBlur}>
                  重试保存
                </button>
              </>
            )}
            {notesStatus === 'idle' && '失焦自动保存'}
          </span>
        </div>
        <div style={{ padding: '16px 18px' }}>
          <textarea
            className="textarea"
            rows={3}
            value={notes}
            disabled={isViewingOldVersion}
            onChange={(e) => setNotes(e.target.value)}
            onBlur={handleNotesBlur}
            placeholder="记录今年的大额变化、财务感受或给明年自己的提醒……"
          />
          {!isViewingOldVersion && (
            <div
              style={{
                display: 'flex',
                justifyContent: 'space-between',
                alignItems: 'center',
                marginTop: 14,
                paddingTop: 14,
                borderTop: '1px solid var(--line-hairline)',
                flexWrap: 'wrap',
                gap: 10,
              }}
            >
              <div style={{ display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}>
                <span className="muted" style={{ fontSize: 12.5 }}>
                  {version.status === 'draft'
                    ? `点击「保存年度报告」后将固化为 ${nextArchiveLabelPreview(versions)}；日后修改将自动派生修订草稿，旧版仍可查看。`
                    : `当前版本（${formatVersionLabel(version)}）已归档固化；任意修改将自动派生修订草稿，原归档版本不受影响。`}
                </span>
                <button
                  type="button"
                  className="btn btn-danger-ghost btn-sm"
                  onClick={() => setConfirmDeleteYear(true)}
                >
                  删除 {year} 年档案
                </button>
              </div>
              <div style={{ display: 'flex', gap: 8 }}>
                <button type="button" className="btn" onClick={handleExportLedger}>
                  导出表格
                </button>
                {version.status === 'draft' ? (
                  <button
                    type="button"
                    className="btn btn-primary"
                    disabled={archiving}
                    onClick={handleArchive}
                  >
                    {archiving ? '归档中...' : '保存年度报告'}
                  </button>
                ) : (
                  <button
                    type="button"
                    className="btn"
                    disabled={unarchiving}
                    onClick={handleUnarchive}
                  >
                    {unarchiving ? '处理中...' : '取消归档'}
                  </button>
                )}
              </div>
            </div>
          )}
        </div>
      </section>

      {/* Delete Year Confirmation Modal */}
      {confirmDeleteYear && (
        <div
          className="modal-backdrop"
          onMouseDown={(e) => {
            deleteBackdropDownRef.current = e.target === e.currentTarget;
          }}
          onClick={(e) => {
            if (deleteBackdropDownRef.current && e.target === e.currentTarget) {
              setConfirmDeleteYear(false);
            }
            deleteBackdropDownRef.current = false;
          }}
        >
          <div className="modal-card" style={{ maxWidth: 440 }} onClick={(e) => e.stopPropagation()}>
            <div className="inspector-head">
              <h3 style={{ margin: 0, fontSize: 16 }}>确认删除 {year} 年度档案？</h3>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => setConfirmDeleteYear(false)}
              >
                取消
              </button>
            </div>
            <p className="secondary" style={{ margin: '0 0 16px', fontSize: 13 }}>
              此操作将永久删除 <strong>{year} 年</strong> 的全部版本快照、收支记录、对话草稿与基于{' '}
              {year} 年创建的明年计划（其他年份档案不受影响）。
            </p>
            <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => setConfirmDeleteYear(false)}
              >
                保留档案
              </button>
              <button
                type="button"
                className="btn btn-danger-ghost btn-sm"
                style={{ borderColor: 'var(--tag-debt-border)' }}
                disabled={busyAction}
                onClick={handleDeleteYear}
              >
                {busyAction ? '删除中...' : `确认删除 ${year} 年`}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
};
