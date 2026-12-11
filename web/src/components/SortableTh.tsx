import React from 'react';
import type { SortState } from '../utils/sort';

interface SortableThProps<K extends string> {
  label: React.ReactNode;
  sortKey: K;
  sort: SortState<K> | null;
  onSort: (key: K) => void;
  align?: 'left' | 'right';
  style?: React.CSSProperties;
}

export function SortableTh<K extends string>({
  label,
  sortKey,
  sort,
  onSort,
  align = 'left',
  style,
}: SortableThProps<K>) {
  const active = sort?.key === sortKey;
  const dir = active ? sort.dir : null;

  return (
    <th
      className={`${align === 'right' ? 'num ' : ''}th-sortable ${active ? 'is-sorted' : ''}`}
      style={style}
      aria-sort={dir === 'asc' ? 'ascending' : dir === 'desc' ? 'descending' : 'none'}
    >
      <button
        type="button"
        className={`th-sort-btn ${align === 'right' ? 'is-right' : ''}`}
        onClick={() => onSort(sortKey)}
        title={
          dir === 'asc'
            ? '当前正序，点击切换倒序'
            : dir === 'desc'
              ? '当前倒序，点击切换正序'
              : '点击按此列正序排列'
        }
      >
        <span className="th-sort-label">{label}</span>
        <span className="th-sort-icons" aria-hidden="true">
          <span className={`th-sort-arrow ${dir === 'asc' ? 'active' : ''}`}>▲</span>
          <span className={`th-sort-arrow ${dir === 'desc' ? 'active' : ''}`}>▼</span>
        </span>
      </button>
    </th>
  );
}
