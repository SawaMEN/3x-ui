import { useCallback, useEffect, useRef, useState } from 'react';
import { Alert, Button, Card, Space, Tag, Typography } from 'antd';
import { HttpUtil } from '@/utils';

type Route = {
  upstream_id: number;
  route_kind: string;
  healthy: boolean | null;
  effective_latency_ms: number | null;
  last_check_age_secs: number | null;
  dc?: { dc: number; latency_ema_ms: number | null; ip_preference: string }[];
};
type MiddleDC = {
  dc: number;
  alive_writers: number | null;
  required_writers: number | null;
  fresh_alive_writers: number | null;
  rtt_ms: number | null;
  coverage_pct: number | null;
};
type Instance = {
  inboundId: number;
  tag: string;
  routed: boolean;
  running: boolean;
  health?: {
    ready: boolean | null;
    reason?: string;
    healthy_upstreams: number | null;
    total_upstreams: number | null;
  };
  upstreams?: { enabled: boolean | null; reason?: string; upstreams?: Route[] };
  middle?: { middle_proxy_enabled: boolean | null; reason?: string; dcs?: MiddleDC[] };
  errors?: string[];
};
type Snapshot = { checkedAt: string; instances: Instance[] };
const ms = (n: number | null | undefined) => (n == null ? '—' : `${Math.round(n)} мс`);

export default function TelemtDCDiagnostics() {
  const [snapshot, setSnapshot] = useState<Snapshot>();
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const pending = useRef<AbortController | null>(null);
  const refresh = useCallback(async () => {
    if (pending.current) return;
    const controller = new AbortController();
    pending.current = controller;
    setLoading(true);
    try {
      const result = await HttpUtil.get<Snapshot>('/panel/api/telemt/diagnostics/dcs', undefined, {
        signal: controller.signal,
        silent: true,
      });
      if (controller.signal.aborted) return;
      if (result?.success && Array.isArray(result.obj?.instances)) {
        setSnapshot(result.obj);
        setError('');
      } else setError(result?.msg || 'Диагностика недоступна');
    } catch (cause) {
      if (!controller.signal.aborted)
        setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      if (pending.current === controller) pending.current = null;
      if (!controller.signal.aborted) setLoading(false);
    }
  }, []);
  useEffect(() => {
    const timer = window.setTimeout(() => void refresh(), 0);
    const interval = window.setInterval(() => {
      if (!document.hidden) void refresh();
    }, 30000);
    return () => {
      window.clearTimeout(timer);
      window.clearInterval(interval);
      pending.current?.abort();
      pending.current = null;
    };
  }, [refresh]);
  return (
    <Card
      className="telemt-card"
      title="Связь с дата-центрами Telegram"
      extra={
        <Button size="small" loading={loading} onClick={() => void refresh()}>
          Проверить
        </Button>
      }
    >
      <Space orientation="vertical" style={{ width: '100%' }} size={12}>
        <Typography.Text type="secondary">
          Локальные обычные MTProto-подключения. Данные самого Telemt, не внешняя проверка
          доступности прокси.
        </Typography.Text>
        {error && <Alert type="warning" title={error} showIcon />}
        {snapshot && !snapshot.instances.length && (
          <Typography.Text type="secondary">
            Нет запущенных управляемых MTProto-подключений.
          </Typography.Text>
        )}
        {snapshot?.instances.map((item) => (
          <div key={item.inboundId}>
            <Space wrap>
              <Typography.Text strong>{item.tag || `MTProto #${item.inboundId}`}</Typography.Text>
              <Tag
                color={
                  !item.running
                    ? 'default'
                    : item.health?.ready === true
                      ? 'green'
                      : item.health?.ready === false
                        ? 'orange'
                        : 'default'
                }
              >
                {!item.running
                  ? 'Остановлен'
                  : item.health?.ready === true
                    ? 'Готов'
                    : item.health?.ready === false
                      ? 'Не готов'
                      : 'Нет данных'}
              </Tag>
              <Tag>{item.routed ? 'Через ядро' : 'Прямой маршрут'}</Tag>
              {item.health?.total_upstreams != null && (
                <Typography.Text>
                  Маршруты: {item.health.healthy_upstreams ?? '—'}/{item.health.total_upstreams}
                </Typography.Text>
              )}
            </Space>
            {item.health?.reason && (
              <div>
                <Typography.Text type="warning">{item.health.reason}</Typography.Text>
              </div>
            )}
            {item.upstreams?.upstreams?.map((route) => (
              <div key={route.upstream_id} style={{ marginTop: 6 }}>
                <Space wrap>
                  <Tag
                    color={
                      route.healthy === true
                        ? 'green'
                        : route.healthy === false
                          ? 'orange'
                          : 'default'
                    }
                  >
                    {route.route_kind} #{route.upstream_id}
                  </Tag>
                  <Typography.Text type="secondary">
                    RTT: {ms(route.effective_latency_ms)} · возраст проверки:{' '}
                    {route.last_check_age_secs ?? '—'} с
                  </Typography.Text>
                  {route.dc?.map((dc) => (
                    <Tag key={dc.dc}>
                      DC {dc.dc}: {ms(dc.latency_ema_ms)}
                    </Tag>
                  ))}
                </Space>
              </div>
            ))}
            {item.middle?.middle_proxy_enabled && (
              <Space wrap style={{ marginTop: 6 }}>
                {item.middle.dcs?.map((dc) => (
                  <Tag key={dc.dc}>
                    DC {dc.dc}: {dc.alive_writers ?? '—'}/{dc.required_writers ?? '—'} соединений ·{' '}
                    {ms(dc.rtt_ms)}
                  </Tag>
                ))}
              </Space>
            )}
            {item.upstreams?.reason && (
              <div>
                <Typography.Text type="secondary">{item.upstreams.reason}</Typography.Text>
              </div>
            )}
            {item.errors?.map((msg) => (
              <div key={msg}>
                <Typography.Text type="warning">{msg}</Typography.Text>
              </div>
            ))}
          </div>
        ))}
        {snapshot && (
          <Typography.Text type="secondary">
            Снимок: {new Date(snapshot.checkedAt).toLocaleTimeString()}
          </Typography.Text>
        )}
      </Space>
    </Card>
  );
}
