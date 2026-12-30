import { createContext, useContext } from 'react';
import { useTranslation } from 'react-i18next';
import type { SubPingStyle } from '@/schemas/setting';
import './PingBadge.css';

type Options = Pick<NonNullable<SubPageData['subPing']>, 'style' | 'method' | 'interval'>;
export const PingOptionsContext = createContext<Options>({
  style: 'signal',
  method: 'median',
  interval: 60,
});

export function usePingDescription() {
  const { t } = useTranslation();
  const { method, interval } = useContext(PingOptionsContext);
  return t('subscription.pingHint', {
    method: t(`subscription.pingMethods.${method}`),
    interval: interval
      ? t('subscription.pingEvery', { seconds: interval })
      : t('subscription.pingOnce'),
  });
}

function PingIcon({ variant, ms }: { variant: SubPingStyle; ms: number }) {
  if (variant === 'minimal') return <span className="ping-dot" aria-hidden />;
  if (variant === 'pulse')
    return (
      <svg
        aria-hidden
        width="27"
        height="16"
        viewBox="0 0 28 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.8"
        strokeLinecap="round"
        strokeLinejoin="round"
      >
        <path d="M1 9h6l3-6 4.5 11 3.5-9 2.5 4H27" />
      </svg>
    );
  if (variant === 'gauge')
    return (
      <svg
        aria-hidden
        width="21"
        height="17"
        viewBox="0 0 24 20"
        fill="none"
        stroke="currentColor"
        strokeLinecap="round"
      >
        <path d="M2 14a10 10 0 0 1 20 0" opacity=".22" strokeWidth="3" />
        <path
          d="M2 14a10 10 0 0 1 20 0"
          pathLength="100"
          strokeDasharray={`${Math.min(100, Math.max(4, ms / 4))} 100`}
          strokeWidth="3"
        />
        <path
          d="M12 14H5.5"
          strokeWidth="2"
          transform={`rotate(${Math.min(180, ms * 0.45)} 12 14)`}
        />
        <circle cx="12" cy="14" r="1.8" fill="currentColor" />
      </svg>
    );
  return (
    <span className="ping-bars" aria-hidden>
      <i />
      <i />
      <i />
      <i />
    </span>
  );
}

export default function PingBadge({
  ms,
  min = ms,
  variant,
}: {
  ms: number;
  min?: number;
  variant?: SubPingStyle;
}) {
  const { t } = useTranslation();
  const options = useContext(PingOptionsContext);
  const look = variant ?? options.style;
  const level = ms <= 100 ? 'fast' : ms <= 250 ? 'medium' : 'slow';
  return (
    <span className={`ping-badge ping-${look} ping-${level}`}>
      <PingIcon variant={look} ms={ms} />
      <bdi>
        {min < ms ? `${min}–${ms}` : ms} {t('subscription.pingUnit')}
      </bdi>
    </span>
  );
}
