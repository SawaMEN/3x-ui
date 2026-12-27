import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryRouter, RouterProvider } from 'react-router';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import SingBoxPage from '@/pages/singbox/SingBoxPage';
import { HttpUtil, Msg } from '@/utils';

vi.mock('@/layouts/AppSidebar', () => ({ default: () => null }));
vi.mock('@/hooks/useTheme', () => ({
  useTheme: () => ({ antdThemeConfig: {}, isDark: false, isUltra: false }),
}));
vi.mock('@/components/form/JsonEditor', () => ({
  default: ({ value, onChange }: { value: string; onChange: (value: string) => void }) => (
    <textarea
      aria-label="JSON editor"
      value={value}
      onChange={(event) => onChange(event.target.value)}
    />
  ),
}));
vi.setConfig({ testTimeout: 15000 });
const configPath = '/panel/api/setting/singbox/config';
const config = {
  outbounds: [
    { type: 'direct', tag: 'direct' },
    { type: 'socks', tag: 'first', server: 'one.example', server_port: 1080 },
    { type: 'http', tag: 'second', server: 'two.example', server_port: 8080 },
    { type: 'selector', tag: 'existing', outbounds: ['first', 'second'] },
  ],
  endpoints: [
    { type: 'wireguard', tag: 'wg' },
    { type: 'openvpn-server', tag: 'vpn-in' },
  ],
  route: { final: 'direct', rules: [{ outbound: 'first', port: [443] }] },
  services: [{ type: 'managed' }],
  dns: { servers: [{ type: 'local', tag: 'local' }], final: 'local' },
};

function mount(initial: string, upstream = false) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const router = createMemoryRouter(
    [
      ...['/singbox', '/routing', '/outbound'].map((path) => ({
        path,
        element: <SingBoxPage upstream={upstream} />,
      })),
      { path: '/settings', element: <div>Panel settings</div> },
    ],
    { initialEntries: [initial] },
  );
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return async (path: string) =>
    act(async () => {
      await router.navigate(path);
    });
}
const save = () => fireEvent.click(screen.getByText('Save').closest('button')!);
function payload() {
  const calls = vi.mocked(HttpUtil.post).mock.calls.filter(([url]) => url === configPath);
  expect(calls).toHaveLength(1);
  const fields = calls[0][1] as { config: string; removeTag?: string; replacement?: string };
  return { ...fields, config: JSON.parse(fields.config) };
}
beforeEach(() => {
  vi.mocked(HttpUtil.get)
    .mockClear()
    .mockImplementation(
      async (path) =>
        new Msg(
          true,
          '',
          path === configPath
            ? {
                config: structuredClone(config),
                subscriptionTags: ['sub-a'],
                running: true,
                version: '1.14',
              }
            : { installed: false },
        ),
    );
  vi.mocked(HttpUtil.post)
    .mockClear()
    .mockResolvedValue(new Msg(true, '', {}));
});

