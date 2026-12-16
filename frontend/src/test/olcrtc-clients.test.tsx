import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import { afterEach, beforeEach, expect, test, vi } from 'vitest';

import InboundFormModal from '@/pages/inbounds/form/InboundFormModal';
import InboundsPage from '@/pages/inbounds/InboundsPage';
import { keys } from '@/api/queryKeys';
import { ClipboardManager, HttpUtil } from '@/utils';
import { makeTestQueryClient, renderWithProviders } from './test-utils';

vi.mock('@/layouts/AppSidebar', () => ({ default: () => null }));
vi.mock('@/hooks/useWebSocket', () => ({ useWebSocket: () => undefined }));

let installed: boolean;
let running: boolean;
let enabled: boolean;
let deleted: boolean;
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
  enabled = true;
  deleted = false;
  vi.spyOn(HttpUtil, 'get').mockImplementation(async (url) => {
    const path = String(url);
    if (path === '/panel/api/olcrtc/status') {
      return {
        success: true,
        obj: { installed, running, native: true, managed: true, supported: true, busy: false },
      } as never;
    }
    if (path === '/panel/api/hosts/list' || path === '/panel/api/nodes/list')
      return { success: true, obj: [] } as never;
    if (path === '/panel/api/olcrtc/settings') return { success: true, obj: settings } as never;
    if (path === '/panel/api/olcrtc/live') throw new Error('metrics unavailable');
    if (path !== '/panel/api/olcrtc/clients') return { success: false, obj: null } as never;
    return {
      success: true,
      obj: deleted
        ? []
        : [
            {
              id: 'alice',
              enable: enabled,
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

function renderInboundsPage(queryClient = makeTestQueryClient()) {
  queryClient.setQueryData(keys.inbounds.slim(), []);
  queryClient.setQueryData(keys.settings.defaults(), {});
  queryClient.setQueryData(keys.clients.onlines(), []);
  queryClient.setQueryData(keys.clients.onlinesByGuid(), {});
  queryClient.setQueryData(keys.clients.activeInbounds(), {});
  queryClient.setQueryData(keys.clients.lastOnline(), {});
  return renderWithProviders(
    <MemoryRouter>
      <InboundsPage />
    </MemoryRouter>,
    { queryClient },
  );
}

function renderInboundEditor(onDraft?: () => void, onSaved = vi.fn(), onClose = vi.fn()) {
  renderWithProviders(
    <MemoryRouter>
      <InboundFormModal
        open
        mode="add"
        dbInbound={null}
        dbInbounds={[]}
        onClose={onClose}
        onSaved={onSaved}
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
  renderInboundsPage();
  expect(await screen.findByText('alice')).toBeTruthy();
  expect(screen.queryByText('metrics unavailable')).toBeNull();
});

test('copies a connection through the shared HTTP-compatible clipboard helper', async () => {
  const copy = vi.spyOn(ClipboardManager, 'copyText').mockResolvedValue(true);
  renderInboundsPage();
  const row = within((await screen.findByText('alice')).closest('tr')!);
  fireEvent.click(row.getByRole('button', { name: 'more' }));
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Export Inbound' }));
  await waitFor(() => expect(copy).toHaveBeenCalledWith('olcrtc://test-link'));
});

test('edits a stopped client through the connection settings form', async () => {
  running = false;
  const post = vi.spyOn(HttpUtil, 'post').mockResolvedValue({ success: true } as never);
  renderInboundsPage();
  const row = within((await screen.findByText('alice')).closest('tr')!);
  fireEvent.click(row.getByRole('button', { name: 'Edit' }));
  const form = within(await screen.findByRole('dialog'));
  const client = await form.findByLabelText<HTMLInputElement>('Имя клиента');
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
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
});

test('saves an OlcRTC connection from the inbound protocol picker and closes the form', async () => {
  const post = vi.spyOn(HttpUtil, 'post').mockResolvedValue({ success: true } as never);
  const onSaved = vi.fn();
  const onClose = vi.fn();
  renderInboundEditor(undefined, onSaved, onClose);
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
  await waitFor(() => {
    expect(onSaved).toHaveBeenCalledTimes(1);
    expect(onClose).toHaveBeenCalledTimes(1);
  });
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

  fireEvent.click(screen.getByText('Defaults'));
  fireEvent.click(await screen.findByRole('button', { name: 'Сохранить настройки' }));
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/panel/api/olcrtc/settings',
      expect.objectContaining({ carrier: 'ktalk', dns: '9.9.9.9:53' }),
    ),
  );
});

test('starts a stopped managed OlcRTC service without leaving the inbound editor', async () => {
  running = false;
  const post = vi.spyOn(HttpUtil, 'post').mockImplementation(async () => {
    running = true;
    return { success: true } as never;
  });
  renderInboundEditor();
  searchProtocols();
  fireEvent.click(await screen.findByTitle('OlcRTC'));
  fireEvent.click(await screen.findByRole('button', { name: 'Start service' }));
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith('/panel/api/olcrtc/restart', undefined, { silent: true }),
  );
  expect(await screen.findByPlaceholderText('https://team.ktalk.ru/room')).toBeTruthy();
});

test('shows a service start failure without enabling client creation', async () => {
  running = false;
  vi.spyOn(HttpUtil, 'post').mockResolvedValue({
    success: false,
    msg: 'Service start failed',
  } as never);
  renderInboundEditor();
  searchProtocols();
  fireEvent.click(await screen.findByTitle('OlcRTC'));
  fireEvent.click(await screen.findByRole('button', { name: 'Start service' }));
  expect(await screen.findByText('Service start failed')).toBeTruthy();
  expect(screen.queryByRole('button', { name: 'Создать' })).toBeNull();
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
  renderInboundsPage();
  expect(await screen.findByText(/2\.00 GB \/ 10\.00 GB/)).toBeTruthy();
});

test('lists saved OlcRTC connections while the service is stopped', async () => {
  running = false;
  renderInboundsPage();
  const row = within((await screen.findByText('alice')).closest('tr')!);
  expect(row.getByText('OlcRTC')).toBeTruthy();
  expect(row.getByText('Stopped')).toBeTruthy();
  expect(row.getByRole<HTMLButtonElement>('button', { name: 'Edit' }).disabled).toBe(false);
  expect(row.getByRole<HTMLButtonElement>('switch').disabled).toBe(false);
  expect(HttpUtil.get).not.toHaveBeenCalledWith(
    '/panel/api/olcrtc/live',
    undefined,
    expect.anything(),
  );
});

test('does not present cached OlcRTC sessions as current after a failed metrics refresh', async () => {
  const original = vi.mocked(HttpUtil.get).getMockImplementation()!;
  let unavailable = false;
  vi.mocked(HttpUtil.get).mockImplementation(async (url, ...args) => {
    if (String(url) === '/panel/api/olcrtc/live' && !unavailable) {
      return {
        success: true,
        obj: {
          runningCount: 1,
          peerCount: 2,
          clients: [{ id: 'alice', running: true, peerCount: 2, failedCount: 0 }],
        },
      } as never;
    }
    return original(url, ...args);
  });
  const queryClient = makeTestQueryClient();
  renderInboundsPage(queryClient);
  const row = within((await screen.findByText('alice')).closest('tr')!);
  expect(await row.findByText('Active sessions: 2')).toBeTruthy();
  unavailable = true;
  await act(async () => {
    await queryClient.refetchQueries({ queryKey: ['olcrtc', 'live'] });
  });
  expect(await row.findByText('Status unavailable')).toBeTruthy();
  expect(row.queryByText('Active sessions: 2')).toBeNull();
});

test('keeps saved OlcRTC connections visible but disables edits when service status is unknown', async () => {
  const original = vi.mocked(HttpUtil.get).getMockImplementation()!;
  let unavailable = false;
  vi.mocked(HttpUtil.get).mockImplementation(async (url, ...args) => {
    if (String(url) === '/panel/api/olcrtc/status' && unavailable) {
      throw new Error('service status unavailable');
    }
    return original(url, ...args);
  });
  const queryClient = makeTestQueryClient();
  renderInboundsPage(queryClient);
  const row = within((await screen.findByText('alice')).closest('tr')!);
  expect(row.getByRole<HTMLButtonElement>('button', { name: 'Edit' }).disabled).toBe(false);
  unavailable = true;
  await act(async () => {
    await queryClient.refetchQueries({ queryKey: ['olcrtc', 'status'] });
  });
  await waitFor(() =>
    expect(row.getByRole<HTMLButtonElement>('button', { name: 'Edit' }).disabled).toBe(true),
  );
  expect(row.getByText('Status unavailable')).toBeTruthy();
  expect(row.queryByText('Stopped')).toBeNull();
});

test('uses the normal enable switch while stopped and persists both states', async () => {
  running = false;
  const post = vi.spyOn(HttpUtil, 'post').mockImplementation(async (_url, data) => {
    enabled = (data as { enable: boolean }).enable;
    return { success: true } as never;
  });
  renderInboundsPage();
  const row = within((await screen.findByText('alice')).closest('tr')!);
  const control = row.getByRole('switch');
  expect(control.getAttribute('aria-checked')).toBe('true');
  fireEvent.click(control);
  await waitFor(() => expect(control.getAttribute('aria-checked')).toBe('false'));
  expect(post).toHaveBeenCalledWith(
    '/panel/api/olcrtc/clients/alice/enable',
    { enable: false },
    { silent: true },
  );
  expect(row.getByText('Disabled')).toBeTruthy();
  await waitFor(() => expect((control as HTMLButtonElement).disabled).toBe(false));
  fireEvent.click(control);
  await waitFor(() => expect(control.getAttribute('aria-checked')).toBe('true'));
  expect(post).toHaveBeenCalledWith(
    '/panel/api/olcrtc/clients/alice/enable',
    { enable: true },
    { silent: true },
  );
  expect(row.getByText('Stopped')).toBeTruthy();
});

test('deletes a stopped profile from the inbound row after confirmation', async () => {
  running = false;
  const post = vi.spyOn(HttpUtil, 'post').mockImplementation(async () => {
    deleted = true;
    return { success: true } as never;
  });
  renderInboundsPage();
  const row = within((await screen.findByText('alice')).closest('tr')!);
  fireEvent.click(row.getByRole('button', { name: 'more' }));
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Delete' }));
  expect(post).not.toHaveBeenCalledWith('/panel/api/olcrtc/clients/alice/delete', undefined, {
    silent: true,
  });
  fireEvent.click(
    within(await screen.findByRole('dialog')).getByRole('button', { name: 'Delete' }),
  );
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith('/panel/api/olcrtc/clients/alice/delete', undefined, {
      silent: true,
    }),
  );
  await waitFor(() => expect(screen.queryByText('alice')).toBeNull());
});

test('renders the shared QR panel for a stopped connection', async () => {
  running = false;
  const copy = vi.spyOn(ClipboardManager, 'copyText').mockResolvedValue(true);
  renderInboundsPage();
  const row = within((await screen.findByText('alice')).closest('tr')!);
  fireEvent.click(row.getByRole('button', { name: 'more' }));
  fireEvent.click(await screen.findByRole('menuitem', { name: 'QR Code' }));
  const dialog = within(await screen.findByRole('dialog'));
  expect(await dialog.findByRole('button', { name: /download image/i })).toBeTruthy();
  fireEvent.click(dialog.getAllByRole('button', { name: 'Copy' })[0]);
  await waitFor(() => expect(copy).toHaveBeenCalledWith('olcrtc://test-link'));
});

test('exports stopped connection links through the normal text modal', async () => {
  running = false;
  const copy = vi.spyOn(ClipboardManager, 'copyText').mockResolvedValue(true);
  renderInboundsPage();
  const row = within((await screen.findByText('alice')).closest('tr')!);
  fireEvent.click(row.getByRole('button', { name: 'more' }));
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Export All URLs' }));
  const dialog = within(await screen.findByRole('dialog', { name: 'Export inbound links' }));
  expect(dialog.getByDisplayValue('olcrtc://test-link')).toBeTruthy();
  fireEvent.click(dialog.getByRole('button', { name: 'Copy' }));
  await waitFor(() => expect(copy).toHaveBeenCalledWith('olcrtc://test-link'));
});
