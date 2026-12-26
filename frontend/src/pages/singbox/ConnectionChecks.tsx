import { useEffect, useRef, useState } from 'react';
import { Button, Space, Tag, Typography } from 'antd';
import { PauseOutlined, ThunderboltOutlined } from '@ant-design/icons';
import { checkOutbound, type ProbeResult } from './outbound-check';

export function useConnectionChecks(config: object) {
  const [results, setResults] = useState(new Map<string, ProbeResult>());
  const [progress, setProgress] = useState<{ done: number; total: number } | null>(null);
  const batch = useRef<AbortController | null>(null);
  const [checkedConfig, setCheckedConfig] = useState(config);
  if (checkedConfig !== config) {
    setCheckedConfig(config);
    setResults(new Map());
    setProgress(null);
  }
  useEffect(() => () => batch.current?.abort(), [config]);
  const stop = () => {
    batch.current?.abort();
    setProgress(null);
  };
  const measure = async (tags: string[]) => {
    batch.current?.abort();
    const controller = new AbortController();
    batch.current = controller;
    const { signal } = controller;
    let cursor = 0;
    setProgress({ done: 0, total: tags.length });
    setResults((old) => {
      const next = new Map(old);
      tags.forEach((tag) => next.delete(tag));
      return next;
    });
    const run = async () => {
      while (!signal.aborted && cursor < tags.length) {
        const tag = tags[cursor++];
        const result = await checkOutbound(tag, signal);
        if (signal.aborted) return;
        setResults((old) => new Map(old).set(tag, result));
        setProgress((prev) => prev && { ...prev, done: prev.done + 1 });
      }
    };
    await Promise.all(Array.from({ length: Math.min(tags.length, 3) }, run));
    if (!signal.aborted) setProgress(null);
  };
  return { results, progress, measure, stop };
}

type Checks = ReturnType<typeof useConnectionChecks>;

export function CheckAll({ checks, tags }: { checks: Checks; tags: string[] }) {
  const { progress, measure, stop } = checks;
  return progress ? (
    <Button icon={<PauseOutlined />} onClick={stop}>
      Остановить · {progress.done}/{progress.total}
    </Button>
  ) : (
    <Button
      icon={<ThunderboltOutlined />}
      disabled={!tags.length}
      onClick={() => void measure(tags)}
    >
      Проверить все
    </Button>
  );
}

export function ConnectionCheck({
  checks,
  tag,
  disabled,
}: {
  checks: Checks;
  tag: string;
  disabled: boolean;
}) {
  const result = checks.results.get(tag);
  return (
    <Space wrap size={4}>
      <Button
        size="small"
        disabled={disabled || !!checks.progress}
        aria-label={'Проверить ' + tag}
        onClick={() => void checks.measure([tag])}
        title="HTTP-запрос через сохранённое подключение"
      >
        Пинг
      </Button>
      {result?.delay !== undefined && (
        <Tag color="success" title={result.url}>
          {result.delay} мс
        </Tag>
      )}
      {result?.error && (
        <Typography.Text type="warning" title={result.error}>
          Ошибка
        </Typography.Text>
      )}
    </Space>
  );
}
