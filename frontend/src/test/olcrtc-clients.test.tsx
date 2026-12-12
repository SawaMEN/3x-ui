import { fireEvent, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, test, vi } from 'vitest';

import OlcRTCClients from '@/pages/olcrtc/OlcRTCClients';
import { ClipboardManager, HttpUtil } from '@/utils';
import { renderWithProviders } from './test-utils';

const settings = {
  defaults: {
    carrier: 'ktalk',
    transport: 'datachannel',
    jitsiBaseUrl: 'https://meet.example.org',
    dns: '9.9.9.9:53',
    options: { sessionMinutes: 45 },
  },
  providers: [
    {
      id: 'jitsi',
      transports: ['datachannel'],
      ghostlaneTransport: 'datachannel',
      roomExample: 'https://meet.example.org/room',
    },
    {
      id: 'ktalk',
      transports: ['datachannel'],
      ghostlaneTransport: 'datachannel',
      requiresUpdate: true,
      roomExample: 'https://team.ktalk.ru/room',
    },
  ],
};

beforeEach(() => {
  vi.spyOn(HttpUtil, 'get').mockImplementation(async (url) => {
    if (String(url).endsWith('/live')) throw new Error('metrics unavailable');
    return {
      success: true,
      obj: [
        {
          id: 'alice',
          locations: [
            {
              name: 'Main',
              carrier: 'jitsi',
              endpoint: { room_id: 'https://meet.example.org/room', key: 'secret' },
              transport: { type: 'datachannel' },
              dns: '1.1.1.1:53',
            },
          ],
          simpleEditable: false,
          link: 'olcrtc://test-link',
        },
      ],
    } as never;
  });
});

afterEach(() => vi.restoreAllMocks());

test('keeps clients available when live metrics cannot be fetched', async () => {
  renderWithProviders(<OlcRTCClients settings={settings} />);
  expect(await screen.findByText('alice')).toBeTruthy();
  expect(screen.queryByText('metrics unavailable')).toBeNull();
});

test('copies a connection through the shared HTTP-compatible clipboard helper', async () => {
  const copy = vi.spyOn(ClipboardManager, 'copyText').mockResolvedValue(true);
  renderWithProviders(<OlcRTCClients settings={settings} />);
  await screen.findByText('alice');
  fireEvent.click(screen.getByRole('button', { name: /Ссылка/ }));
  await waitFor(() => expect(copy).toHaveBeenCalledWith('olcrtc://test-link'));
});

test('creates a Kontur Talk connection with the saved transport, DNS and session defaults', async () => {
  const post = vi.spyOn(HttpUtil, 'post').mockResolvedValue({ success: true } as never);
  renderWithProviders(<OlcRTCClients settings={settings} />);
  await screen.findByText('alice');
  fireEvent.click(screen.getByRole('button', { name: 'Создать подключение' }));
  const room = await screen.findByPlaceholderText('https://team.ktalk.ru/room');
  fireEvent.change(room, { target: { value: 'https://team.ktalk.ru/team-room' } });
  fireEvent.click(screen.getByRole('button', { name: 'Создать' }));
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/panel/api/olcrtc/clients',
      expect.objectContaining({
        carrier: 'ktalk',
        transport: 'datachannel',
        dns: '9.9.9.9:53',
        options: { sessionMinutes: 45 },
        room_id: 'https://team.ktalk.ru/team-room',
      }),
    ),
  );
});

test('refreshes service state until a background restart completes', async () => {
  vi.useFakeTimers();
  try {
    const { act } = await import('@testing-library/react');
    const { default: OlcRTCManagement } = await import('@/pages/olcrtc/OlcRTCManagement');
    const get = vi
      .spyOn(HttpUtil, 'get')
      .mockResolvedValueOnce({
        success: true,
        obj: { installed: true, running: false, busy: true },
      } as never)
      .mockResolvedValueOnce({
        success: true,
        obj: { installed: true, running: true, busy: false },
      } as never);
    renderWithProviders(<OlcRTCManagement />);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(screen.getByText('Служба остановлена')).toBeTruthy();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1500);
    });
    expect(screen.getByText('Служба работает')).toBeTruthy();
    const calls = get.mock.calls.length;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5000);
    });
    expect(get.mock.calls.length).toBe(calls);
  } finally {
    vi.useRealTimers();
  }
});
