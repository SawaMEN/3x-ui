import { Alert, Collapse, Form, Input, Select } from 'antd';
import { useTranslation } from 'react-i18next';
import {
  vetroffLinkInfo,
  vetroffLinkChange,
  VETROFF_FIREFOX_OPTIONS,
} from '@/lib/xray/vetroff-profile';
import VetroffCongestion from '@/pages/inbounds/form/protocols/VetroffCongestion';
import { InstallVPNButton } from '@/pages/inbounds/form/protocols/additional-vpn';

export default function VetroffOutboundEditor({
  settings,
  update,
}: {
  settings: Record<string, unknown>;
  update: (values: Record<string, unknown>) => void;
}) {
  const { t } = useTranslation();
  const label = (key: string) => t(`pages.inbounds.form.vetroffOptions.${key}`);
  const info = vetroffLinkInfo(String(settings.link ?? ''));
  return (
    <>
      <Form.Item label={label('link')} extra={label('linkHint')}>
        <Input.Password
          aria-label={label('link')}
          value={String(settings.link ?? '')}
          onChange={(e) => {
            const next = vetroffLinkChange(e.target.value.trim());
            const nextInfo = vetroffLinkInfo(next.link);
            update(
              nextInfo
                ? { ...next, tcpCongestion: 'auto', quicCongestion: 'auto', brutalMbps: 0 }
                : next,
            );
          }}
          placeholder="vetroff://..."
          autoComplete="new-password"
          spellCheck={false}
        />
      </Form.Item>
      {!!settings.link && !info && (
        <Alert showIcon type="error" description={label('invalidLink')} />
      )}
      {info && (
        <Alert
          type="info"
          showIcon
          description={[
            t('pages.inbounds.form.vetroffOptions.serverCount', { total: info.servers }),
            label('transportNames.' + info.transport),
            info.reality ? 'REALITY' : 'TLS',
            info.browser,
            info.bond ? (info.bondUDP ? 'Bond · TCP + UDP' : 'Bond · TCP') : undefined,
            info.fallback === 'h2' ? 'HTTP/3 → HTTP/2' : undefined,
          ]
            .filter(Boolean)
            .join(' · ')}
        />
      )}
      {info?.fallback === 'none' && (
        <Alert type="info" showIcon description={label('noRecovery')} />
      )}
      {info?.transport === 'vat' && <Alert type="info" showIcon description={label('vatHint')} />}
      {info?.reality && <Alert type="warning" showIcon description={label('realityRuntime')} />}
      {info && (
        <VetroffCongestion
          settings={settings}
          update={update}
          outbound
          neqo={info.reality}
          tcp={
            !info.transport.startsWith('h3-') ||
            info.fallback === 'h2' ||
            settings.h3Fallback === 'h2'
          }
          quic={info.transport.startsWith('h3-') || info.transport === 'vat'}
        />
      )}
      <Collapse
        size="small"
        items={[
          {
            key: 'vetroff-outbound',
            label: label('advanced'),
            children: (
              <>
                <InstallVPNButton protocol="vetroff" />
                {info && (!info.bond || info.bondUDP) && (
                  <Form.Item label={label('enableUDP')}>
                    <Select
                      value={
                        settings.enableUDP === true
                          ? settings.udpStream === true
                            ? 'stream'
                            : 'on'
                          : 'off'
                      }
                      options={['off', 'on', 'stream'].map((value) => ({
                        value,
                        label: label(`udpMode.${value}`),
                      }))}
                      onChange={(mode) =>
                        update({
                          enableUDP: mode !== 'off',
                          udpStream: mode === 'stream',
                        })
                      }
                    />
                  </Form.Item>
                )}
                {(info?.allowQUIC || !!settings.h3Fallback || !!settings.quicHandshakeTimeout) && (
                  <>
                    {(!info?.fallback || !!settings.h3Fallback) && (
                      <Form.Item label={label('h3Fallback')} extra={label('h3FallbackHint')}>
                        <Select
                          value={String(settings.h3Fallback || '')}
                          options={[
                            { value: '', label: label('automatic') },
                            { value: 'none', label: label('udpMode.off') },
                            { value: 'h2', label: 'HTTP/2' },
                          ]}
                          onChange={(value) =>
                            update({
                              h3Fallback: value,
                              ...(value !== 'h2' && { tcpCongestion: 'auto' }),
                            })
                          }
                        />
                      </Form.Item>
                    )}
                    <Form.Item
                      label={label('quicHandshakeTimeout')}
                      extra={label('quicHandshakeTimeoutHint')}
                    >
                      <Input
                        value={String(settings.quicHandshakeTimeout ?? '')}
                        onChange={(e) => update({ quicHandshakeTimeout: e.target.value.trim() })}
                        placeholder={label('automatic')}
                      />
                    </Form.Item>
                  </>
                )}
                {(!info?.reality || !!settings.caCert) && (
                  <Form.Item label={label('caCert')}>
                    <Input
                      value={String(settings.caCert ?? '')}
                      onChange={(e) => update({ caCert: e.target.value })}
                      placeholder="/etc/ssl/vetroff/ca.pem"
                    />
                  </Form.Item>
                )}
                {(info?.allowBrowser || !!settings.browserProfile) && (
                  <Form.Item label={label('browserProfile')}>
                    <Select
                      value={String(settings.browserProfile || 'none')}
                      onChange={(value) =>
                        update({ browserProfile: value === 'none' ? '' : value })
                      }
                      options={[
                        { value: 'none', label: label('automatic') },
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
  );
}
