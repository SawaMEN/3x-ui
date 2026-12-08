import { useState } from 'react';
import {
  Alert,
  Button,
  Card,
  Input,
  InputNumber,
  Popconfirm,
  Select,
  Space,
  Switch,
  Typography,
} from 'antd';
import { useTranslation } from 'react-i18next';
import { HttpUtil } from '@/utils';

type Candidate = {
  id: number;
  name: string;
  protocol: string;
  port: number;
  reason?: string;
  migratable?: boolean;
};
type Preview = {
  port: number;
  candidates: Candidate[];
  routes: {
    id: number;
    protocol: string;
    sni: string;
    backend: string;
    publicAddress: string;
    publicPort: number;
  }[];
  blockers: string[];
  haproxyInstalled: boolean;
  config?: string;
  groups?: Preview[];
  migrations?: {
    id: number;
    publicPort: number;
    revision: string;
    oldListen: string;
    oldPort: number;
    newListen: string;
    newPort: number;
  }[];
};
type Validation = {
  preview: Preview;
  valid: boolean;
  systemd: boolean;
  unitName: string;
  unit?: string;
  diagnostic?: string;
};
type Runtime = {
  installed: boolean;
  managed: boolean;
  running: boolean;
  migrated: boolean;
  autostart: boolean;
};
type Draft = { groups: Omit<Group, 'key'>[] };
type Group = {
  key: number;
  port: number | null;
  publicDomain: string;
  inboundIds: number[];
  ipv6: boolean;
};

const api = '/panel/api/setting/anti-dpi/shared-ingress';
const validPort = (port: number | null) =>
  port !== null && Number.isInteger(port) && port >= 1 && port <= 65535;

