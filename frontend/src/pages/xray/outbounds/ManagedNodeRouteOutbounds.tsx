import { useEffect, useMemo, useState } from 'react';
import { Card, Table, Tag, Typography } from 'antd';
import { ClientPing, ClientPingProvider, ClientPingRefresh } from '@/components/ClientPing';
import type { ClientPingRoute } from '@/lib/clientPing';
import { HttpUtil } from '@/utils';
import type { RouteRecord, RoutingEngine } from '../routing/quick-routing';
import { managedNodeRoutes, type ManagedNodeRoute } from './managed-node-routes';

interface NodeRouteTarget {
  clientPing?: ClientPingRoute;
  tag: string;
  nodeName: string;
  remark: string;
  protocol: string;
  available: boolean;
  reason?: string;
}

interface Props {
  engine: RoutingEngine;
  rules: RouteRecord[];
  final?: string;
}

// Managed cascade destinations exist only in the generated core configuration.
// Show their public metadata here, not the service credentials or the raw
// generated outbound (both are intentionally absent from the editor template).
export default function ManagedNodeRouteOutbounds({ engine, rules, final }: Props) {
  const routes = useMemo(() => managedNodeRoutes(rules, engine, final), [rules, engine, final]);
  const routeKey = engine + ':' + routes.map((route) => route.tag).join(',');
  const [result, setResult] = useState<{
    key: string;
    targets: NodeRouteTarget[];
    success: boolean;
  } | null>(null);
  const status = result?.key !== routeKey ? 'loading' : result.success ? 'ready' : 'error';
  const targets = status === 'ready' ? result?.targets : null;

  useEffect(() => {
    if (routes.length === 0) return;
    let active = true;
    let pending = false;
    const load = () => {
      if (!active || document.hidden || pending) return;
      pending = true;
      void HttpUtil.get<NodeRouteTarget[]>(
        '/panel/api/xray/node-route/targets?core=' + encodeURIComponent(engine),
        undefined,
        { silent: true },
      )
        .then((response) => {
          if (!active) return;
          if (response?.success && Array.isArray(response.obj)) {
            setResult({ key: routeKey, targets: response.obj, success: true });
          } else {
            setResult({ key: routeKey, targets: [], success: false });
          }
        })
        .catch(() => {
          if (active) setResult({ key: routeKey, targets: [], success: false });
        })
        .finally(() => {
          pending = false;
        });
    };
    load();
    const interval = window.setInterval(load, 60000);
    document.addEventListener('visibilitychange', load);
    return () => {
      window.clearInterval(interval);
      document.removeEventListener('visibilitychange', load);
      active = false;
    };
  }, [engine, routeKey, routes.length]);

  if (routes.length === 0) return null;

  const byTag = new Map((targets || []).map((target) => [target.tag, target]));
  const pingRoutes = routes.flatMap((row) => {
    const target = byTag.get(row.tag);
    return target?.clientPing ? [target.clientPing] : [];
  });
  return (
    <ClientPingProvider routes={pingRoutes}>
      <Card title="Каскадные исходящие подключения" size="small" extra={<ClientPingRefresh />}>
        <Typography.Paragraph type="secondary">
          Эти подключения автоматически создаются в рабочей конфигурации ядра по активным правилам
          маршрутизации. Вручную редактировать их не требуется. После изменения маршрутов сохраните
          настройки. Пинг измеряется из этого браузера до конечной ноды. Для проверки через каскад
          включите соответствующий профиль VPN. Нажмите на результат, чтобы посмотреть отдельные
          узлы.
        </Typography.Paragraph>
        <Table<ManagedNodeRoute>
          size="small"
          rowKey="tag"
          dataSource={routes}
          pagination={false}
          scroll={{ x: 860 }}
          columns={[
            {
              title: 'Tag исходящего',
              dataIndex: 'tag',
              render: (tag: string) => <Tag color="blue">{tag}</Tag>,
            },
            {
              title: 'Удалённая нода',
              render: (_: unknown, row: ManagedNodeRoute) => {
                const target = byTag.get(row.tag);
                if (!target) return '—';
                return [target.nodeName, target.remark || target.protocol]
                  .filter(Boolean)
                  .join(' · ');
              },
            },
            {
              title: 'Протокол',
              render: (_: unknown, row: ManagedNodeRoute) => byTag.get(row.tag)?.protocol || '—',
            },
            { title: 'Маршрутов', dataIndex: 'ruleCount', width: 102 },
            {
              title: 'Браузер → выход',
              render: (_: unknown, row: ManagedNodeRoute) => {
                const route = byTag.get(row.tag)?.clientPing;
                return route ? <ClientPing route={route} compact /> : '—';
              },
            },
            {
              title: 'Нода',
              render: (_: unknown, row: ManagedNodeRoute) => {
                if (status === 'loading') return <Tag>Загрузка</Tag>;
                if (status === 'error') return <Tag>Нет данных</Tag>;
                const target = byTag.get(row.tag);
                if (!target) return <Tag color="warning">Не найдена</Tag>;
                return target.available ? (
                  <Tag color="success">Доступна для маршрута</Tag>
                ) : (
                  <Tag color="error" title={target.reason || undefined}>
                    {target.reason || 'Недоступна'}
                  </Tag>
                );
              },
            },
          ]}
        />
      </Card>
    </ClientPingProvider>
  );
}
