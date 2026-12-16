import { expect, test } from 'vitest';
import { componentProgressRemaining } from '@/pages/settings/ComponentUpdateProgress';

test('completed update is visible briefly and never reappears after expiry', () => {
  const finished = '2026-12-16T00:00:00.000Z';
  const time = Date.parse(finished);
  expect(componentProgressRemaining(finished, time)).toBe(5000);
  expect(componentProgressRemaining(finished, time + 3000)).toBe(2000);
  expect(componentProgressRemaining(finished, time + 5000)).toBe(0);
  expect(componentProgressRemaining(finished, time + 60000)).toBe(0);
  expect(componentProgressRemaining(finished, time - 60000)).toBe(5000);
});
