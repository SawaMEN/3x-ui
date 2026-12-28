import { useEffect, useState } from 'react';
import { Alert, Button, Space, Typography } from 'antd';
import {
  ControlOutlined,
  DatabaseOutlined,
  ProfileOutlined,
  AppstoreOutlined,
} from '@ant-design/icons';
import CoreTabs from './CoreTabs';

import DNSTTSettings from './DNSTTSettings';
import NativeDnsRules from './NativeDnsRules';
import NativeDnsServers from './NativeDnsServers';
import OxiDNSSettings from './OxiDNSSettings';
import SimpleSettings from './SimpleSettings';
import { applyDnsPreset, object, records } from './simple-settings';
import type { ConfigObject } from './simple-settings';
import { HttpUtil } from '@/utils';

type InstalledResponse = { success?: boolean; obj?: { installed?: boolean } };
type ServiceAvailability = {
  checked: boolean;
  oxidns: boolean;
  dnstt: boolean;
  error: boolean;
};

type Props = {
  config: ConfigObject;
  onChange: (value: ConfigObject) => void;
  subscriptionTags?: string[];
};

export default function DnsWorkspace({ config, onChange, subscriptionTags = [] }: Props) {
  const [services, setServices] = useState<ServiceAvailability>({
    checked: false,
    oxidns: false,
    dnstt: false,
    error: false,
  });
  useEffect(() => {
    let active = true;
    const refresh = async () => {
      const results = await Promise.allSettled([
        HttpUtil.get('/panel/api/oxidns/status', undefined, {
          silent: true,
        }) as Promise<InstalledResponse>,
        HttpUtil.get('/panel/api/dnstt/status', undefined, {
          silent: true,
        }) as Promise<InstalledResponse>,
      ]);
      if (!active) return;
      const installed = (index: number) => {
        const result = results[index];
        return (
          result.status === 'fulfilled' &&
          result.value.success === true &&
          result.value.obj?.installed === true
        );
      };
      setServices({
        checked: true,
        oxidns: installed(0),
        dnstt: installed(1),
        error: results.some(
          (result) => result.status === 'rejected' || result.value.success !== true,
        ),
      });
    };
    void refresh();
    window.addEventListener('oxidns:changed', refresh);
    window.addEventListener('dnstt:changed', refresh);
    return () => {
      active = false;
      window.removeEventListener('oxidns:changed', refresh);
      window.removeEventListener('dnstt:changed', refresh);
    };
  }, []);
  const dns = object(config.dns);
  const servers = records(dns.servers);
  const finalTag = String(dns.final || '');
  const resolvedFinal = servers.some((server) => server.tag === finalTag);
  const missingFinal = Boolean(finalTag && !resolvedFinal);
  const noServers = servers.length === 0;

  const general = (
    <>
      {(noServers || missingFinal) && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          title={noServers ? 'DNS-сервер не выбран' : 'DNS по умолчанию отсутствует среди серверов'}
          description="Профиль добавит DNS через HTTPS и сохранит ваши правила."
          action={
            <Button
              size="small"
              type="primary"
              onClick={() => onChange(applyDnsPreset(config, 'quad9'))}
            >
              Настроить Quad9
            </Button>
          }
        />
      )}
      <SimpleSettings config={config} onChange={onChange} />
      {services.checked &&
        (services.error ? (
          <Alert
            type="warning"
            showIcon
            title="Не удалось проверить установку всех DNS-компонентов"
          />
        ) : (
          !services.oxidns &&
          !services.dnstt && (
            <Typography.Text type="secondary">
              Дополнительные DNS-компоненты не установлены. Установка доступна в разделе «Настройки
              → Системные пакеты и ядра».
            </Typography.Text>
          )
        ))}
    </>
  );
  return (
    <CoreTabs
      items={[
        {
          key: 'general',
          icon: <ControlOutlined aria-hidden />,
          label: 'Параметры DNS',
          children: general,
        },
        {
          key: 'servers',
          icon: <DatabaseOutlined aria-hidden />,
          label: 'DNS-серверы',
          children: (
            <NativeDnsServers
              config={config}
              onChange={onChange}
              subscriptionTags={subscriptionTags}
            />
          ),
        },
        {
          key: 'rules',
          icon: <ProfileOutlined aria-hidden />,
          label: 'Правила DNS',
          children: <NativeDnsRules config={config} onChange={onChange} />,
        },
        ...(services.oxidns || services.dnstt
          ? [
              {
                key: 'components',
                icon: <AppstoreOutlined aria-hidden />,
                label: 'Установленные DNS-компоненты',
                children: (
                  <Space orientation="vertical" size={12} style={{ width: '100%' }}>
                    <Alert
                      type="info"
                      showIcon
                      title="Эти службы сохраняют свои настройки отдельно от шаблона ядра."
                    />
                    {services.oxidns && <OxiDNSSettings />}
                    {services.dnstt && <DNSTTSettings />}
                  </Space>
                ),
              },
            ]
          : []),
      ]}
    />
  );
}
