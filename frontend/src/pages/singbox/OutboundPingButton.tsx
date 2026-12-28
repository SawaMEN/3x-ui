import { useState } from 'react';
import { Button, Space, Tag, Typography } from 'antd';
import { checkOutbound, type ProbeResult } from './outbound-check';

export default function OutboundPingButton({
  tag,
  disabled = false,
}: {
  tag: string;
  disabled?: boolean;
}) {
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<ProbeResult | null>(null);
  async function measure() {
    setBusy(true);
    setResult(null);
    try {
      setResult(await checkOutbound(tag));
    } finally {
      setBusy(false);
    }
  }
  return (
    <Space wrap>
      <span
        title={
          disabled
            ? 'Сначала сохраните подключение и дождитесь применения ядром'
            : 'Задержка HTTP-запроса через применённое подключение'
        }
      >
        <Button
          size="small"
          loading={busy}
          disabled={disabled || !tag}
          onClick={() => void measure()}
          title="Задержка HTTP-запроса через сохранённое подключение"
        >
          Пинг
        </Button>
      </span>
      {result?.delay !== undefined && (
        <Tag color="green" title={result.url ? `Проверено через ${result.url}` : undefined}>
          {result.delay} мс
        </Tag>
      )}
      {result?.error && (
        <Typography.Text
          type="warning"
          style={{
            display: 'inline-block',
            maxWidth: 440,
            overflowWrap: 'anywhere',
            whiteSpace: 'normal',
          }}
        >
          {result.error}
        </Typography.Text>
      )}
    </Space>
  );
}
