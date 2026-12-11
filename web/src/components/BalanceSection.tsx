import React, { useEffect, useMemo, useState } from 'react';
import { api } from '../api/client';
import type { BalanceItem, YearDetailResponse } from '../types';
import {
  ASSET_CATEGORIES,
  buildCurrencyOptions,
  categoryLabel,
  categoryTagClass,
  formatDateShort,
  formatMoney,
  formatRateMicro,
  inputStringToMinor,
  isLiabilityCategory,
  minorToInputString,
  sourceTypeLabel,
  todayISO,
} from '../utils/format';
import { IconRefresh } from './Icons';
import { SortableTh } from './SortableTh';
import {
  compareNumber,
  compareText,
  minorToMajorNumber,
  nextSortState,
  type SortState,
} from '../utils/sort';

type BalanceSortKey = 'name' | 'platform' | 'category' | 'note' | 'date' | 'orig' | 'conv';

interface BalanceSectionProps {
  detail: YearDetailResponse;
  currentYear: number;
  isViewingOldVersion: boolean;
  selectedRowId: string | null;
  syncingFX: boolean;
  quickFXRequest: { currency: string; seq: number } | null;
  onSyncFX: (currencies?: string[]) => Promise<void>;
  onSelectRow: (id: string | null) => void;
  onDetailChange: (detail: YearDetailResponse) => void;
  onToast: (msg: string) => void;
}

