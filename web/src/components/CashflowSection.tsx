import React, { useMemo, useState } from 'react';
import { api } from '../api/client';
import type { CashflowItem, YearDetailResponse } from '../types';
import {
  CASHFLOW_CATEGORIES,
  CURRENCY_OPTIONS,
  categoryLabel,
  directionLabel,
  formatMoney,
  minorToInputString,
} from '../utils/format';

interface CashflowSectionProps {
  detail: YearDetailResponse;
  isViewingOldVersion: boolean;
  onDetailChange: (detail: YearDetailResponse) => void;
  onToast: (msg: string) => void;
}

export const CashflowSection: React.FC<CashflowSectionProps> = ({
  detail,
  isViewingOldVersion,
  onDetailChange,
  onToast,
}) => {
  const { version, summary } = detail;
  const cashflows = detail.cashflows || [];
  const year = version.year;
  const reportCurr = summary.report_currency || 'CNY';

  const [showCFForm, setShowCFForm] = useState(false);
  const [cfEditId, setCfEditId] = useState<string | undefined>(undefined);
  const [cfParentId, setCfParentId] = useState<string | null>(null);
  const [cfDir, setCfDir] = useState<'income' | 'expense' | 'allocation'>('expense');
  const [cfCat, setCfCat] = useState('living');
  const [cfName, setCfName] = useState('');
  const [cfMode, setCfMode] = useState<'annual' | 'monthly'>('annual');
  const [cfAmount, setCfAmount] = useState('');
  const [cfMonthly, setCfMonthly] = useState('');
  const [cfMonths, setCfMonths] = useState('12');
  const [cfCurr, setCfCurr] = useState(reportCurr);
  const [cfEst, setCfEst] = useState(false);
  const [cfQuote, setCfQuote] = useState('');

  const orderedCashflows = useMemo(() => {
    const parents = cashflows.filter((c) => !c.parent_item_id);
    const byParent = new Map<string, CashflowItem[]>();
    for (const c of cashflows) {
      if (c.parent_item_id) {
        const arr = byParent.get(c.parent_item_id) || [];
        arr.push(c);
        byParent.set(c.parent_item_id, arr);
      }
    }
    const list: { item: CashflowItem; isChild: boolean }[] = [];
    for (const p of parents) {
      list.push({ item: p, isChild: false });
      for (const ch of byParent.get(p.id) || []) {
        list.push({ item: ch, isChild: true });
      }
    }
    return list;
  }, [cashflows]);

  const openNewCashflow = (parent?: CashflowItem) => {
    setCfEditId(undefined);
    setCfParentId(parent ? parent.id : null);
    const dir = parent ? parent.direction : 'expense';
    setCfDir(dir);
    setCfCat(parent ? 'insurance' : CASHFLOW_CATEGORIES[dir][0].value);
    setCfName('');
    setCfMode('annual');
    setCfAmount('');
    setCfMonthly('');
    setCfMonths('12');
    setCfCurr(parent ? parent.currency : reportCurr);
    setCfEst(false);
    setCfQuote('');
    setShowCFForm(true);
  };

  const openEditCashflow = (cf: CashflowItem) => {
    setCfEditId(cf.id);
    setCfParentId(cf.parent_item_id || null);
    setCfDir(cf.direction);
    setCfCat(cf.category);
    setCfName(cf.name);
    if (cf.monthly_amount_minor !== undefined && cf.months_covered && cf.months_covered > 0) {
      setCfMode('monthly');
      setCfMonthly(minorToInputString(cf.monthly_amount_minor, cf.currency));
      setCfMonths(String(cf.months_covered));
      setCfAmount('');
    } else {
      setCfMode('annual');
      setCfAmount(minorToInputString(cf.amount_minor, cf.currency));
      setCfMonthly('');
      setCfMonths('12');
    }
    setCfCurr(cf.currency);
    setCfEst(cf.is_estimated);
    setCfQuote(cf.source_quote || '');
    setShowCFForm(true);
  };

  const submitCashflow = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      const updated = await api.upsertCashflow(year, {
        id: cfEditId,
        direction: cfDir,
        category: cfCat,
        name: cfName.trim() || categoryLabel(cfCat),
        parent_item_id: cfParentId,
        monthly_amount: cfMode === 'monthly' ? cfMonthly.trim() : undefined,
        months_covered: cfMode === 'monthly' ? Number(cfMonths) || 12 : undefined,
        amount: cfMode === 'annual' ? cfAmount.trim() : undefined,
        currency: cfCurr,
        is_estimated: cfEst,
        source_quote: cfQuote.trim(),
      });
      const forked = version.status === 'archived' && updated.version.status === 'draft';
      onDetailChange(updated);
      setShowCFForm(false);
      onToast(
        (cfEditId ? '已更新年度收支记录' : '已保存年度收支记录') +
          (forked ? '（已自动派生修订草稿，原归档版保留）' : '')
      );
    } catch (err) {
      onToast(err instanceof Error ? err.message : '保存收支失败');
    }
  };

  const handleDeleteCashflow = async (id: string) => {
    try {
      const updated = await api.deleteCashflow(year, id);
      const forked = version.status === 'archived' && updated.version.status === 'draft';
      onDetailChange(updated);
      onToast('已删除收支记录' + (forked ? '（已自动派生修订草稿，原归档版保留）' : ''));
    } catch (err) {
      onToast(err instanceof Error ? err.message : '删除失败');
    }
  };

  return (
    <section className="doc-section section-card">
      <div className="section-head">
        <div>
          <h2 className="section-title">全年现金收支</h2>
        </div>
        {!isViewingOldVersion && (
          <button type="button" className="btn btn-sm" onClick={() => openNewCashflow()}>
            + 添加收支 / 调配
          </button>
        )}
      </div>

      {showCFForm && !isViewingOldVersion && (
        <form onSubmit={submitCashflow} className="inspector-box" style={{ marginBottom: 14 }}>
          <div className="inspector-head">
            <strong>
              {cfEditId
                ? '编辑全年收支记录'
                : cfParentId
                  ? '添加其中项（不重复计入总额）'
                  : '添加全年收支记录'}
            </strong>
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              onClick={() => setShowCFForm(false)}
            >
              取消
            </button>
          </div>
          <div className="inspector-grid">
            <div className="field">
              <label>类型</label>
              <select
                className="select"
                value={cfDir}
                disabled={!!cfParentId}
                onChange={(e) => {
                  const d = e.target.value as 'income' | 'expense' | 'allocation';
                  setCfDir(d);
                  setCfCat(CASHFLOW_CATEGORIES[d][0].value);
                }}
              >
                <option value="income">收入</option>
                <option value="expense">现金支出（生活/保费/月供）</option>
                <option value="allocation">资金调配（买入投资/转账）</option>
              </select>
            </div>
            <div className="field">
              <label>分类</label>
              <select className="select" value={cfCat} onChange={(e) => setCfCat(e.target.value)}>
                {(CASHFLOW_CATEGORIES[cfDir] || []).map((c) => (
                  <option key={c.value} value={c.value}>
                    {c.label}
                  </option>
                ))}
              </select>
            </div>
            <div className="field">
              <label>项目名称</label>
              <input
                className="input"
                value={cfName}
                onChange={(e) => setCfName(e.target.value)}
                placeholder="如：全年生活费、房贷月供、保费"
              />
            </div>
            <div className="field">
              <label>录入方式</label>
              <select
                className="select"
                value={cfMode}
                onChange={(e) => setCfMode(e.target.value as 'annual' | 'monthly')}
              >
                <option value="annual">全年汇总金额</option>
                <option value="monthly">按月金额 × 覆盖月数</option>
              </select>
            </div>
            {cfMode === 'annual' ? (
              <div className="field">
                <label>全年金额 *</label>
                <input
                  className="input input-num"
                  value={cfAmount}
                  onChange={(e) => setCfAmount(e.target.value)}
                  placeholder="150000"
                  required
                />
              </div>
            ) : (
              <>
                <div className="field">
                  <label>每月金额 *</label>
                  <input
                    className="input input-num"
                    value={cfMonthly}
                    onChange={(e) => setCfMonthly(e.target.value)}
                    placeholder="8000"
                    required
                  />
                </div>
                <div className="field">
                  <label>实际覆盖月数</label>
                  <input
                    type="number"
                    min={1}
                    max={12}
                    className="input input-num"
                    value={cfMonths}
                    onChange={(e) => setCfMonths(e.target.value)}
                  />
                </div>
              </>
            )}
            <div className="field">
              <label>币种</label>
              <select className="select" value={cfCurr} onChange={(e) => setCfCurr(e.target.value)}>
                {CURRENCY_OPTIONS.map((c) => (
                  <option key={c} value={c}>
                    {c}
                  </option>
                ))}
              </select>
            </div>
            <div className="field">
              <label>来源 / 备注</label>
              <input
                className="input"
                value={cfQuote}
                onChange={(e) => setCfQuote(e.target.value)}
                placeholder="可选"
              />
            </div>
          </div>
          <div
            style={{
              display: 'flex',
              justifyContent: 'space-between',
              alignItems: 'center',
              marginTop: 12,
            }}
          >
            <label className="checkbox-label">
              <input
                type="checkbox"
                checked={cfEst}
                onChange={(e) => setCfEst(e.target.checked)}
              />
              估算值
            </label>
            <button type="submit" className="btn btn-primary btn-sm">
              {cfEditId ? '更新收支' : '保存收支'}
            </button>
          </div>
        </form>
      )}

      {orderedCashflows.length === 0 ? (
        <div className="secondary" style={{ padding: '20px 18px' }}>
          尚未录入全年收支。你也可以只在上方填写自报年度结余，不强制拆解明细。
        </div>
      ) : (
        <>
          <div className="table-wrap desktop-only">
            <table className="ledger-table">
              <thead>
                <tr>
                  <th>项目</th>
                  <th>类型与口径</th>
                  <th>覆盖月数</th>
                  <th className="num">原币金额</th>
                  <th className="num">折算 ({reportCurr})</th>
                  {!isViewingOldVersion && <th style={{ width: 156 }} />}
                </tr>
              </thead>
              <tbody>
                {orderedCashflows.map(({ item: cf, isChild }) => {
                  const sign = cf.direction === 'expense' ? -1 : 1;
                  return (
                    <tr
                      key={cf.id}
                      className={`${isChild ? 'row-child' : ''} ${!cf.include_in_total ? 'row-excluded' : ''}`}
                    >
                      <td>
                        <div style={{ fontWeight: isChild ? 400 : 500 }}>
                          {isChild && <span className="muted">其中：</span>}
                          {cf.name}
                        </div>
                        {cf.source_quote && (
                          <div className="muted" style={{ fontSize: 11.5 }}>
                            {cf.source_quote}
                          </div>
                        )}
                      </td>
                      <td>
                        <div className="tag-row">
                          <span
                            className={`tag ${
                              cf.direction === 'income'
                                ? 'tag-cash'
                                : cf.direction === 'allocation'
                                  ? 'tag-stock'
                                  : 'tag-neutral'
                            }`}
                          >
                            {directionLabel(cf.direction)} · {categoryLabel(cf.category)}
                          </span>
                          {cf.is_estimated && <span className="tag tag-warn">估算</span>}
                          {!cf.include_in_total && <span className="tag tag-neutral">其中项</span>}
                        </div>
                      </td>
                      <td className="secondary num-inline">
                        {cf.monthly_amount_minor && cf.months_covered
                          ? `${formatMoney(cf.monthly_amount_minor, cf.currency)} × ${cf.months_covered}月`
                          : '全年'}
                      </td>
                      <td className={`num ${sign < 0 ? 'neg' : ''}`}>
                        {formatMoney(cf.amount_minor * sign, cf.currency)} {cf.currency}
                      </td>
                      <td className={`num ${sign < 0 ? 'neg' : ''}`}>
                        {!cf.include_in_total ? (
                          <span className="muted">含于父项</span>
                        ) : cf.missing_fx ? (
                          <span className="tag tag-warn">缺汇率</span>
                        ) : (
                          formatMoney((cf.converted_minor ?? 0) * sign, reportCurr)
                        )}
                      </td>
                      {!isViewingOldVersion && (
                        <td style={{ textAlign: 'right', whiteSpace: 'nowrap' }}>
                          <button
                            type="button"
                            className="btn btn-ghost btn-sm"
                            onClick={() => openEditCashflow(cf)}
                          >
                            编辑
                          </button>
                          {!isChild && cf.direction === 'expense' && (
                            <button
                              type="button"
                              className="btn btn-ghost btn-sm"
                              onClick={() => openNewCashflow(cf)}
                            >
                              其中项
                            </button>
                          )}
                          <button
                            type="button"
                            className="btn btn-danger-ghost btn-sm"
                            onClick={() => handleDeleteCashflow(cf.id)}
                          >
                            删
                          </button>
                        </td>
                      )}
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>

          <div className="mobile-only mobile-card-list">
            {orderedCashflows.map(({ item: cf, isChild }) => {
              const sign = cf.direction === 'expense' ? -1 : 1;
              return (
                <div
                  key={cf.id}
                  className={`mobile-ledger-card ${isChild ? 'is-child' : ''} ${!cf.include_in_total ? 'is-excluded' : ''}`}
                >
                  <div className="mobile-ledger-top">
                    <div className="mobile-ledger-name">
                      {isChild && <span className="muted">其中：</span>}
                      <span>{cf.name}</span>
                    </div>
                    <div className={`mobile-ledger-amount num-inline ${sign < 0 ? 'neg' : ''}`}>
                      {!cf.include_in_total ? (
                        <span className="muted" style={{ fontSize: 12, fontWeight: 400 }}>
                          含于父项
                        </span>
                      ) : cf.missing_fx ? (
                        <span className="tag tag-warn">缺汇率</span>
                      ) : (
                        <>
                          {formatMoney((cf.converted_minor ?? 0) * sign, reportCurr)}{' '}
                          <span className="muted" style={{ fontSize: 11, fontWeight: 500 }}>
                            {reportCurr}
                          </span>
                        </>
                      )}
                    </div>
                  </div>
                  <div className="tag-row">
                    <span
                      className={`tag ${
                        cf.direction === 'income'
                          ? 'tag-cash'
                          : cf.direction === 'allocation'
                            ? 'tag-stock'
                            : 'tag-neutral'
                      }`}
                    >
                      {directionLabel(cf.direction)} · {categoryLabel(cf.category)}
                    </span>
                    {cf.is_estimated && <span className="tag tag-warn">估算</span>}
                    {!cf.include_in_total && <span className="tag tag-neutral">其中项</span>}
                  </div>
                  <div className="mobile-ledger-meta">
                    <span className="secondary num-inline">
                      {cf.monthly_amount_minor && cf.months_covered
                        ? `${formatMoney(cf.monthly_amount_minor, cf.currency)} × ${cf.months_covered}月`
                        : '全年汇总'}
                    </span>
                    <span className={`num-inline ${sign < 0 ? 'neg' : 'secondary'}`}>
                      {formatMoney(cf.amount_minor * sign, cf.currency)} {cf.currency}
                    </span>
                  </div>
                  {cf.source_quote && (
                    <div className="muted" style={{ fontSize: 11.5 }}>
                      {cf.source_quote}
                    </div>
                  )}
                  {!isViewingOldVersion && (
                    <div className="mobile-card-actions">
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm"
                        onClick={() => openEditCashflow(cf)}
                      >
                        编辑
                      </button>
                      {!isChild && cf.direction === 'expense' && (
                        <button
                          type="button"
                          className="btn btn-ghost btn-sm"
                          onClick={() => openNewCashflow(cf)}
                        >
                          + 其中项
                        </button>
                      )}
                      <button
                        type="button"
                        className="btn btn-danger-ghost btn-sm"
                        onClick={() => handleDeleteCashflow(cf.id)}
                      >
                        删除
                      </button>
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        </>
      )}
    </section>
  );
};