describe('native core workspace', () => {
  it('retains the draft across sidebar paths and asks before leaving', async () => {
    const go = mount('/outbound');
    fireEvent.click(await screen.findByRole('button', { name: 'Выбрать по умолчанию second' }));
    await go('/routing');
    await screen.findByRole('tab', { name: 'Базовые правила' });
    await go('/singbox#dns');
    fireEvent.click(await screen.findByLabelText('Кэш DNS'));
    expect(vi.mocked(HttpUtil.get).mock.calls.filter(([url]) => url === configPath)).toHaveLength(
      1,
    );
    expect(HttpUtil.post).not.toHaveBeenCalled();
    await go('/settings');
    const dialog = await screen.findByRole('dialog');
    fireEvent.click(within(dialog).getByText('Продолжить настройку'));
    save();
    await waitFor(() =>
      expect(payload().config).toMatchObject({
        route: { final: 'second' },
        dns: { disable_cache: true },
      }),
    );
    expect(payload().config.services).toBeUndefined();
    await waitFor(() => expect(screen.queryByText('Есть несохранённые изменения')).toBeNull());
    await go('/settings');
    expect(await screen.findByText('Panel settings')).toBeTruthy();
  });
  it('builds a latency group from remote connections and subscriptions without a nested group or direct', async () => {
    mount('/singbox#balancer');
    fireEvent.click(await screen.findByRole('button', { name: 'По задержке' }));
    const modal = await screen.findByRole('dialog');
    fireEvent.click(await within(modal).findByRole('button', { name: 'Добавить группу' }));
    await screen.findByText('urltest');
    expect(HttpUtil.post).not.toHaveBeenCalled();
    save();
    await waitFor(() =>
      expect(payload().config.outbounds.at(-1)).toMatchObject({
        type: 'urltest',
        outbounds: ['first', 'second', 'wg', 'sub-a'],
        interval: '3m',
        tolerance: 50,
      }),
    );
  });
  it('omits the VetrOFF load distribution shortcut for upstream sing-box', async () => {
    mount('/singbox#balancer', true);
    await screen.findByRole('button', { name: 'Ручной выбор' });
    expect(screen.queryByRole('button', { name: 'Распределение нагрузки' })).toBeNull();
  });
  it('does not publish the last valid revision over malformed text and can recover', async () => {
    const go = mount('/singbox#advanced');
    const editor = await screen.findByLabelText('JSON editor');
    const value = { route: { final: 'second' }, outbounds: config.outbounds };
    fireEvent.change(editor, { target: { value: JSON.stringify(value) } });
    fireEvent.change(editor, { target: { value: '{"broken"' } });
    await screen.findByText('Исправьте JSON перед сохранением');
    save();
    expect(HttpUtil.post).not.toHaveBeenCalled();
    await go('/outbound');
    fireEvent.click(within(await screen.findByRole('dialog')).getByText('Продолжить настройку'));
    expect((editor as HTMLTextAreaElement).value).toBe('{"broken"');
    fireEvent.click(screen.getByText('Вернуть корректный текст'));
    save();
    expect(payload().config).toEqual(value);
  });
  it('keeps unsaved changes after a failed validation and accepts a retry', async () => {
    vi.mocked(HttpUtil.post).mockResolvedValueOnce(new Msg(false, 'Invalid config', null));
    mount('/outbound');
    fireEvent.click(await screen.findByRole('button', { name: 'Выбрать по умолчанию second' }));
    save();
    await screen.findByText('Invalid config');
    expect(screen.getByText('Есть несохранённые изменения')).toBeTruthy();
    save();
    await waitFor(() => expect(screen.queryByText('Есть несохранённые изменения')).toBeNull());
    expect(HttpUtil.post).toHaveBeenCalledTimes(2);
  });
  it('sends a removal and all rewired rules together, only on explicit save', async () => {
    mount('/outbound');
    fireEvent.click(await screen.findByRole('button', { name: 'Удалить first' }));
    const dialog = await screen.findByRole('dialog');
    const select = within(dialog).getByLabelText('Замена удаляемого подключения');
    fireEvent.mouseDown(select.closest('.ant-select')!.querySelector('.ant-select-content')!);
    fireEvent.click((await screen.findAllByText('second')).at(-1)!);
    fireEvent.click(within(dialog).getByText('Удалить из черновика'));
    await screen.findByText(/Будет удалено/);
    expect(HttpUtil.post).not.toHaveBeenCalled();
    save();
    const sent = payload();
    expect(sent).toMatchObject({ removeTag: 'first', replacement: 'second' });
    expect(sent.config.route.rules[0].outbound).toBe('second');
    expect(sent.config.outbounds.at(-1).outbounds).toEqual(['second']);
  });
  it('checks only eligible saved connections and displays zero delay', async () => {
    vi.mocked(HttpUtil.post).mockResolvedValue(new Msg(true, '', { delay: 0 }));
    mount('/outbound');
    fireEvent.click(await screen.findByText('Проверить все'));
    await waitFor(() => expect(screen.getAllByText('0 мс')).toHaveLength(3));
    expect(
      vi.mocked(HttpUtil.post).mock.calls.map(([, fields]) => (fields as { tag: string }).tag),
    ).toEqual(['first', 'second', 'wg']);
    fireEvent.click(screen.getByRole('button', { name: 'Выбрать по умолчанию second' }));
    await waitFor(() => expect(screen.queryAllByText('0 мс')).toHaveLength(0));
  });
  it('cancels HTTP requests when stopping the batch', async () => {
    vi.mocked(HttpUtil.post).mockImplementation(() => new Promise(() => {}));
    mount('/outbound');
    fireEvent.click(await screen.findByText('Проверить все'));
    fireEvent.click(await screen.findByText(/Остановить ·/));
    expect(
      vi.mocked(HttpUtil.post).mock.calls.map(([, , options]) => options?.signal?.aborted),
    ).toEqual([true, true, true]);
    expect(screen.getByText('Проверить все')).toBeTruthy();
  });
});
