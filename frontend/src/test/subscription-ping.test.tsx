import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import SubLatency, {
  measureSubscriptionPing,
  ProfilePing,
  SubscriptionPings,
} from '@/pages/sub/SubLatency';
import { sameProfileLinks } from '@/pages/sub/subPageModel';
import type { SubPingMode } from '@/schemas/setting';

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const probe = '/.well-known/route-ping/' + 'a'.repeat(26);
const file = {
  name: 'West',
  config: '{}',
  format: 'sing-box',
  nodeMs: 52,
  clientPing: { hops: ['https://exit.example' + probe] },
};

function view(mode: SubPingMode, hops = [probe], files = [file]) {
  return (
    <SubscriptionPings
      mode={mode}
      showSummary
      routes={new Map([['link', { hops }]])}
      nodeMs={new Map([['link', 41]])}
      files={files}
    >
      <ProfilePing profile="link" />
      {files.map((item) => (
        <ProfilePing key={item.name} profile={item} />
      ))}
    </SubscriptionPings>
  );
}

function mockPings() {
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(false);
  const fetch = vi.fn(async (raw: string | URL) => {
    const url = new URL(raw);
    return {
      status: 204,
      headers: new Headers({ 'X-Client-Ping': url.searchParams.get('r') ?? '' }),
    };
  });
  vi.stubGlobal('fetch', fetch);
  return fetch;
}

describe('subscription ping display modes', () => {
  it('keeps the subscription server visible when the final hop has no endpoint', async () => {
    const fetch = mockPings();
    render(view('both', [''], []));
    const server = screen.getByRole('region', { name: 'Ping to subscription server' });
    expect(await within(server).findByText(/^\d+ ms$/)).toBeTruthy();
    const nodes = screen.getByRole('region', { name: 'Device → final node' });
    expect(within(nodes).getByText('No endpoint')).toBeTruthy();
    expect(within(nodes).queryByText(/^\d+ ms$/)).toBeNull();
    expect(screen.getByText('Panel → node')).toBeTruthy();
    expect(screen.getByText('41 ms')).toBeTruthy();
    expect(fetch).toHaveBeenCalledTimes(3);
  });

  it('shows a numeric summary for multiple exits and checks only selected targets', async () => {
    const fetch = mockPings();
    const page = render(view('server'));
    await waitFor(() => expect(fetch).toHaveBeenCalledTimes(3));
    expect(fetch.mock.calls.every(([url]) => new URL(url).search === '?format=ping')).toBe(true);
    expect(screen.queryByText('Panel → node')).toBeNull();
    expect(screen.queryByText('Device → final node')).toBeNull();
    fetch.mockClear();
    page.rerender(view('nodes'));
    const nodes = screen.getByRole('region', { name: 'Device → final node' });
    expect(await within(nodes).findByText(/2 of 2 routes responded/)).toBeTruthy();
    expect(within(nodes).getByText(/^\d+(?:–\d+)? ms$/)).toBeTruthy();
    expect(screen.queryByText('Ping to subscription server')).toBeNull();
    expect(fetch).toHaveBeenCalledTimes(6);
    expect(fetch.mock.calls.every(([url]) => new URL(url).pathname === probe)).toBe(true);
    expect(screen.getAllByText('Panel → node')).toHaveLength(2);
  });

  it('stops in-flight requests, timers and retries when a live refresh disables ping', async () => {
    expect(sameProfileLinks({ subPingMode: 'both' }, { subPingMode: 'off' })).toBe(false);
    vi.useFakeTimers();
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(false);
    const fetch = vi.fn(
      (_url: string, { signal }: RequestInit) =>
        new Promise((_resolve, reject) =>
          signal?.addEventListener('abort', () => reject(new Error('aborted'))),
        ),
    );
    vi.stubGlobal('fetch', fetch);
    const page = render(view('both'));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1);
    });
    expect(fetch).toHaveBeenCalledTimes(3);
    page.rerender(view('off'));
    expect(fetch.mock.calls.every(([, options]) => options.signal?.aborted)).toBe(true);
    expect(page.container.textContent).toBe('');
    await act(async () => {
      window.dispatchEvent(new Event('online'));
      document.dispatchEvent(new Event('visibilitychange'));
      await vi.advanceTimersByTimeAsync(120_000);
    });
    expect(fetch).toHaveBeenCalledTimes(3);
  });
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
