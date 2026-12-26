import { useEffect, useRef } from 'react';
import { Alert, Button, Collapse, Input, InputNumber, Select, Switch } from 'antd';
import { useFieldArray, useFormContext, useWatch } from 'react-hook-form';
import { useTranslation } from 'react-i18next';
import { supportsVetroffFirefox, VETROFF_FIREFOX_OPTIONS } from '@/lib/xray/vetroff-profile';
import { FormField } from '@/components/form/rhf';
import SniSearchInput from '../security/SniSearchInput';
import {
  canUseManagedSniCertificate,
  mayReplaceCertificatePair,
} from '../security/local-certificate';
import { useManagedSniDomains } from '@/api/queries/useManagedSniDomains';
import type { ManagedSniDomain } from '@/api/queries/useManagedSniDomains';
import {
  VETROFF_TRANSPORTS,
  VetroffOptionsSchema,
  VetroffUserPolicySchema,
} from '@/schemas/protocols/inbound/vetroff';

const prefix = 'settings.vetroff';
export function VetroffFields() {
  const { t } = useTranslation();
  const { control, getValues, setValue } = useFormContext();
  const options = useWatch({ control, name: prefix });
  const { data: managedDomains = [] } = useManagedSniDomains();
  const defaultTLSChecked = useRef(false);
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
  const automaticH3 = useRef(false);
  const selectedBrowser =
    options?.browserProfile === 'auto' && supportsBrowser ? 'firefox-162' : options?.browserProfile;
  const browser = VETROFF_FIREFOX_OPTIONS.find(
    ({ value }) =>
      value === (selectedBrowser === 'firefox-162.0.1' ? 'firefox-162' : selectedBrowser),
  );
  const nodeId = useWatch({ control, name: 'nodeId' }) as number | null | undefined;
  const nodes = useFieldArray({ control, name: `${prefix}.nodes` });
  const policies = useFieldArray({ control, name: `${prefix}.userPolicies` });
  const set = (key: string, value: unknown) =>
    setValue(`${prefix}.${key}`, value, { shouldDirty: true });
  const label = (key: string) => t(`pages.inbounds.form.vetroffOptions.${key.split('.').at(-1)}`);
  useEffect(() => {
    if (getValues(prefix)) return;
    const defaults = VetroffOptionsSchema.parse({});
    defaults.autoTLS = !getValues('settings.certificate') && !getValues('settings.privateKey');
    setValue(prefix, defaults);
  }, [getValues, setValue]);
  useEffect(() => {
    if (defaultTLSChecked.current || managedDomains.length === 0) return;
    defaultTLSChecked.current = true;
    if (
      nodeId ||
      getValues('shareAddr') ||
      getValues(`${prefix}.publicServer`) ||
      getValues('settings.hostname') ||
      getValues('settings.certificate') ||
      getValues('settings.privateKey')
    )
      return;
    const domain = ['panel', 'subscription']
      .map((source) =>
        managedDomains.find(
          (site) => site.source === source && canUseManagedSniCertificate(site, nodeId),
        ),
      )
      .find(Boolean);
    if (!domain) return;
    const opts = { shouldDirty: true, shouldValidate: true };
    setValue('settings.hostname', domain.name, opts);
    setValue(`${prefix}.autoTLS`, true, opts);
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
      <InputNumber min={min} max={max} step={step} />
    </FormField>
  );
  const toggle = (key: string) => (
    <FormField key={key} name={`${prefix}.${key}`} label={label(key)} valueProp="checked">
      <Switch />
    </FormField>
  );
  const select = (key: string, values: readonly string[]) => (
    <FormField key={key} name={`${prefix}.${key}`} label={label(key)}>
      <Select options={values.map((value) => ({ value, label: value }))} />
    </FormField>
  );
  function clearAdaptivePadding() {
    set('adaptivePadding', false);
    set('adaptiveFragmentation', false);
    set('trafficShaping', false);
    set('timingJitter', '');
  }
  const userPolicy = (path: string) => (
    <>
      {['maxRequests', 'maxTunnels', 'requestsPerSecond', 'burst', 'quotaBytes'].map((key) => (
        <FormField key={key} name={`${path}.${key}`} label={label(key)}>
          <InputNumber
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
    </>
  );
  return (
    <>
      <Alert type="info" showIcon description={t('pages.inbounds.form.vetroffHint')} />
      <FormField
        name={`${prefix}.transport`}
        label={label('transport')}
        extra={isVAT ? label('vatHint') : isH3 ? label('http3TransportHint') : undefined}
        onAfterChange={(value) => {
          const next = String(value);
          if (next === 'vat') {
            const previous = getValues(prefix);
            const overrides = {
              http3: true,
              h3Listen: '',
              bond: true,
              discover: !!previous.discover,
              bondHub: !previous.bondUpstream,
              enableUDP: false,
              ...(previous.balance === 'adaptive' && { balance: 'failover' }),
              ...(previous.browserProfile?.startsWith('firefox-') && { browserProfile: 'auto' }),
            };
            beforeVAT.current = Object.fromEntries(
              Object.keys(overrides).map((key) => [key, previous[key]]),
            );
            for (const [key, field] of Object.entries(overrides)) set(key, field);
            return;
          }
          if (isVAT && beforeVAT.current) {
            for (const [key, field] of Object.entries(beforeVAT.current)) set(key, field);
            beforeVAT.current = null;
          } else if (isVAT && !options?.discover && !options?.fallbackServers?.length) {
            // A re-opened single-server VAT profile has no previous form state.
            // Ordinary static Bond still needs two servers.
            set('bond', false);
            if (!options?.nodes?.length && !options?.bondUpstream) set('bondHub', false);
          }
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
          options={VETROFF_TRANSPORTS.map((value) => ({
            value,
            disabled: value === 'vat' && !!vatConflict,
            label: t(`pages.inbounds.form.vetroffOptions.transportNames.${value}`),
          }))}
        />
      </FormField>
      <FormField
        name={`${prefix}.browserProfile`}
        label={label('browserProfile')}
        transform={{
          input: (value) => (value === 'firefox-162.0.1' ? 'firefox-162' : value || 'none'),
        }}
        extra={
          browser && supportsBrowser
            ? t('pages.inbounds.form.vetroffOptions.linkV2', { browser: browser.label })
            : label('linkV1')
        }
      >
        <Select
          options={[
            { value: 'auto', label: label('automatic') },
            { value: 'none', label: label('compatible') },
            ...(supportsBrowser ? VETROFF_FIREFOX_OPTIONS : []),
          ]}
        />
      </FormField>
      <FormField name="settings.hostname" label={label('tlsName')}>
        <SniSearchInput
          placeholder={label('automatic')}
          onPickManagedDomain={(domain: ManagedSniDomain) => {
            if (
              canUseManagedSniCertificate(domain, nodeId) &&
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
      {!isVAT && toggle('enableUDP')}
      {toggle('autoPin')}
      {(options?.autoPin === false || Boolean(options?.pin)) && text('pin', 'sha256/...')}
      <Collapse
        ghost
        items={[
          {
            key: 'server',
            label: label('server'),
            children: (
              <>
                {!isVAT && !isH3 && toggle('http3')}
                {!isVAT &&
                  (isH3 || options?.http3 || options?.h3Listen) &&
                  text('h3Listen', label('automatic'))}
                {number('maxConnections', 1, 65536)}
                {number('maxTunnels', 1, 65536)}
                <Button
                  onClick={() => {
                    const defaults = VetroffOptionsSchema.parse({});
                    set('maxConnections', defaults.maxConnections);
                    set('maxTunnels', defaults.maxTunnels);
                  }}
                >
                  {t('reset')}
                </Button>
                {(isXHTTP || options?.xhttpPath || options?.xhttpHost) && (
                  <>
                    {text('xhttpPath', '/.well-known/vetroff-xhttp/')}
                    {text('xhttpHost')}
                  </>
                )}
                {text('webRoot')}
                {toggle('allowPrivate')}
                {text('egressProxy', 'socks5://127.0.0.1:1080')}
                {(options?.egressProxy || options?.egressDNS) && text('egressDNS', '1.1.1.1:53')}
              </>
            ),
          },
          {
            key: 'profile',
            label: label('profile'),
            children: (
              <>
                <FormField
                  name={`${prefix}.tlsBackend`}
                  label={label('tlsBackend')}
                  onAfterChange={(value) => {
                    if (value === 'go' && options?.browserProfile?.startsWith('firefox-'))
                      set('browserProfile', 'auto');
                  }}
                >
                  <Select
                    options={(isH3 ? ['auto', 'go'] : ['auto', 'go', 'nss']).map((value) => ({
                      value,
                      label: value,
                    }))}
                  />
                </FormField>
                <FormField
                  name={`${prefix}.protocolPolicy`}
                  label={label('protocolPolicy')}
                  onAfterChange={(value) => {
                    if (value !== 'strict') set('probeKey', '');
                  }}
                >
                  <Select
                    options={(options?.bond || options?.bondHub || options?.bondUpstream
                      ? ['builtin']
                      : ['builtin', 'strict']
                    ).map((value) => ({ value, label: value }))}
                  />
                </FormField>
                <FormField
                  name={`${prefix}.padding`}
                  label={label('padding')}
                  valueProp="checked"
                  onAfterChange={(value) => {
                    if (value) clearAdaptivePadding();
                  }}
                >
                  <Switch disabled={options?.bond} />
                </FormField>
                <FormField
                  name={`${prefix}.adaptivePadding`}
                  label={label('adaptivePadding')}
                  valueProp="checked"
                  onAfterChange={(value) => {
                    if (value) set('padding', false);
                    else clearAdaptivePadding();
                  }}
                >
                  <Switch disabled={options?.bond} />
                </FormField>
                {options?.adaptivePadding && (
                  <>
                    {toggle('adaptiveFragmentation')}
                    {toggle('trafficShaping')}
                    {text('timingJitter', '2ms')}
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
                {text('publicServer', 'https://vpn.example.com:8443')}
                {!options?.discover && (
                  <FormField name={`${prefix}.fallbackServers`} label={label('fallbackServers')}>
                    <Select mode="tags" tokenSeparators={[',', '\n']} />
                  </FormField>
                )}
                {(options?.bond || options?.fallbackServers?.length > 0) &&
                  select(
                    'balance',
                    options?.bond
                      ? ['failover', 'round-robin', 'least-active']
                      : ['failover', 'round-robin', 'least-active', 'adaptive'],
                  )}
                {options?.bond && select('pipeline', ['auto', '4', '8'])}
                {text('connectTimeout', '15s')}
                {text('attemptTimeout', '5s')}
              </>
            ),
          },
          {
            key: 'bond',
            label: label('cluster'),
            children: (
              <>
                <FormField
                  name={`${prefix}.bond`}
                  label={label('bond')}
                  valueProp="checked"
                  onAfterChange={(value) => {
                    if (value) {
                      if (
                        !getValues(`${prefix}.fallbackServers`)?.length &&
                        !getValues(`${prefix}.bondUpstream`)
                      ) {
                        set('bondHub', true);
                        set('discover', true);
                      }
                      set('protocolPolicy', 'builtin');
                      set('padding', false);
                      set('probeKey', '');
                      clearAdaptivePadding();
                      if (getValues(`${prefix}.balance`) === 'adaptive') set('balance', 'failover');
                    } else set('discover', false);
                  }}
                >
                  <Switch disabled={isVAT} />
                </FormField>
                {options?.bond &&
                  options?.bondHub &&
                  !options?.fallbackServers?.length &&
                  toggle('discover')}
                {!isVAT && !options?.discover && !options?.bondUpstream && toggle('bondHub')}
                {!options?.bondHub && text('bondUpstream')}
                {(options?.bondUpstream ||
                  options?.bondCA ||
                  options?.bondSNI ||
                  options?.bondPin) && (
                  <>
                    {text('bondCA')}
                    {text('bondSNI')}
                    {text('bondPin')}
                  </>
                )}
                {(options?.bondHub || nodes.fields.length > 0) && (
                  <>
                    <Alert type="info" description={label('clusterAuto')} />
                    {nodes.fields.map((row, index) => (
                      <div key={row.id}>
                        {text(`nodes.${index}.url`, 'https://node.example.com')}
                        {number(`nodes.${index}.weight`, 1, 100)}
                        {text(`nodes.${index}.sni`)}
                        {text(`nodes.${index}.pin`)}
                        {toggle(`nodes.${index}.disabled`)}
                        <Button onClick={() => nodes.remove(index)}>{t('delete')}</Button>
                      </div>
                    ))}
                    {options?.bondHub && (
                      <Button
                        onClick={() =>
                          nodes.append({ url: '', weight: 100, sni: '', pin: '', disabled: false })
                        }
                        disabled={nodes.fields.length >= 8}
                      >
                        {label('addNode')}
                      </Button>
                    )}
                  </>
                )}
              </>
            ),
          },
          {
            key: 'access',
            label: label('access'),
            children: (
              <>
                {number('attemptsPerSecond', 0.1, 10000, 0.1)}
                {number('attemptBurst', 1, 20000)}
                {number('accessMaxRequests', 1, 65536)}
                {userPolicy(`${prefix}.userPolicy`)}
                <Alert type="info" description={label('nativeQuota')} />
                {policies.fields.map((row, index) => (
                  <div key={row.id}>
                    <FormField
                      name={`${prefix}.userPolicies.${index}.email`}
                      label={t('pages.clients.email')}
                    >
                      <Select
                        showSearch
                        options={(clients ?? []).flatMap(({ email }) =>
                          email ? [{ value: email, label: email }] : [],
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
                    if (email) policies.append(VetroffUserPolicySchema.parse({ email }));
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
