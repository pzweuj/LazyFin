import React, { useMemo, useState } from 'react';
import { api } from '../api/client';
import type { CashflowItem, YearDetailResponse } from '../types';
import {
  CASHFLOW_CATEGORIES,
  buildCurrencyOptions,
  categoryLabel,
  directionLabel,
  formatMoney,
  inputStringToMinor,
  minorToInputString,
} from '../utils/format';
import {
  compareNumber,
  compareText,
  minorToMajorNumber,
  nextSortState,
  type SortState,
} from '../utils/sort';
import { SortableTh } from './SortableTh';

type CashflowSortKey = 'name' | 'category' | 'months' | 'orig' | 'conv';

interface CashflowSectionProps {
  detail: YearDetailResponse;
  hasPriorYear: boolean;
  isViewingOldVersion: boolean;
  onDetailChange: (detail: YearDetailResponse) => void;
  onToast: (msg: string) => void;
}

export const CashflowSection: React.FC<CashflowSectionProps> = ({
  detail,
  hasPriorYear,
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
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);
  const [copyingPrior, setCopyingPrior] = useState(false);
  const [sort, setSort] = useState<SortState<CashflowSortKey> | null>(null);

  const handleSort = (key: CashflowSortKey) => {
    setSort((prev) => nextSortState(prev, key));
  };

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

    const compareCF = (a: CashflowItem, b: CashflowItem): number => {
      if (!sort) return 0;
      const { key, dir } = sort;
      const signA = a.direction === 'expense' ? -1 : 1;
      const signB = b.direction === 'expense' ? -1 : 1;
      switch (key) {
        case 'name':
          return compareText(a.name, b.name, dir);
        case 'category':
          return compareText(
            `${directionLabel(a.direction)} · ${categoryLabel(a.category)}`,
            `${directionLabel(b.direction)} · ${categoryLabel(b.category)}`,
            dir
          );
        case 'months':
          return compareNumber(a.months_covered ?? 12, b.months_covered ?? 12, dir);
        case 'orig':
          return compareNumber(
            minorToMajorNumber(a.amount_minor * signA, a.currency),
            minorToMajorNumber(b.amount_minor * signB, b.currency),
            dir
          );
        case 'conv': {
          const ca = !a.missing_fx && a.converted_minor !== undefined ? a.converted_minor * signA : null;
          const cb = !b.missing_fx && b.converted_minor !== undefined ? b.converted_minor * signB : null;
          return compareNumber(ca, cb, dir);
        }
      }
    };

    const groups: { parent: CashflowItem; children: CashflowItem[]; isOrphanChild?: boolean }[] = [];
    const seen = new Set<string>();
    for (const p of parents) {
      const ch = [...(byParent.get(p.id) || [])];
      if (sort && ch.length > 1) {
        ch.sort(compareCF);
      }
      groups.push({ parent: p, children: ch });
      seen.add(p.id);
      for (const c of ch) seen.add(c.id);
    }
    for (const c of cashflows) {
      if (!seen.has(c.id)) {
        groups.push({ parent: c, children: [], isOrphanChild: Boolean(c.parent_item_id) });
      }
    }
    if (sort && groups.length > 1) {
      groups.sort((ga, gb) => compareCF(ga.parent, gb.parent));
    }

    const list: { item: CashflowItem; isChild: boolean }[] = [];
    for (const g of groups) {
      list.push({ item: g.parent, isChild: Boolean(g.isOrphanChild) });
      for (const ch of g.children) {
        list.push({ item: ch, isChild: true });
      }
    }
    return list;
  }, [cashflows, sort]);

  const currencyChoices = useMemo(
    () => buildCurrencyOptions(reportCurr, cfCurr, ...cashflows.map((c) => c.currency)),
    [reportCurr, cfCurr, cashflows]
  );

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
    if (cfMode === 'annual') {
      const m = inputStringToMinor(cfAmount, cfCurr);
      if (m === null || m < 0) {
        onToast('请输入有效的非负全年金额');
        return;
      }
    } else {
      const mm = inputStringToMinor(cfMonthly, cfCurr);
      const mc = Number(cfMonths);
      if (mm === null || mm < 0 || !Number.isInteger(mc) || mc < 1 || mc > 24) {
        onToast('请输入有效的非负月度金额与覆盖月数（1–24）');
        return;
      }
    }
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
      setConfirmDeleteId(null);
      onDetailChange(updated);
      onToast('已删除收支记录' + (forked ? '（已自动派生修订草稿，原归档版保留）' : ''));
    } catch (err) {
      onToast(err instanceof Error ? err.message : '删除失败');
    }
  };

  const handleCopyPriorCashflows = async () => {
    setCopyingPrior(true);
    try {
      const res = await api.copyPriorCashflows(year);
      onDetailChange(res.detail);
      if (res.copied > 0) {
        onToast(`已参考上年带入 ${res.copied} 项固定收支（已标估算，请按今年实际微调）`);
      } else {
        onToast('上年没有可带入的新固定收支项目');
      }
    } catch (err) {
      onToast(err instanceof Error ? err.message : '带入上年固定收支失败');
    } finally {
      setCopyingPrior(false);
    }
  };

  return (
    <section className="doc-section section-card">
      <div className="section-head">
        <div>
          <h2 className="section-title">全年现金收支</h2>
        </div>
        {!isViewingOldVersion && (
          <div style={{ display: 'flex', gap: 8, alignItems: 'center', flexWrap: 'wrap' }}>
            {hasPriorYear && cashflows.length === 0 && (
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                disabled={copyingPrior}
                onClick={handleCopyPriorCashflows}
                title="参考上年固定收支结构带入（自动排除一次性旅行消费，带入后标记为估算供微调）"
              >
                {copyingPrior ? '带入中...' : '参考上年固定收支'}
              </button>
            )}
            <button type="button" className="btn btn-sm" onClick={() => openNewCashflow()}>
              + 添加收支 / 调配
            </button>
          </div>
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
                {currencyChoices.map((c) => (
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
                  <SortableTh label="项目" sortKey="name" sort={sort} onSort={handleSort} />
                  <SortableTh label="类型与口径" sortKey="category" sort={sort} onSort={handleSort} />
                  <SortableTh label="覆盖月数" sortKey="months" sort={sort} onSort={handleSort} />
                  <SortableTh label="原币金额" sortKey="orig" sort={sort} onSort={handleSort} align="right" />
                  <SortableTh
                    label={`折算 (${reportCurr})`}
                    sortKey="conv"
                    sort={sort}
                    onSort={handleSort}
                    align="right"
                  />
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
                          {confirmDeleteId === cf.id ? (
                            <>
                              <button
                                type="button"
                                className="btn btn-danger-ghost btn-sm"
                                style={{ borderColor: 'var(--tag-debt-border)' }}
                                onClick={() => handleDeleteCashflow(cf.id)}
                              >
                                确认
                              </button>
                              <button
                                type="button"
                                className="btn btn-ghost btn-sm"
                                onClick={() => setConfirmDeleteId(null)}
                              >
                                取消
                              </button>
                            </>
                          ) : (
                            <button
                              type="button"
                              className="btn btn-danger-ghost btn-sm"
                              onClick={() => setConfirmDeleteId(cf.id)}
                            >
                              删
                            </button>
                          )}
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
                      {confirmDeleteId === cf.id ? (
                        <>
                          <button
                            type="button"
                            className="btn btn-danger-ghost btn-sm"
                            style={{ borderColor: 'var(--tag-debt-border)' }}
                            onClick={() => handleDeleteCashflow(cf.id)}
                          >
                            确认删除
                          </button>
                          <button
                            type="button"
                            className="btn btn-ghost btn-sm"
                            onClick={() => setConfirmDeleteId(null)}
                          >
                            取消
                          </button>
                        </>
                      ) : (
                        <button
                          type="button"
                          className="btn btn-danger-ghost btn-sm"
                          onClick={() => setConfirmDeleteId(cf.id)}
                        >
                          删除
                        </button>
                      )}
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
