import { useState } from 'react';
import { Alert, Col, Input, InputNumber, Row, Select } from 'antd';
import { previewRoute } from './route-preview';
import type { ConfigObject } from './simple-settings';

export default function RoutePreview({
  config,
  inboundTags,
}: {
  config: ConfigObject;
  inboundTags: string[];
}) {
  const [destination, setDestination] = useState('');
  const [port, setPort] = useState<number | null>(443);
  const [network, setNetwork] = useState('tcp');
  const [inbound, setInbound] = useState('');
  const result =
    destination.trim() && port && port >= 1 && port <= 65535
      ? previewRoute(config, { destination, port, network, inbound })
      : null;
  return (
    <>
      <p className="singbox-description">
        Предпросмотр использует правила черновика по порядку. Он не отправляет трафик и не учитывает
        служебные правила ядра, DNS и внешние списки.
      </p>
      <Row gutter={[12, 12]}>
        <Col xs={24} md={9}>
          <Input
            aria-label="Адрес назначения"
            placeholder="Домен или IPv4"
            value={destination}
            onChange={(event) => setDestination(event.target.value)}
            allowClear
          />
        </Col>
        <Col xs={12} md={4}>
          <InputNumber
            aria-label="Порт"
            min={1}
            max={65535}
            precision={0}
            style={{ width: '100%' }}
            value={port}
            onChange={setPort}
          />
        </Col>
        <Col xs={12} md={4}>
          <Select
            aria-label="Сеть"
            style={{ width: '100%' }}
            value={network}
            onChange={setNetwork}
            options={['tcp', 'udp'].map((value) => ({ value, label: value.toUpperCase() }))}
          />
        </Col>
        <Col xs={24} md={7}>
          <Select
            showSearch
            allowClear
            aria-label="Входящее подключение"
            placeholder="Входящее подключение"
            style={{ width: '100%' }}
            value={inbound || undefined}
            onChange={(value) => setInbound(value || '')}
            options={inboundTags.map((value) => ({ value, label: value }))}
          />
        </Col>
      </Row>
      {result && (
        <Alert
          showIcon
          style={{ marginTop: 16 }}
          type={result.unknown ? 'warning' : 'info'}
          title={
            (result.index == null ? 'По умолчанию' : 'Правило №' + (result.index + 1)) +
            ' · ' +
            (result.target || 'Результат зависит от ядра')
          }
          description={result.unknown}
        />
      )}
    </>
  );
}
