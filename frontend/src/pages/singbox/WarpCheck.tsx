import { useEffect, useRef, useState } from 'react';
import { Button, Tag } from 'antd';
import { ThunderboltOutlined } from '@ant-design/icons';
import { checkOutbound, type ProbeResult } from './outbound-check';

const targets = [
  { label: 'Выход WARP', url: undefined },
  { label: 'Gemini', url: 'https://gemini.google.com/robots.txt' },
  { label: 'AI Studio', url: 'https://aistudio.google.com/robots.txt' },
];

// These HTTPS probes dial the applied endpoint by tag. They do not execute the
// inbound rules, use a Google account or establish regional availability.
export default function WarpCheck({ tag, gemini }: { tag: string; gemini: boolean }) {
  const request = useRef<AbortController | null>(null);
  const [results, setResults] = useState<ProbeResult[] | null>(null);
  useEffect(() => () => request.current?.abort(), []);
  async function check() {
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    setResults([]);
    const replies = await Promise.all(
      targets.slice(0, gemini ? 3 : 1).map(({ url }) => checkOutbound(tag, controller.signal, url)),
    );
    if (!controller.signal.aborted) setResults(replies);
  }
  return (
    <div className="warp-sites-check">
      <Button
        size="small"
        icon={<ThunderboltOutlined aria-hidden />}
        loading={results?.length === 0}
        onClick={() => void check()}
      >
        Проверить HTTPS
      </Button>
      <div aria-live="polite">
        {results?.map(({ delay, error, url }, index) => (
          <div key={targets[index].label}>
            <Tag color={error ? 'warning' : 'success'} title={url}>
              {targets[index].label} · {error ? 'Ошибка' : delay + ' мс'}
            </Tag>
            {error}
          </div>
        ))}
      </div>
      {results && (
        <span className="singbox-section-description">
          Запросы идут через «{tag}» в обход правил входящего подключения.
          {gemini &&
            ' Проверка связи с сайтами не подтверждает доступ к Gemini для аккаунта или региона.'}
        </span>
      )}
    </div>
  );
}
