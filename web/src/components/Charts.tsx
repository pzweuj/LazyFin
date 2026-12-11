import React, { useState } from 'react';
import type { CategorySubtotal, YearOverviewItem } from '../types';
import { formatMoney } from '../utils/format';

const CAT_COLORS: Record<string, string> = {
  cash: '#089981',
  stock: '#2962ff',
  fund: '#9575cd',
  other_asset: '#26c6da',
  unclassified: '#ff9800',
  debt: '#f23645',
};

interface DonutProps {
  categories: CategorySubtotal[];
  totalAssetsMinor: number;
  reportCurrency: string;
}

export const AssetAllocationDonut: React.FC<DonutProps> = ({
  categories,
  totalAssetsMinor,
  reportCurrency,
}) => {
  const [hovered, setHovered] = useState<string | null>(null);
  const assets = categories.filter((c) => c.item_type !== 'liability' && c.total_minor > 0);
  const total = assets.reduce((acc, c) => acc + c.total_minor, 0);

  if (total <= 0) {
    return (
      <div className="chart-card">
        <div className="chart-head">
          <span className="chart-title">资产配置结构</span>
          <span className="muted" style={{ fontSize: 12 }}>
            {reportCurrency}
          </span>
        </div>
        <div className="muted" style={{ padding: '26px 0', textAlign: 'center', fontSize: 13 }}>
          添加资产余额后将自动展示资产分布环形图
        </div>
      </div>
    );
  }

  const size = 148;
  const strokeWidth = 18;
  const r = (size - strokeWidth) / 2;
  const circumference = 2 * Math.PI * r;
  let offset = 0;

  const activeItem = assets.find((a) => a.category === hovered);

  return (
    <div className="chart-card">
      <div className="chart-head">
        <span className="chart-title">资产配置结构</span>
        <span className="muted" style={{ fontSize: 12 }}>
          共 {assets.length} 类 · {reportCurrency}
        </span>
      </div>

      <div className="donut-layout">
        <div style={{ position: 'relative', width: size, height: size, flexShrink: 0 }}>
          <svg width={size} height={size} viewBox={`0 0 ${size} ${size}`}>
            <circle
              cx={size / 2}
              cy={size / 2}
              r={r}
              fill="none"
              stroke="var(--line-hairline)"
              strokeWidth={strokeWidth}
            />
            {assets.map((seg) => {
              const frac = seg.total_minor / total;
              const dash = frac * circumference;
              const gap = assets.length > 1 ? 2.5 : 0;
              const dashLen = Math.max(dash - gap, 1);
              const curOffset = offset;
              offset += dash;
              const isHover = hovered === seg.category;
              return (
                <circle
                  key={seg.category}
                  cx={size / 2}
                  cy={size / 2}
                  r={r}
                  fill="none"
                  stroke={CAT_COLORS[seg.category] || '#787b86'}
                  strokeWidth={isHover ? strokeWidth + 3 : strokeWidth}
                  strokeDasharray={`${dashLen} ${circumference - dashLen}`}
                  strokeDashoffset={-curOffset}
                  transform={`rotate(-90 ${size / 2} ${size / 2})`}
                  style={{ transition: 'stroke-width 0.15s ease', cursor: 'pointer' }}
                  onMouseEnter={() => setHovered(seg.category)}
                  onMouseLeave={() => setHovered(null)}
                  onClick={() => setHovered((cur) => (cur === seg.category ? null : seg.category))}
                />
              );
            })}
          </svg>
          <div
            style={{
              position: 'absolute',
              inset: 0,
              display: 'flex',
              flexDirection: 'column',
              alignItems: 'center',
              justifyContent: 'center',
              pointerEvents: 'none',
              textAlign: 'center',
              padding: 16,
            }}
          >
            <span className="muted" style={{ fontSize: 11 }}>
              {activeItem ? activeItem.label : '总资产'}
            </span>
            <span className="num-inline" style={{ fontSize: 14, fontWeight: 700, marginTop: 2 }}>
              {activeItem
                ? `${((activeItem.total_minor / total) * 100).toFixed(1)}%`
                : formatMoney(totalAssetsMinor, reportCurrency)}
            </span>
          </div>
        </div>

        <div className="donut-legend">
          {assets.map((seg) => {
            const pct = (seg.total_minor / total) * 100;
            return (
              <div
                key={seg.category}
                className="legend-row"
                style={{
                  padding: '4px 6px',
                  borderRadius: 5,
                  background: hovered === seg.category ? 'var(--bg-hover)' : 'transparent',
                  cursor: 'pointer',
                }}
                onMouseEnter={() => setHovered(seg.category)}
                onMouseLeave={() => setHovered(null)}
                onClick={() => setHovered((cur) => (cur === seg.category ? null : seg.category))}
              >
                <div style={{ display: 'flex', alignItems: 'center', gap: 7, whiteSpace: 'nowrap', flexShrink: 0 }}>
                  <span
                    className="legend-dot"
                    style={{ background: CAT_COLORS[seg.category] || '#787b86' }}
                  />
                  <span style={{ fontWeight: 500, whiteSpace: 'nowrap' }}>{seg.label}</span>
                  <span className="muted num-inline" style={{ fontSize: 11.5 }}>
                    {pct.toFixed(1)}%
                  </span>
                </div>
                <span className="num-inline" style={{ fontWeight: 600, whiteSpace: 'nowrap' }}>
                  {formatMoney(seg.total_minor, reportCurrency)}
                </span>
              </div>
            );
          })}
        </div>
      </div>
    </div>
  );
};

