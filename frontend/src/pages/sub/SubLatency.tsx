import { useCallback, useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Tooltip } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';

export async function measureSubscriptionPing(signal: AbortSignal): Promise<number> {
  const url = new URL(window.location.href);
  url.search = '?format=ping';
  url.hash = '';
  const samples = [];
  for (let i = 0; i < 3; i++) {
    const start = performance.now();
    const response = await fetch(url, {
      signal,
      mode: 'same-origin',
      cache: 'no-store',
      redirect: 'error',
      referrerPolicy: 'no-referrer',
    });
    if (response.status !== 204) throw new Error('Ping unavailable');
    samples.push(performance.now() - start);
  }
  return Math.max(1, Math.round(samples.sort((a, b) => a - b)[1]));
}

function Meter({ ms }: { ms: number }) {
  const { t } = useTranslation();
  const level = ms <= 100 ? 'fast' : ms <= 250 ? 'medium' : 'slow';
  return (
    <span className={`sub-ping-value sub-ping-${level}`}>
      <span className="sub-ping-bars" aria-hidden>
        <i />
        <i />
        <i />
      </span>
      <bdi>
        {ms} {t('subscription.pingUnit')}
      </bdi>
    </span>
  );
}

export function NodeLatency({ ms }: { ms?: number }) {
  const { t } = useTranslation();
  if (!ms || ms < 0) return null;
  return (
    <span className="sub-node-latency">
      {t('subscription.nodePing')} <Meter ms={ms} />
    </span>
  );
}

export default function SubLatency() {
  const { t } = useTranslation();
  const [ms, setMs] = useState<number | null>(null);
  const [busy, setBusy] = useState(false);
  const request = useRef<AbortController | null>(null);
  const refresh = useCallback(async () => {
    if (request.current || document.hidden) return;
    const controller = new AbortController();
    request.current = controller;
    setBusy(true);
    const timeout = window.setTimeout(() => controller.abort(), 6500);
    try {
      const value = await measureSubscriptionPing(controller.signal);
      if (request.current === controller) setMs(value);
    } catch {
      if (request.current === controller) setMs(null);
    } finally {
      window.clearTimeout(timeout);
      if (request.current === controller) {
        request.current = null;
        setBusy(false);
      }
    }
  }, []);
  useEffect(() => {
    const onVisibility = () => {
      if (document.hidden) request.current?.abort();
      else void refresh();
    };
    const initial = window.setTimeout(refresh, 0);
    const interval = window.setInterval(refresh, 60_000);
    document.addEventListener('visibilitychange', onVisibility);
    return () => {
      window.clearTimeout(initial);
      window.clearInterval(interval);
      document.removeEventListener('visibilitychange', onVisibility);
      request.current?.abort();
      request.current = null;
    };
  }, [refresh]);

  return (
    <section className="sub-ping" aria-label={t('subscription.pingLabel')}>
      <Tooltip title={t('subscription.pingHint')}>
        <span className="sub-ping-label">{t('subscription.pingLabel')}</span>
      </Tooltip>
      <span role="status">
        {ms !== null ? (
          <Meter ms={ms} />
        ) : (
          t(busy ? 'subscription.pingPending' : 'subscription.pingError')
        )}
      </span>
      <Button
        type="text"
        size="small"
        loading={busy}
        icon={<ReloadOutlined aria-hidden />}
        aria-label={t('subscription.pingRefresh')}
        title={t('subscription.pingRefresh')}
        onClick={refresh}
      />
    </section>
  );
}
