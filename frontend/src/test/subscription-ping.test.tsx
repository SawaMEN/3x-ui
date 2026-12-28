import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import SubLatency, { measureSubscriptionPing } from '@/pages/sub/SubLatency';

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe('subscription latency', () => {
  it('uses the current origin and median, ignoring one slow outlier', async () => {
    const fetch = vi.fn().mockResolvedValue({ status: 204 });
    vi.stubGlobal('fetch', fetch);
    const signal = new AbortController().signal;
    const clock = vi.spyOn(performance, 'now');
    for (const ms of [1, 21, 21, 921, 921, 952]) clock.mockReturnValueOnce(ms);
    expect(await measureSubscriptionPing(signal)).toBe(31);
    expect(fetch).toHaveBeenCalledTimes(3);
    const [url, options] = fetch.mock.calls[0];
    expect(url.origin).toBe(location.origin);
    expect(url.pathname).toBe(location.pathname);
    expect(url.search).toBe('?format=ping');
    expect(options).toMatchObject({
      mode: 'same-origin',
      cache: 'no-store',
      redirect: 'error',
      referrerPolicy: 'no-referrer',
      signal,
    });
  });
  it('reports an unexpected HTML page as a failure and allows retry', async () => {
    const fetch = vi.fn().mockResolvedValueOnce({ status: 200 }).mockResolvedValue({ status: 204 });
    vi.stubGlobal('fetch', fetch);
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(false);
    const { unmount } = render(<SubLatency />);
    await waitFor(() => expect(fetch).toHaveBeenCalledTimes(1));
    expect(await screen.findByText('No response')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Check ping again' }));
    expect(await screen.findByText(/^\d+ ms$/)).toBeTruthy();
    expect(fetch).toHaveBeenCalledTimes(4);
    unmount();
  });
});
