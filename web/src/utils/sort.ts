import { currencyDigits } from './format';

export type SortDir = 'asc' | 'desc';

export interface SortState<K extends string = string> {
  key: K;
  dir: SortDir;
}

/**
 * Click-to-sort cycle: first click sorts ascending ('asc'), second click sorts descending ('desc').
 */
export function nextSortState<K extends string>(
  prev: SortState<K> | null,
  key: K
): SortState<K> {
  if (prev && prev.key === key) {
    return { key, dir: prev.dir === 'asc' ? 'desc' : 'asc' };
  }
  return { key, dir: 'asc' };
}

const textCollator = new Intl.Collator('zh-CN', {
  numeric: true,
  sensitivity: 'base',
});

/**
 * Compares two optional numbers; missing/NaN values are always placed at the bottom.
 */
export function compareNumber(
  a: number | null | undefined,
  b: number | null | undefined,
  dir: SortDir
): number {
  const aValid = a !== null && a !== undefined && Number.isFinite(a);
  const bValid = b !== null && b !== undefined && Number.isFinite(b);
  if (!aValid && !bValid) return 0;
  if (!aValid) return 1;
  if (!bValid) return -1;
  const diff = a - b;
  return dir === 'asc' ? diff : -diff;
}

/**
 * Compares two optional strings using locale-aware zh-CN collation; blank strings stay at the bottom.
 */
export function compareText(
  a: string | null | undefined,
  b: string | null | undefined,
  dir: SortDir
): number {
  const sa = (a ?? '').trim();
  const sb = (b ?? '').trim();
  if (!sa && !sb) return 0;
  if (!sa) return 1;
  if (!sb) return -1;
  const cmp = textCollator.compare(sa, sb);
  return dir === 'asc' ? cmp : -cmp;
}

/**
 * Converts a minor-unit amount to its major-unit numeric value for accurate cross-currency numeric sorting
 * (e.g. JPY has 0 decimal digits while CNY/USD have 2).
 */
export function minorToMajorNumber(
  minor: number | null | undefined,
  currency = 'CNY'
): number | null {
  if (minor === null || minor === undefined || !Number.isFinite(minor)) return null;
  const divisor = currencyDigits(currency) === 0 ? 1 : 100;
  return minor / divisor;
}
