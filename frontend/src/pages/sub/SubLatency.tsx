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
import { samplePing, schedulePing, type ClientPingRoute } from '@/lib/clientPing';
import PingBadge, { PingOptionsContext, usePingDescription } from '@/components/PingBadge';
import { pingProfileGroup } from './subscriptionProfiles';
import type { TelegramProxyProfile } from '@/generated/types';
import type { SubPingMode, SubPingMethod } from '@/schemas/setting';

type ProfilePings = {
  routes: ReadonlyMap<string, ClientPingRoute>;
  nodeMs: ReadonlyMap<string, number>;
};
type PingOptions = NonNullable<SubPageData['subPing']>;
const defaults: PingOptions = {
  source: 'both',
  method: 'median',
  style: 'signal',
  interval: 60,
  configs: true,
  amnezia: true,
  telegram: true,
};

const ProfilePingContext = createContext<(ProfilePings & { options: PingOptions }) | null>(null);

export function SubscriptionPings({
  mode,
  options = defaults,
  showSummary,
  hasSelectedProfiles = true,
  routes,
  nodeMs,
  files,
  telegram = [],
  children,
}: ProfilePings & {
  mode: SubPingMode;
  options?: PingOptions;
  showSummary: boolean;
  hasSelectedProfiles?: boolean;
  files: SubPageData['clientFiles'];
  telegram?: TelegramProxyProfile[];
  children: ReactNode;
}) {
  const { t } = useTranslation();
  const server = mode === 'server' || mode === 'both';
  const nodes =
    (mode === 'nodes' || mode === 'both') &&
    hasSelectedProfiles &&
    (options.configs || options.amnezia || options.telegram);
  const browser = nodes && options.source !== 'panel';
  const panel = nodes && options.source !== 'browser';
  // Filter before scheduling and summarising, including stale metadata
  // from a previous page-links or Telegram response.
  const allowed = (link: string) => options[pingProfileGroup(link)];
  const activeRoutes = new Map<string, ClientPingRoute>();
  const activeMs = new Map<string, number>();
  if (browser) for (const [link, route] of routes) if (allowed(link)) activeRoutes.set(link, route);
  if (panel) for (const [link, ms] of nodeMs) if (allowed(link) && ms > 0) activeMs.set(link, ms);
  if (nodes && options.telegram) {
    for (const profile of telegram) {
      if (browser && profile.pingEndpoint && !activeRoutes.has(profile.link)) {
        activeRoutes.set(profile.link, { hops: [profile.pingEndpoint] });
      }
      if (panel && profile.nodeMs && profile.nodeMs > 0 && !activeMs.has(profile.link)) {
        activeMs.set(profile.link, profile.nodeMs);
      }
    }
  }
  const enabledFiles = nodes && options.configs ? (files ?? []) : [];
  const probes = [...activeRoutes.values()];
  const ms = [...activeMs.values()];
  for (const file of enabledFiles) {
    if (browser && file.clientPing) probes.push(file.clientPing);
    if (panel && file.nodeMs && file.nodeMs > 0) ms.push(file.nodeMs);
  }
  return (
    <PingOptionsContext.Provider value={options}>
      <ClientPingProvider routes={probes}>
        {showSummary && server && <SubLatency />}
        {showSummary && browser && probes.length > 0 && <ClientPingSummary routes={probes} />}
        {showSummary && panel && !browser && ms.length > 0 && (
          <section className="sub-ping" aria-label={t('subscription.nodePing')}>
            <Tooltip title={t('subscription.panelPingHint')}>
              <span className="sub-ping-label">{t('subscription.nodePing')}</span>
            </Tooltip>
            <PingBadge min={Math.min(...ms)} ms={Math.max(...ms)} />
          </section>
        )}
        {showSummary && mode === 'nodes' && nodes && !probes.length && !ms.length && (
          <div className="sub-ping sub-muted">
            {t(browser ? 'subscription.pingNoEndpoints' : 'subscription.panelPingMissing')}
          </div>
        )}
        <ProfilePingContext.Provider
          value={nodes ? { routes: activeRoutes, nodeMs: activeMs, options } : null}
        >
          {children}
        </ProfilePingContext.Provider>
      </ClientPingProvider>
    </PingOptionsContext.Provider>
  );
}

export function ProfilePing({
  profile,
}: {
  profile: string | NonNullable<SubPageData['clientFiles']>[number];
}) {
  const data = useContext(ProfilePingContext);
  const { t } = useTranslation();
  if (!data || !data.options[typeof profile === 'string' ? pingProfileGroup(profile) : 'configs'])
    return null;
  const route = typeof profile === 'string' ? data.routes.get(profile) : profile.clientPing;
  const ms = typeof profile === 'string' ? data.nodeMs.get(profile) : profile.nodeMs;
  const { source } = data.options;
  const device = source !== 'panel' && route;
  const heartbeat = source !== 'browser' && ms && ms > 0;
  if (!device && !heartbeat)
    return (
      <span className="sub-node-latency">
        {t(source === 'panel' ? 'subscription.panelPingMissing' : 'subscription.pingMissing')}
      </span>
    );
  return (
    <>
      {device && <ClientPing route={device} />}
      {heartbeat ? (
        <span className="sub-node-latency">
          {t('subscription.nodePing')} <PingBadge ms={ms} />
        </span>
      ) : null}
    </>
  );
}

export async function measureSubscriptionPing(
  signal: AbortSignal,
  method: SubPingMethod = 'median',
): Promise<number> {
  const url = new URL(window.location.href);
  url.search = '?format=ping';
  url.hash = '';
  return samplePing(method, signal, async () => {
    const start = performance.now();
    const response = await fetch(url, {
      signal,
      mode: 'same-origin',
      cache: 'no-store',
      redirect: 'error',
      referrerPolicy: 'no-referrer',
    });
    if (response.status !== 204) throw new Error('Ping unavailable');
    return performance.now() - start;
  });
}

export default function SubLatency() {
  const { t } = useTranslation();
  const { method, interval } = useContext(PingOptionsContext);
  const description = usePingDescription();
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
      const value = await measureSubscriptionPing(controller.signal, method);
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
  }, [method]);
  useEffect(() => {
    const stop = () => {
      if (!request.current) return false;
      request.current.abort();
      request.current = null;
      return true;
    };
    return schedulePing(interval, refresh, stop);
  }, [refresh, interval]);

  return (
    <section className="sub-ping" aria-label={t('subscription.pingLabel')}>
      <Tooltip title={description}>
        <span className="sub-ping-label">{t('subscription.pingLabel')}</span>
      </Tooltip>
      <span role="status">
        {ms !== null ? (
          <PingBadge ms={ms} />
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
