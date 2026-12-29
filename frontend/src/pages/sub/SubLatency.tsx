import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Tooltip } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';
import { ClientPing, ClientPingProvider, ClientPingSummary } from '@/components/ClientPing';
import type { ClientPingRoute } from '@/lib/clientPing';
import type { SubPingMode } from '@/schemas/setting';

type ProfilePings = {
  routes: ReadonlyMap<string, ClientPingRoute>;
  nodeMs: ReadonlyMap<string, number>;
};

const ProfilePingContext = createContext<ProfilePings | null>(null);

export function SubscriptionPings({
  mode,
  showSummary,
  routes,
  nodeMs,
  files,
  children,
}: ProfilePings & {
  mode: SubPingMode;
  showSummary: boolean;
  files: SubPageData['clientFiles'];
  children: ReactNode;
}) {
  const server = mode === 'server' || mode === 'both';
  const nodes = mode === 'nodes' || mode === 'both';
  const probes = nodes
    ? [...routes.values(), ...(files ?? []).flatMap((f) => (f.clientPing ? [f.clientPing] : []))]
    : [];
  return (
    <ClientPingProvider routes={probes}>
      {showSummary && server && <SubLatency />}
      {showSummary && (mode === 'nodes' || probes.length > 0) && (
        <ClientPingSummary routes={probes} />
      )}
      <ProfilePingContext.Provider value={nodes ? { routes, nodeMs } : null}>
        {children}
      </ProfilePingContext.Provider>
    </ClientPingProvider>
  );
}

export function ProfilePing({
  profile,
}: {
  profile: string | NonNullable<SubPageData['clientFiles']>[number];
}) {
  const data = useContext(ProfilePingContext);
  if (!data) return null;
  const route = typeof profile === 'string' ? data.routes.get(profile) : profile.clientPing;
  const ms = typeof profile === 'string' ? data.nodeMs.get(profile) : profile.nodeMs;
  return (
    <>
      {route && <ClientPing route={route} />}
      <NodeLatency ms={ms} />
    </>
  );
}

export async function measureSubscriptionPing(signal: AbortSignal): Promise<number> {
  const url = new URL(window.location.href);
  url.search = '?format=ping';
  url.hash = '';
  const samples = [];
  for (let i = 0; i < 3; i++) {
    if (signal.aborted) throw new Error('Ping cancelled');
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

function NodeLatency({ ms }: { ms?: number }) {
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
  const [busy, setBusy] = useState(true);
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
    window.addEventListener('online', refresh);
    document.addEventListener('visibilitychange', onVisibility);
    return () => {
      window.clearTimeout(initial);
      window.clearInterval(interval);
      window.removeEventListener('online', refresh);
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
