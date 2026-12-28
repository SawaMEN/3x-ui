import { useEffect, useState } from 'react';
import {
  Alert,
  Button,
  Card,
  Input,
  Modal,
  Select,
  Space,
  Spin,
  Switch,
  Tag,
  Typography,
} from 'antd';
import { ReloadOutlined, SafetyOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { HttpUtil } from '@/utils';
import AntiDpiPolicyCard, { type Policy, type PolicyState } from './AntiDpiPolicyCard';
import SharedIngressPreviewCard from './SharedIngressPreviewCard';
import './AntiDpiTab.css';

type Settings = {
  auto: boolean;
  intervalHours: number;
  tspu: boolean;
  gov: boolean;
  countries: string[];
  geoAction: 'allow' | 'deny';
  geoNew?: boolean;
};
type Source = {
  id: string;
  url: string;
  ipv4: number;
  ipv6: number;
  hash?: string;
  lastSuccess: string;
  lastAttempt: string;
  error?: string;
  canRollback?: boolean;
  enabled?: boolean;
  nextAttempt?: string;
};
type Mode = 'off' | 'observe' | 'filter';
type Runtime = {
  mode: Mode;
  actual: Mode | 'unknown';
  backend: string;
  packets: number;
  bytes: number;
  error?: string;
  warning?: string;
  ipv4: boolean;
  ipv6: boolean;
  lastCheck: string;
  lastSuccess: string;
  generation?: string;
  geoActive?: boolean;
  geoPackets?: number;
  geoBytes?: number;
};
type Status = {
  settings: Settings;
  sources: Source[];
  refreshing: boolean;
  runtime: Runtime;
  policy: PolicyState;
  eligiblePorts: number[];
  domesticBlock?: boolean;
  domesticPolicy?: { enabled: boolean; excludedInboundIds: number[] };
  domesticInbounds?: { id: number; label: string }[];
};

const api = '/panel/api/setting/anti-dpi/sources';

export default function AntiDpiTab({ active }: { active: boolean }) {
  const { i18n } = useTranslation();
  const ru = (i18n.resolvedLanguage || i18n.language || '').startsWith('ru');
  const l = (en: string, russian: string) => (ru ? russian : en);
  const [status, setStatus] = useState<Status>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [geoError, setGeoError] = useState('');
  const [revision, setRevision] = useState(0);
  const [geoOpen, setGeoOpen] = useState(false);
  const [geoDraft, setGeoDraft] = useState('');
  const [geoAction, setGeoAction] = useState<'allow' | 'deny'>('deny');
  const [geoNew, setGeoNew] = useState(false);
  const [domesticOpen, setDomesticOpen] = useState(false);
  const [domesticExcluded, setDomesticExcluded] = useState<number[]>([]);

  useEffect(() => {
    if (!active || busy) return;
    let cancelled = false;
    let pending = false;
    const controller = new AbortController();
    async function load() {
      if (pending) return;
      pending = true;
      try {
        const response = await HttpUtil.get<Status>(api, undefined, {
          silent: true,
          signal: controller.signal,
        });
        if (!response?.success || !response.obj)
          throw new Error(response?.msg || 'Status unavailable');
        if (!cancelled) setStatus(response.obj);
      } catch (err) {
        if (!cancelled) setError(err instanceof Error ? err.message : String(err));
      } finally {
        pending = false;
      }
    }
    void load();
    const timer = setInterval(() => void load(), 15000);
    return () => {
      cancelled = true;
      controller.abort();
      clearInterval(timer);
    };
  }, [active, busy, revision]);

  async function mutate(
    path: string,
    settings?:
      | Settings
      | { mode: Mode }
      | Policy
      | { id: string }
      | { enabled: boolean; excludedInboundIds?: number[] },
  ): Promise<boolean> {
    if (busy) return false;
    setBusy(true);
    setError('');
    try {
      const result = await HttpUtil.post<Status>(api + path, settings ?? {}, {
        timeout: 210000,
        silent: true,
      });
      if (!result?.success || !result.obj) throw new Error(result?.msg || 'Request failed');
      setStatus(result.obj);
      return true;
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
      return false;
    } finally {
      setBusy(false);
      setRevision((value) => value + 1);
    }
  }

  const settings = status?.settings;
  const runtime = status?.runtime;
  const modeName = (mode?: string) =>
    mode === 'filter'
      ? l('Filtering', 'Фильтрация')
      : mode === 'observe'
        ? l('Monitoring', 'Наблюдение')
        : mode === 'off'
          ? l('Off', 'Отключено')
          : l('Unknown', 'Неизвестно');
  const disabled = busy || Boolean(status?.refreshing);
  const date = (value?: string) =>
    value && !value.startsWith('0001-') ? new Date(value).toLocaleString(i18n.language) : '—';
  const selected =
    settings && (settings.tspu || settings.gov || (settings.countries?.length ?? 0) > 0);
  const total = status?.sources.reduce((sum, source) => sum + source.ipv4 + source.ipv6, 0);

  return (
    <section className="anti-dpi-page">
      {error && (
        <Alert showIcon type="error" title={error} closable={{ onClose: () => setError('') }} />
      )}
      <Card size="small">
        <div className="anti-dpi-hero">
          <div className="anti-dpi-symbol">
            <SafetyOutlined />
          </div>
          <div className="anti-dpi-summary">
            <Typography.Title level={4}>{l('Network protection', 'Защита сети')}</Typography.Title>
            <Typography.Text type="secondary">
              {l(
                'Manage IP intelligence and automatic updates.',
                'Управление сетевыми списками и автоматическим обновлением.',
              )}
            </Typography.Text>
          </div>
          <Tag
            color={
              runtime?.actual === 'filter'
                ? 'success'
                : runtime?.actual === 'observe'
                  ? 'processing'
                  : 'default'
            }
          >
            {modeName(runtime?.actual)}
          </Tag>
        </div>
        <div className="anti-dpi-metrics">
          <div>
            <Typography.Text type="secondary">
              {l('Cached networks', 'Подсети в кэше')}
            </Typography.Text>
            <strong>{total?.toLocaleString(i18n.language) ?? '—'}</strong>
          </div>
          <div>
            <Typography.Text type="secondary">
              {l('Sources loaded', 'Загружено источников')}
            </Typography.Text>
            <strong>
              {status
                ? status.sources.filter((source) => source.hash).length +
                  ' / ' +
                  status.sources.length
                : '—'}
            </strong>
          </div>
          <div>
            <Typography.Text type="secondary">
              {l('Automatic updates', 'Автообновление')}
            </Typography.Text>
            <strong>
              {settings ? (settings.auto ? l('On', 'Вкл.') : l('Off', 'Выкл.')) : '—'}
            </strong>
          </div>
        </div>
      </Card>
      {active && <SharedIngressPreviewCard />}
      {!status && !error && <Spin />}
      {!status && error && (
        <Button onClick={() => setRevision((value) => value + 1)}>{l('Retry', 'Повторить')}</Button>
      )}
      {status && settings && (
        <>
          <Card size="small" title={l('TCP reset protection', 'Защита TCP-соединений')}>
            <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
              <div className="anti-dpi-row">
                <Typography.Text strong>{l('Operating mode', 'Режим работы')}</Typography.Text>
                <Select
                  aria-label={l('Operating mode', 'Режим работы')}
                  value={runtime?.mode ?? 'off'}
                  disabled={busy || (runtime?.backend === 'unsupported' && runtime?.mode === 'off')}
                  options={(['off', 'observe', 'filter'] as const).map((value) => ({
                    value,
                    label: modeName(value),
                  }))}
                  onChange={(mode: Mode) => {
                    if (mode === 'filter') {
                      Modal.confirm({
                        title: l('Enable RST filtering?', 'Включить фильтрацию RST?'),
                        content: l(
                          'Legitimate resets may also be dropped. Start with monitoring.',
                          'Легитимные пакеты RST тоже могут отбрасываться. Рекомендуется сначала наблюдение.',
                        ),
                        onOk: async () => {
                          if (!(await mutate('/mode', { mode })))
                            throw new Error('Mode change failed');
                        },
                      });
                    } else void mutate('/mode', { mode });
                  }}
                />
              </div>
              <Typography.Text type="secondary">
                {l(
                  'Only eligible local TCP inbounds. Administrative and shared service ports are excluded.',
                  'Только подходящие локальные TCP-подключения. Административные и общие служебные порты исключены.',
                )}
              </Typography.Text>
              <div className="anti-dpi-metrics">
                <div>
                  <Typography.Text type="secondary">
                    {l('Matched RST packets', 'Совпавшие RST-пакеты')}
                  </Typography.Text>
                  <strong>
                    {runtime?.actual === 'unknown'
                      ? '—'
                      : (runtime?.packets.toLocaleString(i18n.language) ?? '—')}
                  </strong>
                </div>
                <div>
                  <Typography.Text type="secondary">
                    {l('Matched bytes', 'Объём совпавших пакетов')}
                  </Typography.Text>
                  <strong>
                    {runtime?.actual === 'unknown'
                      ? '—'
                      : runtime
                        ? (runtime.bytes / 1024).toLocaleString(i18n.language, {
                            maximumFractionDigits: 1,
                          }) + l(' KiB', ' КиБ')
                        : '—'}
                  </strong>
                </div>
                <div>
                  <Typography.Text type="secondary">{l('Backend', 'Бэкенд')}</Typography.Text>
                  <strong>{runtime?.backend || '—'}</strong>
                </div>
              </div>
              {runtime?.error && <Alert type="warning" title={runtime.error} />}
              {runtime?.warning && <Alert type="warning" title={runtime.warning} />}
              {runtime && (
                <div className="anti-dpi-row">
                  <Typography.Text type="secondary">
                    {l('Active families', 'Активные семейства')}:{' '}
                    {runtime.actual === 'unknown'
                      ? '—'
                      : [runtime.ipv4 && 'IPv4', runtime.ipv6 && 'IPv6']
                          .filter(Boolean)
                          .join(' / ') || '—'}
                  </Typography.Text>
                  <Typography.Text type="secondary">
                    {l('Last successful reconciliation', 'Последняя успешная сверка')}:{' '}
                    {date(runtime.lastSuccess)}
                  </Typography.Text>
                </div>
              )}
              {runtime && runtime.mode !== runtime.actual && (
                <Alert
                  type="warning"
                  title={l(
                    'Requested mode differs from active rules. Check sources and server support.',
                    'Выбранный режим не совпадает с действующими правилами. Проверьте списки и поддержку сервера.',
                  )}
                />
              )}
              <Typography.Text type="secondary">
                {l(
                  'Counters reset when rules are replaced. This feature does not cover UDP or all forms of filtering.',
                  'Счётчики сбрасываются при замене правил. Функция не охватывает UDP и все виды фильтрации.',
                )}
              </Typography.Text>
            </Space>
          </Card>
          <Card
            size="small"
            title={l('Block domestic resources', 'Блокировка российских ресурсов')}
            extra={
              <Button
                disabled={disabled}
                onClick={() => {
                  const existing = new Set((status.domesticInbounds ?? []).map((item) => item.id));
                  setDomesticExcluded(
                    (status.domesticPolicy?.excludedInboundIds ?? []).filter((id) =>
                      existing.has(id),
                    ),
                  );
                  setDomesticOpen(true);
                }}
              >
                {l('Exceptions', 'Исключения')}
              </Button>
            }
          >
            <Space orientation="vertical" style={{ width: '100%' }}>
              <div className="anti-dpi-row">
                <Typography.Text>
                  {l('Saved filtering policy', 'Сохранённая политика блокировки')}
                </Typography.Text>
                <Switch
                  aria-label={l('Block Russian resources', 'Блокировать российские ресурсы')}
                  checked={Boolean(status.domesticBlock)}
                  disabled={disabled}
                  onChange={(enabled) => void mutate('/domestic', { enabled })}
                />
              </div>
              <Typography.Text type="secondary">
                {l(
                  'Russian domains (.ru, .su, .рф), GeoSite category-ru and GeoIP RU. Applies to eligible local Xray and sing-box client inbounds only.',
                  'Домены .ru, .su, .рф, GeoSite category-ru и GeoIP RU. Только подходящие локальные клиентские подключения Xray и sing-box.',
                )}
              </Typography.Text>
              <Typography.Text type="secondary">
                {l('Excluded local connections', 'Исключённые локальные подключения')}:{' '}
                {status.domesticPolicy?.excludedInboundIds?.length ?? 0}
              </Typography.Text>
              <Modal
                open={domesticOpen}
                title={l('Domestic filtering exceptions', 'Исключения блокировки ресурсов')}
                confirmLoading={busy}
                onCancel={() => !busy && setDomesticOpen(false)}
                onOk={async () => {
                  if (
                    await mutate('/domestic', {
                      enabled: Boolean(status.domesticBlock),
                      excludedInboundIds: domesticExcluded,
                    })
                  )
                    setDomesticOpen(false);
                }}
              >
                <Space orientation="vertical" style={{ width: '100%' }}>
                  <Typography.Text>
                    {l(
                      'Selected connections skip only domestic filtering and retain their existing routes.',
                      'Выбранные подключения исключаются только из блокировки российских ресурсов, сохраняя обычную маршрутизацию.',
                    )}
                  </Typography.Text>
                  <Select
                    mode="multiple"
                    allowClear
                    disabled={busy}
                    value={domesticExcluded}
                    onChange={setDomesticExcluded}
                    options={(status.domesticInbounds ?? []).map((item) => ({
                      value: item.id,
                      label: item.label,
                    }))}
                    aria-label={l('Excluded connections', 'Исключённые подключения')}
                    placeholder={l('Select connections', 'Выберите подключения')}
                    style={{ width: '100%' }}
                  />
                </Space>
              </Modal>
              <Alert
                type="info"
                title={l(
                  'Restart the active core to apply changes. The switch shows saved settings, not live status. Core-routed relays and local server endpoints are included; independent external cores are excluded.',
                  'Для применения перезапустите активное ядро. Переключатель показывает сохранённые настройки, а не активное состояние. Учитываются реле через ядро и локальные серверные endpoints; независимые внешние ядра исключены.',
                )}
              />
            </Space>
          </Card>
          {status.policy && (
            <AntiDpiPolicyCard
              state={status.policy}
              ports={status.eligiblePorts ?? []}
              busy={busy}
              onSave={(policy) => mutate('/policy', policy)}
              onRollback={() => mutate('/policy/rollback')}
            />
          )}
          <Card
            size="small"
            title={l('IP sources', 'Источники IP')}
            extra={
              <Button
                icon={<ReloadOutlined />}
                loading={disabled}
                disabled={!selected}
                onClick={() => void mutate('/refresh')}
              >
                {l('Update', 'Обновить')}
              </Button>
            }
          >
            <div className="anti-dpi-sources">
              {status.sources.map((source) => {
                const key =
                  source.id === 'tspublock' ? 'tspu' : source.id === 'govips' ? 'gov' : undefined;
                return (
                  <div className="anti-dpi-source" key={source.id}>
                    <div className="anti-dpi-row">
                      <div>
                        <Typography.Text strong>
                          {key
                            ? source.id.toUpperCase()
                            : 'GeoIP ' + source.id.slice(5).toUpperCase() + ' · IPv' + source.id[3]}
                        </Typography.Text>
                        <div>
                          <Typography.Text type="secondary">
                            {source.ipv4.toLocaleString(i18n.language)} IPv4 ·{' '}
                            {source.ipv6.toLocaleString(i18n.language)} IPv6
                          </Typography.Text>
                        </div>
                      </div>
                      {key && (
                        <Switch
                          aria-label={source.id.toUpperCase()}
                          checked={settings[key]}
                          disabled={disabled}
                          onChange={(checked) => {
                            const next = { ...settings, [key]: checked };
                            if (!next.tspu && !next.gov && !next.countries?.length)
                              next.auto = false;
                            void mutate('/settings', next);
                          }}
                        />
                      )}
                    </div>
                    <div className="anti-dpi-row">
                      <Typography.Text type="secondary">
                        {l('Last update', 'Обновлено')}: {date(source.lastSuccess)}
                      </Typography.Text>
                      <Tag color={source.error ? 'warning' : source.hash ? 'success' : 'default'}>
                        {source.error
                          ? l('Error', 'Ошибка')
                          : source.hash
                            ? l('Ready', 'Готово')
                            : l('Not loaded', 'Нет данных')}
                      </Tag>
                    </div>
                    {source.error && <Alert type="warning" title={source.error} />}
                    {source.enabled && settings.auto && (
                      <Typography.Text type="secondary">
                        {l('Next scheduled attempt', 'Следующая попытка обновления')}:{' '}
                        {date(source.nextAttempt)}
                      </Typography.Text>
                    )}
                    <div className="anti-dpi-row">
                      <Typography.Link href={source.url} target="_blank" rel="noreferrer">
                        {l('Source', 'Источник')}
                      </Typography.Link>
                      {source.canRollback && (
                        <Button
                          size="small"
                          disabled={disabled}
                          onClick={() =>
                            Modal.confirm({
                              title: l(
                                'Restore previous IP list?',
                                'Восстановить предыдущий список IP?',
                              ),
                              content: l(
                                'Only this source will be restored. Automatic updates remain enabled if configured.',
                                'Будет восстановлен только этот источник. Настройки автообновления сохранятся.',
                              ),
                              onOk: async () => {
                                if (!(await mutate('/rollback', { id: source.id })))
                                  throw new Error('Rollback failed');
                              },
                            })
                          }
                        >
                          {l('Rollback', 'Откат')}
                        </Button>
                      )}
                    </div>
                  </div>
                );
              })}
            </div>
          </Card>
          <Card
            size="small"
            title={l('GeoIP', 'GeoIP')}
            extra={
              <Button
                disabled={disabled}
                onClick={() => {
                  setGeoError('');
                  setGeoDraft(
                    (settings.countries ?? []).map((code) => code.toUpperCase()).join(', '),
                  );
                  setGeoAction(settings.geoAction ?? 'deny');
                  setGeoNew(Boolean(settings.geoNew));
                  setGeoOpen(true);
                }}
              >
                {l('Configure', 'Настроить')}
              </Button>
            }
          >
            <Space orientation="vertical" style={{ width: '100%' }}>
              <Typography.Text>
                {(settings.countries ?? []).map((code) => code.toUpperCase()).join(', ') ||
                  l('Disabled', 'Отключено')}
              </Typography.Text>
              {settings.geoNew && (
                <Typography.Text>
                  {l('New TCP connections', 'Новые TCP-соединения')}:{' '}
                  {runtime?.geoActive ? modeName(runtime.actual) : l('Inactive', 'Неактивно')} ·{' '}
                  {runtime?.geoPackets ?? 0} {l('packets', 'пакетов')}
                </Typography.Text>
              )}
              <Typography.Text type="secondary">
                {settings.geoAction === 'allow'
                  ? l('Countries excluded from RST matching', 'Страны исключены из RST-фильтрации')
                  : l('Countries added to RST matching', 'Страны добавляются к RST-фильтрации')}
              </Typography.Text>
              <Typography.Text type="secondary">
                {l(
                  'IPdeny IPv4/IPv6 data. Country location is approximate.',
                  'Данные IPdeny IPv4/IPv6. Геолокация приблизительна.',
                )}
              </Typography.Text>
            </Space>
          </Card>
          <Modal
            open={geoOpen}
            title={l('GeoIP settings', 'Настройки GeoIP')}
            onCancel={() => !busy && setGeoOpen(false)}
            confirmLoading={busy}
            onOk={async () => {
              const countries = [
                ...new Set(
                  geoDraft
                    .toLowerCase()
                    .split(/[\s,;]+/)
                    .filter(Boolean),
                ),
              ];
              if (countries.length > 4 || countries.some((code) => !/^[a-z]{2}$/.test(code))) {
                setGeoError(
                  l(
                    'Enter up to four two-letter country codes.',
                    'Укажите до четырёх двухбуквенных кодов стран.',
                  ),
                );
                return;
              }
              if (
                geoNew &&
                countries.length > 0 &&
                geoAction === 'deny' &&
                !status.policy?.current.ports.length
              ) {
                setGeoError(
                  l(
                    'Select explicit inbound ports in Scope and exceptions first.',
                    'Сначала выберите конкретные порты в разделе области действия и исключений.',
                  ),
                );
                return;
              }
              const newCountries = countries.some(
                (code) => !(settings.countries ?? []).includes(code),
              );
              const next = {
                ...settings,
                countries,
                geoAction,
                geoNew: geoNew && countries.length > 0 && geoAction === 'deny',
                auto:
                  newCountries ||
                  (settings.auto && (countries.length > 0 || settings.tspu || settings.gov)),
              };
              if (await mutate('/settings', next)) setGeoOpen(false);
            }}
          >
            <Space orientation="vertical" style={{ width: '100%' }}>
              {geoError && <Alert type="error" title={geoError} />}
              <Input
                aria-label={l('Country codes', 'Коды стран')}
                value={geoDraft}
                onChange={(e) => {
                  setGeoDraft(e.target.value);
                  setGeoError('');
                }}
                placeholder="RU, DE, US"
                disabled={busy}
              />
              <Select
                value={geoAction}
                onChange={(action: 'allow' | 'deny') => {
                  setGeoAction(action);
                  if (action === 'allow') setGeoNew(false);
                }}
                style={{ width: '100%' }}
                disabled={busy}
                options={[
                  {
                    value: 'deny',
                    label: l('Include in RST matching', 'Добавить в RST-фильтрацию'),
                  },
                  {
                    value: 'allow',
                    label: l('Exclude from RST matching', 'Исключить из RST-фильтрации'),
                  },
                ]}
              />
              <div className="anti-dpi-row">
                <Typography.Text>
                  {l('Also restrict new TCP connections', 'Ограничивать новые TCP-соединения')}
                </Typography.Text>
                <Switch
                  checked={geoNew}
                  disabled={busy || geoAction !== 'deny'}
                  onChange={setGeoNew}
                />
              </div>
              {geoNew && (
                <Alert
                  type="warning"
                  title={l(
                    'In filtering mode, new TCP connections from selected countries will be dropped only on explicitly selected inbounds. Existing connections are not affected by this rule.',
                    'В режиме фильтрации новые TCP-соединения из выбранных стран будут отклоняться только на явно выбранных портах. Это правило не разрывает существующие соединения.',
                  )}
                />
              )}
              <Alert
                type="info"
                title={l(
                  'Up to 4 countries. Newly added country lists enable automatic updates. Until all required lists are ready, protection may be inactive.',
                  'До 4 стран. Добавление новых стран включает автообновление. Пока обязательные списки не готовы, защита может быть неактивна.',
                )}
              />
            </Space>
          </Modal>
          <Card size="small" title={l('Automation', 'Автоматизация')}>
            <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
              <div className="anti-dpi-row">
                <div>
                  <Typography.Text strong>
                    {l('Automatic updates', 'Автообновление')}
                  </Typography.Text>
                  <div>
                    <Typography.Text type="secondary">
                      {l(
                        'Keep the last valid list on failure.',
                        'При ошибке сохраняется последний корректный список.',
                      )}
                    </Typography.Text>
                  </div>
                </div>
                <Switch
                  aria-label={l('Automatic updates', 'Автообновление')}
                  checked={settings.auto}
                  disabled={disabled || !selected}
                  onChange={(auto) => void mutate('/settings', { ...settings, auto })}
                />
              </div>
              <div className="anti-dpi-row">
                <Typography.Text>{l('Update interval', 'Интервал обновления')}</Typography.Text>
                <Select
                  aria-label={l('Update interval', 'Интервал обновления')}
                  value={settings.intervalHours}
                  disabled={disabled}
                  options={[...new Set([1, 3, 6, 12, 24, 48, 168, settings.intervalHours])]
                    .sort((a, b) => a - b)
                    .map((value) => ({ value, label: value + l(' h', ' ч') }))}
                  onChange={(intervalHours) =>
                    void mutate('/settings', { ...settings, intervalHours })
                  }
                />
              </div>
            </Space>
          </Card>
          <Typography.Text type="secondary">
            {l(
              'Lists are third-party data, not proof of filtering. Filtering is optional and disabled by default.',
              'Списки получены из сторонних источников и не доказывают фильтрацию. Фильтрация опциональна и отключена по умолчанию.',
            )}
          </Typography.Text>
        </>
      )}
    </section>
  );
}
