import React, { useState } from 'react';
import { api } from '../api/client';
import type { YearDetailResponse } from '../types';
import {
  buildCurrencyOptions,
  categoryTagClass,
  formatMoney,
  minorToInputString,
} from '../utils/format';

interface ReviewSummarySectionProps {
  detail: YearDetailResponse;
  isViewingOldVersion: boolean;
  onDetailChange: (detail: YearDetailResponse) => void;
  onToast: (msg: string) => void;
}

export const ReviewSummarySection: React.FC<ReviewSummarySectionProps> = ({
  detail,
  isViewingOldVersion,
  onDetailChange,
  onToast,
}) => {
  const { version, summary } = detail;
  const year = version.year;
  const reportCurr = summary.report_currency || 'CNY';
  const categories = summary.categories || [];

  const [summaryInspect, setSummaryInspect] = useState<'net_worth' | 'savings' | 'yoy' | null>(null);

  // Self-reported savings editor
  const [editingSavings, setEditingSavings] = useState(false);
  const [savAmount, setSavAmount] = useState('');
  const [savCurr, setSavCurr] = useState(reportCurr);
  const [savEst, setSavEst] = useState(false);
  const [savSource, setSavSource] = useState('');

  const openSavingsEdit = () => {
    setSavAmount(
      minorToInputString(
        summary.savings.self_reported_raw_minor,
        summary.savings.self_reported_currency || reportCurr
      )
    );
    setSavCurr(summary.savings.self_reported_currency || reportCurr);
    setSavEst(summary.savings.self_reported_estimated);
    setSavSource(summary.savings.self_reported_source || '');
    setEditingSavings(true);
  };

  const submitSavings = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      const updated = await api.updateSavings(year, {
        clear: !savAmount.trim(),
        amount: savAmount.trim(),
        currency: savCurr,
        is_estimated: savEst,
        source_quote: savSource.trim(),
      });
      const forked = version.status === 'archived' && updated.version.status === 'draft';
      onDetailChange(updated);
      setEditingSavings(false);
      onToast('已更新自报年度结余' + (forked ? '（已自动派生修订草稿，原归档版保留）' : ''));
    } catch (err) {
      onToast(err instanceof Error ? err.message : '更新结余失败');
    }
  };

  const yoy = summary.yoy;
  const showRawYoY = yoy.has_prior && !yoy.comparable && yoy.scope_changed && yoy.raw_delta_minor !== undefined;
  const longTermDebt = summary.long_term_liabilities_minor ?? 0;
  const shortTermDebt = summary.short_term_liabilities_minor ?? summary.total_liabilities_minor;
  const liquidNetWorth = summary.liquid_net_worth_minor ?? summary.net_worth_minor;
  const hasLongTermDebt = longTermDebt > 0;
  const primaryNetWorth = hasLongTermDebt ? liquidNetWorth : summary.net_worth_minor;

  return (
    <>
      <section className="kpi-grid" aria-label="年度摘要">
        {/* 1. Net Worth (prioritizes Financial Net Worth when long-term mortgage exists) */}
        <div
          className={`kpi-card accent-blue ${summaryInspect === 'net_worth' ? 'active' : ''}`}
          onClick={() => setSummaryInspect(summaryInspect === 'net_worth' ? null : 'net_worth')}
        >
          <div className="kpi-label">
            <span>{hasLongTermDebt ? `金融净值 (${reportCurr})` : `期末净资产 (${reportCurr})`}</span>
            <span style={{ display: 'inline-flex', gap: 4 }}>
              {hasLongTermDebt && <span className="tag tag-neutral">不含长期房贷</span>}
              {summary.is_partial && <span className="tag tag-warn">已知部分</span>}
            </span>
          </div>
          <div className={`kpi-value ${summary.has_balances && primaryNetWorth < 0 ? 'neg' : ''}`}>
            {summary.has_balances ? formatMoney(primaryNetWorth, reportCurr) : '未知'}
          </div>
          <div className="kpi-sub">
            {summary.has_balances ? (
              hasLongTermDebt ? (
                <>
                  <span>资产 {formatMoney(summary.total_assets_minor, reportCurr)}</span>
                  {shortTermDebt > 0 && (
                    <>
                      <span>·</span>
                      <span>短期负债 {formatMoney(shortTermDebt, reportCurr)}</span>
                    </>
                  )}
                  <span>·</span>
                  <span>长期房贷 {formatMoney(longTermDebt, reportCurr)}</span>
                  <span className="muted">
                    （全口径 {formatMoney(summary.net_worth_minor, reportCurr)}，未含房产估值）
                  </span>
                  {summary.estimated_count > 0 && (
                    <span className="tag tag-warn" style={{ padding: '0 6px', fontSize: 10.5 }}>
                      含 {summary.estimated_count} 项估算
                    </span>
                  )}
                </>
              ) : (
                <>
                  <span>资产 {formatMoney(summary.total_assets_minor, reportCurr)}</span>
                  <span>·</span>
                  <span>负债 {formatMoney(summary.total_liabilities_minor, reportCurr)}</span>
                  {summary.estimated_count > 0 && (
                    <span className="tag tag-warn" style={{ padding: '0 6px', fontSize: 10.5 }}>
                      含 {summary.estimated_count} 项估算
                    </span>
                  )}
                </>
              )
            ) : (
              '尚未记录资产或负债余额'
            )}
          </div>
        </div>

        {/* 2. Annual Savings */}
        <div
          className={`kpi-card accent-green ${summaryInspect === 'savings' ? 'active' : ''}`}
          onClick={() => setSummaryInspect(summaryInspect === 'savings' ? null : 'savings')}
        >
          <div className="kpi-label">
            <span>今年结余 ({reportCurr})</span>
            {summary.savings.status === 'self_reported' && (
              <span className="tag tag-neutral">自报口径</span>
            )}
            {summary.savings.status === 'derived' && (
              <span className="tag tag-neutral">收支推算</span>
            )}
            {summary.savings.status === 'both' && (
              <span className="tag tag-neutral">双口径并列</span>
            )}
          </div>
          <div className="kpi-value">
            {summary.savings.status === 'unknown' ? (
              '未知'
            ) : summary.savings.self_reported_minor !== undefined ? (
              <span className={summary.savings.self_reported_minor < 0 ? 'neg' : 'pos'}>
                {formatMoney(summary.savings.self_reported_minor, reportCurr)}
              </span>
            ) : summary.savings.self_reported_missing_fx ? (
              <span className="tag tag-warn">缺汇率</span>
            ) : (
              <span className={(summary.savings.derived_minor ?? 0) < 0 ? 'neg' : 'pos'}>
                {formatMoney(summary.savings.derived_minor, reportCurr)}
              </span>
            )}
          </div>
          <div className="kpi-sub">
            {summary.savings.status === 'both' && (
              <>
                收支推算：{formatMoney(summary.savings.derived_minor, reportCurr)} {reportCurr}
                （点此核对）
              </>
            )}
            {summary.savings.status === 'self_reported' && (
              <>
                {summary.savings.self_reported_estimated ? '估算值 · ' : ''}
                {summary.savings.self_reported_source || '用户直接自报 · 点此编辑'}
              </>
            )}
            {summary.savings.status === 'derived' && (
              <>
                收入 {formatMoney(summary.savings.total_income_minor, reportCurr)} − 支出{' '}
                {formatMoney(summary.savings.total_expense_minor, reportCurr)}
              </>
            )}
            {summary.savings.status === 'unknown' &&
              (summary.savings.derived_missing_side === 'income'
                ? `已录支出 ${formatMoney(summary.savings.total_expense_minor, reportCurr)}，补充收入后自动推算`
                : summary.savings.derived_missing_side === 'expense'
                  ? `已录收入 ${formatMoney(summary.savings.total_income_minor, reportCurr)}，补充支出后自动推算`
                  : '未提及结余或完整收支 · 点此填写自报结余')}
          </div>
        </div>

        {/* 3. YoY Net Worth Change (supports both exact same-scope and scope-changed dual view) */}
        <div
          className={`kpi-card accent-violet ${summaryInspect === 'yoy' ? 'active' : ''}`}
          onClick={() => setSummaryInspect(summaryInspect === 'yoy' ? null : 'yoy')}
        >
          <div className="kpi-label">
            <span>{showRawYoY ? '账面净资产变化' : '同口径净资产变化'}</span>
            <span style={{ display: 'inline-flex', gap: 4 }}>
              {showRawYoY && <span className="tag tag-warn">口径变动</span>}
              {yoy.has_prior && <span className="tag tag-neutral">对比 {yoy.prior_year}</span>}
            </span>
          </div>
          <div className="kpi-value">
            {!yoy.has_prior ? (
              '—'
            ) : yoy.comparable && yoy.delta_minor !== undefined ? (
              <span className={yoy.delta_minor < 0 ? 'neg' : 'pos'}>
                {formatMoney(yoy.delta_minor, reportCurr, { showSign: true })}
              </span>
            ) : showRawYoY ? (
              <span className={yoy.raw_delta_minor! < 0 ? 'neg' : 'pos'}>
                {formatMoney(yoy.raw_delta_minor, reportCurr, { showSign: true })}
              </span>
            ) : (
              <span style={{ fontSize: 18, color: 'var(--ink-secondary)' }}>暂停计算</span>
            )}
          </div>
          <div className="kpi-sub">
            {!yoy.has_prior && '首个年度档案，次年复盘时自动对比'}
            {yoy.has_prior && yoy.comparable && (
              <>
                {yoy.delta_percent !== undefined && (
                  <span className={`delta-pill ${yoy.delta_percent >= 0 ? 'up' : 'down'}`}>
                    {yoy.delta_percent >= 0 ? '▲' : '▼'} {Math.abs(yoy.delta_percent).toFixed(1)}%
                  </span>
                )}
                <span className="muted">
                  {yoy.prior_date_range || `${yoy.prior_year}`} → {yoy.current_date_range || `${year}`}
                </span>
              </>
            )}
            {showRawYoY && (
              <>
                {yoy.raw_delta_percent !== undefined && (
                  <span className={`delta-pill ${yoy.raw_delta_percent >= 0 ? 'up' : 'down'}`}>
                    {yoy.raw_delta_percent >= 0 ? '▲' : '▼'}{' '}
                    {Math.abs(yoy.raw_delta_percent).toFixed(1)}%
                  </span>
                )}
                {yoy.same_scope_delta_minor !== undefined && (
                  <span>
                    同口径 {yoy.same_scope_account_count} 账户{' '}
                    <strong className="num-inline">
                      {formatMoney(yoy.same_scope_delta_minor, reportCurr, { showSign: true })}
                    </strong>
                  </span>
                )}
              </>
            )}
            {yoy.has_prior && !yoy.comparable && !showRawYoY && (
              <span>{yoy.incomparable_reason}</span>
            )}
          </div>
        </div>
      </section>

      {/* Click-to-inspect Summary Provenance Panel */}
      {summaryInspect && (
        <div className="inspector-box-standalone">
          <div className="inspector-head">
            <strong>
              {summaryInspect === 'net_worth' && '期末净资产构成与来源'}
              {summaryInspect === 'savings' && '今年结余口径与来源'}
              {summaryInspect === 'yoy' && '净资产同比变化核对'}
            </strong>
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              onClick={() => setSummaryInspect(null)}
            >
              收起
            </button>
          </div>

          {summaryInspect === 'net_worth' && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
              {hasLongTermDebt && (
                <div className="secondary" style={{ fontSize: 12.5, lineHeight: 1.6 }}>
                  金融净值（总资产 − 短期负债）：
                  <strong className="num-inline">
                    {formatMoney(liquidNetWorth, reportCurr)} {reportCurr}
                  </strong>
                  {' · '}长期房贷/按揭：
                  <strong className="num-inline">
                    {formatMoney(longTermDebt, reportCurr)} {reportCurr}
                  </strong>
                  {' · '}全口径净资产：
                  <strong className="num-inline">
                    {formatMoney(summary.net_worth_minor, reportCurr)} {reportCurr}
                  </strong>
                  （长期按揭分期摊还且通常未计入自住房估值，规划明年请重点看「明年计划」中的每月刚性支出与现金安全垫。）
                </div>
              )}
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: 14 }}>
                {categories.map((c) => (
                  <div
                    key={`${c.item_type}:${c.category}`}
                    style={{
                      padding: '8px 12px',
                      border: '1px solid var(--line-hairline)',
                      borderRadius: 6,
                      minWidth: 150,
                    }}
                  >
                    <div className="tag-row" style={{ marginBottom: 4 }}>
                      <span className={categoryTagClass(c.category)}>{c.label}</span>
                      {c.has_estimated && <span className="tag tag-warn">含估算</span>}
                      {c.has_missing_fx && <span className="tag tag-warn">缺汇率</span>}
                    </div>
                    <div className="num-inline" style={{ fontWeight: 600, fontSize: 15 }}>
                      {c.item_type === 'liability' ? '-' : ''}
                      {formatMoney(c.total_minor, reportCurr)} {reportCurr}
                    </div>
                    <div className="muted" style={{ fontSize: 11.5 }}>
                      {c.item_count} 项计入汇总
                    </div>
                  </div>
                ))}
                {categories.length === 0 && <div className="muted">暂无已计入项目</div>}
              </div>
            </div>
          )}

          {summaryInspect === 'savings' && (
            <div>
              <div style={{ display: 'flex', gap: 24, flexWrap: 'wrap', marginBottom: 12 }}>
                <div>
                  <div className="muted" style={{ fontSize: 12 }}>
                    用户自报结余（优先展示）
                  </div>
                  <div style={{ fontWeight: 600, fontSize: 16 }}>
                    {summary.savings.self_reported_minor !== undefined
                      ? `${formatMoney(summary.savings.self_reported_minor, reportCurr)} ${reportCurr}`
                      : '未填'}
                  </div>
                  {summary.savings.self_reported_source && (
                    <div className="secondary" style={{ fontSize: 12 }}>
                      来源：{summary.savings.self_reported_source}
                    </div>
                  )}
                </div>
                <div>
                  <div className="muted" style={{ fontSize: 12 }}>
                    现金收支推算结余
                  </div>
                  <div style={{ fontWeight: 600, fontSize: 16 }}>
                    {summary.savings.derived_minor !== undefined
                      ? `${formatMoney(summary.savings.derived_minor, reportCurr)} ${reportCurr}`
                      : summary.savings.derived_missing_side === 'income'
                        ? '待补收入'
                        : summary.savings.derived_missing_side === 'expense'
                          ? '待补支出'
                          : '未填'}
                  </div>
                  {summary.savings.included_expense_names &&
                    summary.savings.included_expense_names.length > 0 && (
                      <div className="secondary" style={{ fontSize: 12 }}>
                        已含支出：{summary.savings.included_expense_names.join('、')}
                      </div>
                    )}
                </div>
              </div>
              {!isViewingOldVersion && !editingSavings && (
                <button type="button" className="btn btn-sm" onClick={openSavingsEdit}>
                  编辑自报年度结余
                </button>
              )}
              {editingSavings && (
                <form onSubmit={submitSavings} className="inspector-grid" style={{ marginTop: 10 }}>
                  <div className="field">
                    <label>自报年度结余（留空清除）</label>
                    <input
                      className="input input-num"
                      value={savAmount}
                      onChange={(e) => setSavAmount(e.target.value)}
                      placeholder="例如 80000"
                    />
                  </div>
                  <div className="field">
                    <label>币种</label>
                    <select
                      className="select"
                      value={savCurr}
                      onChange={(e) => setSavCurr(e.target.value)}
                    >
                      {buildCurrencyOptions(savCurr, reportCurr).map((c) => (
                        <option key={c} value={c}>
                          {c}
                        </option>
                      ))}
                    </select>
                  </div>
                  <div className="field">
                    <label>来源说明</label>
                    <input
                      className="input"
                      value={savSource}
                      onChange={(e) => setSavSource(e.target.value)}
                      placeholder="如：今年大概存了 8 万"
                    />
                  </div>
                  <div className="field" style={{ justifyContent: 'flex-end' }}>
                    <label className="checkbox-label">
                      <input
                        type="checkbox"
                        checked={savEst}
                        onChange={(e) => setSavEst(e.target.checked)}
                      />
                      估算值
                    </label>
                    <div style={{ display: 'flex', gap: 6, marginTop: 6 }}>
                      <button type="submit" className="btn btn-primary btn-sm">
                        保存
                      </button>
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm"
                        onClick={() => setEditingSavings(false)}
                      >
                        取消
                      </button>
                    </div>
                  </div>
                </form>
              )}
            </div>
          )}

          {summaryInspect === 'yoy' && (
            <div style={{ fontSize: 13 }}>
              {!yoy.has_prior ? (
                <div className="muted">尚无历史年度档案可对比。</div>
              ) : (
                <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                  <div>
                    对比年份：<strong>{yoy.prior_year}</strong>（
                    {yoy.prior_version_label || `v${yoy.prior_version_no}`}，估值日{' '}
                    {yoy.prior_date_range || '—'}）→ <strong>{year}</strong>（估值日{' '}
                    {yoy.current_date_range || '—'}）
                  </div>
                  <div>
                    上年净资产：
                    <strong className="num-inline">
                      {formatMoney(yoy.prior_net_worth_minor, yoy.prior_report_currency || reportCurr)}{' '}
                      {yoy.prior_report_currency || reportCurr}
                    </strong>
                    ，本年净资产：
                    <strong className="num-inline">
                      {formatMoney(summary.net_worth_minor, reportCurr)} {reportCurr}
                    </strong>
                  </div>
                  {yoy.raw_delta_minor !== undefined && (
                    <div>
                      账面全口径变化：
                      <strong className={`num-inline ${yoy.raw_delta_minor < 0 ? 'neg' : 'pos'}`}>
                        {formatMoney(yoy.raw_delta_minor, reportCurr, { showSign: true })} {reportCurr}
                        {yoy.raw_delta_percent !== undefined
                          ? ` (${yoy.raw_delta_percent >= 0 ? '+' : ''}${yoy.raw_delta_percent.toFixed(1)}%)`
                          : ''}
                      </strong>
                    </div>
                  )}
                  {yoy.same_scope_delta_minor !== undefined && !yoy.comparable && (
                    <div className="secondary">
                      共同账户同口径变化（仅按两年均存在的 {yoy.same_scope_account_count} 个账户计算）：
                      <strong className="num-inline">
                        {formatMoney(yoy.same_scope_delta_minor, reportCurr, { showSign: true })}{' '}
                        {reportCurr}
                        {yoy.same_scope_delta_percent !== undefined
                          ? ` (${yoy.same_scope_delta_percent >= 0 ? '+' : ''}${yoy.same_scope_delta_percent.toFixed(1)}%)`
                          : ''}
                      </strong>
                    </div>
                  )}
                  {!yoy.comparable && yoy.incomparable_reason && (
                    <div className="tag tag-warn" style={{ whiteSpace: 'normal' }}>
                      {yoy.incomparable_reason}
                    </div>
                  )}
                </div>
              )}
            </div>
          )}
        </div>
      )}
    </>
  );
};