interface TrajectoryProps {
  years: YearOverviewItem[];
  activeYear: number;
  totalAssetsMinor: number;
  totalLiabilitiesMinor: number;
  shortTermLiabilitiesMinor?: number;
  longTermLiabilitiesMinor?: number;
  liquidNetWorthMinor?: number;
  reportCurrency: string;
}

export const NetWorthTrajectoryChart: React.FC<TrajectoryProps> = ({
  years,
  activeYear,
  totalAssetsMinor,
  totalLiabilitiesMinor,
  shortTermLiabilitiesMinor,
  longTermLiabilitiesMinor = 0,
  liquidNetWorthMinor,
  reportCurrency,
}) => {
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);
  const [curveScope, setCurveScope] = useState<'liquid' | 'total'>('liquid');

  const allBalanceYears = [...years]
    .filter((y) => y.has_balances && y.net_worth_minor !== undefined)
    .sort((a, b) => a.year - b.year);
  const normReportCurr = (reportCurrency || 'CNY').toUpperCase();
  const points = allBalanceYears.filter(
    (y) => (y.report_currency || 'CNY').toUpperCase() === normReportCurr
  );
  const excludedOtherCurrencyCount = allBalanceYears.length - points.length;

  // If fewer than 2 same-currency years have balances, show a sleek Asset vs Liability Health Meter
  // (never plot heterogeneous currencies with different exchange rates or decimal digits on the same Y-axis!)
  if (points.length < 2) {
    const hasLongTerm = longTermLiabilitiesMinor > 0;
    const shortDebt = shortTermLiabilitiesMinor ?? totalLiabilitiesMinor;
    const liqNW = liquidNetWorthMinor ?? totalAssetsMinor - shortDebt;
    const barDebt = hasLongTerm ? shortDebt : totalLiabilitiesMinor;
    const gross = totalAssetsMinor + barDebt;
    const assetPct = gross > 0 ? (totalAssetsMinor / gross) * 100 : 100;
    const debtPct = gross > 0 ? (barDebt / gross) * 100 : 0;
    const debtRatio = totalAssetsMinor > 0 ? (totalLiabilitiesMinor / totalAssetsMinor) * 100 : 0;

    return (
      <div className="chart-card">
        <div className="chart-head">
          <span className="chart-title">
            {hasLongTerm ? '金融资产与长期房贷' : '资产负债健康度'}
          </span>
          <span className="muted" style={{ fontSize: 12 }}>
            {excludedOtherCurrencyCount > 0
              ? `其余 ${excludedOtherCurrencyCount} 个年份报告币种不同，不混画同轴曲线`
              : '多年度后将自动切换为走势曲线'}
          </span>
        </div>

        <div style={{ display: 'flex', flexDirection: 'column', gap: 14, paddingTop: 6 }}>
          <div>
            <div
              style={{
                display: 'flex',
                justifyContent: 'space-between',
                fontSize: 12.5,
                marginBottom: 6,
              }}
            >
              <span>
                {hasLongTerm ? '金融总资产' : '总资产'}{' '}
                <strong className="num-inline pos">{formatMoney(totalAssetsMinor, reportCurrency)}</strong>
              </span>
              <span>
                {hasLongTerm ? '短期负债' : '总负债'}{' '}
                <strong className={`num-inline ${barDebt > 0 ? 'neg' : ''}`}>
                  {formatMoney(barDebt, reportCurrency)}
                </strong>
              </span>
            </div>
            <div
              style={{
                height: 12,
                borderRadius: 6,
                background: 'var(--bg-subtle)',
                overflow: 'hidden',
                display: 'flex',
              }}
            >
              <div
                style={{
                  width: `${assetPct}%`,
                  background: 'linear-gradient(90deg, #089981, #2962ff)',
                  transition: 'width 0.25s ease',
                }}
              />
              {debtPct > 0 && (
                <div
                  style={{
                    width: `${debtPct}%`,
                    background: '#f23645',
                    transition: 'width 0.25s ease',
                  }}
                />
              )}
            </div>
          </div>

          <div
            style={{
              display: 'grid',
              gridTemplateColumns: '1fr 1fr',
              gap: 10,
              paddingTop: 6,
              borderTop: '1px solid var(--line-hairline)',
            }}
          >
            {hasLongTerm ? (
              <>
                <div>
                  <div className="muted" style={{ fontSize: 11.5 }}>
                    金融净值（不含长期房贷）
                  </div>
                  <div
                    className={`num-inline ${liqNW < 0 ? 'neg' : 'pos'}`}
                    style={{ fontSize: 17, fontWeight: 700, marginTop: 2 }}
                  >
                    {formatMoney(liqNW, reportCurrency)}
                  </div>
                </div>
                <div>
                  <div className="muted" style={{ fontSize: 11.5 }}>
                    长期房贷余额（分期摊还）
                  </div>
                  <div className="num-inline" style={{ fontSize: 17, fontWeight: 700, marginTop: 2 }}>
                    {formatMoney(longTermLiabilitiesMinor, reportCurrency)}
                  </div>
                  <div className="muted" style={{ fontSize: 11, marginTop: 2 }}>
                    规划明年重在月供占收入比
                  </div>
                </div>
              </>
            ) : (
              <>
                <div>
                  <div className="muted" style={{ fontSize: 11.5 }}>
                    资产负债率
                  </div>
                  <div className="num-inline" style={{ fontSize: 18, fontWeight: 700, marginTop: 2 }}>
                    {debtRatio.toFixed(1)}%
                  </div>
                </div>
                <div>
                  <div className="muted" style={{ fontSize: 11.5 }}>
                    净资产占比
                  </div>
                  <div className="num-inline pos" style={{ fontSize: 18, fontWeight: 700, marginTop: 2 }}>
                    {Math.max(0, 100 - debtRatio).toFixed(1)}%
                  </div>
                </div>
              </>
            )}
          </div>
        </div>
      </div>
    );
  }

  // TradingView-style multi-year Area/Line Chart
  const hasAnyLongTerm = points.some((p) => (p.long_term_liabilities_minor ?? 0) > 0);
  const useLiquidCurve = hasAnyLongTerm && curveScope === 'liquid';
  const pointValue = (p: YearOverviewItem) =>
    useLiquidCurve ? (p.liquid_net_worth_minor ?? p.net_worth_minor ?? 0) : (p.net_worth_minor ?? 0);

  const w = 420;
  const h = 152;
  const padX = 28;
  const padY = 20;

  const vals = points.map(pointValue);
  const minVal = Math.min(...vals, 0);
  const maxVal = Math.max(...vals, 1);
  const span = maxVal - minVal || 1;

  const coords = points.map((p, i) => {
    const x = padX + (i / (points.length - 1)) * (w - padX * 2);
    const y = h - padY - ((pointValue(p) - minVal) / span) * (h - padY * 2);
    return { x, y, item: p, val: pointValue(p) };
  });

  const linePath = coords.map((c, i) => `${i === 0 ? 'M' : 'L'} ${c.x} ${c.y}`).join(' ');
  const areaPath = `${linePath} L ${coords[coords.length - 1].x} ${h - padY} L ${coords[0].x} ${h - padY} Z`;

  const isUp = vals[vals.length - 1] >= vals[0];
  const strokeColor = isUp ? '#089981' : '#f23645';
  const focused = hoverIdx !== null ? coords[hoverIdx] : coords.find((c) => c.item.year === activeYear) || coords[coords.length - 1];

  return (
    <div className="chart-card">
      <div className="chart-head" style={{ flexWrap: 'wrap', gap: 6 }}>
        <span className="chart-title">
          {useLiquidCurve ? '跨年金融净值走势' : '跨年净资产走势'}
          {excludedOtherCurrencyCount > 0 && (
            <span className="muted" style={{ fontSize: 11, fontWeight: 400, marginLeft: 6 }}>
              仅同币种 {normReportCurr}
            </span>
          )}
        </span>
        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          {hasAnyLongTerm && (
            <div className="pill-group">
              <button
                type="button"
                className={`pill-btn ${curveScope === 'liquid' ? 'active' : ''}`}
                style={{ padding: '1px 7px', fontSize: 11 }}
                onClick={() => setCurveScope('liquid')}
              >
                金融净值
              </button>
              <button
                type="button"
                className={`pill-btn ${curveScope === 'total' ? 'active' : ''}`}
                style={{ padding: '1px 7px', fontSize: 11 }}
                onClick={() => setCurveScope('total')}
              >
                全口径
              </button>
            </div>
          )}
          <span className="num-inline" style={{ fontSize: 12.5, fontWeight: 600 }}>
            {focused.item.year} 年：{formatMoney(focused.val, focused.item.report_currency)}{' '}
            {focused.item.report_currency}
          </span>
        </div>
      </div>

      <svg width="100%" viewBox={`0 0 ${w} ${h}`} style={{ overflow: 'visible' }}>
        <defs>
          <linearGradient id="tvAreaGrad" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor={strokeColor} stopOpacity="0.28" />
            <stop offset="100%" stopColor={strokeColor} stopOpacity="0.01" />
          </linearGradient>
        </defs>
        {[0, 0.5, 1].map((t) => {
          const gy = padY + t * (h - padY * 2);
          return (
            <line
              key={t}
              x1={padX}
              x2={w - padX}
              y1={gy}
              y2={gy}
              stroke="var(--line-hairline)"
              strokeDasharray="3 4"
            />
          );
        })}
        <path d={areaPath} fill="url(#tvAreaGrad)" />
        <path d={linePath} fill="none" stroke={strokeColor} strokeWidth="2.4" strokeLinecap="round" strokeLinejoin="round" />

        {coords.map((c, i) => {
          const active = c.item.year === focused.item.year;
          return (
            <g
              key={c.item.year}
              style={{ cursor: 'pointer' }}
              onMouseEnter={() => setHoverIdx(i)}
              onMouseLeave={() => setHoverIdx(null)}
              onClick={() => setHoverIdx((cur) => (cur === i ? null : i))}
            >
              <circle
                cx={c.x}
                cy={c.y}
                r={active ? 5.5 : 3.5}
                fill={active ? strokeColor : 'var(--bg-panel)'}
                stroke={strokeColor}
                strokeWidth="2.2"
              />
              <text
                x={c.x}
                y={h - 2}
                textAnchor="middle"
                fill={active ? 'var(--ink-primary)' : 'var(--ink-muted)'}
                fontSize="11"
                fontWeight={active ? 600 : 400}
              >
                {c.item.year}
              </text>
            </g>
          );
        })}
      </svg>
    </div>
  );
};

