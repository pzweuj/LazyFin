import React, { useId } from 'react';

interface IconProps {
  size?: number;
  className?: string;
}

/**
 * LazyFin Brand Logo — a plump, heavy-lidded lazy goldfish lounging in calm water.
 */
export const BrandLogo: React.FC<IconProps> = ({ size = 26, className }) => {
  const uid = useId().replace(/:/g, '');
  const bodyGrad = `lf-body-${uid}`;
  const finGrad = `lf-fin-${uid}`;
  const bellyGrad = `lf-belly-${uid}`;

  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 64 64"
      fill="none"
      aria-hidden="true"
      className={className}
    >
      <defs>
        <linearGradient id={bodyGrad} x1="22" y1="20" x2="50" y2="48" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#ffd166" />
          <stop offset="48%" stopColor="#ff8c38" />
          <stop offset="100%" stopColor="#e85328" />
        </linearGradient>
        <linearGradient id={finGrad} x1="6" y1="22" x2="26" y2="48" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#ffcf70" stopOpacity="0.95" />
          <stop offset="100%" stopColor="#f26b36" stopOpacity="0.88" />
        </linearGradient>
        <linearGradient id={bellyGrad} x1="30" y1="36" x2="46" y2="46" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#fff4d6" stopOpacity="0.9" />
          <stop offset="100%" stopColor="#ffd599" stopOpacity="0.35" />
        </linearGradient>
      </defs>

      {/* Calm water ripple */}
      <path
        d="M14 52.5C23.5 55.5 39.5 55.5 50 52"
        stroke="#8be9f5"
        strokeOpacity="0.38"
        strokeWidth="2.2"
        strokeLinecap="round"
      />

      {/* Lazy drifting bubbles */}
      <circle cx="55" cy="18.5" r="2.7" fill="#dff8ff" fillOpacity="0.72" />
      <circle cx="58.8" cy="11.8" r="1.5" fill="#dff8ff" fillOpacity="0.52" />

      {/* Droopy billowy veil tail */}
      <path
        d="M23 34C16.8 25.5 9.5 23.5 6.5 28.8C5 31.4 9.2 35.5 14 36.6C8.8 38.6 6.2 43.8 9.2 47C12.8 50.6 19.6 44.8 23.6 39.2Z"
        fill={`url(#${finGrad})`}
      />
      <path
        d="M21 35C16.5 31 12 30 9.6 31.8"
        stroke="#fff0c2"
        strokeOpacity="0.6"
        strokeWidth="1.4"
        strokeLinecap="round"
      />
      <path
        d="M21 37.6C16.5 40.2 12.6 43 11 44.6"
        stroke="#fff0c2"
        strokeOpacity="0.48"
        strokeWidth="1.4"
        strokeLinecap="round"
      />

      {/* Soft flopped-back dorsal fin */}
      <path
        d="M25.5 24.5C28.5 16.2 37.8 15.5 42 22.8C36.8 22.3 31 23 25.5 24.5Z"
        fill={`url(#${finGrad})`}
      />

      {/* Plump lounging goldfish body */}
      <path
        d="M20.8 35.6C20.8 25.3 31 20.8 41.8 22.3C49.8 23.5 55 29.2 55 35.3C55 41.7 48.5 46.8 38.6 47.1C28.7 47.3 20.8 42.7 20.8 35.6Z"
        fill={`url(#${bodyGrad})`}
      />

      {/* Soft creamy belly */}
      <path
        d="M26 39.8C31.5 44.8 43.8 45.5 49.8 40.8C44.6 43.4 33 43.2 26 39.8Z"
        fill={`url(#${bellyGrad})`}
      />

      {/* Subtle gill curve */}
      <path
        d="M38.5 29.5C36.4 32.6 36.5 37 39 39.8"
        stroke="#c43f1a"
        strokeOpacity="0.48"
        strokeWidth="1.6"
        strokeLinecap="round"
      />

      {/* Dangling relaxed pectoral fin */}
      <path
        d="M35.5 41.2C31.4 45.6 32.4 51 37.9 49.4C41.4 48.4 42 44.2 39.6 41.3Z"
        fill="#ffbe5c"
        fillOpacity="0.94"
      />

      {/* Sleepy half-lidded eye */}
      <circle cx="46" cy="32.2" r="5.2" fill="#fffdf8" />
      <circle cx="46.8" cy="33.5" r="2.2" fill="#1c1b22" />
      <circle cx="47.6" cy="32.7" r="0.75" fill="#ffffff" />
      {/* Heavy droopy eyelid */}
      <path
        d="M40.6 31.4C43.6 33.1 48.2 32.9 51.4 31C50.7 28.3 48.5 26.6 46 26.6C43.2 26.6 41 28.6 40.6 31.4Z"
        fill="#ef682b"
      />
      <path
        d="M40.4 31.3C43.6 33.2 48.4 33 51.6 30.9"
        stroke="#471d0e"
        strokeWidth="1.9"
        strokeLinecap="round"
      />

      {/* Subtle rosy cheek & chill mouth */}
      <ellipse cx="42.2" cy="37.4" rx="2.4" ry="1.25" fill="#ff5459" fillOpacity="0.42" />
      <path
        d="M50.8 38.4C52.4 39.2 53.8 38.9 54.8 38"
        stroke="#5b2210"
        strokeWidth="1.65"
        strokeLinecap="round"
      />
    </svg>
  );
};

