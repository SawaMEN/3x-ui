import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Alert, Button, Collapse, Flex, Form, Input, InputNumber, Space, Switch } from 'antd';
import { OLCRTC_API } from '@/api/olcrtc';
import { HttpUtil } from '@/utils';
import { ProviderFields, RoomOptionFields } from './OlcRTCFields';
import type { ClientInput, Settings } from './olcrtc';

export default function OlcRTCClientForm({
  id,
  initialValues,
  settings,
  legacyEngine,
  onCancel,
  onSaved,
}: {
  id?: string;
  initialValues: ClientInput;
  settings: Settings;
  legacyEngine: boolean;
  onCancel?: () => void;
  onSaved: () => void;
}) {
  const { t } = useTranslation();
  const [form] = Form.useForm<ClientInput>();
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const carrier = Form.useWatch('carrier', form) ?? initialValues.carrier;
  const transport = Form.useWatch('transport', form) ?? initialValues.transport;
  const provider = settings.providers.find((item) => item.id === carrier);

  const save = async (value: ClientInput) => {
    setSaving(true);
    setError('');
    try {
      const path = id
        ? `${OLCRTC_API}/clients/${encodeURIComponent(id)}/update`
        : `${OLCRTC_API}/clients`;
      const response = await HttpUtil.post<ClientInput>(path, value, { silent: true });
      if (!response.success) throw new Error(response.msg || 'Не удалось сохранить подключение.');
      onSaved();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setSaving(false);
    }
  };

  return (
    <>
      {error && <Alert type="error" showIcon title={error} style={{ marginBottom: 12 }} />}
      <Form<ClientInput>
        form={form}
        initialValues={{ ...initialValues, enable: initialValues.enable !== false }}
        layout="vertical"
        disabled={saving}
        onFinish={(value) => void save(value)}
      >
        <Form.Item name="enable" label={t('enable')} valuePropName="checked">
          <Switch aria-label={t('enable')} />
        </Form.Item>
        <Form.Item name="client_id" label="Имя клиента">
          <Input disabled={!!id} maxLength={64} placeholder="Автоматически" autoComplete="off" />
        </Form.Item>
        <ProviderFields
          providers={settings.providers}
          provider={provider}
          transport={transport}
          legacyEngine={legacyEngine}
          onProviderChange={() => form.setFieldValue('room_id', '')}
        />
        <Form.Item
          name="room_id"
          label="Комната"
          extra={
            provider?.automaticRoom
              ? carrier === 'jitsi'
                ? 'Пустое поле создаёт случайный адрес на настроенном сервере Jitsi.'
                : 'Пустое поле создаёт новую комнату в Салют Jazz.'
              : 'Вставьте ссылку или идентификатор существующей комнаты.'
          }
          rules={provider?.automaticRoom ? [] : [{ required: true, message: 'Укажите комнату' }]}
        >
          <Input autoComplete="off" maxLength={512} placeholder={provider?.roomExample} />
        </Form.Item>
        <Collapse
          items={[
            {
              key: 'settings',
              label: 'Настройки комнаты',
              forceRender: true,
              children: (
                <>
                  <Form.Item name="name" label="Название в клиентском приложении">
                    <Input placeholder="Main" maxLength={128} />
                  </Form.Item>
                  <Form.Item name="key" label="Ключ шифрования">
                    <Input.Password
                      autoComplete="new-password"
                      maxLength={64}
                      placeholder={id ? 'Текущий ключ' : 'Автоматически'}
                    />
                  </Form.Item>
                  <Form.Item
                    name="dns"
                    label="DNS сервера"
                    extra="IPv4, порт 53 (например, 1.1.1.1:53)"
                  >
                    <Input placeholder={settings.defaults.dns} />
                  </Form.Item>
                  {!legacyEngine && (
                    <RoomOptionFields
                      udpAvailable={provider?.udpTransports?.includes(transport) === true}
                    />
                  )}
                </>
              ),
            },
            {
              key: 'quota',
              label: 'Лимиты',
              forceRender: true,
              children: (
                <Space wrap>
                  <Form.Item name={['quota', 'speed_mbps']} label="Скорость, Мбит/с">
                    <InputNumber min={0} max={10000} precision={0} placeholder="Без лимита" />
                  </Form.Item>
                  <Form.Item name={['quota', 'traffic_gb']} label="Трафик, ГБ">
                    <InputNumber min={0} max={1000000} precision={0} placeholder="Без лимита" />
                  </Form.Item>
                  <Form.Item name={['quota', 'expires_at']} label="Действует до">
                    <Input type="date" />
                  </Form.Item>
                </Space>
              ),
            },
          ]}
        />
        <Flex justify="end" gap={8} style={{ marginTop: 16 }}>
          {onCancel && (
            <Button disabled={saving} onClick={onCancel}>
              Отмена
            </Button>
          )}
          <Button type="primary" htmlType="submit" loading={saving}>
            {id ? 'Сохранить' : 'Создать'}
          </Button>
        </Flex>
      </Form>
    </>
  );
}
