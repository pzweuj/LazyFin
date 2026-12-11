const ZERO_DECIMAL_CURRENCIES = new Set(['JPY', 'KRW']);

export function currencyDigits(currency: string): number {
  return ZERO_DECIMAL_CURRENCIES.has((currency || 'CNY').toUpperCase()) ? 0 : 2;
}

export function formatMoney(
  minor: number | undefined | null,
  currency = 'CNY',
  options?: { showCurrency?: boolean; showSign?: boolean }
): string {
  if (minor === undefined || minor === null) return '—';
  const digits = currencyDigits(currency);
  const divisor = digits === 0 ? 1 : 100;
  const val = minor / divisor;
  const neg = val < 0;
  const abs = Math.abs(val);
  const formatted = abs.toLocaleString('zh-CN', {
    minimumFractionDigits: digits === 0 ? 0 : abs % 1 === 0 ? 0 : 2,
    maximumFractionDigits: digits,
  });
  const sign = neg ? '-' : options?.showSign && val > 0 ? '+' : '';
  const suffix = options?.showCurrency ? ` ${currency.toUpperCase()}` : '';
  return `${sign}${formatted}${suffix}`;
}

export function minorToInputString(minor: number | undefined | null, currency = 'CNY'): string {
  if (minor === undefined || minor === null) return '';
  const digits = currencyDigits(currency);
  if (digits === 0) return String(minor);
  const val = minor / 100;
  return Number.isInteger(val) ? String(val) : val.toFixed(2);
}

// Exact string-based decimal parser matching Go's big.Rat half-away-from-zero rounding (no IEEE-754 float drift).
export function inputStringToMinor(raw: string, currency = 'CNY'): number | null {
  const cleaned = raw.replace(/,/g, '').trim();
  if (!cleaned || cleaned.length > 32) return null;
  const m = cleaned.match(/^([+-])?(?:(\d+)(?:\.(\d*))?|\.(\d+))$/);
  if (!m) return null;

  const neg = m[1] === '-';
  const intPart = m[2] || '0';
  const fracPart = m[3] ?? m[4] ?? '';
  const digits = currencyDigits(currency);

  const paddedFrac = fracPart.padEnd(digits + 1, '0');
  const keptFrac = digits > 0 ? paddedFrac.slice(0, digits) : '';
  const nextDigit = Number(paddedFrac[digits] || '0');

  let combined = BigInt(intPart + keptFrac);
  if (nextDigit >= 5) {
    combined += 1n;
  }
  if (neg && combined !== 0n) {
    combined = -combined;
  }
  if (combined > BigInt(Number.MAX_SAFE_INTEGER) || combined < BigInt(Number.MIN_SAFE_INTEGER)) {
    return null;
  }
  return Number(combined);
}

export function formatRateMicro(rateMicro: number | undefined | null): string {
  if (!rateMicro || rateMicro <= 0) return '';
  return String(Number((rateMicro / 1_000_000).toFixed(6)));
}

export function isLiabilityCategory(cat: string): boolean {
  return cat === 'debt' || cat === 'long_term_debt';
}

export function categoryLabel(cat: string): string {
  const map: Record<string, string> = {
    cash: '现金',
    stock: '股票',
    fund: '基金',
    other_asset: '其他资产',
    debt: '短期/其他负债',
    long_term_debt: '长期房贷/按揭',
    unclassified: '未分类',
    salary: '工资薪金',
    bonus: '奖金分红',
    other_income: '其他收入',
    living: '生活开支',
    insurance: '保费',
    mortgage: '房贷/月供',
    travel: '旅行/大额消费',
    other_expense: '其他支出',
    investment_transfer: '投资调配',
    debt_repayment: '提前还本',
  };
  return map[cat] || cat || '未分类';
}

export function categoryTagClass(cat: string): string {
  switch (cat) {
    case 'cash':
      return 'tag tag-cash';
    case 'stock':
      return 'tag tag-stock';
    case 'fund':
      return 'tag tag-fund';
    case 'debt':
      return 'tag tag-debt';
    case 'long_term_debt':
      return 'tag tag-neutral';
    case 'unclassified':
      return 'tag tag-warn';
    default:
      return 'tag tag-neutral';
  }
}

export function directionLabel(dir: string): string {
  if (dir === 'income') return '收入';
  if (dir === 'allocation') return '资金调配';
  return '现金支出';
}

