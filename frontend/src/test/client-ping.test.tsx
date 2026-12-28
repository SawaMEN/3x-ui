import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ClientPing, ClientPingProvider, ClientPingRefresh } from '@/components/ClientPing';
import {
  clientPingEndpoints,
  clientPingURL,
  measureClientPing,
  runClientPings,
} from '@/lib/clientPing';
import { sameProfileLinks } from '@/pages/sub/subPageModel';

const path = '/.well-known/route-ping/' + 'a'.repeat(26);
const first = 'https://entry.example' + path;
const last = 'https://exit.example:8443' + path;
const route = { hops: [first, last] };
function echo(raw: string) {
  const nonce = new URL(raw).searchParams.get('r');
  return { status: 204, headers: new Headers({ 'X-Client-Ping': nonce ?? '' }) };
}
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe('device to final node', () => {
  it('allows only the fixed node path and excludes API URLs, credentials and private hosts', () => {
    expect(clientPingURL(last)?.origin).toBe('https://exit.example:8443');
    expect(clientPingURL(path)?.origin).toBe(location.origin);
    for (const raw of [
      'http://exit.example' + path,
      'https://u:p@exit.example' + path,
      '//exit.example' + path,
      'https://127.1' + path,
      'https://[::1]' + path,
      'https://10.1.1.2' + path,
      'https://router.local' + path,
      'https://exit.example/panel/api',
      last + '?id=abc',
      last + '#abc',
      '',
    ])
      expect(clientPingURL(raw)).toBeUndefined();
  });
  it('measures at the device with three fresh challenges and no credentials', async () => {
    const fetch = vi.fn(async (raw: string, _options: RequestInit) => echo(raw));
    vi.stubGlobal('fetch', fetch);
    const times = vi.spyOn(performance, 'now');
    for (const ms of [0, 555, 555, 634, 634, 712]) times.mockReturnValueOnce(ms);
    expect(await measureClientPing(last, new AbortController().signal)).toBe(79);
    expect(fetch).toHaveBeenCalledTimes(3);
    expect(new Set(fetch.mock.calls.map(([url]) => url)).size).toBe(3);
    for (const [url, opts] of fetch.mock.calls) {
      expect(url.split('?')[0]).toBe(last);
      expect(new URL(url).search).toMatch(/^\?r=[a-f0-9]{32}$/);
      expect(opts).toMatchObject({
        credentials: 'omit',
        mode: 'cors',
        redirect: 'error',
        cache: 'no-store',
        referrerPolicy: 'no-referrer',
      });
    }
  });
  it('never counts a fast ingress or cached response as an exit measurement', async () => {
    const fetch = vi.fn(async (raw: string) =>
      raw.startsWith(first) ? echo(raw) : echo(last + '?r=old'),
    );
    vi.stubGlobal('fetch', fetch);
    const endpoints = clientPingEndpoints([route, route, { hops: [last] }]);
    expect(endpoints).toEqual([last, first]);
    const report = vi.fn();
    await runClientPings(endpoints, new AbortController().signal, report);
    expect(report).toHaveBeenCalledWith(first, expect.any(Number));
    expect(report).toHaveBeenCalledWith(last, null);
    expect(fetch).toHaveBeenCalledTimes(4);
  });
  it('shows only the exit in the badge, retries and clears stale results on a route change', async () => {
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(false);
    let failed = true;
    const fetch = vi.fn(async (raw: string) =>
      failed && raw.startsWith(last) ? { status: 200 } : echo(raw),
    );
    vi.stubGlobal('fetch', fetch);
    const view = (hops: string[]) => (
      <ClientPingProvider routes={[{ hops }]}>
        <ClientPing route={{ hops }} />
        <ClientPingRefresh />
      </ClientPingProvider>
    );
    const { rerender } = render(view(route.hops));
    await waitFor(() => expect(fetch).toHaveBeenCalledTimes(4));
    expect(await screen.findByText('No response')).toBeTruthy();
    expect(screen.queryByText(/^\d+ ms$/)).toBeNull();
    failed = false;
    fireEvent.click(screen.getByRole('button', { name: 'Check ping again' }));
    expect(await screen.findByText(/^\d+ ms$/)).toBeTruthy();
    rerender(view([first, '']));
    expect(screen.getByText('No endpoint')).toBeTruthy();
    expect(screen.queryByText(/^\d+ ms$/)).toBeNull();
  });
  it('refreshes once per minute, pauses in the background and stops after unmount', async () => {
    vi.useFakeTimers();
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false);
    const fetch = vi.fn(async (raw: string) => echo(raw));
    vi.stubGlobal('fetch', fetch);
    const { unmount } = render(
      <ClientPingProvider routes={[route, route]}>
        <div />
      </ClientPingProvider>,
    );
    const advance = async (ms: number) => {
      await act(async () => {
        await vi.advanceTimersByTimeAsync(ms);
      });
    };
    await advance(1);
    expect(fetch).toHaveBeenCalledTimes(6);
    await advance(60000);
    expect(fetch).toHaveBeenCalledTimes(12);
    hidden.mockReturnValue(true);
    await advance(60000);
    expect(fetch).toHaveBeenCalledTimes(12);
    unmount();
    hidden.mockReturnValue(false);
    await advance(60000);
    expect(fetch).toHaveBeenCalledTimes(12);
  });
  it('refreshes metadata even when the profile link is unchanged', () => {
    const next = { hops: [first] };
    expect(sameProfileLinks({ clientRoutes: [route] }, { clientRoutes: [next] })).toBe(false);
    const file = { name: 'one', format: 'xray', config: '{}' };
    expect(
      sameProfileLinks(
        { clientFiles: [{ ...file, clientPing: route }] },
        { clientFiles: [{ ...file, clientPing: next }] },
      ),
    ).toBe(false);
  });
});
