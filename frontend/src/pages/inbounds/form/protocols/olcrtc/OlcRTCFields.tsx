import { Alert, Form, InputNumber, Select, Space, Switch } from 'antd';
import { providerLabel, transportLabel, type Provider } from './olcrtc';

export function ProviderFields({
  providers,
  provider,
  transport,
  legacyEngine,
  onProviderChange,
}: {
  providers: Provider[];
  provider?: Provider;
  transport?: string;
  legacyEngine?: boolean;
  onProviderChange?: () => void;
}) {
  const form = Form.useFormInstance();
  const disableUnsupportedUDP = (nextProvider?: Provider, nextTransport?: string) => {
    if (!nextTransport || !nextProvider?.udpTransports?.includes(nextTransport)) {
      form.setFieldValue(['options', 'udp'], false);
    }
  };
  return (
    <>
      <Space wrap style={{ alignItems: 'start' }}>
        <Form.Item name="carrier" label="Сервис видеосвязи" rules={[{ required: true }]}>
          <Select
            style={{ minWidth: 200 }}
            options={providers.map((item) => ({
              label: providerLabel(item.id),
              value: item.id,
              disabled: legacyEngine && item.requiresUpdate,
            }))}
            onChange={(id: string) => {
              const next = providers.find((item) => item.id === id);
              const defaultTransport = next?.transports[0];
              form.setFieldValue('transport', defaultTransport);
              disableUnsupportedUDP(next, defaultTransport);
              onProviderChange?.();
            }}
          />
        </Form.Item>
        <Form.Item name="transport" label="Транспорт" rules={[{ required: true }]}>
          <Select
            style={{ minWidth: 180 }}
            options={provider?.transports.map((id) => ({
              value: id,
              label: transportLabel(id),
            }))}
            onChange={(value: string) => disableUnsupportedUDP(provider, value)}
          />
        </Form.Item>
      </Space>
      {provider && transport && provider.ghostlaneTransport !== transport && (
        <Alert
          type="info"
          showIcon
          title="Для этого сочетания нужен клиент на базе Go olcRTC"
          description={
            provider.ghostlaneTransport
              ? `В Ghostlane для этого сервиса доступен ${transportLabel(provider.ghostlaneTransport)}.`
              : undefined
          }
          style={{ marginBottom: 16 }}
        />
      )}
    </>
  );
}

export function RoomOptionFields({ udpAvailable }: { udpAvailable: boolean }) {
  return (
    <>
      <Form.Item
        name={['options', 'udp']}
        label="UDP через туннель"
        valuePropName="checked"
        extra={udpAvailable ? undefined : 'Доступно с VP8 или с DataChannel в Салют Jazz.'}
      >
        <Switch disabled={!udpAvailable} />
      </Form.Item>
      <Form.Item
        name={['options', 'sessionMinutes']}
        label="Пересоздавать сеанс через, мин"
        extra="0 отключает плановый перезапуск. При пересоздании активные соединения прерываются."
        rules={[{ type: 'number', min: 0, max: 1440 }]}
      >
        <InputNumber min={0} max={1440} precision={0} placeholder="0" />
      </Form.Item>
    </>
  );
}
