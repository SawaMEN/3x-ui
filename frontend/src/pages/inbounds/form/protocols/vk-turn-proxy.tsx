import CascadeHint from './cascade-hint';
import VkCallAuthorization, { useVkCallsEnabled } from './vk-call-authorization';
import { useEffect } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Alert,
  Button,
  Card,
  Collapse,
  Divider,
  Form,
  Input,
  InputNumber,
  Select,
  Space,
  Switch,
} from 'antd';
import { MinusOutlined, PlusOutlined } from '@ant-design/icons';
import { useFieldArray, useFormContext, useWatch } from 'react-hook-form';

import { RandomUtil } from '@/utils';
import { FormField } from '@/components/form/rhf';
import { useInboundOptions } from '@/api/queries/useInboundOptions';
import type { VkTurnProxyForward } from '@/schemas/protocols/inbound/vk-turn-proxy';

// vk-turn-proxy is a standalone relay listener that decrypts client traffic
// and forwards it to a compatible UDP inbound or an external UDP endpoint.
// The form is modeled closely on the wireguard inbound form: a field array for
// the clients, each carrying an optional managed WG peer that the backend
// auto-provisions on save.

const WRAP_MODES = ['off', 'optional', 'required'] as const;
const TARGET_LABELS: Record<string, string> = {
  wireguard: 'WireGuard',
  hysteria: 'Hysteria 2',
  tuic: 'TUIC',
};

function destinationSettings(value: string): VkTurnProxyForward {
  const [protocol, rawId] = value.split(':');
  const id = Number(rawId);
  switch (protocol) {
    case 'wireguard':
      return { type: 'wireguardInbound', wireguardInboundId: id };
    case 'hysteria':
      return { type: 'hysteria2Inbound', hysteria2InboundId: id };
    case 'tuic':
      return { type: 'tuicInbound', tuicInboundId: id };
    default:
      return { type: 'external' };
  }
}

// Peer allowedIPs are edited as one comma-separated
// input, matching how upstream edits a client's allowedIPs. The transform keeps
// the stored value an array, so the wire payload shape is unchanged.
const csvList = {
  input: (value: unknown) => (Array.isArray(value) ? value.join(', ') : (value ?? '')),
  output: (value: unknown) =>
    String(value ?? '')
      .split(',')
      .map((entry) => entry.trim())
      .filter((entry) => entry !== ''),
};

function VkTurnClientRow({ index, onRemove }: { index: number; onRemove: () => void }) {
  const { t } = useTranslation();
  const { control } = useFormContext();
  const managed = useWatch({ control, name: `settings.clients.${index}.peerManaged` }) as
    | boolean
    | undefined;

  return (
    <div className="wg-peer">
      <Divider titlePlacement="center">
        <Space>
          <span>{t('pages.inbounds.protocols.vkTurnProxy.clientNumber', { n: index + 1 })}</span>
          <Button
            size="small"
            danger
            aria-label={t('remove')}
            icon={<MinusOutlined aria-hidden />}
            onClick={onRemove}
          />
        </Space>
      </Divider>
      <FormField name={['settings', 'clients', index, 'email']} label={t('pages.inbounds.email')}>
        <Input />
      </FormField>
      <FormField name={['settings', 'clients', index, 'comment']} label={t('comment')}>
        <Input />
      </FormField>
      <FormField
        name={['settings', 'clients', index, 'enable']}
        label={t('enable')}
        valueProp="checked"
      >
        <Switch />
      </FormField>
      <FormField
        name={['settings', 'clients', index, 'totalGB']}
        label={t('pages.inbounds.protocols.vkTurnProxy.totalGB')}
      >
        <InputNumber min={0} />
      </FormField>
      <FormField
        name={['settings', 'clients', index, 'expiryTime']}
        label={t('pages.inbounds.expireDate')}
      >
        <InputNumber />
      </FormField>
      <FormField
        name={['settings', 'clients', index, 'limitIp']}
        label={t('pages.inbounds.protocols.vkTurnProxy.limitIp')}
      >
        <InputNumber min={0} />
      </FormField>
      <Collapse
        size="small"
        items={[
          {
            key: 'peer',
            label: t('pages.inbounds.protocols.vkTurnProxy.advanced'),
            children: (
              <>
                <FormField
                  name={['settings', 'clients', index, 'peerManaged']}
                  label={t('pages.inbounds.protocols.vkTurnProxy.peerManaged')}
                  valueProp="checked"
                >
                  <Switch />
                </FormField>
                {managed ? (
                  <FormField
                    name={['settings', 'clients', index, 'peerPublicKey']}
                    label={t('pages.inbounds.protocols.vkTurnProxy.peerPublicKey')}
                  >
                    <Input
                      disabled
                      placeholder={t('pages.inbounds.protocols.vkTurnProxy.peerManagedHint')}
                    />
                  </FormField>
                ) : (
                  <>
                    <FormField
                      name={['settings', 'clients', index, 'peer', 'privateKey']}
                      label={t('pages.xray.wireguard.secretKey')}
                    >
                      <Input />
                    </FormField>
                    <FormField
                      name={['settings', 'clients', index, 'peer', 'publicKey']}
                      label={t('pages.xray.wireguard.publicKey')}
                    >
                      <Input />
                    </FormField>
                    <FormField
                      name={['settings', 'clients', index, 'peer', 'preSharedKey']}
                      label="PSK"
                    >
                      <Input />
                    </FormField>
                    <FormField
                      name={['settings', 'clients', index, 'peer', 'allowedIPs']}
                      label={t('pages.xray.wireguard.allowedIPs')}
                      transform={csvList}
                    >
                      <Input placeholder="10.0.0.2/32" />
                    </FormField>
                  </>
                )}
              </>
            ),
          },
        ]}
      />
    </div>
  );
}

