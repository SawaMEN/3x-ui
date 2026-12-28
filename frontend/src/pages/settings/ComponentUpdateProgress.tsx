import { useEffect, useState, type ReactNode } from 'react';
import { Progress } from 'antd';

export const completedProgressLifetimeMs = 5000;

export function componentProgressRemaining(finishedAt?: string, now = Date.now()): number {
  const end = finishedAt ? Date.parse(finishedAt) : NaN;
  if (!Number.isFinite(end)) return completedProgressLifetimeMs;
  // Bound the lifetime even when the server clock is ahead of the browser.
  return Math.max(
    0,
    Math.min(completedProgressLifetimeMs, end + completedProgressLifetimeMs - now),
  );
}

function CompletedProgress({ finishedAt, children }: { finishedAt?: string; children: ReactNode }) {
  const [visible, setVisible] = useState(() => componentProgressRemaining(finishedAt) > 0);

  useEffect(() => {
    const remaining = componentProgressRemaining(finishedAt);
    const timer = window.setTimeout(() => setVisible(false), remaining);
    return () => window.clearTimeout(timer);
  }, [finishedAt]);

  return visible ? children : null;
}

/** Never rewind confirmed milestones or estimate download bytes. */
export default function ComponentUpdateProgress({
  percent,
  state,
  finishedAt,
}: {
  percent: number;
  state: 'running' | 'success' | 'failed' | 'skipped';
  finishedAt?: string;
}) {
  const [shown, setShown] = useState(percent);
  // A job is keyed by its runId. Ignore out-of-order stages in the same run.
  if (percent > shown) setShown(percent);

  const progress = (
    <Progress
      className="system-component-progress"
      percent={Math.max(shown, percent)}
      status={state === 'running' ? 'active' : state === 'failed' ? 'exception' : 'success'}
    />
  );
  return state === 'running' ? (
    progress
  ) : (
    <CompletedProgress key={finishedAt ?? state} finishedAt={finishedAt}>
      {progress}
    </CompletedProgress>
  );
}
