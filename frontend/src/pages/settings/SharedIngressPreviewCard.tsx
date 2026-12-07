import { useState } from 'react';
import { Alert, Button, Card, Input, InputNumber, Select, Space, Switch, Typography } from 'antd';
import { useTranslation } from 'react-i18next';
import { HttpUtil } from '@/utils';

type Preview = {
  port: number;
  candidates: {
    id: number;
    name: string;
    protocol: string;
    port: number;
    sni?: string;
    reason?: string;
  }[];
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
};

type Validation = { preview: Preview; valid: boolean; systemd: boolean; unitName: string; unit?: string; diagnostic?: string; activationReady: boolean };

const api = '/panel/api/setting/anti-dpi/shared-ingress';

export default function SharedIngressPreviewCard() {
  const { i18n } = useTranslation();
  const ru = (i18n.resolvedLanguage || i18n.language || '').startsWith('ru');
  const l = (en: string, russian: string) => (ru ? russian : en);
  const [preview, setPreview] = useState<Preview>();
  const [domain, setDomain] = useState('');
  const [port, setPort] = useState<number | null>(443);
  const portValid = port !== null && Number.isInteger(port) && port >= 1 && port <= 65535;
  const [ids, setIds] = useState<number[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [checked, setChecked] = useState(false);
  const [ipv6, setIpv6] = useState(false);
  const [validation, setValidation] = useState<Validation>();

  async function load(check: boolean) {
    if (busy || !portValid) return;
    setBusy(true);
    setError('');
    setChecked(false);
    setValidation(undefined);
    try {
      const result = await HttpUtil.post<Preview>(api + '/preview', { publicDomain: domain, inboundIds: check ? ids : [], ipv6, port }, { silent: true });
      if (!result?.success || !result.obj) throw new Error(result?.msg || 'Preview unavailable');
      setPreview(result.obj);
      if (!check) setIds((old) => old.filter((id) => result.obj?.candidates.some((row) => row.id === id && !row.reason)));
      setChecked(check);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function validate() {
    if (busy || !portValid) return;
    setBusy(true);
    setError('');
    setValidation(undefined);
    try {
      const result = await HttpUtil.post<Validation>(api + '/validate', { publicDomain: domain, inboundIds: ids, ipv6, port }, { silent: true });
      if (!result?.success || !result.obj) throw new Error(result?.msg || 'Validation failed');
      setPreview(result.obj.preview);
      setValidation(result.obj);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Card size="small" title={l('Shared TCP port', 'Общий TCP-порт')}>
      <Space orientation="vertical" style={{ width: '100%' }}>
        <Typography.Text type="secondary">
          {l(
            'Independent HAProxy planning without MTProto. Preview only: no services, ports or subscriptions are changed.',
            'Независимый HAProxy без MTProto. Только предварительный план: службы, порты и подписки не изменяются.',
          )}
        </Typography.Text>
        <Space>
          <Typography.Text>{l("Public TCP port", "Внешний TCP-порт")}</Typography.Text>
          <InputNumber min={1} max={65535} precision={0} value={port} disabled={busy} aria-label={l("Public TCP port", "Внешний TCP-порт")} onChange={(value) => { setPort(value); setPreview(undefined); setChecked(false); setValidation(undefined); }} />
        </Space>
        <Button loading={busy} disabled={!portValid} onClick={() => void load(false)}>
          {l('Find compatible connections', 'Найти совместимые подключения')}
        </Button>
        {error && <Alert type="error" title={error} />}
        {preview && (
          <>
            <Input
              aria-label={l('Public hostname', 'Публичный домен')}
              placeholder={l('Public hostname for REALITY / ShadowTLS', 'Публичный домен для REALITY / ShadowTLS')}
              value={domain}
              disabled={busy}
              onChange={(e) => { setDomain(e.target.value); setChecked(false); }}
            />
            <Select
              mode="multiple"
              allowClear
              disabled={busy}
              aria-label={l('Connections', 'Подключения')}
              value={ids}
              onChange={(value: number[]) => { setIds(value); setChecked(false); }}
              options={preview.candidates.map((row) => ({
                value: row.id,
                label: row.name + ' · ' + row.protocol + ' · ' + row.port + (row.reason ? ' — ' + row.reason : ''),
                disabled: Boolean(row.reason),
              }))}
              placeholder={l('Select local TLS connections', 'Выберите локальные TLS-подключения')}
              style={{ width: '100%' }}
            />
            <Space>
              <Typography.Text>{l('IPv4 + IPv6', 'IPv4 + IPv6')}</Typography.Text>
              <Switch checked={ipv6} disabled={busy} onChange={(value) => { setIpv6(value); setChecked(false); setValidation(undefined); }} />
            </Space>
            <Button type="primary" loading={busy} disabled={!ids.length || !portValid} onClick={() => void load(true)}>
              {l('Check configuration', 'Проверить конфигурацию')}
            </Button>
            {checked && (
              <>
                {preview.blockers.map((blocker, i) => <Alert key={i} type="warning" title={blocker} />)}
                {preview.routes.map((route) => (
                  <Typography.Text key={route.id}>
                    {route.protocol}: {route.publicAddress}:{route.publicPort} · SNI {route.sni} → {route.backend}
                  </Typography.Text>
                ))}
                {preview.config && (
                  <>
                    <Input.TextArea readOnly autoSize={{ minRows: 4, maxRows: 14 }} value={preview.config} />
                    <Button disabled={!preview.haproxyInstalled} loading={busy} onClick={() => void validate()}>
                      {l('Validate with HAProxy', 'Проверить бинарником HAProxy')}
                    </Button>
                  </>
                )}
                {validation && (
                  <>
                    <Alert type={validation.valid ? 'success' : 'error'} title={validation.valid ? l('HAProxy syntax valid', 'Синтаксис HAProxy корректен') : l('Validation failed', 'Проверка не пройдена')} description={validation.diagnostic} />
                    <Typography.Text type="secondary">{l('Service', 'Служба')}: {validation.unitName} · systemd: {validation.systemd ? l('available', 'доступен') : l('unavailable', 'недоступен')}</Typography.Text>
                    {validation.unit && <Input.TextArea readOnly autoSize={{ minRows: 4, maxRows: 12 }} value={validation.unit} />}
                    <Alert type="info" title={l('Activation is not available yet. No service has been started.', 'Активация пока недоступна. Служба не запущена.')} />
                  </>
                )}
              </>
            )}
          </>
        )}
      </Space>
    </Card>
  );
}
