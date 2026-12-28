import { fireEvent, screen, waitFor } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

import VkCallAuthorization from '@/pages/inbounds/form/protocols/vk-call-authorization';
import { HttpUtil, Msg } from '@/utils';
import { renderWithProviders } from './test-utils';

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it('opens VK ID and applies the invitation returned to the waiting panel', async () => {
  const popup = { opener: window, close: vi.fn(), location: { replace: vi.fn() } };
  vi.spyOn(window, 'open').mockReturnValue(popup as unknown as Window);
  const authorizeURL = 'https://id.vk.ru/authorize';
  vi.mocked(HttpUtil.post).mockResolvedValue(
    new Msg(true, '', { url: authorizeURL, state: 'test-state' }),
  );
  const channel = { onmessage: (_event: MessageEvent) => {}, close: vi.fn() };
  const openChannel = vi.fn(function () {
    return channel;
  });
  vi.stubGlobal('BroadcastChannel', openChannel);
  const onInvite = vi.fn();

  renderWithProviders(<VkCallAuthorization onInvite={onInvite} />);
  fireEvent.click(screen.getByRole('button', { name: 'Sign in with VK ID and create a call' }));
  await waitFor(() => expect(popup.location.replace).toHaveBeenCalledWith(authorizeURL));
  expect(popup.opener).toBeNull();
  expect(openChannel).toHaveBeenCalledWith('xui-vk-calls-test-state');

  const invite = 'https://vk.com/call/join/test-invitation';
  channel.onmessage(new MessageEvent('message', { data: { invite } }));
  expect(onInvite).toHaveBeenCalledWith(invite);
  expect(channel.close).toHaveBeenCalled();
});
