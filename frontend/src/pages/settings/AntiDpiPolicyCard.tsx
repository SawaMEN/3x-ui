import { useState } from 'react';
import { Alert, Button, Card, Input, Modal, Select, Space, Typography } from 'antd';
import { useTranslation } from 'react-i18next';

export type Policy = { allow: string[]; deny: string[]; ports: number[] };
export type PolicyState = { current: Policy; previous?: Policy; updatedAt: string };

export default function AntiDpiPolicyCard({
  state,
  ports,
  busy,
  onSave,
  onRollback,
}: {
  state: PolicyState;
  ports: number[];
  busy: boolean;
  onSave: (policy: Policy) => Promise<boolean>;
  onRollback: () => Promise<boolean>;
}) {
  const { i18n } = useTranslation();
  const ru = (i18n.resolvedLanguage || i18n.language || '').startsWith('ru');
  const l = (en: string, russian: string) => (ru ? russian : en);
  const [open, setOpen] = useState(false);
  const [allow, setAllow] = useState('');
  const [deny, setDeny] = useState('');
  const [selected, setSelected] = useState<number[]>([]);
  const current = state.current;
  const entries = (value: string) => value.split(/[\s,;]+/).filter(Boolean);
  function edit() {
    setAllow(current.allow.join('\n'));
    setDeny(current.deny.join('\n'));
    setSelected(current.ports);
    setOpen(true);
  }
  return (
    <Card
      size="small"
      title={l('Scope and exceptions', 'Область действия и исключения')}
      extra={
        <Button disabled={busy} onClick={edit}>
          {l('Edit', 'Настроить')}
        </Button>
      }
    >
      <div className="anti-dpi-metrics" style={{ marginTop: 0 }}>
        <div>
          <Typography.Text type="secondary">{l('TCP ports', 'TCP-порты')}</Typography.Text>
          <strong>{current.ports.length || l('Auto', 'Авто')}</strong>
        </div>
        <div>
          <Typography.Text type="secondary">{l('Exceptions', 'Исключения')}</Typography.Text>
          <strong>{current.allow.length}</strong>
        </div>
        <div>
          <Typography.Text type="secondary">
            {l('Custom RST list', 'Свой RST-список')}
          </Typography.Text>
          <strong>{current.deny.length}</strong>
        </div>
      </div>
      <Space orientation="vertical" style={{ width: '100%', marginTop: 12 }}>
        <Typography.Text type="secondary">
          {l(
            'Exceptions take priority. Lists affect RST rules only, never the main firewall.',
            'Исключения имеют приоритет. Списки действуют только на RST, не на основной файрволл.',
          )}
        </Typography.Text>
        {state.previous && (
          <Button
            disabled={busy}
            onClick={() =>
              Modal.confirm({
                title: l('Restore previous settings?', 'Вернуть предыдущие настройки?'),
                onOk: async () => {
                  if (!(await onRollback())) throw new Error('Rollback failed');
                },
              })
            }
          >
            {l('Undo last change', 'Отменить последнее изменение')}
          </Button>
        )}
      </Space>
      <Modal
        open={open}
        title={l('Anti-DPI policy', 'Настройки Anti-DPI')}
        onCancel={() => !busy && setOpen(false)}
        confirmLoading={busy}
        okText={l('Save', 'Сохранить')}
        cancelText={l('Cancel', 'Отмена')}
        onOk={async () => {
          if (await onSave({ allow: entries(allow), deny: entries(deny), ports: selected }))
            setOpen(false);
        }}
      >
        <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
          <div>
            <Typography.Text strong>{l('TCP ports', 'TCP-порты')}</Typography.Text>
            <Select
              mode="multiple"
              allowClear
              value={selected}
              onChange={setSelected}
              disabled={busy}
              aria-label={l('TCP ports', 'TCP-порты')}
              placeholder={l('All eligible ports', 'Все подходящие порты')}
              options={[...new Set([...ports, ...selected])]
                .sort((a, b) => a - b)
                .map((value) => ({
                  value,
                  label: ports.includes(value)
                    ? String(value)
                    : value + l(' (inactive)', ' (неактивен)'),
                }))}
              style={{ width: '100%', marginTop: 6 }}
            />
          </div>
          <div>
            <Typography.Text strong>{l('Allow list', 'Белый список исключений')}</Typography.Text>
            <Input.TextArea
              aria-label={l('Allow list', 'Белый список исключений')}
              autoSize={{ minRows: 3, maxRows: 8 }}
              disabled={busy}
              value={allow}
              onChange={(e) => setAllow(e.target.value)}
              placeholder="192.0.2.0/24"
            />
          </div>
          <div>
            <Typography.Text strong>
              {l('Custom RST list', 'Свой список для RST-фильтрации')}
            </Typography.Text>
            <Input.TextArea
              aria-label={l('Custom RST list', 'Свой список для RST-фильтрации')}
              autoSize={{ minRows: 3, maxRows: 8 }}
              disabled={busy}
              value={deny}
              onChange={(e) => setDeny(e.target.value)}
              placeholder="2001:db8::/32"
            />
          </div>
          <Alert
            type="info"
            title={l(
              'IPv4, IPv6 and CIDR; one per line. Administrative ports are excluded automatically.',
              'IPv4, IPv6 и CIDR, по одной записи на строку. Служебные порты исключаются автоматически.',
            )}
          />
        </Space>
      </Modal>
    </Card>
  );
}
