import { Select, Switch } from 'antd';
import { SettingListItem } from '@/components/ui';
import {
  applyDnsPreset,
  currentDnsPreset,
  object,
  optimisticCacheEnabled,
  setDnsCache,
  setOptimisticCache,
  type ConfigObject,
  type DnsPreset,
} from './simple-settings';

export default function SimpleSettings({
  config,
  onChange,
}: {
  config: ConfigObject;
  onChange: (config: ConfigObject) => void;
}) {
  const dns = object(config.dns);
  const preset = currentDnsPreset(config);
  return (
    <div className="core-dns-settings">
      <SettingListItem
        paddings="small"
        title="Определение адресов сайтов (DNS)"
        description="Профиль подставит адрес, порт и параметры TLS. Существующие серверы и правила сохранятся."
      >
        <Select
          aria-label="DNS-сервис"
          style={{ width: '100%' }}
          value={preset}
          options={[
            { value: 'system', label: 'Системный DNS' },
            { value: 'cloudflare', label: 'Cloudflare · HTTPS' },
            { value: 'quad9', label: 'Quad9 · HTTPS' },
            ...(preset === 'custom'
              ? [{ value: 'custom', label: 'Своя конфигурация', disabled: true }]
              : []),
          ]}
          onChange={(value: DnsPreset | 'custom') => {
            if (value !== 'custom') onChange(applyDnsPreset(config, value));
          }}
        />
      </SettingListItem>
      <SettingListItem
        paddings="small"
        title="Выбор IP-адреса"
        description="Задаёт предпочтительную версию IP при разрешении доменных имён."
      >
        <Select
          style={{ width: '100%' }}
          value={String(dns.strategy || '')}
          options={[
            { value: '', label: 'Автоматически' },
            { value: 'prefer_ipv4', label: 'Сначала IPv4' },
            { value: 'prefer_ipv6', label: 'Сначала IPv6' },
            { value: 'ipv4_only', label: 'Только IPv4' },
            { value: 'ipv6_only', label: 'Только IPv6' },
          ]}
          onChange={(strategy) => {
            const next = { ...dns };
            if (strategy) next.strategy = strategy;
            else delete next.strategy;
            onChange({ ...config, dns: next });
          }}
        />
      </SettingListItem>
      <SettingListItem
        paddings="small"
        title="Кэш DNS"
        description="Сохраняет ответы для повторных запросов."
      >
        <Switch
          aria-label="Кэш DNS"
          checked={dns.disable_cache !== true}
          onChange={(enabled) => onChange(setDnsCache(config, enabled))}
        />
      </SettingListItem>
      <SettingListItem
        paddings="small"
        title="Фоновое обновление кэша"
        description="Ядро может сразу вернуть последний ответ и обновить его в фоне. При включении восстановится обычный кэш со сроком действия."
      >
        <Switch
          checked={optimisticCacheEnabled(dns)}
          onChange={(enabled) => onChange(setOptimisticCache(config, enabled))}
        />
      </SettingListItem>
    </div>
  );
}
