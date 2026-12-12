import { useCallback, useEffect, useState } from 'react';
import { Alert, Button, Flex, Progress, Space, Spin, Tabs, Tag, Typography, message } from 'antd';
import { DownloadOutlined, ReloadOutlined, SyncOutlined } from '@ant-design/icons';
import { HttpUtil } from '@/utils';
import OlcRTCClients from './OlcRTCClients';
import OlcRTCDefaults from './OlcRTCDefaults';
import { OLCRTC_API, type ApiResponse, type Settings } from './olcrtc';

type Status = {
  installed?: boolean;
  managed?: boolean;
  running?: boolean;
  busy?: boolean;
  supported?: boolean;
  unsupportedReason?: string;
  updateAvailable?: boolean;
  installedVersion?: string;
  availableVersion?: string;
  engineVersion?: string;
  clientVersion?: string;
  needsMigration?: boolean;
  operation?: string;
  stage?: string;
  error?: string;
};

const phases = [
  ['packages', 'Установка системных пакетов'],
  ['toolchain', 'Подготовка Go'],
  ['sources', 'Загрузка исходников'],
  ['dependencies-server', 'Загрузка зависимостей движка'],
  ['build-server', 'Сборка движка'],
  ['dependencies-manager', 'Загрузка зависимостей менеджера'],
  ['build-manager', 'Сборка менеджера'],
  ['deploy', 'Развёртывание'],
  ['config', 'Подготовка конфигурации'],
  ['service', 'Запуск службы'],
  ['health', 'Проверка службы'],
  ['complete', 'Готово'],
];

type Operation = 'install' | 'update' | 'restart';

