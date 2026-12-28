import { useCallback, useEffect, useRef, useState } from 'react';
import { Alert, Button, Space } from 'antd';
import { useFormContext, useWatch } from 'react-hook-form';
import { useTranslation } from 'react-i18next';

import { HttpUtil } from '@/utils';

type MekoStatus = {
  enabled: boolean;
  applied: boolean;
  healthy: boolean;
  backend?: string;
  statusError?: string;
  lastApplyError?: string;
  ports: number[];
  appliedPorts: number[];
  verifiedPorts: number[];
  desiredProfiles?: Record<number, string>;
  activeProfiles?: Record<number, string>;
  portBackends?: Record<number, string>;
  provision?: { state: string; error?: string };
};

export default function MtprotoMekoStatus() {
  const { control } = useFormContext();
  const { i18n } = useTranslation();
  const russian = i18n.resolvedLanguage?.startsWith('ru') ?? false;
  const port = useWatch({ control, name: 'port' }) as number | undefined;
  const selectedProfile = useWatch({ control, name: 'settings.mekoProfile' }) ?? 'meko-v3';
  const [status, setStatus] = useState<MekoStatus | null>(null);
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);
  const [applying, setApplying] = useState(false);
  const requestInFlight = useRef(false);

  const refresh = useCallback(async () => {
    if (requestInFlight.current) return;
    requestInFlight.current = true;
    setLoading(true);
    try {
      const response = (await HttpUtil.get('/panel/api/telemt/meko/config', undefined, {
        silent: true,
      })) as { success: boolean; msg?: string; obj?: MekoStatus };
      if (!response.success || !response.obj) {
        setError(response.msg || 'MEKO status unavailable');
        return;
      }
      setStatus(response.obj);
      setError('');
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      requestInFlight.current = false;
      setLoading(false);
    }
  }, []);

  const applyNow = useCallback(async () => {
    if (requestInFlight.current) return;
    requestInFlight.current = true;
    setApplying(true);
    try {
      const response = (await HttpUtil.post('/panel/api/telemt/meko/reconcile', {})) as {
        success: boolean;
        msg?: string;
        obj?: MekoStatus;
      };
      if (!response.success || !response.obj) {
        setError(response.msg || 'MEKO firewall apply failed');
        return;
      }
      setStatus(response.obj);
      setError('');
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      requestInFlight.current = false;
      setApplying(false);
    }
  }, []);

  useEffect(() => {
    // Defer the initial network request to avoid synchronous state updates
    // while React is committing the inbound form.
    const timer = window.setTimeout(() => void refresh(), 0);
    const interval = window.setInterval(() => {
      if (!document.hidden) void refresh();
    }, 15000);
    const componentChanged = () => void refresh();
    window.addEventListener('zapret2:changed', componentChanged);
    return () => {
      window.clearTimeout(timer);
      window.clearInterval(interval);
      window.removeEventListener('zapret2:changed', componentChanged);
    };
  }, [refresh]);

  const wanted = !!port && status?.ports?.includes(port);
  const active =
    !!port && status?.appliedPorts?.includes(port) && status?.verifiedPorts?.includes(port);
  const message = wanted && !active ? status?.statusError : undefined;
  const backend = port ? status?.portBackends?.[port] || status?.backend : status?.backend;
  const actualProfile = port ? status?.activeProfiles?.[port] : undefined;
  const provision = status?.provision;
  const needsZapret2 = selectedProfile !== 'meko-v3';
  const missingZapret2 = needsZapret2 && provision?.state === 'missing';
  let type: 'success' | 'warning' | 'error' | 'info' = 'info';
  let description = russian
    ? 'После сохранения прокси проверьте применение правил к выбранному TCP-порту.'
    : 'Save the inbound, then verify the firewall rules for this TCP port.';
  if (missingZapret2) {
    type = 'warning';
    description = russian
      ? 'Zapret2 не установлен. Откройте «Дополнительные настройки → Установка и обновление компонентов → Zapret2» и нажмите «Установить».'
      : 'Zapret2 is not installed. Open Advanced settings → Installation and update of components → Zapret2 and click Install.';
    if (selectedProfile === 'auto' && wanted && active && actualProfile === 'meko-v3') {
      description += russian
        ? ' Сейчас работает резервный MEKO V3.'
        : ' MEKO V3 fallback is currently active.';
    }
  } else if (needsZapret2 && provision?.state === 'unsupported') {
    type = 'warning';
    description =
      (russian ? 'Zapret2 пока недоступен. ' : 'Zapret2 is not ready. ') + (provision.error || '');
  } else if (error) {
    type = 'error';
    description = error;
  } else if (
    wanted &&
    port &&
    status?.desiredProfiles?.[port] &&
    status.desiredProfiles[port] !== selectedProfile
  ) {
    type = 'info';
    description = russian
      ? 'Сохраните новый профиль для применения.'
      : 'Save the new profile to apply it.';
  } else if (message) {
    type = 'error';
    description = message;
  } else if (wanted && selectedProfile === 'auto' && actualProfile === 'meko-v3' && active) {
    type = 'warning';
    description = russian
      ? 'Авто: активен резервный MEKO V3. Панель повторит проверку зависимостей.'
      : 'Auto: MEKO V3 fallback active. The panel will recheck prerequisites.';
    if (status?.lastApplyError) description += ` ${status.lastApplyError}`;
  } else if (
    wanted &&
    port &&
    actualProfile &&
    selectedProfile !== 'auto' &&
    actualProfile !== selectedProfile
  ) {
    type = 'warning';
    description = russian
      ? `Обнаружены правила прежнего профиля: ${actualProfile}. Новый профиль не подтверждён.`
      : `Previous profile rules detected: ${actualProfile}. The new profile is not confirmed.`;
  } else if (wanted && active && !error) {
    // The iptables fallback handles IPv4 only. It must not look like full
    // dual-stack protection when the host also exposes the MTProto port on IPv6.
    type = backend === 'iptables' ? 'warning' : 'success';
    description =
      backend === 'iptables'
        ? russian
          ? `MEKO применён к TCP-порту ${port} только для IPv4 (iptables). Для IPv6 нужен nftables.`
          : `MEKO applies to TCP port ${port} on IPv4 only (iptables). Install nftables for IPv6.`
        : russian
          ? `Профиль ${actualProfile || selectedProfile} применён к TCP-порту ${port}. Firewall: ${backend || 'неизвестно'}.`
          : `Profile ${actualProfile || selectedProfile} applied to TCP port ${port}. Firewall: ${backend || 'unknown'}.`;
  } else if (wanted) {
    type = 'warning';
    const incomplete =
      !!status?.appliedPorts?.includes(port) && !status?.verifiedPorts?.includes(port);
    description = incomplete
      ? russian
        ? `На порту ${port} обнаружены неполные правила MEKO. Проверьте nftables/iptables и повторите применение.`
        : `Incomplete MEKO firewall rules detected on port ${port}. Check nftables/iptables and retry.`
      : russian
        ? `Для порта ${port} MEKO выбран, но применение правил не подтверждено. Проверьте журнал x-ui.`
        : `MEKO is selected for port ${port}, but firewall rules are not confirmed. Check x-ui logs.`;
  } else if (status) {
    type = 'info';
    description = russian
      ? 'Новые настройки MEKO вступят в силу после сохранения входящего подключения.'
      : 'New MEKO settings take effect after saving the inbound.';
  }

  return (
    <Alert
      showIcon
      type={type}
      title={russian ? 'Фактический статус Fix by MEKO' : 'Fix by MEKO firewall status'}
      description={description}
      action={
        <Space size="small" wrap>
          <Button size="small" loading={loading} disabled={applying} onClick={() => void refresh()}>
            {russian ? 'Проверить' : 'Check'}
          </Button>
          {wanted && !missingZapret2 && (
            <Button
              size="small"
              loading={applying}
              disabled={loading}
              onClick={() => void applyNow()}
            >
              {russian ? 'Применить повторно' : 'Retry MEKO'}
            </Button>
          )}
        </Space>
      }
    />
  );
}
