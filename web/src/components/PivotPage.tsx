import React, { useEffect, useMemo, useState } from 'react';
import { api } from '../api/client';
import type { PivotCell, PivotRequest, PivotResult, YearOverviewItem } from '../types';
import {
  buildCurrencyOptions,
  categoryLabel,
  categoryTagClass,
  formatMoney,
  formatRateMicro,
} from '../utils/format';
import {
  compareNumber,
  compareText,
  minorToMajorNumber,
  nextSortState,
  type SortState,
} from '../utils/sort';
import { SortableTh } from './SortableTh';

type DrillSortKey = 'year' | 'name' | 'platform' | 'category' | 'date' | 'orig' | 'conv';

interface PivotPageProps {
  years: YearOverviewItem[];
  activeYear: number | null;
  refreshKey?: string;
  onToast: (msg: string) => void;
}

export const PivotPage: React.FC<PivotPageProps> = ({
  years,
  activeYear,
  refreshKey,
  onToast,
}) => {
  const [req, setReq] = useState<PivotRequest>(() => ({
    metric: 'asset',
    row_dim: 'platform',
    col_dim: 'category',
    value_mode: 'converted',
    years: activeYear ? [activeYear] : [],
  }));
  const [result, setResult] = useState<PivotResult | null>(null);
  const [loading, setLoading] = useState(false);
  const [selectedDrill, setSelectedDrill] = useState<{
    title: string;
    cell: PivotCell;
  } | null>(null);
  const [pivotSort, setPivotSort] = useState<SortState<string> | null>(null);
  const [drillSort, setDrillSort] = useState<SortState<DrillSortKey> | null>(null);

  const handlePivotSort = (key: string) => {
    setPivotSort((prev) => nextSortState(prev, key));
  };

  const handleDrillSort = (key: DrillSortKey) => {
    setDrillSort((prev) => nextSortState(prev, key));
  };

  const isSingleYearBalanceMode = req.metric !== 'cashflow' && req.col_dim !== 'year';
  const fallbackYear = activeYear ?? years[0]?.year;

  // Sync single-year selection when activeYear changes in single-year mode
  useEffect(() => {
    if (activeYear && req.metric !== 'cashflow' && req.col_dim !== 'year') {
      setReq((prev) => ({ ...prev, years: [activeYear] }));
    }
  }, [activeYear]);

  // Guard: ensure single-year selection whenever switching to a balance metric with non-year column
  useEffect(() => {
    if (isSingleYearBalanceMode && fallbackYear && (!req.years || req.years.length !== 1)) {
      const preferred =
        req.years && req.years.length > 0 ? req.years[req.years.length - 1] : fallbackYear;
      setReq((prev) => ({ ...prev, years: [preferred] }));
    }
  }, [isSingleYearBalanceMode, fallbackYear]);

  useEffect(() => {
    let mounted = true;
    setLoading(true);
    api
      .queryPivot(req)
      .then((res) => {
        if (!mounted) return;
        setResult(res);
        setSelectedDrill(null);
        setDrillSort(null);
        setPivotSort((prev) => {
          if (!prev) return null;
          if (prev.key === '__row_label') return prev;
          if (prev.key === '__row_total') return res.show_row_totals ? prev : null;
          return res.columns.some((c) => c.key === prev.key) ? prev : null;
        });
      })
      .catch((err) => {
        if (mounted) onToast(err instanceof Error ? err.message : '透视加载失败');
      })
      .finally(() => {
        if (mounted) setLoading(false);
      });
    return () => {
      mounted = false;
    };
  }, [req, refreshKey]);

  const applyPreset = (preset: 'platform_category' | 'category_year') => {
    if (preset === 'platform_category') {
      const targetYear = activeYear ?? fallbackYear;
      setReq({
        metric: 'asset',
        row_dim: 'platform',
        col_dim: 'category',
        value_mode: 'converted',
        years: targetYear ? [targetYear] : [],
      });
    } else {
      setReq({
        metric: 'asset',
        row_dim: 'category',
        col_dim: 'year',
        value_mode: 'converted',
        years: years.map((y) => y.year),
      });
    }
  };

  const toggleYear = (y: number) => {
    setReq((prev) => {
      // Point-in-time balance metrics with non-year columns must stay single-year to never sum across years.
      if (prev.metric !== 'cashflow' && prev.col_dim !== 'year') {
        return { ...prev, years: [y] };
      }
      const cur = prev.years && prev.years.length > 0 ? prev.years : years.map((x) => x.year);
      const exists = cur.includes(y);
      if (exists && cur.length <= 1) {
        // Keep at least 1 year selected so the filter never ambiguously resets to all years
        return prev;
      }
      const next = exists ? cur.filter((x) => x !== y) : [...cur, y].sort((a, b) => a - b);
      return { ...prev, years: next };
    });
  };

  const maxCellAbs = React.useMemo(() => {
    if (!result) return 1;
    let m = 1;
    for (const row of result.rows) {
      for (const col of result.columns) {
        const v = Math.abs(row.cells[col.key]?.amount_minor ?? 0);
        if (v > m) m = v;
      }
    }
    return m;
  }, [result]);

  const renderCellContent = (cell?: PivotCell) => {
    if (!cell || cell.item_count === 0) return <span className="muted">—</span>;
    const curr = cell.currency || result?.report_currency || 'CNY';
    return (
      <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-end', gap: 2 }}>
        {cell.amount_minor !== undefined && (
          <span className={cell.amount_minor < 0 ? 'neg' : ''}>
            {formatMoney(cell.amount_minor, curr)}
          </span>
        )}
        {cell.has_missing_fx && cell.unconverted && (
          <span className="tag tag-warn" style={{ fontSize: 10.5 }}>
            {Object.entries(cell.unconverted)
              .map(([c, m]) => `${formatMoney(m, c)} ${c} 缺汇率`)
              .join(' + ')}
          </span>
        )}
        {cell.has_estimated && (
          <span className="muted" style={{ fontSize: 10.5 }}>
            含估算
          </span>
        )}
      </div>
    );
  };

  const handleExportPivot = async () => {
    try {
      await api.exportPivotCSV(req);
      onToast('已导出当前透视表 CSV');
    } catch (err) {
      onToast(err instanceof Error ? err.message : '导出失败');
    }
  };

  const handleExportLedger = async () => {
    try {
      await api.exportLedgerCSV(req.years);
      onToast('已导出原始财务底表 CSV');
    } catch (err) {
      onToast(err instanceof Error ? err.message : '导出失败');
    }
  };

  const unitLabel =
    req.value_mode === 'original'
      ? '原币'
      : result?.mixed_currency_note
        ? '各年报告币种'
        : result?.report_currency || 'CNY';

  const rowDimHeaderLabel =
    req.metric === 'cashflow'
      ? req.row_dim === 'category'
        ? '收支分类'
        : req.row_dim === 'account'
          ? '项目名称'
          : '收支方向'
      : req.row_dim === 'platform'
        ? '平台'
        : req.row_dim === 'account'
          ? '账户'
          : req.row_dim === 'market'
            ? '市场'
            : '类别';

  const targetCurrencyOptions = buildCurrencyOptions(...years.map((y) => y.report_currency));

  const sortedPivotRows = useMemo(() => {
    if (!result) return [];
    const rows = [...result.rows];
    if (!pivotSort) return rows;
    const { key, dir } = pivotSort;
    rows.sort((a, b) => {
      if (key === '__row_label') {
        return compareText(a.label, b.label, dir);
      }
      if (key === '__row_total') {
        const va = minorToMajorNumber(
          a.row_total?.amount_minor,
          a.row_total?.currency || result.report_currency
        );
        const vb = minorToMajorNumber(
          b.row_total?.amount_minor,
          b.row_total?.currency || result.report_currency
        );
        return compareNumber(va, vb, dir);
      }
      const ca = a.cells[key];
      const cb = b.cells[key];
      const va = minorToMajorNumber(ca?.amount_minor, ca?.currency || result.report_currency);
      const vb = minorToMajorNumber(cb?.amount_minor, cb?.currency || result.report_currency);
      return compareNumber(va, vb, dir);
    });
    return rows;
  }, [result, pivotSort]);

  const sortedDrillItems = useMemo(() => {
    const items = [...(selectedDrill?.cell.items || [])];
    if (!drillSort) return items;
    const { key, dir } = drillSort;
    const drillConvCurr = selectedDrill?.cell.currency || result?.report_currency || 'CNY';
    items.sort((a, b) => {
      switch (key) {
        case 'year':
          return compareNumber(a.year, b.year, dir);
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
        case 'date':
          return compareText(a.valuation_date, b.valuation_date, dir);
        case 'orig':
          return compareNumber(
            minorToMajorNumber(a.amount_minor, a.currency),
            minorToMajorNumber(b.amount_minor, b.currency),
            dir
          );
        case 'conv':
          return compareNumber(
            a.missing_fx ? null : minorToMajorNumber(a.converted_minor, drillConvCurr),
            b.missing_fx ? null : minorToMajorNumber(b.converted_minor, drillConvCurr),
            dir
          );
      }
    });
    return items;
  }, [selectedDrill, drillSort, result?.report_currency]);

  return (
    <div>
      <header className="doc-header">
        <div>
          <div className="doc-title-row">
            <h1 className="doc-title">资产透视</h1>
            <span className="tag tag-neutral">单位：{unitLabel}</span>
          </div>
          <p className="doc-subtitle">
            切换行、列维度与指标核对各分类小计；点击任意单元格或小计展开查看组成明细。
          </p>
        </div>
        <div className="header-actions">
          <button type="button" className="btn" onClick={handleExportLedger}>
            导出底表 CSV
          </button>
          <button type="button" className="btn btn-primary" onClick={handleExportPivot}>
            导出当前透视 CSV
          </button>
        </div>
      </header>

      <div className="pivot-controls">
        <div className="field">
          <label>快捷预设</label>
          <div className="pill-group">
            <button
              type="button"
              className={`pill-btn ${req.row_dim === 'platform' && req.col_dim === 'category' ? 'active' : ''}`}
              onClick={() => applyPreset('platform_category')}
            >
              平台 × 类别
            </button>
            <button
              type="button"
              className={`pill-btn ${req.row_dim === 'category' && req.col_dim === 'year' ? 'active' : ''}`}
              onClick={() => applyPreset('category_year')}
            >
              类别 × 年份
            </button>
          </div>
        </div>

        <div className="field" style={{ minWidth: 118 }}>
          <label>统计指标</label>
          <select
            className="select"
            value={req.metric}
            onChange={(e) =>
              setReq((p) => ({ ...p, metric: e.target.value as PivotRequest['metric'] }))
            }
          >
            <option value="asset">资产余额</option>
            <option value="liability">负债余额</option>
            <option value="net_worth">净资产</option>
            <option value="cashflow">全年收支</option>
          </select>
        </div>

        <div className="field" style={{ minWidth: 112 }}>
          <label>行维度</label>
          <select
            className="select"
            value={req.metric === 'cashflow' && req.row_dim === 'market' ? 'platform' : req.row_dim}
            onChange={(e) =>
              setReq((p) => ({ ...p, row_dim: e.target.value as PivotRequest['row_dim'] }))
            }
          >
            {req.metric === 'cashflow' ? (
              <>
                <option value="platform">收支方向</option>
                <option value="category">收支分类</option>
                <option value="account">项目名称</option>
              </>
            ) : (
              <>
                <option value="platform">平台</option>
                <option value="account">账户</option>
                <option value="category">资产类别</option>
                <option value="market">市场</option>
              </>
            )}
          </select>
        </div>

        <div className="field" style={{ minWidth: 112 }}>
          <label>列维度</label>
          <select
            className="select"
            value={req.col_dim}
            onChange={(e) => {
              const nextCol = e.target.value as PivotRequest['col_dim'];
              setReq((p) => ({
                ...p,
                col_dim: nextCol,
                years:
                  nextCol === 'year'
                    ? years.map((y) => y.year)
                    : p.metric !== 'cashflow' && fallbackYear
                      ? [p.years?.[p.years.length - 1] ?? fallbackYear]
                      : p.years,
              }));
            }}
          >
            <option value="category">类别</option>
            <option value="year">年份</option>
            <option value="currency">币种</option>
          </select>
        </div>

        <div className="field" style={{ minWidth: 136 }}>
          <label>币种口径</label>
          <select
            className="select"
            value={req.value_mode}
            onChange={(e) =>
              setReq((p) => ({
                ...p,
                value_mode: e.target.value as PivotRequest['value_mode'],
              }))
            }
          >
            <option value="converted">折算为报告币种</option>
            <option value="original">原币分栏</option>
          </select>
        </div>

        {req.value_mode === 'converted' && (
          <div className="field" style={{ minWidth: 122 }}>
            <label>目标币种</label>
            <select
              className="select"
              value={req.report_currency || ''}
              onChange={(e) =>
                setReq((p) => ({
                  ...p,
                  report_currency: e.target.value || undefined,
                }))
              }
            >
              <option value="">自动（按各年）</option>
              {targetCurrencyOptions.map((c) => (
                <option key={c} value={c}>
                  {c}
                </option>
              ))}
            </select>
          </div>
        )}

        {years.length > 0 && (
          <div className="field">
            <label>
              年份筛选{isSingleYearBalanceMode ? '（单年；跨年请选「列维度=年份」）' : '（可多选）'}
            </label>
            <div className="pill-group">
              {years.map((y) => {
                const active = !req.years?.length || req.years.includes(y.year);
                return (
                  <button
                    key={y.year}
                    type="button"
                    className={`pill-btn ${active ? 'active' : ''}`}
                    onClick={() => toggleYear(y.year)}
                  >
                    {y.year}
                  </button>
                );
              })}
            </div>
          </div>
        )}
      </div>

      {result?.no_cross_year_note && (
        <div className="notice-strip">
          <div className="notice-text">{result.no_cross_year_note}</div>
        </div>
      )}

      {result?.mixed_currency_note && (
        <div className="notice-strip warn">
          <div className="notice-text">{result.mixed_currency_note}</div>
        </div>
      )}

      {result?.allocation_note && (
        <div className="notice-strip">
          <div className="notice-text">{result.allocation_note}</div>
        </div>
      )}

      {result?.warnings?.map((w, idx) => (
        <div key={idx} className="notice-strip warn">
          <div className="notice-text">{w.message}</div>
        </div>
      ))}

      {loading && <div className="muted">正在计算透视表……</div>}

      {!loading && result && result.rows.length === 0 && (
        <div className="secondary" style={{ padding: '28px 0' }}>
          当前筛选条件下暂无可透视的数据。
        </div>
      )}

      {!loading && result && result.rows.length > 0 && (
        <div className="section-card">
          <div className="mobile-only mobile-swipe-hint">
            ← 左右滑动表格查看全部列，点击任意数值查看明细 →
          </div>
          <div className="table-wrap">
            <table className="ledger-table pivot-table">
              <thead>
                <tr>
                  <SortableTh
                    label={rowDimHeaderLabel}
                    sortKey="__row_label"
                    sort={pivotSort}
                    onSort={handlePivotSort}
                  />
                  {result.columns.map((col) => (
                    <SortableTh
                      key={col.key}
                      label={col.label}
                      sortKey={col.key}
                      sort={pivotSort}
                      onSort={handlePivotSort}
                      align="right"
                    />
                  ))}
                  {result.show_row_totals && (
                    <SortableTh
                      label={`行小计 (${result.report_currency})`}
                      sortKey="__row_total"
                      sort={pivotSort}
                      onSort={handlePivotSort}
                      align="right"
                    />
                  )}
                </tr>
              </thead>
              <tbody>
                {sortedPivotRows.map((row) => (
                  <tr key={row.key}>
                    <td style={{ fontWeight: 600 }}>
                      {req.row_dim === 'category' && req.metric !== 'cashflow' ? (
                        <span className={categoryTagClass(row.key)}>{row.label}</span>
                      ) : (
                        row.label
                      )}
                    </td>
                    {result.columns.map((col) => {
                      const cell = row.cells[col.key];
                      const pct =
                        cell?.amount_minor !== undefined
                          ? Math.min(100, Math.round((Math.abs(cell.amount_minor) / maxCellAbs) * 100))
                          : 0;
                      return (
                        <td key={col.key} className="num">
                          {cell ? (
                            <button
                              type="button"
                              className="pivot-cell-btn"
                              onClick={() =>
                                setSelectedDrill({
                                  title: `${row.label} · ${col.label}`,
                                  cell,
                                })
                              }
                            >
                              {pct > 0 && (
                                <span
                                  className="pivot-heatbar"
                                  style={{ width: `${pct}%` }}
                                />
                              )}
                              <div className="pivot-cell-content">
                                {renderCellContent(cell)}
                              </div>
                            </button>
                          ) : (
                            <span className="muted">—</span>
                          )}
                        </td>
                      );
                    })}
                    {result.show_row_totals && (
                      <td className="num" style={{ fontWeight: 600 }}>
                        {row.row_total ? (
                          <button
                            type="button"
                            className="pivot-cell-btn"
                            onClick={() =>
                              setSelectedDrill({
                                title: `${row.label} · 行小计`,
                                cell: row.row_total!,
                              })
                            }
                          >
                            {renderCellContent(row.row_total)}
                          </button>
                        ) : (
                          '—'
                        )}
                      </td>
                    )}
                  </tr>
                ))}
              </tbody>
              <tfoot>
                <tr>
                  <td>列小计</td>
                  {result.columns.map((col) => {
                    const cell = result.col_totals[col.key];
                    return (
                      <td key={col.key} className="num">
                        {cell ? (
                          <button
                            type="button"
                            className="pivot-cell-btn"
                            onClick={() =>
                              setSelectedDrill({
                                title: `${col.label} · 列小计`,
                                cell,
                              })
                            }
                          >
                            {renderCellContent(cell)}
                          </button>
                        ) : (
                          '—'
                        )}
                      </td>
                    );
                  })}
                  {result.show_row_totals && (
                    <td className="num">
                      {result.grand_total ? (
                        <button
                          type="button"
                          className="pivot-cell-btn"
                          onClick={() =>
                            setSelectedDrill({
                              title: '总计组成明细',
                              cell: result.grand_total!,
                            })
                          }
                        >
                          {renderCellContent(result.grand_total)}
                        </button>
                      ) : (
                        '—'
                      )}
                    </td>
                  )}
                </tr>
              </tfoot>
            </table>
          </div>
        </div>
      )}

      {selectedDrill && (
        <div className="inspector-box-standalone" style={{ marginTop: 18 }}>
          <div className="inspector-head">
            <div>
              <strong>{selectedDrill.title}</strong>
              <span className="muted" style={{ marginLeft: 8, fontSize: 12.5 }}>
                共 {selectedDrill.cell.item_count} 条底层明细
              </span>
            </div>
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              onClick={() => setSelectedDrill(null)}
            >
              收起
            </button>
          </div>

          <div className="table-wrap">
            <table className="ledger-table">
              <thead>
                <tr>
                  <SortableTh label="年份" sortKey="year" sort={drillSort} onSort={handleDrillSort} />
                  <SortableTh label="项目 / 账户" sortKey="name" sort={drillSort} onSort={handleDrillSort} />
                  <SortableTh label="平台 / 市场" sortKey="platform" sort={drillSort} onSort={handleDrillSort} />
                  <SortableTh label="类别与状态" sortKey="category" sort={drillSort} onSort={handleDrillSort} />
                  <SortableTh label="估值日" sortKey="date" sort={drillSort} onSort={handleDrillSort} />
                  <SortableTh label="原币金额" sortKey="orig" sort={drillSort} onSort={handleDrillSort} align="right" />
                  <SortableTh
                    label={`折算 (${selectedDrill.cell.currency || result?.report_currency || 'CNY'})`}
                    sortKey="conv"
                    sort={drillSort}
                    onSort={handleDrillSort}
                    align="right"
                  />
                </tr>
              </thead>
              <tbody>
                {sortedDrillItems.map((it) => {
                  const drillConvCurr =
                    selectedDrill.cell.currency || result?.report_currency || 'CNY';
                  return (
                  <tr key={`${it.year}-${it.id}`}>
                    <td className="num-inline">{it.year}</td>
                    <td>
                      <div style={{ fontWeight: 500 }}>{it.display_name}</div>
                      {it.source_quote && (
                        <div className="muted" style={{ fontSize: 11.5 }}>
                          {it.source_quote}
                        </div>
                      )}
                    </td>
                    <td className="secondary">
                      {[it.platform, it.market].filter(Boolean).join(' · ') || '—'}
                    </td>
                    <td>
                      <div className="tag-row">
                        <span className={categoryTagClass(it.category)}>
                          {categoryLabel(it.category)}
                        </span>
                        {it.is_estimated && <span className="tag tag-warn">估算</span>}
                        {it.carried_from && (
                          <span className="tag tag-neutral">沿用 {it.carried_from}</span>
                        )}
                      </div>
                    </td>
                    <td className="num-inline secondary">{it.valuation_date || '—'}</td>
                    <td className="num">
                      {formatMoney(it.amount_minor, it.currency)} {it.currency}
                    </td>
                    <td className="num">
                      {it.missing_fx ? (
                        <span className="tag tag-warn">缺汇率</span>
                      ) : (
                        <>
                          {formatMoney(it.converted_minor, drillConvCurr)}
                          {it.fx_rate_micro && it.currency !== drillConvCurr && (
                            <div className="muted" style={{ fontSize: 11 }}>
                              @{formatRateMicro(it.fx_rate_micro)}
                            </div>
                          )}
                        </>
                      )}
                    </td>
                  </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </div>
  );
};
