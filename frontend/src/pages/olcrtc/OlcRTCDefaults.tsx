import { useState } from 'react';
import { Button, Form, Input, Typography, message } from 'antd';
import { HttpUtil } from '@/utils';
import { ProviderFields, RoomOptionFields } from './OlcRTCFields';
import { OLCRTC_API, type ApiResponse, type Defaults, type Settings } from './olcrtc';

export default function OlcRTCDefaults({
  settings,
  onSaved,
}: {
  settings: Settings;
  onSaved: (next: Settings) => void;
}) {
  const [form] = Form.useForm<Defaults>();
  const [saving, setSaving] = useState(false);
  const [toast, holder] = message.useMessage();
  const carrier = Form.useWatch('carrier', form) ?? settings.defaults.carrier;
  const transport = Form.useWatch('transport', form) ?? settings.defaults.transport;
  const provider = settings.providers.find((item) => item.id === carrier);

  const save = async (value: Defaults) => {
    setSaving(true);
    try {
      const response = (await HttpUtil.post(
        `${OLCRTC_API}/settings`,
        value,
      )) as ApiResponse<Settings>;
      if (!response.success || !response.obj) {
        throw new Error(response.msg || 'Не удалось сохранить настройки.');
      }
      form.setFieldsValue(response.obj.defaults);
      onSaved(response.obj);
      toast.success('Настройки по умолчанию сохранены.');
    } catch (error) {
      toast.error(error instanceof Error ? error.message : String(error));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Form<Defaults>
      form={form}
      initialValues={settings.defaults}
      layout="vertical"
      disabled={saving}
      onFinish={(value) => void save(value)}
      style={{ maxWidth: 680 }}
    >
      {holder}
      <Typography.Paragraph type="secondary">
        Эти значения подставляются при создании подключения.
      </Typography.Paragraph>
      <ProviderFields providers={settings.providers} provider={provider} transport={transport} />
      <Form.Item
        name="jitsiBaseUrl"
        label="Сервер Jitsi для автоматических комнат"
        extra="Укажите HTTPS-адрес публичного или собственного сервера Jitsi, который допускает гостей."
      >
        <Input placeholder="https://meet.example.org" autoComplete="off" maxLength={400} />
      </Form.Item>
      <Form.Item name="dns" label="DNS сервера" extra="IP-адрес и порт">
        <Input placeholder="1.1.1.1:53" />
      </Form.Item>
      <RoomOptionFields udpAvailable={provider?.udpTransports?.includes(transport) === true} />
      <Button type="primary" htmlType="submit" loading={saving}>
        Сохранить настройки
      </Button>
    </Form>
  );
}
