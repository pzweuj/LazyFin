import React, { useEffect, useMemo, useRef, useState } from 'react';
import { api } from '../api/client';
import type { PlanCalculation, PlanScenario } from '../types';
import {
  formatDateShort,
  formatMoney,
  inputStringToMinor,
  makeIdempotencyKey,
  minorToInputString,
} from '../utils/format';
import { compareNumber, compareText, nextSortState, type SortState } from '../utils/sort';

import { PlanScenarioBarChart } from './Charts';
import { SortableTh } from './SortableTh';

type PlanSortKey = 'name' | 'invest' | 'repay' | 'ending' | 'notes';

interface PlanPageProps {
  baseYear: number;
  refreshKey?: string;
  onToast: (msg: string) => void;
}

export const PlanPage: React.FC<PlanPageProps> = ({ baseYear, refreshKey, onToast }) => {
  const [calc, setCalc] = useState<PlanCalculation | null>(null);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [isDirty, setIsDirty] = useState(false);
  const isDirtyRef = useRef(false);
  const prevBaseYearRef = useRef<number>(baseYear);

  // Input cadence toggle: monthly (default, matches monthly living & mortgage budgeting) vs annual
  const [inputMode, setInputMode] = useState<'monthly' | 'annual'>('monthly');

  // Local editable assumption strings (canonical annual + synced monthly for recurring cashflow items)
  const [openingCash, setOpeningCash] = useState('');
  const [openingOverridden, setOpeningOverridden] = useState(false);
  const [expectedIncome, setExpectedIncome] = useState('');
  const [livingExpense, setLivingExpense] = useState('');
  const [regularDebt, setRegularDebt] = useState('0');
  const [monthlyIncome, setMonthlyIncome] = useState('');
  const [monthlyLiving, setMonthlyLiving] = useState('');
  const [monthlyDebt, setMonthlyDebt] = useState('0');
  const [oneOffExpense, setOneOffExpense] = useState('0');
  const [stressDrop, setStressDrop] = useState('0');
  const [scenarios, setScenarios] = useState<PlanScenario[]>([]);
  // Keep raw input strings per scenario row so typing decimals ("12.5") or clearing to empty never jumps
  const [scenarioDrafts, setScenarioDrafts] = useState<
    Record<string, { invest: string; repay: string }>
  >({});
  const [selectedId, setSelectedId] = useState<string>('');
  const [decisionReason, setDecisionReason] = useState('');
  const [scenarioSort, setScenarioSort] = useState<SortState<PlanSortKey> | null>(null);
  const [scenarioOrderIds, setScenarioOrderIds] = useState<string[] | null>(null);

  const hydrateFromCalc = (data: PlanCalculation) => {
    const p = data.plan;
    const c = p.report_currency || 'CNY';
    setCalc(data);
    setOpeningCash(minorToInputString(p.opening_cash_minor, c));
    setOpeningOverridden(p.opening_cash_overridden);
    setExpectedIncome(minorToInputString(p.expected_income_minor, c));
    setLivingExpense(minorToInputString(p.living_and_insurance_minor, c));
    setRegularDebt(minorToInputString(p.regular_debt_service_minor, c) || '0');
    setMonthlyIncome(
      p.expected_income_minor !== undefined
        ? minorToInputString(Math.round(p.expected_income_minor / 12), c)
        : ''
    );
    setMonthlyLiving(
      p.living_and_insurance_minor !== undefined
        ? minorToInputString(Math.round(p.living_and_insurance_minor / 12), c)
        : ''
    );
    setMonthlyDebt(
      minorToInputString(Math.round((p.regular_debt_service_minor || 0) / 12), c) || '0'
    );
    setOneOffExpense(minorToInputString(p.one_off_expense_minor, c) || '0');
    setStressDrop(minorToInputString(p.income_stress_drop_minor, c) || '0');
    const scList = p.scenarios || [];
    setScenarios(scList);
    const nextDrafts: Record<string, { invest: string; repay: string }> = {};
    for (const sc of scList) {
      nextDrafts[sc.id] = {
        invest: minorToInputString(sc.new_investment_minor, c),
        repay: minorToInputString(sc.extra_debt_repay_minor, c),
      };
    }
    setScenarioDrafts(nextDrafts);
    setSelectedId(p.selected_scenario_id || scList[0]?.id || '');
    setDecisionReason(p.decision_reason || '');
    setScenarioSort(null);
    setScenarioOrderIds(null);
    setIsDirty(false);
    isDirtyRef.current = false;
  };

  const markDirty = () => {
    setIsDirty(true);
    isDirtyRef.current = true;
  };

  useEffect(() => {
    let mounted = true;
    const yearChanged = prevBaseYearRef.current !== baseYear;
    prevBaseYearRef.current = baseYear;
    if (yearChanged) {
      setLoading(true);
    }
    api
      .getPlan(baseYear)
      .then((res) => {
        if (!mounted) return;
        if (yearChanged || !isDirtyRef.current) {
          hydrateFromCalc(res);
        } else {
          // Keep user's unsaved form edits intact while refreshing base year metadata (e.g. confirmed cash/liabilities)
          setCalc(res);
        }
      })
      .catch((err) => {
        if (mounted) onToast(err instanceof Error ? err.message : '加载明年计划失败');
      })
      .finally(() => {
        if (mounted) setLoading(false);
      });
    return () => {
      mounted = false;
    };
  }, [baseYear, refreshKey]);

  useEffect(() => {
    if (!isDirty) return;
    const onBeforeUnload = (e: BeforeUnloadEvent) => {
      e.preventDefault();
      e.returnValue = '';
    };
    window.addEventListener('beforeunload', onBeforeUnload);
    return () => window.removeEventListener('beforeunload', onBeforeUnload);
  }, [isDirty]);

  const displayedScenarios = useMemo(() => {
    if (!scenarioOrderIds) return scenarios;
    const byId = new Map(scenarios.map((s) => [s.id, s]));
    const ordered: PlanScenario[] = [];
    const seen = new Set<string>();
    for (const id of scenarioOrderIds) {
      const sc = byId.get(id);
      if (sc) {
        ordered.push(sc);
        seen.add(id);
      }
    }
    for (const sc of scenarios) {
      if (!seen.has(sc.id)) ordered.push(sc);
    }
    return ordered;
  }, [scenarios, scenarioOrderIds]);

  if (loading || !calc) {
    return <div className="muted">正在载入 {baseYear + 1} 年计划……</div>;
  }

  const curr = calc.plan.report_currency || 'CNY';

  // Live deterministic calculation matching Go review.ComputePlan formula
  const openMinor = inputStringToMinor(openingCash, curr) ?? 0;
  const incMinor = inputStringToMinor(expectedIncome, curr);
  const livMinor = inputStringToMinor(livingExpense, curr);
  const debtMinor = inputStringToMinor(regularDebt, curr) ?? 0;
  const oneOffMinor = inputStringToMinor(oneOffExpense, curr) ?? 0;
  const stressMinor = inputStringToMinor(stressDrop, curr) ?? 0;

  const missingFields: string[] = [];
  if (incMinor === null) missingFields.push('预计到手收入');
  if (livMinor === null) missingFields.push('生活费及保费等现金支出');
  const ready = missingFields.length === 0;

  const effectiveIncome = ready ? incMinor! - stressMinor : null;
  const annualCoreOutflow = ready ? livMinor! + debtMinor : null;
  const preAllocCash = ready
    ? openMinor + effectiveIncome! - livMinor! - debtMinor - oneOffMinor
    : null;
  const stressExceedsIncome = ready && incMinor !== null && stressMinor > incMinor;

  // Monthly cashflow breakdown (core lens for next-year planning with mortgage & living expenses)
  const monthlyEffIncMinor = effectiveIncome !== null ? Math.round(effectiveIncome / 12) : null;
  const monthlyLivMinor = livMinor !== null ? Math.round(livMinor / 12) : null;
  const monthlyDebtMinor = Math.round(debtMinor / 12);
  const monthlyCoreOutflowMinor =
    monthlyLivMinor !== null ? monthlyLivMinor + monthlyDebtMinor : null;
  const monthlySurplusMinor =
    monthlyEffIncMinor !== null && monthlyCoreOutflowMinor !== null
      ? monthlyEffIncMinor - monthlyCoreOutflowMinor
      : null;
  const debtServiceRatioPct =
    effectiveIncome !== null && effectiveIncome > 0
      ? (debtMinor / effectiveIncome) * 100
      : null;
  const openingRunwayMonths =
    annualCoreOutflow !== null && annualCoreOutflow > 0
      ? Math.max(0, (openMinor / annualCoreOutflow) * 12)
      : null;

  const computeEnding = (sc: PlanScenario, includeStress = true) => {
    if (!ready || preAllocCash === null) return null;
    const scOneOff = sc.one_off_override_minor ?? oneOffMinor;
    const inc = includeStress ? effectiveIncome! : incMinor!;
    return (
      openMinor +
      inc -
      livMinor! -
      debtMinor -
      scOneOff -
      sc.new_investment_minor -
      sc.extra_debt_repay_minor
    );
  };

  const computeRunwayMonths = (ending: number | null): number | null => {
    if (ending === null || annualCoreOutflow === null || annualCoreOutflow <= 0) return null;
    if (ending <= 0) return 0;
    return (ending / annualCoreOutflow) * 12;
  };

  const handleSave = async (markSaved: boolean) => {
    if (
      (incMinor !== null && incMinor < 0) ||
      (livMinor !== null && livMinor < 0) ||
      debtMinor < 0 ||
      oneOffMinor < 0 ||
      stressMinor < 0
    ) {
      onToast('收入、支出与压力减收假设不能为负数');
      return;
    }
    if (scenarios.some((s) => s.new_investment_minor < 0 || s.extra_debt_repay_minor < 0)) {
      onToast('各方案的新增投资与额外还本不能为负数');
      return;
    }
    setSaving(true);
    try {
      const updated = await api.updatePlan(baseYear, {
        opening_cash_minor: openMinor,
        opening_cash_overridden: openingOverridden,
        expected_income_minor: incMinor ?? undefined,
        clear_expected_income: incMinor === null,
        living_and_insurance_minor: livMinor ?? undefined,
        clear_living_expense: livMinor === null,
        regular_debt_service_minor: debtMinor,
        one_off_expense_minor: oneOffMinor,
        income_stress_drop_minor: stressMinor,
        selected_scenario_id: selectedId || undefined,
        clear_selected_scenario: !selectedId,
        decision_reason: decisionReason,
        mark_saved: markSaved,
        scenarios,
      });
      hydrateFromCalc(updated);
      onToast(markSaved ? `已保存 ${baseYear + 1} 年计划与选择理由` : '假设与方案已更新');
    } catch (err) {
      onToast(err instanceof Error ? err.message : '保存计划失败');
    } finally {
      setSaving(false);
    }
  };

  const handleSyncOpeningCash = async () => {
    try {
      const updated = await api.updatePlan(baseYear, {
        sync_opening_cash_from_base: true,
      });
      // Only sync opening cash & base metadata without discarding unsaved user edits in other fields
      const c = updated.plan.report_currency || 'CNY';
      setCalc(updated);
      setOpeningCash(minorToInputString(updated.plan.opening_cash_minor, c));
      setOpeningOverridden(false);
      onToast('已同步本年度最新确认现金余额（其他未保存编辑已保留）');
    } catch (err) {
      onToast(err instanceof Error ? err.message : '同步失败');
    }
  };

  const updateScenario = (id: string, patch: Partial<PlanScenario>) => {
    markDirty();
    setScenarios((prev) => prev.map((s) => (s.id === id ? { ...s, ...patch } : s)));
  };

  const addScenario = () => {
    const newId = makeIdempotencyKey();
    const newSc: PlanScenario = {
      id: newId,
      plan_id: calc.plan.id,
      preset_key: 'custom',
      name: '自定义方案',
      new_investment_minor: 0,
      extra_debt_repay_minor: 0,
      notes: '',
      sort_order: scenarios.length,
    };
    markDirty();
    setScenarios((prev) => [...prev, newSc]);
    setScenarioDrafts((prev) => ({ ...prev, [newId]: { invest: '0', repay: '0' } }));
  };

  const removeScenario = (id: string) => {
    if (scenarios.length <= 1) return;
    markDirty();
    setScenarios((prev) => prev.filter((s) => s.id !== id));
    setScenarioOrderIds((prev) => (prev ? prev.filter((x) => x !== id) : null));
    if (selectedId === id) {
      setSelectedId('');
    }
  };

  const handleSortScenarios = (key: PlanSortKey) => {
    const next = nextSortState(scenarioSort, key);
    const sorted = [...scenarios].sort((a, b) => {
      switch (next.key) {
        case 'name':
          return compareText(a.name, b.name, next.dir);
        case 'invest':
          return compareNumber(a.new_investment_minor, b.new_investment_minor, next.dir);
        case 'repay':
          return compareNumber(a.extra_debt_repay_minor, b.extra_debt_repay_minor, next.dir);
        case 'ending':
          return compareNumber(computeEnding(a, true), computeEnding(b, true), next.dir);
        case 'notes':
          return compareText(a.notes, b.notes, next.dir);
      }
    });
    setScenarioSort(next);
    setScenarioOrderIds(sorted.map((s) => s.id));
  };

  return (
    <div>
      <header className="doc-header">
        <div>
          <div className="doc-title-row">
            <h1 className="doc-title">{calc.plan.target_year} 明年计划</h1>
            <span className="tag tag-neutral">
              锚定 {calc.plan.base_year} 年快照 ·{' '}
              {calc.base_version_label ||
                (calc.base_year_status === 'archived' ? `v${calc.base_version_no}` : '草稿')}
            </span>
            {calc.plan.saved_at && (
              <span className="tag tag-cash">
                已保存 · {formatDateShort(calc.plan.saved_at)}
              </span>
            )}
            {isDirty && <span className="tag tag-warn">有未保存修改</span>}
          </div>
          <p className="doc-subtitle">
            所有收入、支出与投资均为独立可编辑假设；未来投资回报与汇率变动不自动计为已实现收益。
          </p>
        </div>
        <div className="header-actions">
          <button
            type="button"
            className="btn"
            disabled={saving}
            onClick={() => handleSave(false)}
          >
            暂存草稿
          </button>
          <button
            type="button"
            className="btn btn-primary"
            disabled={saving}
            onClick={() => handleSave(true)}
          >
            {saving ? '保存中...' : '保存明年计划'}
          </button>
        </div>
      </header>

      {calc.plan.agent_preference_note && (
        <div className="notice-strip">
          <div className="notice-text">
            <strong>复盘中提到的偏好：</strong>
            {calc.plan.agent_preference_note}
          </div>
        </div>
      )}

      {/* Assumptions Section */}
      <section className="section-card">
        <div className="section-head">
          <div style={{ display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}>
            <h2 className="section-title">预算假设（单位：{curr}）</h2>
            <div className="pill-group" role="group" aria-label="录入周期">
              <button
                type="button"
                className={`pill-btn ${inputMode === 'monthly' ? 'active' : ''}`}
                style={{ padding: '2px 10px', fontSize: 12 }}
                onClick={() => setInputMode('monthly')}
              >
                按月估算
              </button>
              <button
                type="button"
                className={`pill-btn ${inputMode === 'annual' ? 'active' : ''}`}
                style={{ padding: '2px 10px', fontSize: 12 }}
                onClick={() => setInputMode('annual')}
              >
                按年估算
              </button>
            </div>
          </div>
          <span className="section-meta">
            {baseYear} 年已确认现金：{formatMoney(calc.base_confirmed_cash_minor, curr)} {curr}
            {openingOverridden && (
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                style={{ marginLeft: 8 }}
                onClick={handleSyncOpeningCash}
              >
                恢复同步最新现金
              </button>
            )}
          </span>
        </div>

        <div className="plan-grid">
          <div className="field">
            <label>期初可动用现金 ({curr})</label>
            <input
              className="input input-num"
              value={openingCash}
              onChange={(e) => {
                setOpeningCash(e.target.value);
                setOpeningOverridden(true);
                markDirty();
              }}
              placeholder="0"
            />
            <span className="field-hint">当前手头可随时动用的现金余额</span>
          </div>

          <div className="field">
            <label>
              {inputMode === 'monthly'
                ? `预计月均到手收入 (${curr}/月) *`
                : `预计全年到手收入 (${curr}/年) *`}
            </label>
            <input
              className="input input-num"
              value={inputMode === 'monthly' ? monthlyIncome : expectedIncome}
              onChange={(e) => {
                const raw = e.target.value;
                if (inputMode === 'monthly') {
                  setMonthlyIncome(raw);
                  const m = inputStringToMinor(raw, curr);
                  setExpectedIncome(m !== null ? minorToInputString(m * 12, curr) : '');
                } else {
                  setExpectedIncome(raw);
                  const a = inputStringToMinor(raw, curr);
                  setMonthlyIncome(a !== null ? minorToInputString(Math.round(a / 12), curr) : '');
                }
                markDirty();
              }}
              placeholder={inputMode === 'monthly' ? '如 25000' : '如 300000'}
            />
            <span className="field-hint">
              {incMinor !== null
                ? inputMode === 'monthly'
                  ? `折合全年 ${formatMoney(incMinor, curr)} ${curr}`
                  : `≈ 月均 ${formatMoney(Math.round(incMinor / 12), curr)} ${curr}/月`
                : '含工资、奖金摊平或稳定副业收入'}
            </span>
          </div>

          <div className="field">
            <label>
              {inputMode === 'monthly'
                ? `每月生活与保费支出 (${curr}/月) *`
                : `全年生活与保费支出 (${curr}/年) *`}
            </label>
            <input
              className="input input-num"
              value={inputMode === 'monthly' ? monthlyLiving : livingExpense}
              onChange={(e) => {
                const raw = e.target.value;
                if (inputMode === 'monthly') {
                  setMonthlyLiving(raw);
                  const m = inputStringToMinor(raw, curr);
                  setLivingExpense(m !== null ? minorToInputString(m * 12, curr) : '');
                } else {
                  setLivingExpense(raw);
                  const a = inputStringToMinor(raw, curr);
                  setMonthlyLiving(a !== null ? minorToInputString(Math.round(a / 12), curr) : '');
                }
                markDirty();
              }}
              placeholder={inputMode === 'monthly' ? '如 8000' : '如 96000'}
            />
            <span className="field-hint">
              {livMinor !== null
                ? inputMode === 'monthly'
                  ? `折合全年 ${formatMoney(livMinor, curr)} ${curr}`
                  : `≈ 月均 ${formatMoney(Math.round(livMinor / 12), curr)} ${curr}/月`
                : '日常衣食住行、固定保费等不含房贷的刚性开支'}
            </span>
          </div>

          <div className="field">
            <label>
              {inputMode === 'monthly'
                ? `每月房贷 / 常规月供 (${curr}/月)`
                : `全年常规还贷（含本息）(${curr}/年)`}
            </label>
            <input
              className="input input-num"
              value={inputMode === 'monthly' ? monthlyDebt : regularDebt}
              onChange={(e) => {
                const raw = e.target.value;
                if (inputMode === 'monthly') {
                  setMonthlyDebt(raw);
                  const m = inputStringToMinor(raw, curr);
                  setRegularDebt(m !== null ? minorToInputString(m * 12, curr) : '0');
                } else {
                  setRegularDebt(raw);
                  const a = inputStringToMinor(raw, curr);
                  setMonthlyDebt(a !== null ? minorToInputString(Math.round(a / 12), curr) : '0');
                }
                markDirty();
              }}
              placeholder="0"
            />
            <span className="field-hint">
              {debtMinor > 0
                ? inputMode === 'monthly'
                  ? `折合全年 ${formatMoney(debtMinor, curr)} ${curr}`
                  : `≈ 月供 ${formatMoney(Math.round(debtMinor / 12), curr)} ${curr}/月`
                : '房贷月供、车贷月供等每月固定还款额'}
            </span>
          </div>

          <div className="field">
            <label>全年一次性计划支出 ({curr})</label>
            <input
              className="input input-num"
              value={oneOffExpense}
              onChange={(e) => {
                setOneOffExpense(e.target.value);
                markDirty();
              }}
              placeholder="如旅行、装修、换车"
            />
            <span className="field-hint">非每月发生的年度大额计划支出</span>
          </div>

          <div className="field">
            <label>压力假设：全年收入减少 ({curr})</label>
            <input
              className="input input-num"
              value={stressDrop}
              onChange={(e) => {
                setStressDrop(e.target.value);
                markDirty();
              }}
              placeholder="0（按同公式重算）"
            />
            <span className="field-hint">
              {stressMinor > 0
                ? `相当于月均少收 ${formatMoney(Math.round(stressMinor / 12), curr)} ${curr}/月`
                : '模拟年终奖取消或降薪后的现金流韧性'}
            </span>
          </div>
        </div>

        <div
          style={{
            display: 'flex',
            justifyContent: 'space-between',
            alignItems: 'center',
            flexWrap: 'wrap',
            gap: 12,
            padding: '12px 18px',
            borderTop: '1px solid var(--line-hairline)',
            background: 'var(--bg-subtle)',
          }}
        >
          <div className="muted" style={{ fontSize: 12 }}>
            预计期末现金 = 期初现金 + (全年收入 − 压力减收) − 生活及保费 − 常规还贷 − 一次性支出 − 新增投资 − 额外还本
          </div>
          {ready && preAllocCash !== null && (
            <div style={{ fontSize: 13.5 }}>
              调配前预计可用现金：
              <strong className={`num-inline ${preAllocCash < 0 ? 'neg' : 'pos'}`}>
                {formatMoney(preAllocCash, curr)} {curr}
              </strong>
            </div>
          )}
        </div>
      </section>

      {/* Monthly Cashflow Health Strip (directly connects monthly mortgage & living outflow to planning decisions) */}
      {ready && monthlyCoreOutflowMinor !== null && monthlySurplusMinor !== null && (
        <section className="monthly-health-grid" aria-label="未来一年月度现金流体检">
          <div className="monthly-health-card">
            <div className="muted" style={{ fontSize: 12 }}>
              每月刚性支出（生活 + 月供）
            </div>
            <div className="num-inline" style={{ fontSize: 20, fontWeight: 700, marginTop: 4 }}>
              {formatMoney(monthlyCoreOutflowMinor, curr)}{' '}
              <span className="muted" style={{ fontSize: 12, fontWeight: 400 }}>
                {curr}/月
              </span>
            </div>
            <div className="muted" style={{ fontSize: 11.5, marginTop: 4 }}>
              生活 {formatMoney(monthlyLivMinor, curr)} + 月供 {formatMoney(monthlyDebtMinor, curr)}
            </div>
          </div>

          <div className="monthly-health-card">
            <div className="muted" style={{ fontSize: 12 }}>
              月均固定结余空间
            </div>
            <div
              className={`num-inline ${monthlySurplusMinor < 0 ? 'neg' : 'pos'}`}
              style={{ fontSize: 20, fontWeight: 700, marginTop: 4 }}
            >
              {formatMoney(monthlySurplusMinor, curr, { showSign: true })}{' '}
              <span className="muted" style={{ fontSize: 12, fontWeight: 400 }}>
                {curr}/月
              </span>
            </div>
            <div className="muted" style={{ fontSize: 11.5, marginTop: 4 }}>
              {monthlySurplusMinor >= 0
                ? '可用于每月定投、攒应急金或抵消大额消费'
                : '月度入不敷出，需动用期初现金垫付'}
            </div>
          </div>

          <div className="monthly-health-card">
            <div className="muted" style={{ fontSize: 12 }}>
              月供占收入比（偿债压力）
            </div>
            <div style={{ display: 'flex', alignItems: 'baseline', gap: 8, marginTop: 4 }}>
              <span
                className={`num-inline ${
                  debtServiceRatioPct !== null && debtServiceRatioPct > 45 ? 'neg' : ''
                }`}
                style={{ fontSize: 20, fontWeight: 700 }}
              >
                {debtServiceRatioPct !== null ? `${debtServiceRatioPct.toFixed(1)}%` : '—'}
              </span>
              {debtServiceRatioPct !== null && (
                <span
                  className={`tag ${
                    debtServiceRatioPct === 0
                      ? 'tag-neutral'
                      : debtServiceRatioPct <= 30
                        ? 'tag-cash'
                        : debtServiceRatioPct <= 45
                          ? 'tag-warn'
                          : 'tag-debt'
                  }`}
                  style={{ fontSize: 10.5 }}
                >
                  {debtServiceRatioPct === 0
                    ? '无月供'
                    : debtServiceRatioPct <= 30
                      ? '轻松'
                      : debtServiceRatioPct <= 45
                        ? '适中'
                        : '偏高'}
                </span>
              )}
            </div>
            <div className="muted" style={{ fontSize: 11.5, marginTop: 4 }}>
              {debtMinor > 0
                ? `月均收入 ${formatMoney(monthlyEffIncMinor, curr)} 中有 ${formatMoney(monthlyDebtMinor, curr)} 用于还贷`
                : '当前假设无常规月供'}
            </div>
          </div>

          <div className="monthly-health-card">
            <div className="muted" style={{ fontSize: 12 }}>
              期初现金安全垫
            </div>
            <div
              className={`num-inline ${
                openingRunwayMonths !== null && openingRunwayMonths >= 6 ? 'pos' : ''
              }`}
              style={{ fontSize: 20, fontWeight: 700, marginTop: 4 }}
            >
              {openingRunwayMonths !== null ? `${openingRunwayMonths.toFixed(1)} 个月` : '—'}
            </div>
            <div className="muted" style={{ fontSize: 11.5, marginTop: 4 }}>
              {openingRunwayMonths !== null
                ? openingRunwayMonths >= 6
                  ? '即使断收也能稳扛 6 个月以上生活与月供'
                  : '建议优先补足至 6 个月刚性支出以上'
                : '补充刚性支出后自动测算'}
            </div>
          </div>
        </section>
      )}

      {!ready && (
        <div className="notice-strip warn" style={{ marginTop: 18 }}>
          <div className="notice-text">
            请先补充 <strong>{missingFields.join('、')}</strong> 的年度估算，系统将立即计算各方案的预计期末现金。
          </div>
        </div>
      )}

      {stressExceedsIncome && (
        <div className="notice-strip warn" style={{ marginTop: 12 }}>
          <div className="notice-text">
            当前压力减收假设高于预计到手收入，压力后收入已为负值，请确认是否符合预期。
          </div>
        </div>
      )}

      {/* Visual Scenario Comparison Chart */}
      <div style={{ marginTop: 18 }}>
        <PlanScenarioBarChart
          currency={curr}
          items={scenarios.map((sc) => ({
            id: sc.id,
            name: sc.name,
            endingCashMinor: computeEnding(sc),
            newInvestmentMinor: sc.new_investment_minor,
            extraDebtMinor: sc.extra_debt_repay_minor,
            selected: selectedId === sc.id,
          }))}
        />
      </div>

      {/* Scenario Comparison Table */}
      <section className="doc-section section-card">
        <div className="section-head">
          <div>
            <h2 className="section-title">资金安排方案对比</h2>
          </div>
          <button type="button" className="btn btn-sm" onClick={addScenario}>
            + 添加自定义方案
          </button>
        </div>

        <div className="table-wrap desktop-only">
          <table className="ledger-table">
            <thead>
              <tr>
                <th style={{ width: 42 }}>选用</th>
                <SortableTh
                  label="方案名称"
                  sortKey="name"
                  sort={scenarioSort}
                  onSort={handleSortScenarios}
                />
                <SortableTh
                  label={`新增投资 (${curr})`}
                  sortKey="invest"
                  sort={scenarioSort}
                  onSort={handleSortScenarios}
                  align="right"
                  style={{ width: 150 }}
                />
                <SortableTh
                  label={`额外还本 (${curr})`}
                  sortKey="repay"
                  sort={scenarioSort}
                  onSort={handleSortScenarios}
                  align="right"
                  style={{ width: 150 }}
                />
                <SortableTh
                  label={`预计期末现金 (${curr})`}
                  sortKey="ending"
                  sort={scenarioSort}
                  onSort={handleSortScenarios}
                  align="right"
                  style={{ width: 170 }}
                />
                <SortableTh
                  label="备注 / 说明"
                  sortKey="notes"
                  sort={scenarioSort}
                  onSort={handleSortScenarios}
                  style={{ minWidth: 220 }}
                />
                <th style={{ width: 52 }} />
              </tr>
            </thead>
            <tbody>
              {displayedScenarios.map((sc) => {
                const isSelected = selectedId === sc.id;
                const ending = computeEnding(sc, true);
                const baselineEnding = computeEnding(sc, false);
                const runwayMonths = computeRunwayMonths(ending);
                const exceedsDebt =
                  calc.total_liabilities_minor > 0 &&
                  sc.extra_debt_repay_minor > calc.total_liabilities_minor;
                const draft = scenarioDrafts[sc.id] ?? {
                  invest: minorToInputString(sc.new_investment_minor, curr),
                  repay: minorToInputString(sc.extra_debt_repay_minor, curr),
                };
                return (
                  <tr
                    key={sc.id}
                    className={isSelected ? 'row-selected' : ''}
                    onClick={() => {
                      setSelectedId(sc.id);
                      markDirty();
                    }}
                  >
                    <td>
                      <input
                        type="radio"
                        name="selected_scenario"
                        checked={isSelected}
                        onChange={() => {
                          setSelectedId(sc.id);
                          markDirty();
                        }}
                      />
                    </td>
                    <td onClick={(e) => e.stopPropagation()}>
                      <input
                        className="input"
                        style={{ padding: '5px 8px', fontWeight: 500 }}
                        value={sc.name}
                        onChange={(e) => updateScenario(sc.id, { name: e.target.value })}
                      />
                    </td>
                    <td className="num" onClick={(e) => e.stopPropagation()}>
                      <input
                        className="input input-num"
                        style={{ padding: '5px 8px' }}
                        value={draft.invest}
                        onChange={(e) => {
                          const raw = e.target.value;
                          setScenarioDrafts((prev) => ({
                            ...prev,
                            [sc.id]: { ...draft, invest: raw },
                          }));
                          const m = inputStringToMinor(raw, curr) ?? 0;
                          updateScenario(sc.id, { new_investment_minor: m });
                        }}
                      />
                      {sc.new_investment_minor > 0 && (
                        <div className="muted num-inline" style={{ fontSize: 11, marginTop: 3 }}>
                          ≈ {formatMoney(Math.round(sc.new_investment_minor / 12), curr)}/月
                        </div>
                      )}
                    </td>
                    <td className="num" onClick={(e) => e.stopPropagation()}>
                      <input
                        className="input input-num"
                        style={{ padding: '5px 8px' }}
                        value={draft.repay}
                        onChange={(e) => {
                          const raw = e.target.value;
                          setScenarioDrafts((prev) => ({
                            ...prev,
                            [sc.id]: { ...draft, repay: raw },
                          }));
                          const m = inputStringToMinor(raw, curr) ?? 0;
                          updateScenario(sc.id, { extra_debt_repay_minor: m });
                        }}
                      />
                    </td>
                    <td className="num" style={{ fontWeight: 600, fontSize: 15 }}>
                      {ending === null ? (
                        <span className="muted">待补假设</span>
                      ) : (
                        <>
                          <span className={ending < 0 ? 'neg' : ''}>
                            {formatMoney(ending, curr)}
                          </span>
                          {stressMinor > 0 && baselineEnding !== null && (
                            <div className="muted" style={{ fontSize: 11, fontWeight: 400 }}>
                              基准 {formatMoney(baselineEnding, curr)}
                            </div>
                          )}
                          {runwayMonths !== null && (
                            <div className="muted" style={{ fontSize: 11, fontWeight: 400 }}>
                              安全垫约 {runwayMonths.toFixed(1)} 个月刚性支出
                            </div>
                          )}
                        </>
                      )}
                      {sc.extra_debt_repay_minor > 0 && (
                        <div className="muted" style={{ fontSize: 11, fontWeight: 400 }}>
                          另减本金{' '}
                          {formatMoney(
                            exceedsDebt ? calc.total_liabilities_minor : sc.extra_debt_repay_minor,
                            curr
                          )}
                        </div>
                      )}
                      {exceedsDebt && (
                        <div style={{ fontSize: 10.5, color: 'var(--tv-amber)', fontWeight: 500 }}>
                          超过当前总负债
                        </div>
                      )}
                    </td>
                    <td onClick={(e) => e.stopPropagation()}>
                      <input
                        className="input"
                        style={{ padding: '5px 8px', fontSize: 12.5 }}
                        value={sc.notes}
                        title={sc.notes}
                        onChange={(e) => updateScenario(sc.id, { notes: e.target.value })}
                        placeholder="方案说明"
                      />
                      {sc.extra_debt_repay_minor > 0 && (
                        <div className="muted" style={{ fontSize: 11, marginTop: 3 }}>
                          仅展示现金与本金影响；利息节省需具体还款规则支持。
                        </div>
                      )}
                    </td>
                    <td onClick={(e) => e.stopPropagation()}>
                      {scenarios.length > 1 && (
                        <button
                          type="button"
                          className="btn btn-danger-ghost btn-sm"
                          onClick={() => removeScenario(sc.id)}
                          title="删除方案"
                        >
                          删
                        </button>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>

        {/* Mobile Interactive Scenario Cards */}
        <div className="mobile-only mobile-scenario-list">
          {scenarios.map((sc) => {
            const isSelected = selectedId === sc.id;
            const ending = computeEnding(sc, true);
            const baselineEnding = computeEnding(sc, false);
            const runwayMonths = computeRunwayMonths(ending);
            const draft = scenarioDrafts[sc.id] ?? {
              invest: minorToInputString(sc.new_investment_minor, curr),
              repay: minorToInputString(sc.extra_debt_repay_minor, curr),
            };
            return (
              <div
                key={sc.id}
                className={`mobile-scenario-card ${isSelected ? 'selected' : ''}`}
                onClick={() => {
                  setSelectedId(sc.id);
                  markDirty();
                }}
              >
                <div className="mobile-scenario-head">
                  <label
                    className="checkbox-label"
                    style={{ fontWeight: 600, color: 'var(--ink-primary)' }}
                    onClick={(e) => e.stopPropagation()}
                  >
                    <input
                      type="radio"
                      name="selected_scenario_mobile"
                      checked={isSelected}
                      onChange={() => {
                        setSelectedId(sc.id);
                        markDirty();
                      }}
                    />
                    <span>{isSelected ? '已选用方案' : '点击选用'}</span>
                  </label>
                  <div style={{ textAlign: 'right' }}>
                    <div className="muted" style={{ fontSize: 11 }}>
                      预计期末现金
                    </div>
                    <div className="num-inline" style={{ fontWeight: 700, fontSize: 16 }}>
                      {ending === null ? (
                        <span className="muted">待补假设</span>
                      ) : (
                        <span className={ending < 0 ? 'neg' : 'pos'}>
                          {formatMoney(ending, curr)} {curr}
                        </span>
                      )}
                    </div>
                    {stressMinor > 0 && baselineEnding !== null && (
                      <div className="muted" style={{ fontSize: 11 }}>
                        基准 {formatMoney(baselineEnding, curr)}
                      </div>
                    )}
                    {runwayMonths !== null && (
                      <div className="muted" style={{ fontSize: 11 }}>
                        安全垫约 {runwayMonths.toFixed(1)} 个月
                      </div>
                    )}
                  </div>
                </div>

                <div
                  style={{ display: 'flex', flexDirection: 'column', gap: 10 }}
                  onClick={(e) => e.stopPropagation()}
                >
                  <div className="field">
                    <label>方案名称</label>
                    <input
                      className="input"
                      value={sc.name}
                      onChange={(e) => updateScenario(sc.id, { name: e.target.value })}
                    />
                  </div>
                  <div className="mobile-scenario-nums">
                    <div className="field">
                      <label>新增投资 ({curr})</label>
                      <input
                        className="input input-num"
                        value={draft.invest}
                        onChange={(e) => {
                          const raw = e.target.value;
                          setScenarioDrafts((prev) => ({
                            ...prev,
                            [sc.id]: { ...draft, invest: raw },
                          }));
                          const m = inputStringToMinor(raw, curr) ?? 0;
                          updateScenario(sc.id, { new_investment_minor: m });
                        }}
                      />
                    </div>
                    <div className="field">
                      <label>额外还本 ({curr})</label>
                      <input
                        className="input input-num"
                        value={draft.repay}
                        onChange={(e) => {
                          const raw = e.target.value;
                          setScenarioDrafts((prev) => ({
                            ...prev,
                            [sc.id]: { ...draft, repay: raw },
                          }));
                          const m = inputStringToMinor(raw, curr) ?? 0;
                          updateScenario(sc.id, { extra_debt_repay_minor: m });
                        }}
                      />
                    </div>
                  </div>
                  <div className="field">
                    <label>备注 / 说明</label>
                    <input
                      className="input"
                      value={sc.notes}
                      onChange={(e) => updateScenario(sc.id, { notes: e.target.value })}
                      placeholder="方案说明"
                    />
                  </div>
                  {scenarios.length > 1 && (
                    <div style={{ display: 'flex', justifyContent: 'flex-end' }}>
                      <button
                        type="button"
                        className="btn btn-danger-ghost btn-sm"
                        onClick={() => removeScenario(sc.id)}
                      >
                        删除该方案
                      </button>
                    </div>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      </section>

      {/* Decision Reason */}
      <section className="doc-section section-card">
        <div className="section-head">
          <h2 className="section-title">当时选择这个方案的理由</h2>
          <span className="section-meta">次年复盘时将与实际结果并排展示，便于回顾</span>
        </div>
        <div style={{ padding: '16px 18px' }}>
          <textarea
            className="textarea"
            rows={3}
            value={decisionReason}
            onChange={(e) => {
              setDecisionReason(e.target.value);
              markDirty();
            }}
            placeholder="例如：明年行业波动较大，优先把现金储备垫高到一年生活费以上，保持温和定投。"
          />
          <div style={{ display: 'flex', justifyContent: 'flex-end', marginTop: 12 }}>
            <button
              type="button"
              className="btn btn-primary"
              disabled={saving}
              onClick={() => handleSave(true)}
            >
              {saving ? '保存中...' : '保存明年计划'}
            </button>
          </div>
        </div>
      </section>
    </div>
  );
};
