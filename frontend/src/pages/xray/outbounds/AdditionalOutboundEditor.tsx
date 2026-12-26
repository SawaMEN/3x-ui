import { Alert, Button, Collapse, Form, Input, InputNumber, Select, Space } from 'antd';
import { useTranslation } from 'react-i18next';
import {
  vetroffLinkInfo,
  vetroffLinkChange,
  VETROFF_FIREFOX_OPTIONS,
} from '@/lib/xray/vetroff-profile';
import OpenFluxOutboundEditor from './OpenFluxOutboundEditor';
import { InstallVPNButton } from '@/pages/inbounds/form/protocols/additional-vpn';

export default function AdditionalOutboundEditor({
  text,
  onChange,
}: {
  text: string;
  onChange: (text: string) => void;
}) {
  const { t } = useTranslation();
  let raw: Record<string, unknown>;
  try {
    raw = JSON.parse(text) as Record<string, unknown>;
  } catch {
    return null;
  }
  const protocol = raw?.protocol;
  const vetroffLabel = (key: string) => t(`pages.inbounds.form.vetroffOptions.${key}`);
  if (!['fptn', 'openflux', 'vetroff', 'snell', 'singbox:snell'].includes(String(protocol)))
    return null;
  const settings = (raw.settings ?? {}) as Record<string, unknown>;
  const info = protocol === 'vetroff' ? vetroffLinkInfo(String(settings.link ?? '')) : null;
  const isSnell = protocol === 'snell' || protocol === 'singbox:snell';
  const snellVersion = Number(settings.version ?? 6) === 4 ? 4 : 6;
  const modeOptions = ['default', 'unshaped'].map((mode) => ({ value: mode, label: mode }));
  const obfsOptions = ['none', 'http'].map((mode) => ({ value: mode, label: mode }));
  const update = (values: Record<string, unknown>) =>
    onChange(JSON.stringify({ ...raw, settings: { ...settings, ...values } }, null, 2));
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      {!isSnell && protocol !== 'openflux' && protocol !== 'vetroff' && (
        <Alert type="info" showIcon description={t('pages.inbounds.form.vpnOutboundHint')} />
      )}
      {protocol === 'fptn' ? (
        <>
          <InstallVPNButton protocol="fptn" />
          <Form.Item label={t('pages.inbounds.form.fptnToken')}>
            <Input.TextArea
              value={String(settings.token ?? '')}
              onChange={(e) => update({ token: e.target.value })}
              autoSize
            />
          </Form.Item>
          <Form.Item label="MTU">
            <InputNumber
              value={Number(settings.mtu ?? 1400)}
              min={576}
              max={9000}
              onChange={(mtu) => update({ mtu })}
            />
          </Form.Item>
          <Form.Item label="SNI">
            <Input
              value={String(settings.sni ?? '')}
              onChange={(e) => update({ sni: e.target.value })}
            />
          </Form.Item>
          <Form.Item label={t('pages.inbounds.form.fptnBypass')}>
            <Select
              value={String(settings.bypass ?? 'sni-spoofing')}
              options={['sni-spoofing', 'obfuscation'].map((value) => ({ value, label: value }))}
              onChange={(bypass) => update({ bypass })}
            />
          </Form.Item>
          <Button
            onClick={() => update({ mtu: 1280, bypass: 'sni-spoofing', sni: 'www.bing.com' })}
          >
            {t('pages.inbounds.form.vpnMobile')}
          </Button>
        </>
      ) : protocol === 'vetroff' ? (
        <>
          <InstallVPNButton protocol="vetroff" />
          <Form.Item label={vetroffLabel('link')} extra={vetroffLabel('linkHint')}>
            <Input.TextArea
              rows={3}
              value={String(settings.link ?? '')}
              onChange={(e) => update(vetroffLinkChange(e.target.value.trim()))}
              placeholder="vetroff://..."
              autoComplete="off"
              spellCheck={false}
            />
          </Form.Item>
          {info && (
            <Alert
              type="info"
              showIcon
              description={[
                vetroffLabel('link') + ' v' + info.version,
                vetroffLabel('transportNames.' + info.transport),
                info.reality ? 'REALITY' : 'TLS',
                info.browser,
              ]
                .filter(Boolean)
                .join(' · ')}
            />
          )}
          {info?.transport === 'vat' && (
            <Alert type="info" showIcon description={vetroffLabel('vatHint')} />
          )}
          {info?.reality && (
            <Alert type="warning" showIcon description={vetroffLabel('realityRuntime')} />
          )}
          <Collapse
            ghost
            items={[
              {
                key: 'vetroff-outbound',
                label: vetroffLabel('advanced'),
                children: (
                  <>
                    <Form.Item label={vetroffLabel('enableUDP')}>
                      <Select
                        value={
                          settings.enableUDP === true
                            ? settings.udpStream === true
                              ? 'stream'
                              : 'on'
                            : 'off'
                        }
                        options={(info?.bond ? ['off'] : ['off', 'on', 'stream']).map((value) => ({
                          value,
                          label: vetroffLabel(`udpMode.${value}`),
                        }))}
                        onChange={(mode) =>
                          update({
                            enableUDP: mode !== 'off',
                            udpStream: mode === 'stream',
                          })
                        }
                      />
                    </Form.Item>
                    {(info?.allowQUIC ||
                      !!settings.h3Fallback ||
                      !!settings.quicHandshakeTimeout) && (
                      <>
                        <Form.Item
                          label={vetroffLabel('h3Fallback')}
                          extra={vetroffLabel('h3FallbackHint')}
                        >
                          <Select
                            value={String(settings.h3Fallback || 'none')}
                            options={[
                              { value: 'none', label: vetroffLabel('udpMode.off') },
                              { value: 'h2', label: 'HTTP/2' },
                            ]}
                            onChange={(value) =>
                              update({ h3Fallback: value === 'none' ? '' : value })
                            }
                          />
                        </Form.Item>
                        <Form.Item
                          label={vetroffLabel('quicHandshakeTimeout')}
                          extra={vetroffLabel('quicHandshakeTimeoutHint')}
                        >
                          <Input
                            value={String(settings.quicHandshakeTimeout ?? '')}
                            onChange={(e) =>
                              update({ quicHandshakeTimeout: e.target.value.trim() })
                            }
                            placeholder={vetroffLabel('automatic')}
                          />
                        </Form.Item>
                      </>
                    )}
                    {(!info?.reality || !!settings.caCert) && (
                      <Form.Item label={vetroffLabel('caCert')}>
                        <Input
                          value={String(settings.caCert ?? '')}
                          onChange={(e) => update({ caCert: e.target.value })}
                          placeholder="/etc/ssl/vetroff/ca.pem"
                        />
                      </Form.Item>
                    )}
                    {(info?.allowBrowser || !!settings.browserProfile) && (
                      <Form.Item label={vetroffLabel('browserProfile')}>
                        <Select
                          value={String(settings.browserProfile || 'none')}
                          onChange={(value) =>
                            update({ browserProfile: value === 'none' ? '' : value })
                          }
                          options={[
                            { value: 'none', label: vetroffLabel('automatic') },
                            ...(info?.allowBrowser ? VETROFF_FIREFOX_OPTIONS : []),
                          ]}
                        />
                      </Form.Item>
                    )}
                  </>
                ),
              },
            ]}
          />
        </>
      ) : protocol === 'openflux' ? (
        <>
          <OpenFluxOutboundEditor settings={settings} update={update} />
        </>
      ) : (
        <>
          <Alert type="info" showIcon description={t('pages.inbounds.form.snellOutboundHint')} />
          <Form.Item
            label={t('pages.inbounds.form.snellVersion')}
            tooltip={t('pages.inbounds.form.snellVersionTooltip')}
          >
            <Select
              value={snellVersion}
              options={[
                { value: 4, label: 'v4 (server v5)' },
                { value: 6, label: 'v6' },
              ]}
              onChange={(version: 4 | 6) =>
                update({
                  version,
                  mode: version === 6 ? 'default' : undefined,
                  obfs_mode: version === 4 ? 'none' : undefined,
                  obfs_host: undefined,
                })
              }
            />
          </Form.Item>
          <Form.Item label="PSK" tooltip={t('pages.inbounds.form.snellPskTooltip')}>
            <Input.Password
              value={String(settings.psk ?? '')}
              onChange={(e) => update({ psk: e.target.value })}
            />
          </Form.Item>
          <Form.Item label="User key" tooltip={t('pages.inbounds.form.snellUserkeyTooltip')}>
            <Input.Password
              value={String(settings.userkey ?? '')}
              onChange={(e) => update({ userkey: e.target.value })}
            />
          </Form.Item>
          {snellVersion === 6 ? (
            <Form.Item
              label={t('pages.inbounds.form.snellMode')}
              tooltip={t('pages.inbounds.form.snellModeTooltip')}
            >
              <Select
                value={String(settings.mode ?? 'default')}
                options={modeOptions}
                onChange={(mode) => update({ mode })}
              />
            </Form.Item>
          ) : (
            <>
              <Form.Item
                label={t('pages.inbounds.form.snellObfs')}
                tooltip={t('pages.inbounds.form.snellObfsTooltip')}
              >
                <Select
                  value={String(settings.obfs_mode ?? 'none')}
                  options={obfsOptions}
                  onChange={(obfs_mode) =>
                    update({
                      obfs_mode,
                      obfs_host:
                        obfs_mode === 'http' ? (settings.obfs_host ?? 'bing.com') : undefined,
                    })
                  }
                />
              </Form.Item>
              {settings.obfs_mode === 'http' && (
                <Form.Item
                  label={t('pages.inbounds.form.snellObfsHost')}
                  tooltip={t('pages.inbounds.form.snellObfsHostTooltip')}
                >
                  <Input
                    value={String(settings.obfs_host ?? 'bing.com')}
                    onChange={(e) => update({ obfs_host: e.target.value })}
                  />
                </Form.Item>
              )}
            </>
          )}
        </>
      )}
    </Space>
  );
}