export const BalanceSection: React.FC<BalanceSectionProps> = ({
  detail,
  currentYear,
  isViewingOldVersion,
  selectedRowId,
  syncingFX,
  quickFXRequest,
  onSyncFX,
  onSelectRow,
  onDetailChange,
  onToast,
}) => {
  const { version, summary } = detail;
  const balances = detail.balances || [];
  const fx_rates = detail.fx_rates || [];
  const year = version.year;
  const reportCurr = summary.report_currency || 'CNY';
  const isHistoricalYear = year < currentYear;

  // Add/Edit balance form state
  const [showBalForm, setShowBalForm] = useState(false);
  const [balEditId, setBalEditId] = useState<string | undefined>(undefined);
  const [balParentId, setBalParentId] = useState<string | null>(null);
  const [balAccountId, setBalAccountId] = useState<string | undefined>(undefined);
  const [balName, setBalName] = useState('');
  const [balPlatform, setBalPlatform] = useState('');
  const [balCategory, setBalCategory] = useState('cash');
  const [balMarket, setBalMarket] = useState('');
  const [balAmount, setBalAmount] = useState('');
  const [balCurr, setBalCurr] = useState(reportCurr);
  const [balDate, setBalDate] = useState(todayISO());
  const [balEst, setBalEst] = useState(false);
  const [balNote, setBalNote] = useState('');
  const [balQuote, setBalQuote] = useState('');

  // Quick inline note editing state
  const [editingNoteId, setEditingNoteId] = useState<string | null>(null);
  const [noteDraft, setNoteDraft] = useState('');
  const [savingNote, setSavingNote] = useState(false);

  // FX quick editor
  const [showFXForm, setShowFXForm] = useState(false);
  const [fxFrom, setFxFrom] = useState('USD');
  const [fxRate, setFxRate] = useState('');
  const [fxDate, setFxDate] = useState(todayISO());
  const [fxSource, setFxSource] = useState('手工录入');
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);
  const [sort, setSort] = useState<SortState<BalanceSortKey> | null>(null);

  const handleSort = (key: BalanceSortKey) => {
    setSort((prev) => nextSortState(prev, key));
  };

  const openQuickFX = (currency: string) => {
    setFxFrom(currency);
    const existing = fx_rates.find((r) => r.from_currency === currency);
    setFxRate(existing ? formatRateMicro(existing.rate_micro) : '');
    setFxDate(existing?.rate_date || (isHistoricalYear ? `${year}-12-31` : todayISO()));
    setFxSource(existing?.source || '手工录入');
    setShowFXForm(true);
  };

  useEffect(() => {
    if (quickFXRequest && !isViewingOldVersion) {
      openQuickFX(quickFXRequest.currency);
    }
  }, [quickFXRequest?.seq]);

  useEffect(() => {
    setEditingNoteId(null);
    setNoteDraft('');
  }, [year, version.id]);

  // Organize balances in parent -> children order, preserving parent-child grouping when sorted
  const orderedBalances = useMemo(() => {
    const parents = balances.filter((b) => !b.parent_item_id);
    const childrenByParent = new Map<string, BalanceItem[]>();
    for (const b of balances) {
      if (b.parent_item_id) {
        const arr = childrenByParent.get(b.parent_item_id) || [];
        arr.push(b);
        childrenByParent.set(b.parent_item_id, arr);
      }
    }

    const signedConvFor = (b: BalanceItem, children?: BalanceItem[]): number | null => {
      if (!b.missing_fx && b.converted_minor !== undefined) {
        return b.item_type === 'liability' ? -b.converted_minor : b.converted_minor;
      }
      if (children && children.length > 0) {
        let sum = 0;
        let hasAny = false;
        for (const ch of children) {
          if (!ch.missing_fx && ch.converted_minor !== undefined) {
            sum += ch.item_type === 'liability' ? -ch.converted_minor : ch.converted_minor;
            hasAny = true;
          }
        }
        return hasAny ? sum : null;
      }
      return null;
    };

    const compareItem = (
      a: BalanceItem,
      b: BalanceItem,
      aChildren?: BalanceItem[],
      bChildren?: BalanceItem[]
    ): number => {
      if (!sort) return 0;
      const { key, dir } = sort;
      switch (key) {
        case 'name':
          return compareText(a.display_name, b.display_name, dir);
        case 'platform':
          return compareText(
            [a.platform, a.market].filter(Boolean).join(' · '),
            [b.platform, b.market].filter(Boolean).join(' · '),
            dir
          );
        case 'category':
          return compareText(categoryLabel(a.category), categoryLabel(b.category), dir);
        case 'note':
          return compareText(a.note, b.note, dir);
        case 'date':
          return compareText(a.valuation_date, b.valuation_date, dir);
        case 'orig': {
          const sa = minorToMajorNumber(
            a.item_type === 'liability' ? -a.amount_minor : a.amount_minor,
            a.currency
          );
          const sb = minorToMajorNumber(
            b.item_type === 'liability' ? -b.amount_minor : b.amount_minor,
            b.currency
          );
          return compareNumber(sa, sb, dir);
        }
        case 'conv':
          return compareNumber(signedConvFor(a, aChildren), signedConvFor(b, bChildren), dir);
      }
    };

    const groups: { parent: BalanceItem; children: BalanceItem[]; isOrphanChild?: boolean }[] = [];
    const seen = new Set<string>();
    for (const p of parents) {
      const ch = [...(childrenByParent.get(p.id) || [])];
      if (sort && ch.length > 1) {
        ch.sort((a, b) => compareItem(a, b));
      }
      groups.push({ parent: p, children: ch });
      seen.add(p.id);
      for (const c of ch) seen.add(c.id);
    }
    // Defensive fallback: never silently hide an item if an unexpected orphan link exists
    for (const b of balances) {
      if (!seen.has(b.id)) {
        groups.push({ parent: b, children: [], isOrphanChild: Boolean(b.parent_item_id) });
      }
    }
    if (sort && groups.length > 1) {
      groups.sort((ga, gb) => compareItem(ga.parent, gb.parent, ga.children, gb.children));
    }

    const list: { item: BalanceItem; isChild: boolean; hasChildren: boolean }[] = [];
    for (const g of groups) {
      list.push({
        item: g.parent,
        isChild: Boolean(g.isOrphanChild),
        hasChildren: g.children.length > 0,
      });
      for (const c of g.children) {
        list.push({ item: c, isChild: true, hasChildren: false });
      }
    }
    return list;
  }, [balances, sort]);

  const hasForeignItems = useMemo(
    () =>
      balances.some((b) => b.currency !== reportCurr) ||
      (detail.cashflows || []).some((c) => c.currency !== reportCurr) ||
      (version.self_reported_savings_minor !== undefined &&
        Boolean(version.self_reported_savings_currency) &&
        version.self_reported_savings_currency !== reportCurr) ||
      fx_rates.length > 0,
    [balances, detail.cashflows, fx_rates, reportCurr, version.self_reported_savings_currency, version.self_reported_savings_minor]
  );

  const currencyChoices = useMemo(
    () =>
      buildCurrencyOptions(
        reportCurr,
        balCurr,
        fxFrom,
        ...(summary.missing_fx_currencies || []),
        ...balances.map((b) => b.currency),
        ...fx_rates.map((r) => r.from_currency)
      ),
    [reportCurr, balCurr, fxFrom, summary.missing_fx_currencies, balances, fx_rates]
  );

  const selectedBalance = balances.find((b) => b.id === selectedRowId) || null;

  const openNewBalance = (parent?: BalanceItem) => {
    setBalEditId(undefined);
    setBalParentId(parent ? parent.id : null);
    // Inherit parent's stable account_id so manual child splits match AI splits & keep YoY intact
    setBalAccountId(parent ? parent.account_id : undefined);
    setBalName('');
    setBalPlatform(parent ? parent.platform : '');
    setBalCategory(parent ? 'fund' : 'cash');
    setBalMarket(parent ? parent.market : '');
    setBalAmount('');
    setBalCurr(parent ? parent.currency : reportCurr);
    setBalDate(parent ? parent.valuation_date || todayISO() : isHistoricalYear ? `${year}-12-31` : todayISO());
    setBalEst(false);
    setBalNote('');
    setBalQuote('');
    setShowBalForm(true);
  };

  const openEditBalance = (b: BalanceItem) => {
    setBalEditId(b.id);
    setBalParentId(b.parent_item_id || null);
    setBalAccountId(b.account_id);
    setBalName(b.display_name);
    setBalPlatform(b.platform);
    setBalCategory(b.category === 'unclassified' ? 'cash' : b.category);
    setBalMarket(b.market);
    setBalAmount(minorToInputString(b.amount_minor, b.currency));
    setBalCurr(b.currency);
    setBalDate(b.valuation_date || todayISO());
    setBalEst(b.is_estimated);
    setBalNote(b.note || '');
    setBalQuote(b.source_quote || '');
    setShowBalForm(true);
  };

  const startInlineNoteEdit = (b: BalanceItem) => {
    if (isViewingOldVersion) return;
    setEditingNoteId(b.id);
    setNoteDraft(b.note || '');
  };

  const cancelInlineNoteEdit = () => {
    setEditingNoteId(null);
    setNoteDraft('');
  };

  const saveInlineNote = async (b: BalanceItem) => {
    if (savingNote) return;
    const trimmed = noteDraft.trim();
    const prev = (b.note || '').trim();
    if (trimmed === prev) {
      cancelInlineNoteEdit();
      return;
    }
    setSavingNote(true);
    try {
      const updated = await api.updateBalanceNote(year, b.id, trimmed);
      const forked = version.status === 'archived' && updated.version.status === 'draft';
      onDetailChange(updated);
      cancelInlineNoteEdit();
      onToast(
        (trimmed ? '已更新备注' : '已清空备注') +
          (forked ? '（已自动派生修订草稿，原归档版保留）' : '')
      );
    } catch (err) {
      onToast(err instanceof Error ? err.message : '保存备注失败');
    } finally {
      setSavingNote(false);
    }
  };

  const submitBalance = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!balName.trim() || !balAmount.trim()) return;
    const parsedMinor = inputStringToMinor(balAmount, balCurr);
    if (parsedMinor === null || parsedMinor < 0) {
      onToast('请输入有效的非负金额（负债请直接填正数本金）');
      return;
    }
    try {
      const updated = await api.upsertBalance(year, {
        id: balEditId,
        account_id: balAccountId,
        parent_item_id: balParentId,
        display_name: balName.trim(),
        platform: balPlatform.trim(),
        item_type: isLiabilityCategory(balCategory) ? 'liability' : 'asset',
        category: balCategory,
        market: balMarket.trim(),
        amount: balAmount.trim(),
        currency: balCurr,
        valuation_date: balDate || todayISO(),
        is_estimated: balEst,
        note: balNote.trim(),
        source_quote: balQuote.trim(),
        confirmed: true,
      });
      const forked = version.status === 'archived' && updated.version.status === 'draft';
      onDetailChange(updated);
      setShowBalForm(false);
      onToast(
        (balEditId ? '已更新余额记录' : '已添加余额记录') +
          (forked ? '（已自动派生修订草稿，原归档版保留）' : '')
      );
    } catch (err) {
      onToast(err instanceof Error ? err.message : '保存失败');
    }
  };

  const handleDeleteBalance = async (id: string) => {
    try {
      const updated = await api.deleteBalance(year, id);
      const forked = version.status === 'archived' && updated.version.status === 'draft';
      setConfirmDeleteId(null);
      if (selectedRowId === id) onSelectRow(null);
      onDetailChange(updated);
      onToast('已删除该条余额' + (forked ? '（已自动派生修订草稿，原归档版保留）' : ''));
    } catch (err) {
      onToast(err instanceof Error ? err.message : '删除失败');
    }
  };

  const handleDeleteFX = async (fromCurrency: string) => {
    try {
      const updated = await api.deleteFX(year, fromCurrency);
      const forked = version.status === 'archived' && updated.version.status === 'draft';
      onDetailChange(updated);
      onToast(
        `已移除 ${fromCurrency} → ${reportCurr} 汇率` +
          (forked ? '（已自动派生修订草稿，原归档版保留）' : '')
      );
    } catch (err) {
      onToast(err instanceof Error ? err.message : '删除汇率失败');
    }
  };

  const handleConfirmCarryOver = async (ids?: string[]) => {
    try {
      const updated = await api.confirmCarryOver(year, ids);
      onDetailChange(updated);
      onToast(ids && ids.length > 0 ? '已确认沿用该账户（保留原估值日期）' : '已确认沿用全部剩余上年账户');
    } catch (err) {
      onToast(err instanceof Error ? err.message : '沿用确认失败');
    }
  };

  const submitFX = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!fxRate.trim()) return;
    try {
      const updated = await api.upsertFX(year, {
        from_currency: fxFrom,
        to_currency: reportCurr,
        rate: fxRate.trim(),
        rate_date: fxDate || todayISO(),
        source: fxSource.trim() || '手工录入',
      });
      const forked = version.status === 'archived' && updated.version.status === 'draft';
      onDetailChange(updated);
      setShowFXForm(false);
      onToast(
        `已更新 ${fxFrom} → ${reportCurr} 汇率` +
          (forked ? '（已自动派生修订草稿，原归档版保留）' : '')
      );
    } catch (err) {
      onToast(err instanceof Error ? err.message : '保存汇率失败');
    }
  };

  const fxSyncLabel = isHistoricalYear ? `拉取 ${year} 年末汇率` : '同步实时汇率';
  const longTermDebt = summary.long_term_liabilities_minor ?? 0;
  const liquidNetWorth = summary.liquid_net_worth_minor ?? summary.net_worth_minor;
  const hasLongTermDebt = longTermDebt > 0;
  const legacyMortgageItems = useMemo(
    () =>
      balances.filter(
        (b) =>
          b.item_type === 'liability' &&
          b.category === 'debt' &&
          b.source_type !== 'derived_remainder' &&
          /房贷|按揭|住房贷|公积金贷/.test(b.display_name)
      ),
    [balances]
  );

  const handleMarkAsLongTermMortgage = async (b: BalanceItem) => {
    try {
      const updated = await api.upsertBalance(year, {
        id: b.id,
        account_id: b.account_id,
        parent_item_id: b.parent_item_id || null,
        display_name: b.display_name,
        platform: b.platform,
        item_type: 'liability',
        category: 'long_term_debt',
        market: b.market,
        amount: minorToInputString(b.amount_minor, b.currency),
        currency: b.currency,
        valuation_date: b.valuation_date || todayISO(),
        is_estimated: b.is_estimated,
        note: b.note || '',
        source_quote: b.source_quote || '',
        confirmed: Boolean(b.confirmed_at),
      });
      onDetailChange(updated);
      onToast(`已将「${b.display_name}」归类为长期房贷/按揭，顶部摘要将优先展示金融净值`);
    } catch (err) {
      onToast(err instanceof Error ? err.message : '更新分类失败');
    }
  };

  return (
    <section className="doc-section section-card">
      <div className="section-head">
        <div>
          <h2 className="section-title">资产与负债明细</h2>
        </div>
        <div style={{ display: 'flex', gap: 8, alignItems: 'center', flexWrap: 'wrap' }}>
          {!isViewingOldVersion && (
            <>
              {hasForeignItems && (
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => openQuickFX(summary.missing_fx_currencies?.[0] || 'USD')}
                >
                  设汇率
                </button>
              )}
              <button
                type="button"
                className="btn btn-primary btn-sm"
                onClick={() => openNewBalance()}
              >
                + 添加资产 / 负债
              </button>
            </>
          )}
        </div>
      </div>

      {/* Inline Add/Edit Balance Form */}
      {showBalForm && !isViewingOldVersion && (
        <form onSubmit={submitBalance} className="inspector-box" style={{ marginBottom: 14 }}>
          <div className="inspector-head">
            <strong>
              {balEditId
                ? '编辑余额记录'
                : balParentId
                  ? '添加子分项（自动防重复加总并继承账户归属）'
                  : '添加资产 / 负债'}
            </strong>
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              onClick={() => setShowBalForm(false)}
            >
              取消
            </button>
          </div>
          <div className="inspector-grid">
            <div className="field">
              <label>账户 / 项目名称 *</label>
              <input
                className="input"
                value={balName}
                onChange={(e) => setBalName(e.target.value)}
                placeholder="如：招行储蓄卡、支付宝基金"
                required
              />
            </div>
            <div className="field">
              <label>平台 / 机构</label>
              <input
                className="input"
                value={balPlatform}
                onChange={(e) => setBalPlatform(e.target.value)}
                placeholder="如：招商银行、支付宝、盈透"
              />
            </div>
            <div className="field">
              <label>类别</label>
              <select
                className="select"
                value={balCategory}
                onChange={(e) => setBalCategory(e.target.value)}
              >
                {ASSET_CATEGORIES.map((c) => (
                  <option key={c.value} value={c.value}>
                    {c.label}
                  </option>
                ))}
              </select>
            </div>
            <div className="field">
              <label>市场（可选）</label>
              <input
                className="input"
                value={balMarket}
                onChange={(e) => setBalMarket(e.target.value)}
                placeholder="如：中国大陆、美国、香港"
              />
            </div>
            <div className="field">
              <label>余额金额 *</label>
              <input
                className="input input-num"
                value={balAmount}
                onChange={(e) => setBalAmount(e.target.value)}
                placeholder="200000"
                required
              />
            </div>
            <div className="field">
              <label>币种</label>
              <select
                className="select"
                value={balCurr}
                onChange={(e) => setBalCurr(e.target.value)}
              >
                {currencyChoices.map((c) => (
                  <option key={c} value={c}>
                    {c}
                  </option>
                ))}
              </select>
            </div>
            <div className="field">
              <label>估值日期</label>
              <input
                type="date"
                className="input"
                value={balDate}
                onChange={(e) => setBalDate(e.target.value)}
              />
            </div>
            <div className="field">
              <label>备注（本人或 AI 可编辑）</label>
              <input
                className="input"
                value={balNote}
                onChange={(e) => setBalNote(e.target.value)}
                placeholder="如：利率 3.45%、应急备用金、到期日等"
              />
            </div>
            <div className="field">
              <label>来源说明</label>
              <input
                className="input"
                value={balQuote}
                onChange={(e) => setBalQuote(e.target.value)}
                placeholder="可选，记录数据出处或原话"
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
                checked={balEst}
                onChange={(e) => setBalEst(e.target.checked)}
              />
              标记为估算值（约数）
            </label>
            <button type="submit" className="btn btn-primary btn-sm">
              保存记录
            </button>
          </div>
        </form>
      )}

      {/* Inline FX Rate Form */}
      {showFXForm && !isViewingOldVersion && (
        <form onSubmit={submitFX} className="inspector-box" style={{ marginBottom: 14 }}>
          <div className="inspector-head">
            <strong>设置 {year} 年快照折算汇率</strong>
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              onClick={() => setShowFXForm(false)}
            >
              取消
            </button>
          </div>
          <div className="inspector-grid">
            <div className="field">
              <label>原币种</label>
              <select
                className="select"
                value={fxFrom}
                onChange={(e) => setFxFrom(e.target.value)}
              >
                {currencyChoices.filter((c) => c !== reportCurr).map((c) => (
                  <option key={c} value={c}>
                    {c}
                  </option>
                ))}
              </select>
            </div>
            <div className="field">
              <label>
                1 {fxFrom} = ? {reportCurr}
              </label>
              <input
                className="input input-num"
                value={fxRate}
                onChange={(e) => setFxRate(e.target.value)}
                placeholder="如 7.25"
                required
              />
            </div>
            <div className="field">
              <label>汇率日期</label>
              <input
                type="date"
                className="input"
                value={fxDate}
                onChange={(e) => setFxDate(e.target.value)}
              />
            </div>
            <div className="field">
              <label>来源说明</label>
              <input
                className="input"
                value={fxSource}
                onChange={(e) => setFxSource(e.target.value)}
                placeholder="央行中间价 / 手工录入"
              />
            </div>
          </div>
          <div style={{ display: 'flex', justifyContent: 'flex-end', marginTop: 12 }}>
            <button type="submit" className="btn btn-primary btn-sm">
              保存汇率
            </button>
          </div>
        </form>
      )}

      {/* Gentle suggestion for existing mortgage items still under short-term debt */}
      {!isViewingOldVersion && legacyMortgageItems.length > 0 && (
        <div
          style={{
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: 10,
            flexWrap: 'wrap',
            padding: '10px 18px',
            background: 'var(--bg-subtle)',
            borderBottom: '1px solid var(--line-hairline)',
            fontSize: 12.5,
          }}
        >
          <span className="secondary">
            检测到「{legacyMortgageItems.map((m) => m.display_name).join('、')}」目前归在普通负债中；改为「长期房贷/按揭」后，顶部将分开展示金融净值与长期房贷。
          </span>
          <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
            {legacyMortgageItems.map((m) => (
              <button
                key={m.id}
                type="button"
                className="btn btn-sm"
                onClick={() => handleMarkAsLongTermMortgage(m)}
              >
                将「{m.display_name}」归为长期房贷
              </button>
            ))}
          </div>
        </div>
      )}

      {/* Balance Table (Desktop) + Card List (Mobile) */}
      {orderedBalances.length === 0 ? (
        <div className="secondary" style={{ padding: '24px 18px' }}>
          还没有记录资产或负债。你可以点「Agent 决策团队」用自然语言讲述，或点击「+ 添加资产 / 负债」手工录入。
        </div>
      ) : (
        <>
          <div className="table-wrap desktop-only">
            <table className="ledger-table">
              <thead>
                <tr>
                  <SortableTh label="账户 / 项目" sortKey="name" sort={sort} onSort={handleSort} />
                  <SortableTh label="平台与市场" sortKey="platform" sort={sort} onSort={handleSort} />
                  <SortableTh label="类别与状态" sortKey="category" sort={sort} onSort={handleSort} />
                  <SortableTh label="备注" sortKey="note" sort={sort} onSort={handleSort} />
                  <SortableTh label="估值日" sortKey="date" sort={sort} onSort={handleSort} />
                  <SortableTh label="原币金额" sortKey="orig" sort={sort} onSort={handleSort} align="right" />
                  <SortableTh
                    label={`折算 (${reportCurr})`}
                    sortKey="conv"
                    sort={sort}
                    onSort={handleSort}
                    align="right"
                  />
                </tr>
              </thead>
              <tbody>
                {orderedBalances.map(({ item: b, isChild, hasChildren }) => {
                  const selected = selectedRowId === b.id;
                  const rowClass = [
                    selected ? 'row-selected' : '',
                    isChild ? 'row-child' : '',
                    !b.include_in_total ? 'row-excluded' : '',
                  ]
                    .filter(Boolean)
                    .join(' ');
                  const signedOrig = b.item_type === 'liability' ? -b.amount_minor : b.amount_minor;
                  const signedConv =
                    b.converted_minor !== undefined
                      ? b.item_type === 'liability'
                        ? -b.converted_minor
                        : b.converted_minor
                      : undefined;

                  return (
                    <tr
                      key={b.id}
                      className={rowClass}
                      onClick={() => onSelectRow(selected ? null : b.id)}
                    >
                      <td>
                        <div style={{ fontWeight: isChild ? 400 : 500 }}>
                          {selected && <span className="row-check">✓</span>}
                          {isChild && <span className="muted">↳ </span>}
                          {b.display_name}
                        </div>
                        {hasChildren && (
                          <div className="muted" style={{ fontSize: 11.5 }}>
                            所记总额（已按下方分项汇总，不重复计入）
                          </div>
                        )}
                      </td>
                      <td className="secondary">
                        {[b.platform, b.market].filter(Boolean).join(' · ') || '—'}
                      </td>
                      <td>
                        <div className="tag-row">
                          <span className={categoryTagClass(b.category)}>
                            {categoryLabel(b.category)}
                          </span>
                          {b.is_estimated && <span className="tag tag-warn">估算</span>}
                          {b.carried_from_year && (
                            <span className="tag tag-neutral">
                              沿用 {b.carried_from_year}
                              {!b.confirmed_at ? ' · 待确认' : ''}
                            </span>
                          )}
                          {b.source_type === 'derived_remainder' && (
                            <span className="tag tag-warn">待补充</span>
                          )}
                        </div>
                      </td>
                      <td className="balance-note-cell" onClick={(e) => e.stopPropagation()}>
                        {editingNoteId === b.id ? (
                          <div className="balance-note-inline">
                            <input
                              className="input balance-note-input"
                              value={noteDraft}
                              autoFocus
                              disabled={savingNote}
                              placeholder="输入备注（Enter 保存，Esc 取消）"
                              onChange={(e) => setNoteDraft(e.target.value)}
                              onKeyDown={(e) => {
                                if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
                                  e.preventDefault();
                                  saveInlineNote(b);
                                } else if (e.key === 'Escape') {
                                  e.preventDefault();
                                  cancelInlineNoteEdit();
                                }
                              }}
                              aria-label={`编辑 ${b.display_name} 的备注`}
                            />
                            <button
                              type="button"
                              className="btn btn-primary btn-sm"
                              style={{ padding: '3px 8px', fontSize: 11.5 }}
                              disabled={savingNote}
                              onClick={() => saveInlineNote(b)}
                            >
                              {savingNote ? '...' : '保存'}
                            </button>
                            <button
                              type="button"
                              className="btn btn-ghost btn-sm"
                              style={{ padding: '3px 6px', fontSize: 11.5 }}
                              disabled={savingNote}
                              onClick={cancelInlineNoteEdit}
                            >
                              取消
                            </button>
                          </div>
                        ) : isViewingOldVersion ? (
                          <span className={b.note ? 'balance-note-text' : 'muted'} title={b.note || undefined}>
                            {b.note || '—'}
                          </span>
                        ) : (
                          <button
                            type="button"
                            className={`balance-note-trigger ${b.note ? 'has-note' : ''}`}
                            onClick={() => startInlineNoteEdit(b)}
                            title={b.note ? `${b.note}（点击编辑备注）` : '点击添加备注'}
                          >
                            {b.note ? (
                              <span className="balance-note-text">{b.note}</span>
                            ) : (
                              <span className="balance-note-placeholder">+ 备注</span>
                            )}
                          </button>
                        )}
                      </td>
                      <td className="num-inline secondary">{b.valuation_date}</td>
                      <td className={`num ${signedOrig < 0 ? 'neg' : ''}`}>
                        {formatMoney(signedOrig, b.currency)} {b.currency}
                      </td>
                      <td className={`num ${signedConv !== undefined && signedConv < 0 ? 'neg' : ''}`}>
                        {!b.include_in_total ? (
                          <span className="muted">不重复计入</span>
                        ) : b.missing_fx ? (
                          <button
                            type="button"
                            className="btn btn-sm"
                            style={{ padding: '2px 8px' }}
                            onClick={(e) => {
                              e.stopPropagation();
                              openQuickFX(b.currency);
                            }}
                          >
                            缺 {b.currency} 汇率 · 补充
                          </button>
                        ) : (
                          formatMoney(signedConv, reportCurr)
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
              <tfoot>
                {hasLongTermDebt ? (
                  <>
                    <tr>
                      <td colSpan={6}>
                        金融净值（不含长期房贷）{summary.is_partial ? ' · 已知部分' : ''}
                      </td>
                      <td className={`num ${liquidNetWorth < 0 ? 'neg' : ''}`}>
                        {formatMoney(liquidNetWorth, reportCurr)}
                      </td>
                    </tr>
                    <tr className="tfoot-subrow">
                      <td colSpan={6} className="muted" style={{ fontWeight: 400, fontSize: 12 }}>
                        全口径净资产（扣除长期房贷 {formatMoney(longTermDebt, reportCurr)} {reportCurr}，未含房产估值仅供参考）
                      </td>
                      <td className="num muted" style={{ fontWeight: 500, fontSize: 12.5 }}>
                        {formatMoney(summary.net_worth_minor, reportCurr)}
                      </td>
                    </tr>
                  </>
                ) : (
                  <tr>
                    <td colSpan={6}>
                      净资产合计{summary.is_partial ? '（已知部分）' : ''}
                    </td>
                    <td className={`num ${summary.net_worth_minor < 0 ? 'neg' : ''}`}>
                      {formatMoney(summary.net_worth_minor, reportCurr)}
                    </td>
                  </tr>
                )}
              </tfoot>
            </table>
          </div>

          <div className="mobile-only mobile-card-list">
            {orderedBalances.map(({ item: b, isChild, hasChildren }) => {
              const selected = selectedRowId === b.id;
              const signedOrig = b.item_type === 'liability' ? -b.amount_minor : b.amount_minor;
              const signedConv =
                b.converted_minor !== undefined
                  ? b.item_type === 'liability'
                    ? -b.converted_minor
                    : b.converted_minor
                  : undefined;

              return (
                <div
                  key={b.id}
                  className={`mobile-ledger-card ${selected ? 'selected' : ''} ${isChild ? 'is-child' : ''} ${!b.include_in_total ? 'is-excluded' : ''}`}
                  onClick={() => onSelectRow(selected ? null : b.id)}
                >
                  <div className="mobile-ledger-top">
                    <div className="mobile-ledger-name">
                      {selected && <span className="row-check">✓</span>}
                      {isChild && <span className="muted">↳ </span>}
                      <span>{b.display_name}</span>
                    </div>
                    <div
                      className={`mobile-ledger-amount num-inline ${
                        signedConv !== undefined && signedConv < 0 ? 'neg' : ''
                      }`}
                    >
                      {!b.include_in_total ? (
                        <span className="muted" style={{ fontSize: 12, fontWeight: 400 }}>
                          不重复计入
                        </span>
                      ) : b.missing_fx ? (
                        <button
                          type="button"
                          className="btn btn-sm"
                          style={{ padding: '2px 8px', fontSize: 11.5 }}
                          onClick={(e) => {
                            e.stopPropagation();
                            openQuickFX(b.currency);
                          }}
                        >
                          补 {b.currency} 汇率
                        </button>
                      ) : (
                        <>
                          {formatMoney(signedConv, reportCurr)}{' '}
                          <span className="muted" style={{ fontSize: 11, fontWeight: 500 }}>
                            {reportCurr}
                          </span>
                        </>
                      )}
                    </div>
                  </div>
                  {hasChildren && (
                    <div className="muted" style={{ fontSize: 11.5 }}>
                      所记总额（已按下方分项汇总，不重复计入）
                    </div>
                  )}
                  <div className="tag-row">
                    <span className={categoryTagClass(b.category)}>
                      {categoryLabel(b.category)}
                    </span>
                    {b.is_estimated && <span className="tag tag-warn">估算</span>}
                    {b.carried_from_year && (
                      <span className="tag tag-neutral">
                        沿用 {b.carried_from_year}
                        {!b.confirmed_at ? ' · 待确认' : ''}
                      </span>
                    )}
                    {b.source_type === 'derived_remainder' && (
                      <span className="tag tag-warn">待补充</span>
                    )}
                  </div>
                  <div className="mobile-ledger-meta">
                    <span className="secondary">
                      {[b.platform, b.market, b.valuation_date].filter(Boolean).join(' · ')}
                    </span>
                    <span className={`num-inline ${signedOrig < 0 ? 'neg' : 'secondary'}`}>
                      {formatMoney(signedOrig, b.currency)} {b.currency}
                    </span>
                  </div>
                  {b.note && (
                    <div className="mobile-balance-note" title={b.note}>
                      备注：{b.note}
                    </div>
                  )}
                </div>
              );
            })}
            {hasLongTermDebt ? (
              <div className="mobile-ledger-total" style={{ flexDirection: 'column', alignItems: 'stretch', gap: 4 }}>
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                  <span>金融净值（不含长期房贷）{summary.is_partial ? ' · 已知部分' : ''}</span>
                  <strong className={`num-inline ${liquidNetWorth < 0 ? 'neg' : ''}`}>
                    {formatMoney(liquidNetWorth, reportCurr)} {reportCurr}
                  </strong>
                </div>
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 12 }} className="muted">
                  <span>全口径净资产（含长期房贷，未含房产估值）</span>
                  <span className="num-inline">
                    {formatMoney(summary.net_worth_minor, reportCurr)} {reportCurr}
                  </span>
                </div>
              </div>
            ) : (
              <div className="mobile-ledger-total">
                <span>净资产合计{summary.is_partial ? '（已知部分）' : ''}</span>
                <strong className={`num-inline ${summary.net_worth_minor < 0 ? 'neg' : ''}`}>
                  {formatMoney(summary.net_worth_minor, reportCurr)} {reportCurr}
                </strong>
              </div>
            )}
          </div>
        </>
      )}

      {/* Selected Row Provenance & Actions Inspector */}
      {selectedBalance && (
        <div className="inspector-box">
          <div className="inspector-head">
            <div>
              <strong>{selectedBalance.display_name}</strong>
              <span className="muted" style={{ marginLeft: 8, fontSize: 12 }}>
                来源：{sourceTypeLabel(selectedBalance.source_type)}
              </span>
            </div>
            <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
              {!isViewingOldVersion &&
                selectedBalance.carried_from_year &&
                !selectedBalance.confirmed_at && (
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    onClick={() => handleConfirmCarryOver([selectedBalance.id])}
                  >
                    确认沿用（保留原估值日）
                  </button>
                )}
              {!isViewingOldVersion &&
                !selectedBalance.parent_item_id &&
                selectedBalance.source_type !== 'derived_remainder' && (
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={() => openNewBalance(selectedBalance)}
                  >
                    拆分子项
                  </button>
                )}
              {!isViewingOldVersion && selectedBalance.source_type !== 'derived_remainder' && (
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => openEditBalance(selectedBalance)}
                >
                  编辑
                </button>
              )}
              {!isViewingOldVersion && selectedBalance.source_type !== 'derived_remainder' && (
                confirmDeleteId === selectedBalance.id ? (
                  <div style={{ display: 'inline-flex', gap: 4, alignItems: 'center' }}>
                    <button
                      type="button"
                      className="btn btn-danger-ghost btn-sm"
                      style={{ borderColor: 'var(--tag-debt-border)' }}
                      onClick={() => handleDeleteBalance(selectedBalance.id)}
                    >
                      确认删除{balances.some((c) => c.parent_item_id === selectedBalance.id) ? '（含子项）' : ''}
                    </button>
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm"
                      onClick={() => setConfirmDeleteId(null)}
                    >
                      取消
                    </button>
                  </div>
                ) : (
                  <button
                    type="button"
                    className="btn btn-danger-ghost btn-sm"
                    onClick={() => setConfirmDeleteId(selectedBalance.id)}
                  >
                    删除
                  </button>
                )
              )}
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => onSelectRow(null)}
              >
                关闭
              </button>
            </div>
          </div>
          <div style={{ fontSize: 12.5, display: 'flex', flexDirection: 'column', gap: 4 }}>
            <div>
              估值日期：<span className="num-inline">{selectedBalance.valuation_date}</span>
              {selectedBalance.confirmed_at && (
                <> · 本年确认于 {formatDateShort(selectedBalance.confirmed_at)}</>
              )}
            </div>
            {selectedBalance.fx_rate_micro && selectedBalance.currency !== reportCurr && (
              <div>
                折算汇率：1 {selectedBalance.currency} ={' '}
                <span className="num-inline">
                  {formatRateMicro(selectedBalance.fx_rate_micro)}
                </span>{' '}
                {reportCurr}
                {selectedBalance.fx_rate_date ? `（${selectedBalance.fx_rate_date}` : ''}
                {selectedBalance.fx_rate_source
                  ? ` · ${selectedBalance.fx_rate_source}）`
                  : selectedBalance.fx_rate_date
                    ? '）'
                    : ''}
              </div>
            )}
            <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
              <span>备注：{selectedBalance.note || <span className="muted">暂无</span>}</span>
              {!isViewingOldVersion && editingNoteId !== selectedBalance.id && (
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  style={{ padding: '2px 7px', fontSize: 11.5 }}
                  onClick={() => startInlineNoteEdit(selectedBalance)}
                >
                  {selectedBalance.note ? '编辑备注' : '+ 添加备注'}
                </button>
              )}
            </div>
            {editingNoteId === selectedBalance.id && !isViewingOldVersion && (
              <div className="balance-note-inline" style={{ marginTop: 4, maxWidth: 480 }}>
                <input
                  className="input balance-note-input"
                  value={noteDraft}
                  autoFocus
                  disabled={savingNote}
                  placeholder="输入备注（Enter 保存，Esc 取消）"
                  onChange={(e) => setNoteDraft(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
                      e.preventDefault();
                      saveInlineNote(selectedBalance);
                    } else if (e.key === 'Escape') {
                      e.preventDefault();
                      cancelInlineNoteEdit();
                    }
                  }}
                />
                <button
                  type="button"
                  className="btn btn-primary btn-sm"
                  disabled={savingNote}
                  onClick={() => saveInlineNote(selectedBalance)}
                >
                  {savingNote ? '保存中...' : '保存'}
                </button>
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  disabled={savingNote}
                  onClick={cancelInlineNoteEdit}
                >
                  取消
                </button>
              </div>
            )}
            {selectedBalance.source_quote && (
              <div className="quote-snippet" style={{ marginTop: 4 }}>
                {selectedBalance.source_quote}
              </div>
            )}
          </div>
        </div>
      )}

      {/* Active FX Rates Strip (only displayed when foreign items or snapshot FX rates exist) */}
      {hasForeignItems && (
        <div className="fx-strip">
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
            <span className="muted" style={{ fontSize: 12 }}>
              快照汇率：
            </span>
            {fx_rates.length > 0 ? (
              fx_rates.map((r) => (
                <span key={r.id} className="tag tag-neutral">
                  1 {r.from_currency} = {formatRateMicro(r.rate_micro)} {r.to_currency} (
                  {r.rate_date} · {r.source})
                  {!isViewingOldVersion && (
                    <>
                      <button
                        type="button"
                        style={{
                          border: 'none',
                          background: 'transparent',
                          cursor: 'pointer',
                          padding: '0 0 0 4px',
                          color: 'inherit',
                        }}
                        onClick={() => openQuickFX(r.from_currency)}
                        title="手工覆盖此汇率"
                      >
                        ✎
                      </button>
                      <button
                        type="button"
                        style={{
                          border: 'none',
                          background: 'transparent',
                          cursor: 'pointer',
                          padding: '0 0 0 4px',
                          color: 'inherit',
                          opacity: 0.75,
                        }}
                        onClick={() => handleDeleteFX(r.from_currency)}
                        title={`删除 ${r.from_currency} 汇率`}
                        aria-label={`删除 ${r.from_currency} 汇率`}
                      >
                        ×
                      </button>
                    </>
                  )}
                </span>
              ))
            ) : (
              <span className="muted" style={{ fontSize: 12 }}>
                尚未设定外币汇率
              </span>
            )}
          </div>
          {!isViewingOldVersion && version.status === 'draft' && (
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              disabled={syncingFX}
              onClick={() => onSyncFX()}
              title={
                isHistoricalYear
                  ? `按 ${year}-12-31 历史收盘汇率同步（Frankfurter/ECB）`
                  : '同步最新公共参考汇率'
              }
            >
              <IconRefresh size={12} className={syncingFX ? 'spin' : ''} />
              {syncingFX ? '同步中...' : fxSyncLabel}
            </button>
          )}
        </div>
      )}
    </section>
  );
};
