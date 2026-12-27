import { useEffect, useRef } from 'react';
import {
  Alert,
  AutoComplete,
  Button,
  Collapse,
  Flex,
  Input,
  InputNumber,
  Select,
  Switch,
  Tag,
  Typography,
  Divider,
} from 'antd';
import { useFieldArray, useFormContext, useWatch } from 'react-hook-form';
import { useTranslation } from 'react-i18next';
import { supportsVetroffFirefox, VETROFF_FIREFOX_OPTIONS } from '@/lib/xray/vetroff-profile';
import VetroffCluster from './VetroffCluster';
import {
  CloudServerOutlined,
  NodeIndexOutlined,
  SlidersOutlined,
  TeamOutlined,
} from '@ant-design/icons';
import { FormField } from '@/components/form/rhf';
import LocalCertificateAssistant from '../security/LocalCertificateAssistant';
import { managedSniForNode } from '@/lib/managed-sni-target';
import {
  canUseManagedSniCertificate,
  mayReplaceCertificatePair,
} from '../security/local-certificate';
import { useManagedSniDomains } from '@/api/queries/useManagedSniDomains';
import {
  VETROFF_TRANSPORTS,
  VetroffOptionsSchema,
  VetroffUserPolicySchema,
} from '@/schemas/protocols/inbound/vetroff';

