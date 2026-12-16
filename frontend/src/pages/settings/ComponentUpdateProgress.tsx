import { useEffect, useState } from 'react';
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

/** Interpolate visually between confirmed milestones; never estimate download bytes. */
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
  const [visible, setVisible] = useState(
    () => state === 'running' || componentProgressRemaining(finishedAt) > 0,
  );

  useEffect(() => {
    // A job is keyed by its runId, so a newer run starts from zero.
    // Out-of-order stages (including the native installer handoff) cannot rewind it.
    setShown((old) => Math.max(old, percent));
  }, [percent]);

  useEffect(() => {
    if (state === 'running') {
      setVisible(true);
      return;
    }
    const remaining = componentProgressRemaining(finishedAt);
    setVisible(remaining > 0);
    if (!remaining) return;
    const timer = window.setTimeout(() => setVisible(false), remaining);
    return () => window.clearTimeout(timer);
  }, [state, finishedAt]);

  if (!visible) return null;
  return (
    <Progress
      className="system-component-progress"
      percent={shown}
      status={state === 'running' ? 'active' : state === 'failed' ? 'exception' : 'success'}
    />
  );
}
