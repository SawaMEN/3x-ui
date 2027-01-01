import { useRef } from 'react';
import { useFormContext, useWatch } from 'react-hook-form';
import { useTranslation } from 'react-i18next';
import { Card, Flex, Radio, Tag, Typography, theme } from 'antd';
import { KeyOutlined, LockOutlined, SafetyCertificateOutlined } from '@ant-design/icons';
import { FormField } from '@/components/form/rhf';
import { vetroffQUICSupported, type VetroffOptions } from '@/schemas/protocols/inbound/vetroff';
import SniSearchInput from '../security/SniSearchInput';
import VetroffTLS from './VetroffTLS';

type TLSDraft = {
  node: number;
  hostname: string;
  certificate: string;
  privateKey: string;
  options: Pick<VetroffOptions, 'autoTLS' | 'autoPin' | 'pin' | 'webRoot'>;
  incompatible: Partial<VetroffOptions>;
  expectedTransport: string;
};

export default function VetroffSecurity() {
  const { t } = useTranslation();
  const label = (name: string) => t('pages.inbounds.form.vetroffOptions.' + name);
  const { token } = theme.useToken();
  const { control, getValues, setValue, clearErrors } = useFormContext();
  const node = Number(useWatch({ control, name: 'nodeId' }) || 0);
  const reality = useWatch({ control, name: 'settings.vetroff.security' }) === 'reality';
  const tlsDraft = useRef<TLSDraft | null>(null);
  const realityName = useRef<string | null>(null);

  function switchMode(next: unknown) {
    const current = getValues('settings.vetroff') as VetroffOptions;
    const hostname = String(getValues('settings.hostname') || '');
    const update = { shouldDirty: true };
    const set = (key: string, value: unknown) => setValue('settings.' + key, value, update);
    clearErrors([
      'settings.hostname',
      'settings.certificate',
      'settings.privateKey',
      'settings.vetroff.pin',
    ]);
    if (!vetroffQUICSupported(current.quicCongestion || 'auto', next === 'reality')) {
      set('vetroff.quicCongestion', 'auto');
    }
    if (next === 'reality') {
      const { autoTLS, autoPin, pin, webRoot, transport, tlsBackend, bond, bondHub, discover } =
        current;
      const incompatible: Partial<VetroffOptions> = {};
      if (transport === 'wss' || transport === 'vat') incompatible.transport = transport;
      if (tlsBackend === 'go') incompatible.tlsBackend = tlsBackend;
      if (transport === 'vat' || discover) Object.assign(incompatible, { bond, bondHub, discover });
      tlsDraft.current = {
        node,
        hostname,
        certificate: getValues('settings.certificate') || '',
        privateKey: getValues('settings.privateKey') || '',
        options: { autoTLS, autoPin, pin, webRoot },
        incompatible,
        expectedTransport:
          transport === 'vat' ? 'h3-connect' : transport === 'wss' ? 'h2-connect' : transport,
      };
      set('hostname', realityName.current ?? hostname);
      set('certificate', '');
      set('privateKey', '');
      set('vetroff.autoTLS', false);
      set('vetroff.autoPin', false);
      set('vetroff.pin', '');
      set('vetroff.webRoot', '');
      if (incompatible.transport) set('vetroff.transport', tlsDraft.current.expectedTransport);
      if (incompatible.tlsBackend) set('vetroff.tlsBackend', 'auto');
      if (transport === 'vat' || discover) {
        set('vetroff.discover', false);
        set('vetroff.bond', false);
        if (!current.nodes?.length) set('vetroff.bondHub', false);
      }
    } else {
      realityName.current = hostname;
      const draft = tlsDraft.current?.node === node ? tlsDraft.current : null;
      set('hostname', draft?.hostname ?? '');
      set('certificate', draft?.certificate ?? '');
      set('privateKey', draft?.privateKey ?? '');
      const restored = draft?.options ?? { autoTLS: true, autoPin: true, pin: '', webRoot: '' };
      for (const [key, value] of Object.entries(restored)) set('vetroff.' + key, value);
      // Restore automatically adjusted choices only if the user did not
      // select a different transport while trying REALITY.
      const saved = draft?.incompatible;
      if (
        saved &&
        current.transport === draft?.expectedTransport &&
        !(
          saved.transport === 'vat' &&
          (current.enableUDP ||
            current.h3Listen ||
            current.padding ||
            current.adaptivePadding ||
            current.protocolPolicy === 'strict')
        ) &&
        !(
          saved.discover &&
          (current.fallbackServers?.length || current.protocolPolicy === 'strict')
        )
      ) {
        for (const [key, value] of Object.entries(saved)) set('vetroff.' + key, value);
        if (saved.transport === 'vat') set('vetroff.h3Fallback', '');
        if (saved.transport === 'wss' || saved.tlsBackend === 'go')
          set('vetroff.browserProfile', 'auto');
      }
    }
  }

  return (
    <Card
      size="small"
      title={
        <Flex align="center" gap={8}>
          <LockOutlined />
          {label('security')}
        </Flex>
      }
      extra={<Tag color={reality ? 'purple' : 'blue'}>{reality ? 'NSS · v2' : 'TLS 1.3'}</Tag>}
    >
      <Flex vertical gap={14}>
        <FormField
          name="settings.vetroff.security"
          transform={{ input: (value) => value || 'tls' }}
          onAfterChange={switchMode}
          style={{ marginBottom: 0 }}
        >
          <Radio.Group
            block
            size="large"
            buttonStyle="solid"
            optionType="button"
            aria-label={label('security')}
            options={[
              {
                value: 'tls',
                label: (
                  <span>
                    <SafetyCertificateOutlined aria-hidden /> TLS
                  </span>
                ),
              },
              {
                value: 'reality',
                label: (
                  <span>
                    <KeyOutlined aria-hidden /> REALITY
                  </span>
                ),
              },
            ]}
          />
        </FormField>
        {reality ? (
          <>
            <FormField
              name="settings.hostname"
              required
              label={label('realityName')}
              style={{ marginBottom: 0 }}
              extra={label('realityHint')}
            >
              <SniSearchInput
                key={node}
                purpose="reality"
                allowClear
                placeholder="www.example.com"
              />
            </FormField>
            <Flex
              vertical
              gap={4}
              style={{
                padding: token.paddingSM,
                borderRadius: token.borderRadiusLG,
                background: token.colorFillQuaternary,
              }}
            >
              <Typography.Text strong>
                <KeyOutlined /> {label('realityKeys')}
              </Typography.Text>
              <Typography.Text type="secondary">{label('realityRequirements')}</Typography.Text>
            </Flex>
          </>
        ) : (
          <VetroffTLS />
        )}
      </Flex>
    </Card>
  );
}