const prefix = 'settings.vetroff';
export function VetroffFields({
  status,
}: {
  status?: { version?: string; updateAvailable?: boolean };
}) {
  const { t } = useTranslation();
  const { control, getValues, setValue } = useFormContext();
  const options = useWatch({ control, name: prefix });
  const { data: managedDomains = [] } = useManagedSniDomains();
  const autoDomain = useRef<{ node: number; name: string } | null>(null);
  const hostname = useWatch({ control, name: 'settings.hostname' }) || '';
  const clients = useWatch({ control, name: 'settings.clients' }) as
    | { email?: string }[]
    | undefined;
  const isVAT = options?.transport === 'vat';
  const beforeVAT = useRef<Record<string, unknown> | null>(null);
  const vatConflict =
    options?.protocolPolicy === 'strict' || options?.padding || options?.adaptivePadding;
  const isH3 = options?.transport?.startsWith('h3-');
  const isXHTTP = options?.transport?.startsWith('xhttp-');
  const supportsBrowser = supportsVetroffFirefox(
    options?.transport ?? 'h2-connect',
    options?.tlsBackend ?? 'auto',
  );
  const port = useWatch({ control, name: 'port' });
  const manualCert = useWatch({ control, name: 'settings.certificate' });
  const manualKey = useWatch({ control, name: 'settings.privateKey' });
  const listen = String(useWatch({ control, name: 'listen' }) || '0.0.0.0').replace(/^\[|\]$/g, '');
  const tcpBind = (listen.includes(':') ? '[' + listen + ']' : listen) + ':' + port;
  const separateH3 = !!options?.h3Listen && options.h3Listen !== tcpBind;
  const fallbackH2 =
    isH3 && (options?.h3Fallback === 'h2' || (!options?.h3Fallback && !separateH3));
  const automaticH3 = useRef(!!(isVAT || isH3) && !options?.h3Listen);
  const automaticFirefox = supportsBrowser && !isH3 && !isVAT;
  const selectedBrowser =
    (!options?.browserProfile || options.browserProfile === 'auto') && automaticFirefox
      ? 'firefox-162'
      : options?.browserProfile;
  const browser = VETROFF_FIREFOX_OPTIONS.find(
    ({ value }) =>
      value === (selectedBrowser === 'firefox-162.0.1' ? 'firefox-162' : selectedBrowser),
  );
  const goTLS = options?.tlsBackend === 'go' || (!browser && isH3 && (fallbackH2 || vatConflict));
  const nodeId = useWatch({ control, name: 'nodeId' }) as number | null | undefined;
  const names = [
    ...new Set(managedSniForNode(managedDomains, nodeId, 'tls').map((site) => site.name)),
  ];
  const policies = useFieldArray({ control, name: `${prefix}.userPolicies` });
  const set = (key: string, value: unknown) =>
    setValue(`${prefix}.${key}`, value, { shouldDirty: true });
  const tr = (key: string) => t(`pages.inbounds.form.vetroffOptions.${key}`);
  const label = (key: string) => tr(key.split('.').at(-1) ?? key);
  useEffect(() => {
    if (getValues(prefix)) return;
    const defaults = VetroffOptionsSchema.parse({});
    defaults.autoTLS = !getValues('settings.certificate') && !getValues('settings.privateKey');
    setValue(prefix, defaults);
  }, [getValues, setValue]);
  useEffect(() => {
    const node = nodeId ?? 0;
    const previous = autoDomain.current;
    if (previous?.node === node || !managedDomains.length) return;
    if (
      getValues('shareAddr') ||
      getValues(`${prefix}.publicServer`) ||
      getValues('settings.certificate') ||
      getValues('settings.privateKey')
    )
      return;
    const current = getValues('settings.hostname');
    if (current && previous?.name !== current) return;
    // A generated hostname belongs to one machine. Never transfer it, or
    // replace a name the administrator typed, when changing the target.
    const sites = managedSniForNode(managedDomains, node, 'tls');
    const preferred =
      sites.find((site) => site.source === 'panel') ??
      sites.find((site) => site.source === 'subscription');
    const name = preferred?.name ?? (sites.length === 1 ? sites[0].name : '');
    autoDomain.current = { node, name };
    const opts = { shouldDirty: true, shouldValidate: true };
    if (name || current) setValue('settings.hostname', name, opts);
    if (name) setValue(`${prefix}.autoTLS`, true, opts);
  }, [getValues, managedDomains, nodeId, setValue]);
  const certificateChanged = () =>
    set('autoTLS', !getValues('settings.certificate') && !getValues('settings.privateKey'));
  const text = (key: string, placeholder?: string) => (
    <FormField key={key} name={`${prefix}.${key}`} label={label(key)}>
      <Input placeholder={placeholder} />
    </FormField>
  );
  const number = (key: string, min: number, max: number, step = 1) => (
    <FormField key={key} name={`${prefix}.${key}`} label={label(key)}>
      <InputNumber style={{ width: '100%' }} min={min} max={max} step={step} />
    </FormField>
  );
  const toggle = (key: string) => (
    <FormField key={key} name={`${prefix}.${key}`} label={label(key)} valueProp="checked">
      <Switch />
    </FormField>
  );
  function clearAdaptivePadding() {
    set('adaptivePadding', false);
    set('adaptiveFragmentation', false);
    set('trafficShaping', false);
    set('timingJitter', '');
  }
  const userPolicy = (path: string) => (
    <div
      style={{
        display: 'grid',
        gridTemplateColumns: 'repeat(auto-fit,minmax(min(100%,190px),1fr))',
        columnGap: 12,
      }}
    >
      {['maxRequests', 'maxTunnels', 'requestsPerSecond', 'burst', 'quotaBytes'].map((key) => (
        <FormField key={key} name={`${path}.${key}`} label={label(key)}>
          <InputNumber
            style={{ width: '100%' }}
            min={key === 'quotaBytes' ? 0 : key === 'requestsPerSecond' ? 0.1 : 1}
            step={key === 'requestsPerSecond' ? 0.1 : 1}
            max={
              key === 'quotaBytes'
                ? Number.MAX_SAFE_INTEGER
                : key === 'maxRequests' || key === 'maxTunnels'
                  ? 4096
                  : key === 'burst'
                    ? 20000
                    : 10000
            }
          />
        </FormField>
      ))}
    </div>
  );

  const manual = !options?.autoTLS && !!(manualCert || manualKey);
  return (
    <>
      <Flex vertical gap={8} style={{ marginBottom: 16 }}>
        <Flex gap={6} wrap align="center">
          <Typography.Text strong>VetroffProxy {status?.version || '≥ 0.1.7'}</Typography.Text>
          <Tag color="blue">TCP{port ? ' · ' + port : ''}</Tag>
          {options?.http3 && <Tag color="cyan">UDP · {options.h3Listen || port || 'HTTP/3'}</Tag>}
          {(options?.bondHub || options?.bondUpstream) && (
            <Tag color="purple">{options?.bondUpstream ? 'Bond Relay' : 'Bond Hub'}</Tag>
          )}
          {fallbackH2 && <Tag color="green">HTTP/3 → HTTP/2</Tag>}
          <Tag>
            {goTLS
              ? 'Go TLS'
              : browser && supportsBrowser
                ? browser.label
                : options?.tlsBackend === 'nss'
                  ? 'NSS'
                  : 'TLS 1.3'}
          </Tag>
        </Flex>
        {status?.updateAvailable && (
          <Alert showIcon type="warning" description={label('updateCore')} />
        )}
        <Typography.Text type="secondary">{t('pages.inbounds.form.vetroffHint')}</Typography.Text>
      </Flex>
      <FormField
        name={`${prefix}.transport`}
        label={label('transport')}
        extra={label(
          isVAT
            ? 'vatHint'
            : isH3
              ? 'http3TransportHint'
              : isXHTTP
                ? 'xhttpHint'
                : options?.transport === 'wss'
                  ? 'wsHint'
                  : 'h2Hint',
        )}
        onAfterChange={(value) => {
          const next = String(value);
          if (next === 'vat') {
            const previous = getValues(prefix);
            const overrides = {
              http3: true,
              h3Fallback: '',
              ...(previous.tlsBackend === 'nss' && { tlsBackend: 'auto' }),
              h3Listen: '',
              bond: true,
              discover: !!previous.discover && !previous.bondUpstream,
              bondHub: !previous.bondUpstream,
              enableUDP: false,
              ...(previous.balance === 'adaptive' && { balance: 'failover' }),
            };
            beforeVAT.current = Object.fromEntries(
              Object.keys(overrides).map((key) => [key, previous[key]]),
            );
            for (const [key, field] of Object.entries(overrides)) set(key, field);
            return;
          }
          if (isVAT) {
            const prior = beforeVAT.current;
            const clusterChanged =
              !!options?.bondUpstream || !!options?.nodes?.length || !!options?.discover;
            for (const [key, field] of Object.entries(prior ?? {})) {
              if (clusterChanged && ['bond', 'bondHub', 'discover'].includes(key)) continue;
              set(key, field);
            }
            beforeVAT.current = null;
            if (
              !getValues(`${prefix}.discover`) &&
              !getValues(`${prefix}.fallbackServers`)?.length
            ) {
              set('bond', false);
              if (!prior && !clusterChanged) set('bondHub', false);
            }
          }
          if (!next.startsWith('h3-')) set('h3Fallback', '');
          if (next.startsWith('h3-')) {
            if (!getValues(`${prefix}.http3`)) automaticH3.current = true;
            set('http3', true);
            if (getValues(`${prefix}.tlsBackend`) === 'nss') set('tlsBackend', 'auto');
          } else if (automaticH3.current) {
            if (!getValues(`${prefix}.h3Listen`)) set('http3', false);
            automaticH3.current = false;
          }
          if (
            !supportsVetroffFirefox(next, getValues(`${prefix}.tlsBackend`) ?? 'auto') &&
            getValues(`${prefix}.browserProfile`)?.startsWith('firefox-')
          )
            set('browserProfile', 'auto');
        }}
      >
        <Select
          virtual={false}
          options={VETROFF_TRANSPORTS.map((value) => ({
            value,
            disabled: value === 'vat' && !!vatConflict,
            label: t(`pages.inbounds.form.vetroffOptions.transportNames.${value}`),
          }))}
        />
      </FormField>

      {vatConflict && <Alert type="warning" showIcon description={label('vatConflict')} />}
      <FormField
        name="settings.hostname"
        label={label('tlsName')}
        extra={<LocalCertificateAssistant sni={hostname} />}
        onAfterChange={() => {
          autoDomain.current = { node: nodeId ?? 0, name: '' };
        }}
      >
        <AutoComplete
          allowClear
          placeholder={label('automatic')}
          options={names.map((value) => ({ value }))}
          onSelect={(value) => {
            if (
              managedDomains.some(
                (domain) => domain.name === value && canUseManagedSniCertificate(domain, nodeId),
              ) &&
              mayReplaceCertificatePair(
                String(getValues('settings.certificate') || ''),
                String(getValues('settings.privateKey') || ''),
                managedDomains,
                nodeId,
              )
            ) {
              set('autoTLS', true);
              setValue('settings.certificate', '', { shouldDirty: true });
              setValue('settings.privateKey', '', { shouldDirty: true });
            }
          }}
        />
      </FormField>
      {isH3 && (
        <FormField
          name={`${prefix}.h3Fallback`}
          label={label('h3Fallback')}
          extra={label('recoveryHint')}
          transform={{ input: (value) => value || '' }}
        >
          <Select
            options={[
              { value: '', label: label('automatic') },
              { value: 'h2', label: 'HTTP/2', disabled: separateH3 },
              { value: 'none', label: tr('udpMode.off') },
            ]}
          />
        </FormField>
      )}
      {isXHTTP && (
        <>
          {text('xhttpPath', '/.well-known/vetroff-xhttp/')}
          {text('xhttpHost', label('automatic'))}
        </>
      )}
      {!isVAT && (
        <FormField
          name={`${prefix}.enableUDP`}
          label={label('enableUDP')}
          valueProp="checked"
          extra={options?.bond ? label('bondUDP') : label('udpHint')}
        >
          <Switch />
        </FormField>
      )}
      <Collapse
        size="small"
        defaultActiveKey={manual || options?.pin || options?.autoPin === false ? ['trust'] : []}
        items={[
          {
            key: 'trust',
            label: label('tlsSource'),
            extra: manual ? label('manualTLS') : label('managedTLS'),
            children: (
              <>
                <Typography.Paragraph type="secondary">{label('certHint')}</Typography.Paragraph>
                <FormField
                  name="settings.certificate"
                  label={label('certificate')}
                  onAfterChange={certificateChanged}
                >
                  <Input placeholder="/etc/ssl/vetroff/fullchain.pem" />
                </FormField>
                <FormField
                  name="settings.privateKey"
                  label={label('privateKey')}
                  onAfterChange={certificateChanged}
                >
                  <Input placeholder="/etc/ssl/vetroff/privkey.pem" />
                </FormField>

                {(manualCert || manualKey) && (
                  <Button
                    onClick={() => {
                      setValue('settings.certificate', '', { shouldDirty: true });
                      setValue('settings.privateKey', '', { shouldDirty: true });
                      set('autoTLS', true);
                    }}
                  >
                    {label('managedTLS')}
                  </Button>
                )}
                {toggle('autoPin')}
                {(options?.autoPin === false || Boolean(options?.pin)) && text('pin', 'sha256/...')}
                {options?.pin && (
                  <Typography.Text type="secondary">{label('pinOverride')}</Typography.Text>
                )}
              </>
            ),
          },
          {
            key: 'profile',
            label: (
              <Flex gap={8}>
                <SlidersOutlined />
                {label('profile')}
              </Flex>
            ),
            children: (
              <>
                <FormField
                  name={`${prefix}.tlsBackend`}
                  label={label('tlsBackend')}
                  extra={!supportsBrowser && label('browserUnavailable')}
                  onAfterChange={(value) => {
                    if (value === 'go' && options?.browserProfile?.startsWith('firefox-'))
                      set('browserProfile', 'auto');
                  }}
                >
                  <Select
                    options={(isH3 || isVAT ? ['auto', 'go'] : ['auto', 'go', 'nss']).map(
                      (value) => ({
                        value,
                        label: tr('choices.' + value),
                      }),
                    )}
                  />
                </FormField>
                {supportsBrowser && (
                  <FormField
                    name={`${prefix}.browserProfile`}
                    label={label('browserProfile')}
                    extra={(isH3 || isVAT) && label('quicBrowserHint')}
                    transform={{
                      input: (value) =>
                        value === 'firefox-162.0.1' ? 'firefox-162' : value || 'auto',
                    }}
                  >
                    <Select
                      options={[
                        { value: 'auto', label: label('automatic') },
                        { value: 'none', label: label('noBrowser') },
                        ...VETROFF_FIREFOX_OPTIONS,
                      ]}
                    />
                  </FormField>
                )}
                {!options?.bond && !options?.bondHub && !options?.bondUpstream && (
                  <FormField
                    name={`${prefix}.protocolPolicy`}
                    label={label('protocolPolicy')}
                    onAfterChange={(value) => {
                      if (value !== 'strict') set('probeKey', '');
                    }}
                  >
                    <Select
                      options={['builtin', 'strict'].map((value) => ({
                        value,
                        label: tr('choices.' + value),
                      }))}
                    />
                  </FormField>
                )}
                {!isVAT && (
                  <>
                    {toggle('padding')}
                    <FormField
                      name={`${prefix}.adaptivePadding`}
                      label={label('adaptivePadding')}
                      valueProp="checked"
                      onAfterChange={(value) => {
                        if (!value) clearAdaptivePadding();
                      }}
                    >
                      <Switch />
                    </FormField>
                    {options?.adaptivePadding && (
                      <>
                        {toggle('adaptiveFragmentation')}
                        {toggle('trafficShaping')}
                        {text('timingJitter', '2ms')}
                      </>
                    )}
                  </>
                )}
                {options?.protocolPolicy === 'strict' && (
                  <>
                    <FormField name={`${prefix}.probeKey`} label={label('probeKey')}>
                      <Input.Password autoComplete="new-password" spellCheck={false} />
                    </FormField>
                    <Button
                      onClick={() => {
                        const bytes = crypto.getRandomValues(new Uint8Array(32));
                        const key = btoa(String.fromCharCode(...bytes))
                          .replaceAll('+', '-')
                          .replaceAll('/', '_')
                          .replace(/=+$/, '');
                        set('probeKey', key);
                      }}
                    >
                      {label('generateProbeKey')}
                    </Button>
                  </>
                )}

                {text('connectTimeout', '15s')}
                {text('attemptTimeout', '5s')}
              </>
            ),
          },
          {
            key: 'cluster',
            label: (
              <Flex gap={8}>
                <NodeIndexOutlined />
                {label('cluster')}
              </Flex>
            ),
            children: <VetroffCluster />,
          },
          {
            key: 'server',
            label: (
              <Flex gap={8}>
                <CloudServerOutlined />
                {label('server')}
              </Flex>
            ),
            children: (
              <>
                {!isVAT && !isH3 && (
                  <FormField
                    name={`${prefix}.http3`}
                    label={label('http3')}
                    valueProp="checked"
                    onAfterChange={(v) => {
                      if (!v) set('h3Listen', '');
                    }}
                  >
                    <Switch />
                  </FormField>
                )}
                {!isVAT && (isH3 || options?.http3) && (
                  <FormField
                    name={`${prefix}.h3Listen`}
                    label={label('h3Listen')}
                    onAfterChange={(v) => {
                      if (v && v !== tcpBind && options?.h3Fallback === 'h2') set('h3Fallback', '');
                    }}
                  >
                    <Input placeholder={label('automatic')} />
                  </FormField>
                )}
                <Flex gap={12} wrap>
                  {number('maxConnections', 1, 65536)}
                  {number('maxTunnels', 1, 65536)}
                </Flex>
                <Button
                  onClick={() => {
                    const defaults = VetroffOptionsSchema.parse({});
                    set('maxConnections', defaults.maxConnections);
                    set('maxTunnels', defaults.maxTunnels);
                  }}
                >
                  {t('reset')}
                </Button>

                <Divider />
                {text('webRoot')}
                {toggle('allowPrivate')}
                <FormField
                  name={`${prefix}.egressProxy`}
                  label={label('egressProxy')}
                  onAfterChange={(v) => {
                    if (!v) set('egressDNS', '');
                  }}
                >
                  <Input.Password
                    autoComplete="new-password"
                    placeholder="socks5://127.0.0.1:1080"
                  />
                </FormField>
                {(options?.egressProxy || options?.egressDNS) && text('egressDNS', '1.1.1.1:53')}
              </>
            ),
          },
          {
            key: 'access',
            label: (
              <Flex gap={8}>
                <TeamOutlined />
                {label('access')}
              </Flex>
            ),
            children: (
              <>
                {number('attemptsPerSecond', 0.1, 10000, 0.1)}
                {number('attemptBurst', 1, 20000)}
                {number('accessMaxRequests', 1, 65536)}
                <Divider>{label('defaultsForClients')}</Divider>
                {userPolicy(`${prefix}.userPolicy`)}
                <Alert type="info" description={label('nativeQuota')} />
                {policies.fields.map((row, index) => (
                  <div key={row.id}>
                    <Divider />
                    <FormField
                      name={`${prefix}.userPolicies.${index}.email`}
                      label={t('pages.clients.email')}
                    >
                      <Select
                        showSearch
                        options={(clients ?? []).flatMap(({ email }) =>
                          email
                            ? [
                                {
                                  value: email,
                                  label: email,
                                  disabled: options?.userPolicies?.some(
                                    (policy: { email: string }, i: number) =>
                                      i !== index && policy.email === email,
                                  ),
                                },
                              ]
                            : [],
                        )}
                      />
                    </FormField>
                    {userPolicy(`${prefix}.userPolicies.${index}`)}
                    <Button onClick={() => policies.remove(index)}>{t('delete')}</Button>
                  </div>
                ))}
                <Button
                  onClick={() => {
                    const used = new Set(
                      (getValues(`${prefix}.userPolicies`) ?? []).map(
                        (policy: { email: string }) => policy.email,
                      ),
                    );
                    const email = clients?.find(
                      (client) => client.email && !used.has(client.email),
                    )?.email;
                    if (email)
                      policies.append({
                        ...VetroffUserPolicySchema.parse({}),
                        ...getValues(`${prefix}.userPolicy`),
                        email,
                      });
                  }}
                  disabled={
                    !clients?.some((client) => client.email) ||
                    policies.fields.length >= clients.length
                  }
                >
                  {label('addPolicy')}
                </Button>
              </>
            ),
          },
        ]}
      />
    </>
  );
}