export function sourceTypeLabel(st: string): string {
  const map: Record<string, string> = {
    manual: '手工录入',
    agent: '对话整理',
    carry_over: '沿用上年',
    derived_remainder: '自动余项',
  };
  return map[st] || st;
}

export function formatDateShort(iso?: string): string {
  if (!iso) return '—';
  return iso.slice(0, 10);
}

export function formatDateTimeShort(iso?: string): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) {
    return iso.slice(0, 10);
  }
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, '0');
  const day = String(d.getDate()).padStart(2, '0');
  const hh = String(d.getHours()).padStart(2, '0');
  const mm = String(d.getMinutes()).padStart(2, '0');
  return `${y}-${m}-${day} ${hh}:${mm}`;
}

export function formatVersionLabel(ver?: {
  status?: string;
  archive_date?: string;
  daily_seq?: number;
  version_no?: number;
  version_label?: string;
  archived_at?: string;
} | null): string {
  if (!ver) return '草稿';
  if (ver.version_label && ver.version_label.trim()) {
    return ver.version_label.trim();
  }
  if (ver.status === 'archived') {
    const d = (ver.archive_date || '').trim() || (ver.archived_at ? ver.archived_at.slice(0, 10) : '');
    if (d) {
      const seq = ver.daily_seq && ver.daily_seq > 0 ? ver.daily_seq : 1;
      return `${d} 第${seq}版`;
    }
    return ver.version_no ? `v${ver.version_no}` : '已归档';
  }
  return (ver.version_no ?? 1) > 1 ? '修订草稿' : '草稿';
}

export function nextArchiveLabelPreview(
  versions: Array<{
    status?: string;
    archive_date?: string;
    daily_seq?: number;
    archived_at?: string;
  }>
): string {
  const today = todayISO();
  let maxSeq = 0;
  for (const v of versions) {
    if (v.status !== 'archived') continue;
    const d = (v.archive_date || '').trim() || (v.archived_at ? v.archived_at.slice(0, 10) : '');
    if (d === today) {
      const seq = v.daily_seq && v.daily_seq > 0 ? v.daily_seq : 1;
      if (seq > maxSeq) maxSeq = seq;
    }
  }
  return `${today} 第${maxSeq + 1}版`;
}

export function todayISO(): string {
  const d = new Date();
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, '0');
  const day = String(d.getDate()).padStart(2, '0');
  return `${y}-${m}-${day}`;
}

export function makeIdempotencyKey(): string {
  if (typeof crypto !== 'undefined' && crypto.randomUUID) {
    return crypto.randomUUID();
  }
  return `req-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`;
}

export const CURRENCY_OPTIONS = [
  'CNY',
  'USD',
  'HKD',
  'EUR',
  'GBP',
  'JPY',
  'SGD',
  'AUD',
  'CAD',
  'CHF',
  'TWD',
  'KRW',
];

export function buildCurrencyOptions(...extras: Array<string | undefined | null>): string[] {
  const list = [...CURRENCY_OPTIONS];
  for (const raw of extras) {
    const code = (raw || '').trim().toUpperCase();
    if (code && !list.includes(code)) {
      list.push(code);
    }
  }
  return list;
}

export const ASSET_CATEGORIES = [
  { value: 'cash', label: '现金' },
  { value: 'stock', label: '股票' },
  { value: 'fund', label: '基金' },
  { value: 'other_asset', label: '其他资产' },
  { value: 'debt', label: '短期/其他负债' },
  { value: 'long_term_debt', label: '长期房贷/按揭' },
];

export const CASHFLOW_CATEGORIES: Record<string, { value: string; label: string }[]> = {
  income: [
    { value: 'salary', label: '工资薪金' },
    { value: 'bonus', label: '奖金分红' },
    { value: 'other_income', label: '其他收入' },
  ],
  expense: [
    { value: 'living', label: '生活开支' },
    { value: 'insurance', label: '保费' },
    { value: 'mortgage', label: '房贷/月供' },
    { value: 'travel', label: '旅行/大额消费' },
    { value: 'other_expense', label: '其他支出' },
  ],
  allocation: [
    { value: 'investment_transfer', label: '投资调配' },
    { value: 'debt_repayment', label: '提前还本' },
  ],
};
