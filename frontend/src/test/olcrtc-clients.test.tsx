import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import { afterEach, beforeEach, expect, test, vi } from 'vitest';

import InboundFormModal from '@/pages/inbounds/form/InboundFormModal';
import OlcRTCClients from '@/pages/inbounds/form/protocols/olcrtc/OlcRTCClients';
import { ClipboardManager, HttpUtil } from '@/utils';
import { renderWithProviders } from './test-utils';

let installed: boolean;
let running: boolean;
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
  installed = true;
  running = true;
  vi.spyOn(HttpUtil, 'get').mockImplementation(async (url) => {
    const path = String(url);
    if (path === '/panel/api/olcrtc/status') {
      return { success: true, obj: { installed, running, managed: true, busy: false } } as never;
    }
    if (path === '/panel/api/olcrtc/settings') return { success: true, obj: settings } as never;
    if (path === '/panel/api/olcrtc/live') throw new Error('metrics unavailable');
    if (path !== '/panel/api/olcrtc/clients') return { success: false, obj: null } as never;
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
          simpleEditable: true,
          link: 'olcrtc://test-link',
        },
      ],
    } as never;
  });
});

afterEach(() => vi.restoreAllMocks());

function renderInboundEditor(onDraft?: () => void) {
  renderWithProviders(
    <MemoryRouter>
      <InboundFormModal
        open
        mode="add"
        dbInbound={null}
        dbInbounds={[]}
        onClose={() => {}}
        onSaved={() => {}}
        onDraft={onDraft}
      />
    </MemoryRouter>,
  );
}

function searchProtocols() {
  const picker = screen.getByRole('combobox', { name: 'Protocol' });
  fireEvent.mouseDown(picker);
  fireEvent.change(picker, { target: { value: 'OlcRTC' } });
  return picker;
}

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

test('edits an existing client through the connection settings form', async () => {
  const post = vi.spyOn(HttpUtil, 'post').mockResolvedValue({ success: true } as never);
  const onChanged = vi.fn();
  renderWithProviders(<OlcRTCClients settings={settings} onChanged={onChanged} />);
  await screen.findByText('alice');
  fireEvent.click(screen.getByRole('button', { name: 'Редактировать' }));
  const form = within(await screen.findByRole('dialog'));
  const client = form.getByLabelText<HTMLInputElement>('Имя клиента');
  expect(client.disabled).toBe(true);
  expect(client.value).toBe('alice');
  fireEvent.change(form.getByLabelText('Комната'), {
    target: { value: 'https://meet.example.org/updated' },
  });
  fireEvent.click(form.getByRole('button', { name: 'Сохранить' }));

  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/panel/api/olcrtc/clients/alice/update',
      expect.objectContaining({ client_id: 'alice', room_id: 'https://meet.example.org/updated' }),
      { silent: true },
    ),
  );
  await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(1));
});

test('creates an OlcRTC connection from the inbound protocol picker and opens its links', async () => {
  const post = vi.spyOn(HttpUtil, 'post').mockResolvedValue({ success: true } as never);
  renderInboundEditor();
  searchProtocols();
  fireEvent.click(await screen.findByTitle('OlcRTC'));
  const room = await screen.findByPlaceholderText('https://team.ktalk.ru/room');
  const dialog = within(screen.getByRole('dialog'));
  expect(dialog.queryByLabelText('Port')).toBeNull();
  expect(dialog.queryByRole('button', { name: /Install OlcRTC/ })).toBeNull();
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
      { silent: true },
    ),
  );
  expect(post).not.toHaveBeenCalledWith('/panel/api/inbounds/add', expect.anything());
  expect(await screen.findByText('alice')).toBeTruthy();
  expect(screen.getByRole('tab', { name: 'Connections' }).getAttribute('aria-selected')).toBe(
    'true',
  );
});

test('keeps OlcRTC defaults available when the installed service is stopped', async () => {
  running = false;
  const post = vi.spyOn(HttpUtil, 'post').mockResolvedValue({
    success: true,
    obj: settings,
  } as never);
  renderInboundEditor();
  searchProtocols();
  fireEvent.click(await screen.findByTitle('OlcRTC'));
  expect(await screen.findByText('OlcRTC service stopped')).toBeTruthy();
  expect(
    screen.getByRole('link', { name: 'Component installation and updates' }).getAttribute('href'),
  ).toBe('/settings#advanced/components');

  fireEvent.click(screen.getByRole('tab', { name: 'Defaults' }));
  fireEvent.click(await screen.findByRole('button', { name: 'Сохранить настройки' }));
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/panel/api/olcrtc/settings',
      expect.objectContaining({ carrier: 'ktalk', dns: '9.9.9.9:53' }),
    ),
  );
});

test('hides OlcRTC in the inbound protocol picker until the component is installed', async () => {
  installed = false;
  renderInboundEditor();
  const picker = searchProtocols();
  await waitFor(() =>
    expect(HttpUtil.get).toHaveBeenCalledWith(
      '/panel/api/olcrtc/status',
      undefined,
      expect.objectContaining({ silent: true }),
    ),
  );
  expect(picker.closest('.ant-select')?.classList.contains('ant-select-open')).toBe(true);
  expect(screen.queryByTitle('OlcRTC')).toBeNull();
});

test('keeps OlcRTC side effects out of the inbound template editor', () => {
  renderInboundEditor(vi.fn());
  searchProtocols();
  expect(screen.queryByTitle('OlcRTC')).toBeNull();
  expect(HttpUtil.get).not.toHaveBeenCalledWith(
    '/panel/api/olcrtc/status',
    undefined,
    expect.anything(),
  );
});

test('shows live traffic usage instead of the initial client snapshot', async () => {
  const original = vi.mocked(HttpUtil.get).getMockImplementation()!;
  vi.mocked(HttpUtil.get).mockImplementation(async (url, ...args) => {
    if (String(url) === '/panel/api/olcrtc/live') {
      return {
        success: true,
        obj: {
          runningCount: 1,
          peerCount: 0,
          clients: [
            {
              id: 'alice',
              running: true,
              peerCount: 0,
              failedCount: 0,
              quota: { used_bytes: 2 * 1024 ** 3, traffic_gb: 10 },
            },
          ],
        },
      } as never;
    }
    return original(url, ...args);
  });
  renderWithProviders(<OlcRTCClients settings={settings} />);
  expect(await screen.findByText('Трафик 2.00 / 10 ГБ')).toBeTruthy();
});