export const IconLedger: React.FC<IconProps> = ({ size = 16, className }) => (
  <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" className={className}>
    <rect x="3" y="4" width="18" height="16" rx="2" />
    <path d="M3 10h18" />
    <path d="M8 15h4" />
    <path d="M15 15h2" />
  </svg>
);

export const IconPivot: React.FC<IconProps> = ({ size = 16, className }) => (
  <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" className={className}>
    <rect x="3" y="3" width="7" height="7" rx="1.5" />
    <rect x="14" y="3" width="7" height="7" rx="1.5" />
    <rect x="3" y="14" width="7" height="7" rx="1.5" />
    <rect x="14" y="14" width="7" height="7" rx="1.5" />
  </svg>
);

export const IconPlan: React.FC<IconProps> = ({ size = 16, className }) => (
  <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" className={className}>
    <path d="M3 20h18" />
    <path d="M6 16v-5" />
    <path d="M12 16V8" />
    <path d="M18 16V5" />
  </svg>
);

export const IconSparkles: React.FC<IconProps> = ({ size = 15, className }) => (
  <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" className={className}>
    <path d="M12 3l1.9 5.3L19 10l-5.1 1.7L12 17l-1.9-5.3L5 10l5.1-1.7L12 3z" />
    <path d="M19 15l.9 2.1L22 18l-2.1.9L19 21l-.9-2.1L16 18l2.1-.9L19 15z" />
  </svg>
);

export const IconTeam: React.FC<IconProps> = ({ size = 16, className }) => (
  <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" className={className}>
    <path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2" />
    <circle cx="9" cy="7" r="3.5" />
    <path d="M22 21v-2a4 4 0 0 0-3-3.87" />
    <path d="M16 3.13a3.5 3.5 0 0 1 0 6.75" />
  </svg>
);

export const IconRefresh: React.FC<IconProps> = ({ size = 14, className }) => (
  <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" className={className}>
    <path d="M21 12a9 9 0 1 1-2.64-6.36" />
    <path d="M21 3v6h-6" />
  </svg>
);

export const IconSettings: React.FC<IconProps> = ({ size = 15, className }) => (
  <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" className={className}>
    <circle cx="12" cy="12" r="3" />
    <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z" />
  </svg>
);

export const IconDatabase: React.FC<IconProps> = ({ size = 15, className }) => (
  <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" className={className}>
    <ellipse cx="12" cy="5" rx="9" ry="3" />
    <path d="M21 12c0 1.66-4 3-9 3s-9-1.34-9-3" />
    <path d="M3 5v14c0 1.66 4 3 9 3s9-1.34 9-3V5" />
  </svg>
);

export const IconSun: React.FC<IconProps> = ({ size = 15, className }) => (
  <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" className={className}>
    <circle cx="12" cy="12" r="4" />
    <path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M4.93 19.07l1.41-1.41M17.66 6.34l1.41-1.41" />
  </svg>
);

export const IconMoon: React.FC<IconProps> = ({ size = 15, className }) => (
  <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" className={className}>
    <path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" />
  </svg>
);

export const IconUser: React.FC<IconProps> = ({ size = 14, className }) => (
  <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" className={className}>
    <path d="M20 21v-2a4 4 0 0 0-4-4H8a4 4 0 0 0-4 4v2" />
    <circle cx="12" cy="7" r="4" />
  </svg>
);

export const IconLock: React.FC<IconProps> = ({ size = 15, className }) => (
  <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" className={className}>
    <rect x="4" y="11" width="16" height="10" rx="2" />
    <path d="M8 11V7a4 4 0 0 1 8 0v4" />
  </svg>
);

export const IconChevronDown: React.FC<IconProps> = ({ size = 14, className }) => (
  <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" className={className}>
    <path d="M6 9l6 6 6-6" />
  </svg>
);

export const IconPanelLeft: React.FC<IconProps> = ({ size = 15, className }) => (
  <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" className={className}>
    <rect x="3" y="3" width="18" height="18" rx="2" />
    <path d="M9 3v18" />
  </svg>
);
