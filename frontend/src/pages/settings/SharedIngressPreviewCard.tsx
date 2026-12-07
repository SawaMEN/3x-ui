import { useState } from 'react';
import { Alert, Button, Card, Input, Select, Space, Typography } from 'antd';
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
  }[];
  blockers: string[];
  haproxyInstalled: boolean;
  config?: string;
};

const api = '/panel/api/setting/anti-dpi/shared-ingress';

export default function SharedIngressPreviewCard() {
  const { i18n } = useTranslation();
  const ru = (i18n.resolvedLanguage || i18n.language || '').startsWith('ru');
  const l = (en: string, russian: string) => (ru ? russian : en);
  const [preview, setPreview] = useState<Preview>();
  const [domain, setDomain] = useState('');
  const [ids, setIds] = useState<number[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [checked, setChecked] = useState(false);

  async function load(check: boolean) {
    if (busy) return;
    setBusy(true);
    setError('');
    setChecked(false);
    try {
      const result = check
        ? await HttpUtil.post<Preview>(api + '/preview', { publicDomain: domain, inboundIds: ids }, { silent: true })
        : await HttpUtil.get<Preview>(api, undefined, { silent: true });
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

  return (
    <Card size="small" title={l('Shared TCP port 443', 'Общий TCP-порт 443')}>
      <Space orientation="vertical" style={{ width: '100%' }}>
        <Typography.Text type="secondary">
          {l(
            'Independent HAProxy planning without MTProto. Preview only: no services, ports or subscriptions are changed.',
            'Независимый HAProxy без MTProto. Только предварительный план: службы, порты и подписки не изменяются.',
          )}
        </Typography.Text>
        <Button loading={busy} onClick={() => void load(false)}>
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
            <Button type="primary" loading={busy} disabled={!ids.length} onClick={() => void load(true)}>
              {l('Check configuration', 'Проверить конфигурацию')}
            </Button>
            {checked && (
              <>
                {preview.blockers.map((blocker, i) => <Alert key={i} type="warning" title={blocker} />)}
                {preview.routes.map((route) => (
                  <Typography.Text key={route.id}>
                    {route.protocol}: {route.publicAddress}:443 · SNI {route.sni} → {route.backend}
                  </Typography.Text>
                ))}
                {preview.config && (
                  <Input.TextArea readOnly autoSize={{ minRows: 4, maxRows: 14 }} value={preview.config} />
                )}
              </>
            )}
          </>
        )}
      </Space>
    </Card>
  );
}
