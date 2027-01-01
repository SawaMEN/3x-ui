import { useId } from 'react';
import { Alert, Card, Flex, Form, InputNumber, Select, Typography } from 'antd';
import { DashboardOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import {
  VETROFF_TCP,
  VETROFF_QUIC,
  vetroffNeedsRate,
  vetroffQUICSupported,
} from '@/schemas/protocols/inbound/vetroff';

type Props = {
  settings: Record<string, unknown>;
  update: (patch: Record<string, unknown>) => void;
  tcp: boolean;
  quic: boolean;
  neqo: boolean;
  outbound?: boolean;
};

export default function VetroffCongestion({ settings, update, tcp, quic, neqo, outbound }: Props) {
  const uid = useId();
  const { t } = useTranslation();
  const label = (key: string) => t('pages.inbounds.form.vetroffOptions.congestion.' + key);
  const selectedTCP = String(settings.tcpCongestion || 'auto');
  const selectedQUIC = String(settings.quicCongestion || 'auto');
  const target = Number(settings.brutalMbps || 0);
  const invalid = !Number.isInteger(target) || target < 1 || target > 10000;
  const manual = selectedTCP !== 'auto' || selectedQUIC !== 'auto';
  const selector = (kind: 'tcp' | 'quic', id: string, active: boolean) => {
    const isTCP = kind === 'tcp';
    const items = isTCP ? VETROFF_TCP : VETROFF_QUIC;
    const prefix = kind + 'Profiles.';
    const supported = active && (isTCP || vetroffQUICSupported(id, neqo));
    const showError = !supported && id !== 'auto';
    return (
      <Form.Item
        label={label(kind)}
        style={{ flex: '1 1 245px', marginBottom: 8, minWidth: 0 }}
        validateStatus={showError ? 'error' : undefined}
        help={showError ? label('unsupported') : undefined}
        extra={
          active ? (
            <Flex vertical gap={4}>
              <Typography.Text>{label(prefix + id + '.description')}</Typography.Text>
              <Typography.Text type="secondary">
                <strong>{label('suggest')}. </strong>
                {label(prefix + id + '.tip')}
              </Typography.Text>
            </Flex>
          ) : (
            label('needH3')
          )
        }
      >
        <Select
          id={uid + '-' + kind}
          aria-label={label(kind)}
          virtual={false}
          disabled={!active && id === 'auto'}
          value={id}
          options={items.map((value) => ({
            value,
            label: label(prefix + value + '.name'),
            disabled:
              value !== 'auto' && (!active || (!isTCP && !vetroffQUICSupported(value, neqo))),
          }))}
          onChange={(value) =>
            update(
              isTCP
                ? { tcpCongestion: value }
                : {
                    quicCongestion: value,
                    ...(!vetroffNeedsRate(value) && { brutalMbps: 0 }),
                  },
            )
          }
        />
      </Form.Item>
    );
  };
  return (
    <Card
      size="small"
      title={
        <Flex align="center" gap={8}>
          <DashboardOutlined />
          {label('title')}
        </Flex>
      }
    >
      <Flex vertical gap={12}>
        <Typography.Text type="secondary">{label(outbound ? 'client' : 'server')}</Typography.Text>
        <Flex gap={16} wrap>
          {(tcp || selectedTCP !== 'auto') && selector('tcp', selectedTCP, tcp)}
          {(!outbound || quic || selectedQUIC !== 'auto') && selector('quic', selectedQUIC, quic)}
        </Flex>
        {vetroffNeedsRate(selectedQUIC) && (
          <Form.Item
            label={label('rate')}
            extra={label('rateHint')}
            style={{ marginBottom: 0 }}
            validateStatus={invalid ? 'error' : undefined}
            help={invalid ? label('invalidRate') : undefined}
          >
            <InputNumber
              style={{ width: '100%' }}
              aria-label={label('rate')}
              min={1}
              max={10000}
              step={1}
              value={target || null}
              placeholder="1–10000"
              onChange={(value) => update({ brutalMbps: value ?? 0 })}
            />
          </Form.Item>
        )}
        {manual && <Alert showIcon type="info" description={label('manual')} />}
      </Flex>
    </Card>
  );
}
