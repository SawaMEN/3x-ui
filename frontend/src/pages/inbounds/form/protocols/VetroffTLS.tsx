import { useEffect, useRef } from 'react';
import { useFormContext, useWatch } from 'react-hook-form';
import { useTranslation } from 'react-i18next';
import { Collapse, Flex, Input, Radio, Switch, Typography } from 'antd';
import { FormField } from '@/components/form/rhf';
import { useManagedSniDomains } from '@/api/queries/useManagedSniDomains';
import { managedSniForNode } from '@/lib/managed-sni-target';
import SniSearchInput from '../security/SniSearchInput';

type FilePair = { certificate: string; privateKey: string };

export default function VetroffTLS() {
  const { t } = useTranslation();
  const label = (name: string) => t('pages.inbounds.form.vetroffOptions.' + name);
  const { control, getValues, setValue } = useFormContext();
  const node = Number(useWatch({ control, name: 'nodeId' }) || 0);
  const hostname = String(useWatch({ control, name: 'settings.hostname' }) || '');
  const options = useWatch({ control, name: 'settings.vetroff' });
  const share = useWatch({ control, name: 'shareAddr' });
  const automatic = options?.autoTLS !== false;
  const { data: sites = [], isLoading, isError } = useManagedSniDomains();
  const available = managedSniForNode(sites, node, 'tls');
  const names = new Set(available.map((site) => site.name));
  const previousNode = useRef(node);
  const generated = useRef<string | null>(null);
  const drafts = useRef(new Map<number, FilePair>());

  // A file path has meaning only on the machine that supplied it. Keep
  // manual edits in this form so a round trip through Auto is reversible.
  const selectSource = (auto: boolean) => {
    if (automatic === auto) return;
    if (auto) {
      drafts.current.set(node, {
        certificate: getValues('settings.certificate') || '',
        privateKey: getValues('settings.privateKey') || '',
      });
    }
    const pair = auto ? undefined : drafts.current.get(node);
    const update = { shouldDirty: true, shouldValidate: true };
    setValue('settings.vetroff.autoTLS', auto, update);
    setValue('settings.certificate', pair?.certificate ?? '', update);
    setValue('settings.privateKey', pair?.privateKey ?? '', update);
  };

  useEffect(() => {
    const changed = previousNode.current !== node;
    const update = { shouldDirty: true, shouldValidate: true };
    const current = String(getValues('settings.hostname') || '');
    const certificate = String(getValues('settings.certificate') || '');
    const privateKey = String(getValues('settings.privateKey') || '');
    if (changed) {
      if (!automatic) {
        drafts.current.set(previousNode.current, { certificate, privateKey });
      }
      previousNode.current = node;
      setValue('settings.certificate', '', update);
      setValue('settings.privateKey', '', update);
      setValue('settings.vetroff.autoTLS', true, update);
      setValue('settings.vetroff.pin', '', update);
      setValue('settings.vetroff.autoPin', true, update);
    }
    if (!changed && !automatic) return;
    // Keep an explicitly selected or typed SNI even during background refresh.
    const managed = automatic && certificate && privateKey;
    if (current && current !== generated.current && !(changed && managed)) return;
    if (current && !changed) return;
    const choices = managedSniForNode(sites, node, 'tls');
    const distinct = new Set(choices.map((site) => site.name));
    const preferred =
      choices.find((site) => site.source === 'panel') ??
      choices.find((site) => site.source === 'subscription');
    const suggested = preferred?.name ?? (distinct.size === 1 ? choices[0].name : '');
    const name = node === 0 && (share || options?.publicServer) ? '' : suggested;
    if (current !== name) {
      generated.current = name;
      setValue('settings.hostname', name, update);
    }
  }, [node, automatic, sites, share, options?.publicServer, getValues, setValue]);

  const changeSNI = () => {
    generated.current = null;
    if (!automatic) return;
    setValue('settings.certificate', '', { shouldDirty: true });
    setValue('settings.privateKey', '', { shouldDirty: true });
  };

  return (
    <Flex vertical gap={12}>
      <Flex align="center" justify="space-between" gap={8} wrap>
        <Typography.Text strong>{label('tlsSource')}</Typography.Text>
        <Radio.Group
          size="middle"
          optionType="button"
          aria-label={label('tlsSource')}
          value={automatic ? 'auto' : 'files'}
          onChange={(event) => selectSource(event.target.value === 'auto')}
          options={[
            { value: 'auto', label: label('nodeCertificate') },
            { value: 'files', label: label('manualTLS') },
          ]}
        />
      </Flex>
      <FormField
        name="settings.hostname"
        label={label('tlsName')}
        onAfterChange={changeSNI}
        style={{ marginBottom: 0 }}
        extra={
          automatic && !hostname ? (
            <Typography.Text type={isError ? 'warning' : 'secondary'}>
              {label(
                isLoading
                  ? 'checkingNode'
                  : isError
                    ? 'nodeLookupFailed'
                    : names.size > 1
                      ? 'chooseDomain'
                      : 'enterDomain',
              )}
            </Typography.Text>
          ) : !automatic ? (
            label('fileHint')
          ) : null
        }
      >
        <SniSearchInput
          key={node}
          purpose="tls"
          placeholder="vpn.example.com"
          allowClear
          showCertificateAssistant={automatic}
          stacked
        />
      </FormField>
      {!automatic && (
        <>
          <FormField
            name="settings.certificate"
            label={label('certificate')}
            required
            style={{ marginBottom: 0 }}
          >
            <Input placeholder="/etc/ssl/vetroff/fullchain.pem" />
          </FormField>
          <FormField
            name="settings.privateKey"
            label={label('privateKey')}
            required
            style={{ marginBottom: 0 }}
          >
            <Input placeholder="/etc/ssl/vetroff/privkey.pem" />
          </FormField>
        </>
      )}
      <Collapse
        ghost
        size="small"
        defaultActiveKey={options?.pin ? ['pin'] : []}
        items={[
          {
            key: 'pin',
            label: label('pinSettings'),
            children: (
              <Flex vertical gap={8}>
                {node === 0 && (
                  <FormField
                    name="settings.vetroff.autoPin"
                    label={label('autoPin')}
                    valueProp="checked"
                    style={{ marginBottom: 0 }}
                  >
                    <Switch />
                  </FormField>
                )}
                {(node > 0 || options?.autoPin === false || options?.pin) && (
                  <FormField
                    name="settings.vetroff.pin"
                    label={label('pin')}
                    extra={node > 0 ? label('remotePinHint') : options?.pin && label('pinOverride')}
                    style={{ marginBottom: 0 }}
                  >
                    <Input placeholder="sha256/..." allowClear />
                  </FormField>
                )}
              </Flex>
            ),
          },
        ]}
      />
    </Flex>
  );
}
