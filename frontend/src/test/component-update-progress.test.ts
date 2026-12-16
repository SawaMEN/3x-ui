import { act, render, screen } from '@testing-library/react';
import { createElement } from 'react';
import { expect, test, vi } from 'vitest';
import ComponentUpdateProgress, {
  componentProgressRemaining,
} from '@/pages/settings/ComponentUpdateProgress';

test('completed update is visible briefly and never reappears after expiry', () => {
  const finished = '2026-12-16T00:00:00.000Z';
  const time = Date.parse(finished);
  expect(componentProgressRemaining(finished, time)).toBe(5000);
  expect(componentProgressRemaining(finished, time + 3000)).toBe(2000);
  expect(componentProgressRemaining(finished, time + 5000)).toBe(0);
  expect(componentProgressRemaining(finished, time + 60000)).toBe(0);
  expect(componentProgressRemaining(finished, time - 60000)).toBe(5000);
});

test('keeps the highest milestone and hides the completed run on schedule', () => {
  vi.useFakeTimers();
  try {
    const finishedAt = '2026-12-16T00:00:00.000Z';
    vi.setSystemTime(new Date(finishedAt));
    const { rerender, unmount } = render(
      createElement(ComponentUpdateProgress, { percent: 65, state: 'running' }),
    );
    expect(screen.getByRole('progressbar').getAttribute('aria-valuenow')).toBe('65');
    rerender(createElement(ComponentUpdateProgress, { percent: 40, state: 'running' }));
    expect(screen.getByRole('progressbar').getAttribute('aria-valuenow')).toBe('65');

    rerender(
      createElement(ComponentUpdateProgress, { percent: 100, state: 'success', finishedAt }),
    );
    expect(screen.getByRole('progressbar').getAttribute('aria-valuenow')).toBe('100');
    act(() => {
      vi.advanceTimersByTime(5000);
    });
    expect(screen.queryByRole('progressbar')).toBeNull();
    rerender(
      createElement(ComponentUpdateProgress, { percent: 100, state: 'success', finishedAt }),
    );
    expect(screen.queryByRole('progressbar')).toBeNull();
    unmount();
  } finally {
    vi.useRealTimers();
  }
});