export default function VkTurnProxyFields() {
  const { t } = useTranslation();
  const { control, getValues, setValue } = useFormContext();
  const forwardType = useWatch({ control, name: 'settings.forward.type' });
  const nodeId = useWatch({ control, name: 'nodeId' });
  const forward = useWatch({ control, name: 'settings.forward' }) as VkTurnProxyForward | undefined;
  const vkLoginEnabled = useVkCallsEnabled();
  const { fields, append, remove } = useFieldArray({ control, name: 'settings.clients' });

  const useCreatedInvite = (invite: string) => {
    const current: string[] = getValues('settings.links') ?? [];
    const legacy: string | undefined = getValues('settings.link');
    const links = legacy ? [invite, legacy, ...current] : [invite, ...current];
    setValue('settings.links', [...new Set(links)], { shouldDirty: true });
    if (legacy) setValue('settings.link', '', { shouldDirty: true });
  };

  const { data: inboundOptions } = useInboundOptions();
  const targets = (inboundOptions ?? []).filter(
    (o) =>
      (o.nodeId ?? 0) === (nodeId ?? 0) &&
      ['wireguard', 'hysteria', 'tuic'].includes(o.protocol ?? ''),
  );
  const targetValue =
    forwardType === 'wireguardInbound' && forward?.wireguardInboundId
      ? `wireguard:${forward.wireguardInboundId}`
      : forwardType === 'hysteria2Inbound' && forward?.hysteria2InboundId
        ? `hysteria:${forward.hysteria2InboundId}`
        : forwardType === 'tuicInbound' && forward?.tuicInboundId
          ? `tuic:${forward.tuicInboundId}`
          : forwardType === 'external' || forwardType === 'host'
            ? 'external'
            : undefined;

  const enabledTargets = targets.filter((o) => o.enable !== false);
  const automaticTarget =
    enabledTargets.length === 1
      ? `${enabledTargets[0].protocol}:${enabledTargets[0].id}`
      : undefined;
  useEffect(() => {
    if (targetValue || !automaticTarget || fields.length > 0) return;
    setValue('settings.forward', destinationSettings(automaticTarget), {
      shouldDirty: true,
      shouldValidate: true,
    });
  }, [automaticTarget, targetValue, fields.length, setValue]);

  const targetOptions = targets.map((o) => ({
    value: `${o.protocol}:${o.id}`,
    label: `${o.remark || o.tag || `#${o.id}`} — ${TARGET_LABELS[o.protocol ?? '']}${o.port ? ` (:${o.port})` : ''}`,
    disabled: o.enable === false || (fields.length > 0 && `${o.protocol}:${o.id}` !== targetValue),
  }));
  if (
    targetValue &&
    targetValue !== 'external' &&
    !targetOptions.some((o) => o.value === targetValue)
  ) {
    targetOptions.push({ value: targetValue, label: targetValue, disabled: true });
  }
  targetOptions.push({
    value: 'external',
    label: t('pages.inbounds.protocols.vkTurnProxy.forwardTypes.external'),
    disabled: fields.length > 0,
  });

  return (
    <>
      <Card
        size="small"
        title={t('pages.inbounds.protocols.vkTurnProxy.setup')}
        style={{ marginBottom: 16 }}
      >
        <p>
          {t(
            vkLoginEnabled
              ? 'pages.inbounds.protocols.vkTurnProxy.authHint'
              : 'pages.inbounds.protocols.vkTurnProxy.setupHint',
          )}
        </p>
        {vkLoginEnabled && <VkCallAuthorization onInvite={useCreatedInvite} />}
        <p style={{ marginTop: 8 }}>
          <a href="https://calls.vk.com/" target="_blank" rel="noopener noreferrer">
            {t('pages.inbounds.protocols.vkTurnProxy.openVk')}
          </a>
        </p>
        <FormField
          name={['settings', 'links']}
          label={t('pages.inbounds.protocols.vkTurnProxy.links')}
        >
          <Select
            mode="tags"
            tokenSeparators={[',', ' ', '\n', '\t']}
            open={false}
            maxTagTextLength={38}
            placeholder="https://vk.com/call/join/…"
          />
        </FormField>
      </Card>
      <Form.Item
        label={t('pages.inbounds.protocols.vkTurnProxy.forward')}
        extra={t('pages.inbounds.protocols.vkTurnProxy.destinationHint')}
        required
      >
        <Select
          value={targetValue}
          onChange={(value) =>
            setValue('settings.forward', destinationSettings(value), {
              shouldDirty: true,
              shouldValidate: true,
            })
          }
          options={targetOptions}
          placeholder={t('pages.inbounds.protocols.vkTurnProxy.selectDestination')}
          showSearch={{ optionFilterProp: 'label' }}
        />
      </Form.Item>
      {(forwardType === 'external' || forwardType === 'host') && (
        <>
          <FormField
            name={['settings', 'forward', 'host']}
            label={t('pages.inbounds.protocols.vkTurnProxy.host')}
          >
            <Input placeholder="vpn.example.com" />
          </FormField>
          <FormField name={['settings', 'forward', 'port']} label={t('pages.inbounds.port')}>
            <InputNumber min={1} max={65535} />
          </FormField>
        </>
      )}

      <Collapse
        size="small"
        style={{ marginBottom: 16 }}
        items={[
          {
            key: 'advanced',
            label: t('pages.inbounds.protocols.vkTurnProxy.advanced'),
            children: (
              <>
                <CascadeHint protocol="vk" />
                <FormField
                  name={['settings', 'link']}
                  label={t('pages.inbounds.protocols.vkTurnProxy.link')}
                >
                  <Input />
                </FormField>
                <FormField
                  name={['settings', 'linkSecondary']}
                  label={t('pages.inbounds.protocols.vkTurnProxy.linkSecondary')}
                >
                  <Input />
                </FormField>
                <Divider titlePlacement="center">
                  {t('pages.inbounds.protocols.vkTurnProxy.wgParams')}
                </Divider>
                <FormField
                  name={['settings', 'sessionMode']}
                  label={t('pages.inbounds.protocols.vkTurnProxy.sessionMode')}
                >
                  <Select
                    options={['auto', 'mainline', 'mux'].map((value) => ({
                      value,
                      label: t(`pages.inbounds.protocols.vkTurnProxy.sessionModes.${value}`),
                    }))}
                  />
                </FormField>
                <FormField
                  name={['settings', 'localEndpoint']}
                  label={t('pages.inbounds.protocols.vkTurnProxy.localEndpoint')}
                >
                  <Input />
                </FormField>
                {forwardType === 'wireguardInbound' && (
                  <>
                    <FormField
                      name={['settings', 'wgDns']}
                      label={t('pages.inbounds.protocols.vkTurnProxy.wgDns')}
                    >
                      <Input />
                    </FormField>
                    <FormField name={['settings', 'wgMtu']} label="MTU">
                      <InputNumber min={1} />
                    </FormField>
                    <FormField
                      name={['settings', 'wgAllowedIps']}
                      label={t('pages.inbounds.protocols.vkTurnProxy.wgAllowedIps')}
                    >
                      <Input placeholder="0.0.0.0/0, ::/0" />
                    </FormField>
                  </>
                )}
                <FormField
                  name={['settings', 'threads']}
                  label={t('pages.inbounds.protocols.vkTurnProxy.threads')}
                >
                  <InputNumber min={1} />
                </FormField>
                <FormField
                  name={['settings', 'credsGroupSize']}
                  label={t('pages.inbounds.protocols.vkTurnProxy.credsGroupSize')}
                >
                  <InputNumber min={1} />
                </FormField>
                <FormField
                  name={['settings', 'useUdp']}
                  label={t('pages.inbounds.protocols.vkTurnProxy.useUdp')}
                  valueProp="checked"
                >
                  <Switch />
                </FormField>
                <FormField
                  name={['settings', 'noObfuscation']}
                  label={t('pages.inbounds.protocols.vkTurnProxy.noObfuscation')}
                  valueProp="checked"
                >
                  <Switch />
                </FormField>

                <Divider titlePlacement="center">
                  {t('pages.inbounds.protocols.vkTurnProxy.wrap')}
                </Divider>
                <FormField
                  name={['settings', 'wrapMode']}
                  label={t('pages.inbounds.protocols.vkTurnProxy.wrapMode')}
                >
                  <Select
                    allowClear
                    options={WRAP_MODES.map((value) => ({
                      value,
                      label: t(`pages.inbounds.protocols.vkTurnProxy.wrapModes.${value}`),
                    }))}
                  />
                </FormField>
                <FormField
                  name={['settings', 'wrapCipher']}
                  label={t('pages.inbounds.protocols.vkTurnProxy.wrapCipher')}
                >
                  <Input />
                </FormField>
                <FormField
                  name={['settings', 'wrapKeyHex']}
                  label={t('pages.inbounds.protocols.vkTurnProxy.wrapKeyHex')}
                >
                  <Input />
                </FormField>
                <FormField
                  name={['settings', 'wrapAcceptClientKeys']}
                  label={t('pages.inbounds.protocols.vkTurnProxy.wrapAcceptClientKeys')}
                  valueProp="checked"
                >
                  <Switch />
                </FormField>

                <Divider titlePlacement="center">
                  {t('pages.inbounds.protocols.vkTurnProxy.panel')}
                </Divider>
                <FormField
                  name={['settings', 'panelGrpc']}
                  label={t('pages.inbounds.protocols.vkTurnProxy.panelGrpc')}
                  tooltip={t('pages.inbounds.protocols.vkTurnProxy.panelGrpcHint')}
                >
                  <Input placeholder="v.wingsnet.org:443" />
                </FormField>
                <FormField
                  name={['settings', 'nodeId']}
                  label={t('pages.inbounds.protocols.vkTurnProxy.nodeId')}
                  tooltip={t('pages.inbounds.protocols.vkTurnProxy.nodeIdHint')}
                >
                  <Input />
                </FormField>
                <FormField
                  name={['settings', 'panelToken']}
                  label={t('pages.inbounds.protocols.vkTurnProxy.panelToken')}
                >
                  <Input.Password />
                </FormField>
                <FormField
                  name={['settings', 'panelCaPin']}
                  label={t('pages.inbounds.protocols.vkTurnProxy.panelCaPin')}
                  tooltip={t('pages.inbounds.protocols.vkTurnProxy.panelCaPinHint')}
                >
                  <Input placeholder="sha256/..." />
                </FormField>
                <FormField
                  name={['settings', 'panelInsecure']}
                  label={t('pages.inbounds.protocols.vkTurnProxy.panelInsecure')}
                  tooltip={t('pages.inbounds.protocols.vkTurnProxy.panelInsecureHint')}
                  valueProp="checked"
                >
                  <Switch />
                </FormField>
              </>
            ),
          },
        ]}
      />

      {(forwardType === 'wireguardInbound' || fields.length > 0) && (
        <>
          <Divider titlePlacement="center">
            {t('pages.inbounds.protocols.vkTurnProxy.clients')}
          </Divider>
          {forwardType !== 'wireguardInbound' && (
            <Alert
              type="warning"
              showIcon
              title={t('pages.inbounds.protocols.vkTurnProxy.clientsNeedWireguard')}
            />
          )}
          {forwardType === 'wireguardInbound' && (
            <Form.Item label={t('pages.inbounds.protocols.vkTurnProxy.clients')}>
              <Button
                size="small"
                onClick={() =>
                  append({
                    id: RandomUtil.randomUUID(),
                    email: RandomUtil.randomLowerAndNum(10),
                    enable: true,
                    subId: RandomUtil.randomLowerAndNum(16),
                    peerManaged: true,
                  })
                }
              >
                <PlusOutlined /> {t('pages.inbounds.protocols.vkTurnProxy.addClient')}
              </Button>
            </Form.Item>
          )}
          {fields.map((field, idx) => (
            <VkTurnClientRow key={field.id} index={idx} onRemove={() => remove(idx)} />
          ))}
        </>
      )}
    </>
  );
}