interface PlanBarProps {
  items: {
    id: string;
    name: string;
    endingCashMinor: number | null;
    newInvestmentMinor: number;
    extraDebtMinor: number;
    selected: boolean;
  }[];
  currency: string;
}

export const PlanScenarioBarChart: React.FC<PlanBarProps> = ({ items, currency }) => {
  const ready = items.some((i) => i.endingCashMinor !== null);
  if (!ready || items.length === 0) return null;

  const maxTotal = Math.max(
    ...items.map((i) => Math.max(0, i.endingCashMinor ?? 0) + i.newInvestmentMinor + i.extraDebtMinor),
    1
  );

  return (
    <div className="chart-card" style={{ marginBottom: 18 }}>
      <div className="chart-head" style={{ flexWrap: 'wrap' }}>
        <span className="chart-title">各方案资金去向对比</span>
        <div style={{ display: 'flex', gap: 10, fontSize: 11.5, flexWrap: 'wrap' }} className="muted">
          <span style={{ display: 'inline-flex', alignItems: 'center', gap: 5 }}>
            <span className="legend-dot" style={{ background: '#089981' }} /> 预计期末现金
          </span>
          <span style={{ display: 'inline-flex', alignItems: 'center', gap: 5 }}>
            <span className="legend-dot" style={{ background: '#2962ff' }} /> 新增投资
          </span>
          <span style={{ display: 'inline-flex', alignItems: 'center', gap: 5 }}>
            <span className="legend-dot" style={{ background: '#ff9800' }} /> 额外还本
          </span>
        </div>
      </div>

      <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
        {items.map((it) => {
          const endPos = Math.max(0, it.endingCashMinor ?? 0);
          const endW = (endPos / maxTotal) * 100;
          const invW = (it.newInvestmentMinor / maxTotal) * 100;
          const debtW = (it.extraDebtMinor / maxTotal) * 100;
          return (
            <div key={it.id} style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
              <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 12.5 }}>
                <span style={{ fontWeight: it.selected ? 700 : 500 }}>
                  {it.name}
                  {it.selected && (
                    <span className="tag tag-stock" style={{ marginLeft: 6, fontSize: 10.5 }}>
                      已选用
                    </span>
                  )}
                </span>
                <span className={`num-inline ${(it.endingCashMinor ?? 0) < 0 ? 'neg' : 'pos'}`} style={{ fontWeight: 600 }}>
                  期末现金 {formatMoney(it.endingCashMinor, currency)} {currency}
                </span>
              </div>
              <div
                style={{
                  height: 10,
                  borderRadius: 5,
                  background: 'var(--bg-subtle)',
                  overflow: 'hidden',
                  display: 'flex',
                  gap: 2,
                }}
              >
                {endW > 0 && <div style={{ width: `${endW}%`, background: '#089981', borderRadius: 3 }} />}
                {invW > 0 && <div style={{ width: `${invW}%`, background: '#2962ff', borderRadius: 3 }} />}
                {debtW > 0 && <div style={{ width: `${debtW}%`, background: '#ff9800', borderRadius: 3 }} />}
              </div>
            </div>
          );
        })}
      </div>
    </div>
  );
};
