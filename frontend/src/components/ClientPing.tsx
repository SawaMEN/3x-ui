import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from 'react';
import { Button, Popover, Tag, Typography, theme } from 'antd';
import { ReloadOutlined, DownOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import {
  clientPingEndpoints,
  clientPingURL,
  runClientPings,
  type ClientPingRoute,
} from '@/lib/clientPing';

type Results = ReadonlyMap<string, number | null>;
const PingContext = createContext<{ values: Results; busy: boolean; refresh: () => void }>({
  values: new Map(),
  busy: false,
  refresh: () => {},
});
export function ClientPingProvider({
  routes,
  children,
}: {
  routes: ClientPingRoute[];
  children: ReactNode;
}) {
  // A page-links heartbeat can change unrelated metadata every few seconds.
  // Keep the current round alive across identical sets and shuffled profiles.
  const key = JSON.stringify(clientPingEndpoints(routes));
  const [snapshot, setSnapshot] = useState<{ key: string; values: Results; busy: boolean }>({
    key: '',
    values: new Map(),
    busy: false,
  });
  const refresh = useRef(() => {});
  useEffect(() => {
    const endpoints = JSON.parse(key) as string[];
    if (!endpoints.length) return;
    let active: AbortController | undefined;
    const stop = () => {
      active?.abort();
      active = undefined;
    };
    const check = () => {
      if (document.hidden || active) return;
      const request = new AbortController();
      active = request;
      setSnapshot({ key, values: new Map(), busy: true });
      void runClientPings(endpoints, request.signal, (endpoint, ms) => {
        if (active === request)
          setSnapshot((prev) => ({
            key,
            values: new Map(prev.values).set(endpoint, ms),
            busy: true,
          }));
      }).finally(() => {
        if (active === request) {
          active = undefined;
          setSnapshot((prev) => ({ ...prev, busy: false }));
        }
      });
    };
    refresh.current = check;
    const visibility = () => (document.hidden ? stop() : check());
    const initial = window.setTimeout(check, 0);
    const interval = window.setInterval(check, 60000);
    window.addEventListener('online', check);
    document.addEventListener('visibilitychange', visibility);
    return () => {
      stop();
      refresh.current = () => {};
      window.clearTimeout(initial);
      window.clearInterval(interval);
      window.removeEventListener('online', check);
      document.removeEventListener('visibilitychange', visibility);
    };
  }, [key]);
  return (
    <PingContext.Provider
      value={{
        values: snapshot.key === key ? snapshot.values : new Map(),
        busy: snapshot.key === key && snapshot.busy,
        refresh: () => refresh.current(),
      }}
    >
      {children}
    </PingContext.Provider>
  );
}

function Result({ endpoint }: { endpoint?: string }) {
  const { t } = useTranslation();
  const { values } = useContext(PingContext);
  if (!endpoint || !clientPingURL(endpoint)) return <Tag>{t('subscription.pingMissing')}</Tag>;
  const ms = values.get(endpoint);
  if (ms === undefined) return <Tag color="processing">{t('subscription.pingPending')}</Tag>;
  if (ms === null) return <Tag color="error">{t('subscription.pingError')}</Tag>;
  return <PingValue ms={ms} />;
}

function PingValue({ ms, min = ms }: { ms: number; min?: number }) {
  const { t } = useTranslation();
  const { token } = theme.useToken();
  const tint = ms <= 100 ? token.colorSuccess : ms <= 250 ? token.colorWarning : token.colorError;
  return (
    <Tag
      color={ms <= 100 ? 'success' : ms <= 250 ? 'warning' : 'error'}
      style={{
        color: 'color-mix(in srgb, ' + tint + ' 46%, ' + token.colorText + ')',
        fontWeight: 650,
        fontVariantNumeric: 'tabular-nums',
      }}
    >
      {min < ms ? `${min}–${ms}` : ms} {t('subscription.pingUnit')}
    </Tag>
  );
}

export function ClientPingRefresh() {
  const { t } = useTranslation();
  const { busy, refresh } = useContext(PingContext);
  return (
    <Button
      type="text"
      size="small"
      loading={busy}
      icon={<ReloadOutlined aria-hidden />}
      aria-label={t('subscription.pingRefresh')}
      title={t('subscription.pingRefresh')}
      onClick={refresh}
    />
  );
}

export function ClientPing({
  route,
  compact = false,
}: {
  route: ClientPingRoute;
  compact?: boolean;
}) {
  const { t } = useTranslation();
  const details = (
    <div style={{ maxWidth: 'min(340px,75vw)', fontSize: 13 }}>
      {route.hops.map((endpoint, index) => (
        <div key={index} style={{ display: 'flex', gap: 8, alignItems: 'center', marginBottom: 6 }}>
          <span style={{ flex: 1, overflowWrap: 'anywhere' }}>
            {index + 1}. {clientPingURL(endpoint)?.host || t('subscription.pingHop')}{' '}
            {index === route.hops.length - 1 && '· ' + t('subscription.pingExit')}
          </span>
          <Result endpoint={endpoint} />
        </div>
      ))}
      <Typography.Text type="secondary">{t('subscription.clientPingHelp')}</Typography.Text>
      {route.hops.includes('') && <div>{t('subscription.pingSetup')}</div>}
      {route.conditional && <div>{t('subscription.pingConditional')}</div>}
      {route.warp && <div>{t('subscription.pingWarp')}</div>}
    </div>
  );
  return (
    <Popover trigger="click" content={details} title={t('subscription.clientPing')}>
      <Button
        type="text"
        size="small"
        style={{
          paddingInline: 0,
          fontSize: 12,
          display: 'inline-flex',
          gap: 4,
          maxWidth: '100%',
          height: 'auto',
          whiteSpace: 'normal',
          flexWrap: 'wrap',
        }}
      >
        {!compact && t('subscription.clientPing')}
        {route.hops.length > 1 && <span>×{route.hops.length}</span>}
        {route.warp && <span>WARP</span>}
        {route.conditional && <span>{t('subscription.pingRule')}</span>}
        <Result endpoint={route.hops.at(-1)} />
        <DownOutlined style={{ fontSize: 9 }} aria-hidden />
      </Button>
    </Popover>
  );
}

export function ClientPingSummary({ routes }: { routes: ClientPingRoute[] }) {
  const { t } = useTranslation();
  const { values } = useContext(PingContext);
  const unique = [...new Map(routes.map((route) => [JSON.stringify(route), route])).values()];
  // Only final hops can contribute to the range. A quick ingress is not a
  // successful exit measurement, even when it is the only hop responding.
  const exits = unique.map((route) => route.hops.at(-1) ?? '').filter(clientPingURL);
  const replies = exits.map((url) => values.get(url)).filter((ms) => typeof ms === 'number');
  const pending = exits.some((url) => !values.has(url));
  const canCheck = routes.some((route) => route.hops.some((hop) => clientPingURL(hop)));
  return (
    <section className="sub-ping sub-client-ping" aria-label={t('subscription.clientPing')}>
      <div className="sub-client-ping-main">
        <strong>{t('subscription.clientPing')}</strong>
        <span role="status">
          {unique.length === 1 ? (
            <ClientPing route={unique[0]} compact />
          ) : replies.length ? (
            <PingValue min={Math.min(...replies)} ms={Math.max(...replies)} />
          ) : (
            t(
              !exits.length
                ? 'subscription.pingMissing'
                : pending
                  ? 'subscription.pingPending'
                  : 'subscription.pingError',
            )
          )}
        </span>
        {canCheck && <ClientPingRefresh />}
      </div>
      {unique.length > 1 && (
        <div className="sub-muted">
          {t('subscription.pingReplies', { received: replies.length, total: unique.length })}{' '}
          {t('subscription.pingInConfigs')}
        </div>
      )}
      <div className="sub-muted">
        {t(exits.length ? 'subscription.clientPingHint' : 'subscription.pingNoEndpoints')}
      </div>
    </section>
  );
}
