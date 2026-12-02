import { fireEvent, screen, waitFor } from '@testing-library/react';
import { renderWithProviders as render } from './test-utils';
import { HttpUtil, Msg } from '@/utils';
import { describe, expect, it, vi } from 'vitest';
import SingBoxOutboundModal from '@/pages/singbox/SingBoxOutboundModal';
import { importNativeConnections } from '@/pages/singbox/native-import';
vi.mock('@/components/form/JsonEditor', () => ({
  default: ({ value, onChange }: { value: string; onChange: (v: string) => void }) => (
    <textarea aria-label="JSON editor" value={value} onChange={(e) => onChange(e.target.value)} />
  ),
}));
vi.mock('@/pages/singbox/native-import', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/pages/singbox/native-import')>()),
  importNativeConnections: vi.fn(),
}));
describe('native outbound modal', () => {
  it.each([false, true])(
    'offers OpenFlux only after component installation: %s',
    async (installed) => {
      vi.mocked(HttpUtil.get).mockResolvedValue(new Msg(true, '', { installed }));
      render(
        <SingBoxOutboundModal
          open
          value={null}
          existingTags={[]}
          onCancel={() => {}}
          onSave={() => {}}
        />,
      );
      await waitFor(() => expect(HttpUtil.get).toHaveBeenCalled());
      const input = screen.getByLabelText('Протокол');
      fireEvent.mouseDown(
        input.closest('.ant-select')?.querySelector('.ant-select-selector') ?? input,
      );
      fireEvent.change(input, { target: { value: 'openflux' } });
      await waitFor(() =>
        expect(
          document.querySelectorAll('.ant-select-item-option[title="openflux"]').length > 0,
        ).toBe(installed),
      );
    },
  );
  it('creates Cloudflare WARP through the protocol picker with a unique tag', async () => {
    const onSave = vi.fn();
    render(
      <SingBoxOutboundModal
        open
        value={null}
        existingTags={['proxy', 'warp-masque']}
        onCancel={() => {}}
        onSave={onSave}
      />,
    );
    const protocolInput = screen.getByLabelText('Протокол');
    const picker =
      protocolInput.closest('.ant-select')?.querySelector('.ant-select-selector') ?? protocolInput;
    fireEvent.mouseDown(picker);
    fireEvent.change(protocolInput, { target: { value: 'WARP' } });
    fireEvent.click(await screen.findByText('Cloudflare WARP (MASQUE)'));
    expect(screen.getByText('Cloudflare WARP через MASQUE')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Создать недостающие учётные данные' })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Добавить подключение' }));
    expect(onSave).toHaveBeenCalledWith(
      {
        type: 'warp',
        tag: 'warp-masque-2',
        mode: 'masque',
        profile: { recreate: false },
        masque: { enabled: true, vhttp: 'auto', use_ipv6: false },
      },
      [],
    );
  });
  it('keeps the original tag and cached WARP options when editing', () => {
    const onSave = vi.fn();
    const warp = {
      type: 'masque',
      tag: 'my-warp',
      use_http2: true,
      use_ipv6: false,
      profile: { recreate: false, detour: 'registration-proxy' },
      reconnect_delay: '5s',
    };
    render(
      <SingBoxOutboundModal
        open
        value={warp}
        existingTags={['my-warp', 'registration-proxy']}
        onCancel={() => {}}
        onSave={onSave}
      />,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Сохранить изменения' }));
    expect(onSave).toHaveBeenCalledWith(
      {
        type: 'warp',
        tag: 'my-warp',
        mode: 'masque',
        profile: warp.profile,
        masque: { enabled: true, vhttp: 'h2', use_ipv6: false, reconnect_delay: '5s' },
      },
      [],
    );
  });
  it('opens the subscription form for a pasted URL without sending it to the URI decoder', () => {
    const onSubscriptionURL = vi.fn();
    vi.mocked(importNativeConnections).mockClear();
    render(
      <SingBoxOutboundModal
        open
        value={null}
        existingTags={[]}
        onCancel={() => {}}
        onSave={() => {}}
        onSubscriptionURL={onSubscriptionURL}
      />,
    );
    fireEvent.click(screen.getByText('JSON и импорт ссылок'));
    fireEvent.change(screen.getByLabelText('Ссылка подключения'), {
      target: { value: 'https://provider.test/sub/token' },
    });
    fireEvent.click(screen.getByRole('button', { name: /Импортировать/ }));
    expect(onSubscriptionURL).toHaveBeenCalledWith('https://provider.test/sub/token');
    expect(importNativeConnections).not.toHaveBeenCalled();
  });
  it('imports a link inside JSON and saves the same native data with a unique tag', async () => {
    const onSave = vi.fn();
    vi.mocked(importNativeConnections).mockResolvedValue([
      {
        type: 'anytls',
        tag: 'proxy',
        server: 'host.test',
        server_port: 443,
        password: 'secret',
        tls: { enabled: true },
        idle_session_timeout: '30s',
      },
    ]);
    render(
      <SingBoxOutboundModal
        open
        value={null}
        existingTags={['proxy']}
        onCancel={() => {}}
        onSave={onSave}
      />,
    );
    fireEvent.click(screen.getByText('JSON и импорт ссылок'));
    fireEvent.change(screen.getByLabelText('Ссылка подключения'), {
      target: { value: 'anytls://secret@host.test' },
    });
    fireEvent.click(screen.getByRole('button', { name: /Импортировать/ }));
    await waitFor(() =>
      expect(
        screen.getByLabelText('JSON editor').getAttribute('value') ||
          (screen.getByLabelText('JSON editor') as HTMLTextAreaElement).value,
      ).toContain('idle_session_timeout'),
    );
    expect(screen.getByDisplayValue('host.test')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Добавить подключение' }));
    expect(onSave).toHaveBeenCalledWith(
      expect.objectContaining({ type: 'anytls', tag: 'proxy-2', idle_session_timeout: '30s' }),
      [],
    );
  });
  it('does not save the last valid draft while JSON has a syntax error', async () => {
    const onSave = vi.fn();
    render(
      <SingBoxOutboundModal
        open
        value={{ type: 'direct', tag: 'direct' }}
        existingTags={['direct']}
        onCancel={() => {}}
        onSave={onSave}
      />,
    );
    fireEvent.click(screen.getByText('JSON и импорт ссылок'));
    fireEvent.change(screen.getByLabelText('JSON editor'), { target: { value: '{"type":' } });
    const save = screen.getByRole('button', { name: 'Сохранить изменения' }) as HTMLButtonElement;
    expect(save.disabled).toBe(true);
    fireEvent.click(save);
    expect(onSave).not.toHaveBeenCalled();
    fireEvent.change(screen.getByLabelText('JSON editor'), {
      target: { value: '{"type":"direct","tag":"direct","tcp_fast_open":true}' },
    });
    fireEvent.click(save);
    expect(onSave).toHaveBeenCalledWith({ type: 'direct', tag: 'direct', tcp_fast_open: true }, []);
  });
});
