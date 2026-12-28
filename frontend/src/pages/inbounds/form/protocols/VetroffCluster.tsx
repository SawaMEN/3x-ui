import { useId } from 'react';
import { Alert, Button, Divider, Form, Input, InputNumber, Select, Switch, Typography } from 'antd';
import { useFormContext, useFieldArray, useWatch } from 'react-hook-form';
import { useTranslation } from 'react-i18next';
import { FormField } from '@/components/form/rhf';
import type { VetroffOptions } from '@/schemas/protocols/inbound/vetroff';

const prefix = 'settings.vetroff';
type Role = 'single' | 'discover' | 'static' | 'hub' | 'relay';

function roleOf(v: VetroffOptions): Role {
  if (v.bondUpstream || (v.bond && !v.bondHub)) return 'relay';
  if (v.discover) return 'discover';
  if (v.bond && v.transport !== 'vat') return 'static';
  return v.bondHub ? 'hub' : 'single';
}

export default function VetroffCluster() {
  const { t } = useTranslation();
  const { control, setValue } = useFormContext();
  const options = useWatch({ control, name: prefix }) as VetroffOptions;
  const nodes = useFieldArray({ control, name: `${prefix}.nodes` });
  const label = (key: string) => t(`pages.inbounds.form.vetroffOptions.${key}`);
  const vat = options.transport === 'vat';
  const role = roleOf(options);
  const roleId = useId();
  const roles: Role[] =
    options.security === 'reality'
      ? ['single', 'static', 'hub', 'relay']
      : vat
        ? ['hub', 'discover', 'relay']
        : ['single', 'discover', 'static', 'hub', 'relay'];
  const hasFallback = !!options.fallbackServers?.length;
  const hasTrust = !!(options.bondCA || options.bondSNI || options.bondPin);
  const strict = options.protocolPolicy === 'strict';
  function changeRole(next: Role) {
    const bond = vat || next === 'discover' || next === 'static' || next === 'relay';
    const patch: Partial<VetroffOptions> = {
      bond,
      bondHub: next !== 'single' && next !== 'relay',
      discover: next === 'discover',
      ...(next !== 'relay' && { bondUpstream: '' }),
      ...(bond && options.balance === 'adaptive' && { balance: 'failover' }),
      ...(!bond && { pipeline: 'auto' }),
    };
    for (const [key, value] of Object.entries(patch))
      setValue(`${prefix}.${key}`, value, { shouldDirty: true });
  }
  const text = (key: string, placeholder?: string) => (
    <FormField name={`${prefix}.${key}`} label={label(key.split('.').at(-1) ?? key)}>
      <Input placeholder={placeholder} />
    </FormField>
  );
  const number = (key: string, min: number, max: number) => (
    <FormField name={`${prefix}.${key}`} label={label('weight')}>
      <InputNumber min={min} max={max} />
    </FormField>
  );
  const toggle = (key: string) => (
    <FormField name={`${prefix}.${key}`} label={label('disabled')} valueProp="checked">
      <Switch />
    </FormField>
  );
  const select = (key: string, values: string[]) => (
    <FormField name={`${prefix}.${key}`} label={label(key)}>
      <Select options={values.map((value) => ({ value, label: label('choices.' + value) }))} />
    </FormField>
  );
  return (
    <>
      {text('publicServer', 'https://vpn.example.com:8443')}
      <Form.Item htmlFor={roleId} label={label('role')} extra={label('roleHints.' + role)}>
        <Select
          id={roleId}
          value={role}
          onChange={changeRole}
          options={roles.map((value) => ({
            value,
            label: label('roles.' + value),
            disabled:
              (strict && value !== 'single') ||
              (value === 'discover' && hasFallback) ||
              ((value === 'single' || value === 'relay') && nodes.fields.length > 0) ||
              (value !== 'relay' && hasTrust),
          }))}
        />
      </Form.Item>
      {(hasTrust || nodes.fields.length > 0 || hasFallback) && (
        <Typography.Paragraph type="secondary">{label('roleLock')}</Typography.Paragraph>
      )}
      {role === 'relay' && (
        <>
          {text('bondUpstream', 'https://hub.example.com')}
          {text('bondCA')}
          {text('bondSNI')}
          {text('bondPin')}
        </>
      )}
      {role !== 'discover' && (
        <FormField name={`${prefix}.fallbackServers`} label={label('fallbackServers')}>
          <Select
            mode="tags"
            maxCount={7}
            tokenSeparators={[',', '\n', ' ']}
            placeholder="https://node.example.com"
          />
        </FormField>
      )}
      {options.bond && !vat && !options.discover && !hasFallback && (
        <Alert showIcon type="warning" description={label('bondNeedsNode')} />
      )}
      {!options.bond &&
        hasFallback &&
        select('balance', ['failover', 'round-robin', 'least-active', 'adaptive'])}
      {options.bond && select('pipeline', ['auto', '4', '8'])}
      {(options?.bondHub || nodes.fields.length > 0) && (
        <>
          <Alert type="info" description={label('clusterAuto')} />
          {nodes.fields.map((row, index) => (
            <div key={row.id}>
              <Divider />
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
  );
}