export default function SharedIngressPreviewCard() {
  const { i18n } = useTranslation();
  const ru = (i18n.resolvedLanguage || i18n.language || '').startsWith('ru');
  const l = (en: string, russian: string) => (ru ? russian : en);
  const [groups, setGroups] = useState<Group[]>([
    { key: 1, port: 443, publicDomain: '', inboundIds: [], ipv6: false },
  ]);
  const [nextKey, setNextKey] = useState(2);
  const [preview, setPreview] = useState<Preview>();
  const [validation, setValidation] = useState<Validation>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const valid = groups.every((group) => validPort(group.port));

  const [saved, setSaved] = useState(false);
  const [runtime, setRuntime] = useState<Runtime>();

  async function manage(action: 'runtime' | 'start' | 'stop' | 'install' | 'restore') {
    if (busy) return;
    setBusy(true);
    setError('');
    try {
      const result =
        action === 'runtime'
          ? await HttpUtil.get<Runtime>(api + '/runtime', undefined, { silent: true })
          : await HttpUtil.post<Runtime>(api + '/' + action, {}, { silent: true });
      if (!result?.success || !result.obj) throw new Error(result?.msg || 'Runtime unavailable');
      setRuntime(result.obj);
      if (action === 'restore') {
        setSaved(false);
        setPreview(undefined);
        setValidation(undefined);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
      setRuntime(undefined);
    } finally {
      setBusy(false);
    }
  }

  async function setAutostart(enabled: boolean) {
    if (busy) return;
    setBusy(true);
    setError('');
    try {
      const result = await HttpUtil.post<Runtime>(
        api + '/autostart',
        { enabled },
        { silent: true },
      );
      if (!result?.success || !result.obj) throw new Error(result?.msg || 'Autostart failed');
      setRuntime(result.obj);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function applyMigration() {
    if (busy || !preview?.migrations?.length || !valid) return;
    setBusy(true);
    setError('');
    try {
      const result = await HttpUtil.post<Runtime>(
        api + '/apply',
        {
          groups: groups.map(({ port, publicDomain, inboundIds, ipv6 }) => ({
            port,
            publicDomain,
            inboundIds,
            ipv6,
          })),
          moves: preview.migrations,
        },
        { silent: true },
      );
      if (!result?.success || !result.obj) throw new Error(result?.msg || 'Migration failed');
      setRuntime(result.obj);
      setSaved(true);
      setPreview(undefined);
      setValidation(undefined);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
      setRuntime(undefined);
    } finally {
      setBusy(false);
    }
  }

  async function draft(action: 'load' | 'save' | 'clear') {
    if (busy) return;
    setBusy(true);
    setError('');
    setSaved(false);
    try {
      const result =
        action === 'load'
          ? await HttpUtil.get<Draft>(api + '/draft', undefined, { silent: true })
          : await HttpUtil.post<Draft>(
              api + '/draft',
              {
                groups:
                  action === 'clear'
                    ? []
                    : groups.map(({ port, publicDomain, inboundIds, ipv6 }) => ({
                        port,
                        publicDomain,
                        inboundIds,
                        ipv6,
                      })),
              },
              { silent: true },
            );
      if (!result?.success || !result.obj) throw new Error(result?.msg || 'Draft unavailable');
      if (action !== 'save') {
        const stored = result.obj.groups;
        setGroups(
          stored.length
            ? stored.map((group, index) => ({ ...group, key: index + 1 }))
            : [{ key: 1, port: 443, publicDomain: '', inboundIds: [], ipv6: false }],
        );
        setNextKey(stored.length + 2);
      }
      setSaved(true);
      setPreview(undefined);
      setValidation(undefined);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  function change(key: number, patch: Partial<Group>) {
    setSaved(false);
    setGroups((old) => old.map((group) => (group.key === key ? { ...group, ...patch } : group)));
    setValidation(undefined);
    setPreview((old) => old && { ...old, migrations: undefined });
    if ('port' in patch || 'publicDomain' in patch || 'ipv6' in patch) setPreview(undefined);
  }

  function add() {
    setSaved(false);
    const used = new Set(groups.map((group) => group.port));
    let port = 8443;
    while (used.has(port)) port++;
    setGroups((old) => [
      ...old,
      { key: nextKey, port, publicDomain: '', inboundIds: [], ipv6: false },
    ]);
    setNextKey((old) => old + 1);
    setPreview(undefined);
    setValidation(undefined);
  }

  async function load(check: boolean) {
    if (busy || !valid) return;
    setBusy(true);
    setError('');
    setValidation(undefined);
    const body = {
      groups: groups.map((group) => ({
        port: group.port,
        publicDomain: group.publicDomain,
        inboundIds: group.inboundIds,
        ipv6: group.ipv6,
      })),
    };
    try {
      if (check) {
        const result = await HttpUtil.post<Validation>(api + '/validate', body, { silent: true });
        if (!result?.success || !result.obj) throw new Error(result?.msg || 'Validation failed');
        setValidation(result.obj);
        setPreview(result.obj.preview);
      } else {
        const result = await HttpUtil.post<Preview>(api + '/preview', body, { silent: true });
        if (!result?.success || !result.obj) throw new Error(result?.msg || 'Preview unavailable');
        setPreview(result.obj);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Card size="small" title={l('Shared TCP ports', 'Общие TCP-порты')}>
      <Space orientation="vertical" style={{ width: '100%' }}>
        <Typography.Text type="secondary">
          {l(
            'Start saved groups only after preparing all local backends. Autostart is optional.',
            'Запуск сохранённых групп только после подготовки локальных подключений. Автозапуск настраивается отдельно.',
          )}
        </Typography.Text>
        <Space wrap>
          <Button disabled={busy} onClick={() => void draft('load')}>
            {l('Load saved groups', 'Загрузить сохранённые группы')}
          </Button>
          <Button
            disabled={
              busy || runtime?.managed || !valid || groups.some((group) => !group.inboundIds.length)
            }
            onClick={() => void draft('save')}
          >
            {l('Save and reserve ports', 'Сохранить и зарезервировать порты')}
          </Button>
          <Button danger disabled={busy || runtime?.managed} onClick={() => void draft('clear')}>
            {l('Release saved ports', 'Освободить сохранённые порты')}
          </Button>
        </Space>
        <Space wrap>
          <Button disabled={busy} onClick={() => void manage('runtime')}>
            {l('Service status', 'Статус службы')}
          </Button>
          <Button
            type="primary"
            disabled={busy || !runtime?.installed || runtime.managed || !saved}
            onClick={() => void manage('start')}
          >
            {l('Start saved groups', 'Запустить сохранённые группы')}
          </Button>
          <Button danger disabled={busy} onClick={() => void manage('stop')}>
            {l('Stop and clean up', 'Остановить и очистить')}
          </Button>
        </Space>
        {runtime?.managed && (
          <Space>
            <Typography.Text>{l('Start with panel', 'Запускать вместе с панелью')}</Typography.Text>
            <Switch
              checked={runtime.autostart}
              disabled={busy || (!runtime.running && !runtime.autostart)}
              onChange={(enabled) => void setAutostart(enabled)}
            />
          </Space>
        )}
        {runtime && !runtime.installed && (
          <Popconfirm
            title={l(
              'Install HAProxy from the system repository?',
              'Установить HAProxy из системного репозитория?',
            )}
            description={l(
              'The new stock service will stay masked. Existing services are not changed.',
              'Новая штатная служба останется заблокированной. Существующие службы не изменяются.',
            )}
            onConfirm={() => void manage('install')}
          >
            <Button disabled={busy || runtime.managed}>
              {l('Install HAProxy', 'Установить HAProxy')}
            </Button>
          </Popconfirm>
        )}
        {runtime && (
          <Alert
            type={runtime.running ? 'success' : 'info'}
            title={
              runtime.running
                ? l('HAProxy running', 'HAProxy работает')
                : l('HAProxy stopped', 'HAProxy остановлен')
            }
            description={
              runtime.managed
                ? l(
                    'Stop before editing saved groups.',
                    'Остановите службу перед изменением групп.',
                  )
                : undefined
            }
          />
        )}
        {saved && (
          <Alert
            type="success"
            title={l('Saved draft synchronized', 'Сохранённый план синхронизирован')}
          />
        )}
        {groups.map((group, index) => (
          <Card
            key={group.key}
            size="small"
            title={l('Group', 'Группа') + ' ' + (index + 1)}
            extra={
              <Button
                danger
                disabled={busy || groups.length === 1}
                onClick={() => {
                  setSaved(false);
                  setGroups((old) => old.filter((item) => item.key !== group.key));
                  setPreview(undefined);
                  setValidation(undefined);
                }}
              >
                {l('Remove', 'Удалить')}
              </Button>
            }
          >
            <Space orientation="vertical" style={{ width: '100%' }}>
              <Space>
                <Typography.Text>{l('Public TCP port', 'Внешний TCP-порт')}</Typography.Text>
                <InputNumber
                  min={1}
                  max={65535}
                  precision={0}
                  value={group.port}
                  disabled={busy}
                  onChange={(port) => change(group.key, { port })}
                />
                <Typography.Text>IPv6</Typography.Text>
                <Switch
                  checked={group.ipv6}
                  disabled={busy}
                  onChange={(ipv6) => change(group.key, { ipv6 })}
                />
              </Space>
              <Input
                placeholder={l(
                  'Public hostname for REALITY / ShadowTLS',
                  'Домен для REALITY / ShadowTLS',
                )}
                value={group.publicDomain}
                disabled={busy}
                onChange={(e) => change(group.key, { publicDomain: e.target.value })}
              />
              <Select
                mode="multiple"
                allowClear
                disabled={busy || !preview?.groups?.[index]}
                value={group.inboundIds}
                onChange={(inboundIds: number[]) => change(group.key, { inboundIds })}
                options={(preview?.groups?.[index]?.candidates ?? []).map((row) => ({
                  value: row.id,
                  label:
                    row.name +
                    ' · ' +
                    row.protocol +
                    ' · ' +
                    row.port +
                    (row.migratable ? ' · ' + l('migration required', 'требуется перенос') : ''),
                  disabled:
                    (Boolean(row.reason) && !row.migratable) ||
                    groups.some(
                      (other) => other.key !== group.key && other.inboundIds.includes(row.id),
                    ),
                }))}
                placeholder={l(
                  'Load and select local TLS inbounds',
                  'Загрузите и выберите подключения',
                )}
                style={{ width: '100%' }}
              />
            </Space>
          </Card>
        ))}
        <Space wrap>
          <Button disabled={busy || groups.length >= 16} onClick={add}>
            {l('Add port group', 'Добавить группу портов')}
          </Button>
          <Button loading={busy} disabled={!valid} onClick={() => void load(false)}>
            {l('Refresh plan', 'Обновить план')}
          </Button>
          <Button
            type="primary"
            loading={busy}
            disabled={!valid || groups.some((group) => !group.inboundIds.length)}
            onClick={() => void load(true)}
          >
            {l('Validate all groups', 'Проверить все группы')}
          </Button>
        </Space>
        {error && <Alert type="error" title={error} />}
        {preview?.blockers.map((blocker, index) => (
          <Alert key={index} type="warning" title={blocker} />
        ))}
        {preview?.migrations?.map((move) => (
          <Alert
            key={move.id}
            type="info"
            title={l('Proposed migration', 'Предлагаемый перенос') + ' #' + move.id}
            description={
              (move.oldListen || '*') +
              ':' +
              move.oldPort +
              ' → ' +
              move.newListen +
              ':' +
              move.newPort
            }
          />
        ))}
        {Boolean(preview?.migrations?.length) && !runtime?.migrated && (
          <Popconfirm
            title={l('Migrate and restart the VPN core?', 'Перенести и перезапустить VPN-ядро?')}
            description={l(
              'Supported TCP TLS, VLESS REALITY, ShadowTLS and compatible VetrOFF/TrustTunnel. Client connections may disconnect; refresh subscriptions after migration.',
              'Совместимые TCP TLS, VLESS REALITY, ShadowTLS и VetrOFF/TrustTunnel. Подключения могут прерваться; обновите подписки после переноса.',
            )}
            onConfirm={() => void applyMigration()}
          >
            <Button type="primary" disabled={busy || !runtime?.installed || runtime.managed}>
              {l('Apply migration', 'Применить перенос')}
            </Button>
          </Popconfirm>
        )}
        {runtime?.migrated && (
          <Popconfirm
            title={l('Restore original listeners?', 'Восстановить исходные порты?')}
            onConfirm={() => void manage('restore')}
          >
            <Button danger disabled={busy}>
              {l('Restore listeners', 'Восстановить подключения')}
            </Button>
          </Popconfirm>
        )}
        {validation && (
          <>
            <Alert
              type={validation.valid ? 'success' : 'error'}
              title={
                validation.valid
                  ? l('HAProxy syntax valid', 'Синтаксис HAProxy корректен')
                  : l('Validation failed', 'Проверка не пройдена')
              }
              description={validation.diagnostic}
            />
            {validation.preview.routes.map((route) => (
              <Typography.Text key={route.publicPort + ':' + route.id}>
                {route.protocol}: {route.publicAddress}:{route.publicPort} · SNI {route.sni} →{' '}
                {route.backend}
              </Typography.Text>
            ))}
            {validation.preview.config && (
              <Input.TextArea
                readOnly
                autoSize={{ minRows: 4, maxRows: 14 }}
                value={validation.preview.config}
              />
            )}
            {validation.unit && (
              <Input.TextArea
                readOnly
                autoSize={{ minRows: 4, maxRows: 12 }}
                value={validation.unit}
              />
            )}
            <Alert
              type="info"
              title={l(
                'Save groups and start the service separately.',
                'Сохраните группы и запустите службу отдельно.',
              )}
            />
          </>
        )}
      </Space>
    </Card>
  );
}