export default function OlcRTCManagement() {
  const [status, setStatus] = useState<Status | null>(null);
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(true);
  const [operation, setOperation] = useState<Operation | null>(null);
  const [tab, setTab] = useState('service');
  const [settings, setSettings] = useState<Settings | null>(null);
  const [settingsError, setSettingsError] = useState('');
  const [toast, holder] = message.useMessage();

  const refresh = useCallback(async () => {
    try {
      const response = (await HttpUtil.get(`${OLCRTC_API}/status`, undefined, {
        silent: true,
      })) as ApiResponse<Status>;
      if (!response.success || !response.obj) {
        throw new Error(response.msg || 'Не удалось получить состояние OlcRTC.');
      }
      setStatus(response.obj);
      setError('');
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    const timer = window.setTimeout(() => void refresh(), 0);
    return () => window.clearTimeout(timer);
  }, [refresh]);

  useEffect(() => {
    if (!status?.busy) return;
    let active = true;
    let timer: number;
    const poll = async () => {
      await refresh();
      if (active) timer = window.setTimeout(() => void poll(), 1500);
    };
    timer = window.setTimeout(() => void poll(), 1500);
    return () => {
      active = false;
      window.clearTimeout(timer);
    };
  }, [status?.busy, refresh]);

  const loadSettings = useCallback(async () => {
    setSettingsError('');
    try {
      const result = (await HttpUtil.get(`${OLCRTC_API}/settings`, undefined, {
        silent: true,
      })) as ApiResponse<Settings>;
      if (!result.success || !result.obj) {
        throw new Error(result.msg || 'Не удалось загрузить настройки OlcRTC.');
      }
      setSettings(result.obj);
    } catch (cause) {
      setSettingsError(cause instanceof Error ? cause.message : String(cause));
    }
  }, []);

  useEffect(() => {
    if (tab === 'service' || settings) return;
    const timer = window.setTimeout(() => void loadSettings(), 0);
    return () => window.clearTimeout(timer);
  }, [tab, settings, loadSettings]);

  const start = async (action: Operation) => {
    setOperation(action);
    try {
      const response = (await HttpUtil.post(`${OLCRTC_API}/${action}`)) as ApiResponse<unknown>;
      if (!response.success) throw new Error(response.msg || 'Не удалось выполнить операцию.');
      setStatus(
        (current) => current && { ...current, busy: true, stage: '', operation: action, error: '' },
      );
      await refresh();
    } catch (cause) {
      toast.error(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setOperation(null);
    }
  };

  const disabled = loading || !!status?.busy || operation !== null || !status?.supported;
  const phaseIndex = phases.findIndex(([id]) => id === status?.stage);
  const installing =
    status?.busy && (status.operation === 'install' || status.operation === 'update');
  const settingsLoadState = settingsError ? (
    <Alert
      type="error"
      showIcon
      title={settingsError}
      action={<Button onClick={() => void loadSettings()}>Повторить</Button>}
    />
  ) : (
    <Spin />
  );

  return (
    <>
      {holder}
      <Typography.Title level={3} style={{ marginTop: 0 }}>
        OlcRTC
      </Typography.Title>
      {error && <Alert type="error" showIcon title={error} />}
      <Tabs
        activeKey={tab}
        onChange={setTab}
        destroyOnHidden
        items={[
          {
            key: 'service',
            label: 'Служба',
            children: (
              <Flex vertical gap={16}>
                <Space wrap>
                  <Tag
                    color={status?.running ? 'success' : status?.installed ? 'warning' : 'default'}
                  >
                    {loading
                      ? 'Загрузка…'
                      : status?.running
                        ? 'Служба работает'
                        : status?.installed
                          ? 'Служба остановлена'
                          : 'Не установлено'}
                  </Tag>
                  {status?.installedVersion && (
                    <Typography.Text>{status.installedVersion}</Typography.Text>
                  )}
                </Space>
                {status?.supported === false && status.unsupportedReason && (
                  <Alert type="warning" showIcon title={status.unsupportedReason} />
                )}
                {status?.error && <Alert type="error" showIcon title={status.error} />}
                {status?.needsMigration && (
                  <Alert
                    type="info"
                    showIcon
                    title={`Доступен переход на OlcRTC ${status.engineVersion}`}
                    description="Во время обновления служба перезапустится. Для подключения выберите клиент с поддержкой OLC2."
                  />
                )}
                {status?.installed && status.managed === false && (
                  <Alert type="info" showIcon title="Компонент установлен вне 3x-ui" />
                )}
                <Space wrap>
                  {(!status?.installed || status?.updateAvailable) && (
                    <Button
                      type="primary"
                      icon={status?.installed ? <SyncOutlined /> : <DownloadOutlined />}
                      disabled={disabled}
                      loading={operation === 'install' || operation === 'update'}
                      onClick={() => void start(status?.installed ? 'update' : 'install')}
                    >
                      {status?.installed ? 'Обновить OlcRTC' : 'Установить OlcRTC'}
                    </Button>
                  )}
                  {status?.installed && (
                    <Button
                      disabled={disabled || status.managed === false}
                      loading={operation === 'restart'}
                      onClick={() => void start('restart')}
                    >
                      {status.running ? 'Перезапустить службу' : 'Запустить службу'}
                    </Button>
                  )}
                  <Button
                    icon={<ReloadOutlined />}
                    onClick={() => void refresh()}
                    disabled={loading}
                  >
                    Обновить состояние
                  </Button>
                </Space>
                {installing && (
                  <div aria-live="polite">
                    <Typography.Text>
                      {phaseIndex >= 0 ? phases[phaseIndex]?.[1] : 'Подготовка к установке'}
                    </Typography.Text>
                    <Progress
                      percent={Math.round(((phaseIndex + 1) / phases.length) * 100)}
                      status="active"
                      format={() => `${phaseIndex + 1}/${phases.length}`}
                    />
                  </div>
                )}
                {status?.busy && !installing && (
                  <Typography.Text type="secondary">
                    Выполняется операция со службой…
                  </Typography.Text>
                )}
                {status?.clientVersion && (
                  <Typography.Link
                    href={`https://github.com/ghostlane-project/ghostlane/releases/tag/${status.clientVersion}`}
                    target="_blank"
                    rel="noreferrer"
                  >
                    Скачать Ghostlane {status.clientVersion}
                  </Typography.Link>
                )}
              </Flex>
            ),
          },
          {
            key: 'clients',
            label: 'Подключения',
            children:
              status?.installed && status.running && !status.busy ? (
                settings ? (
                  <OlcRTCClients
                    settings={settings}
                    legacyEngine={status.updateAvailable === true || status.managed === false}
                  />
                ) : (
                  settingsLoadState
                )
              ) : (
                <Alert
                  type="info"
                  showIcon
                  title={
                    status?.busy
                      ? 'Дождитесь завершения операции со службой'
                      : 'Установите и запустите службу OlcRTC'
                  }
                  action={<Button onClick={() => setTab('service')}>Служба</Button>}
                />
              ),
          },
          {
            key: 'defaults',
            label: 'По умолчанию',
            children: settings ? (
              <OlcRTCDefaults settings={settings} onSaved={setSettings} />
            ) : (
              settingsLoadState
            ),
          },
        ]}
      />
    </>
  );
}
