import { fireEvent, screen, waitFor } from '@testing-library/react';
import { expect, test, vi } from 'vitest';

import OlcRTCMigrationPreparation from '@/pages/inbounds/form/protocols/olcrtc/OlcRTCMigrationPreparation';
import { HttpUtil } from '@/utils';
import { renderWithProviders } from './test-utils';

test('preparation requires an explicit confirmation and reports a point-in-time copy', async () => {
  const post = vi.mocked(HttpUtil.post);
  post.mockClear();
  post.mockResolvedValue({
    success: true,
    obj: { engineVerified: true, configCompatible: false, clients: 1, locations: 2 },
  } as never);
  const refresh = vi.fn().mockResolvedValue(undefined);
  renderWithProviders(<OlcRTCMigrationPreparation disabled={false} refresh={refresh} />);
  expect(post).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('button', { name: 'Verify engine and prepare migration copy' }));
  expect(post).not.toHaveBeenCalled();
  fireEvent.click(await screen.findByRole('button', { name: 'OK' }));
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith('/panel/api/olcrtc/migration/prepare', undefined, {
      silent: true,
    }),
  );
  expect(
    await screen.findByText('Engine verified; copy prepared: 1 clients, 2 rooms.'),
  ).toBeTruthy();
  expect(refresh).toHaveBeenCalledOnce();
  expect(screen.getByText(/The live configuration may have changed/)).toBeTruthy();
});

test('preparation is disabled while unavailable', () => {
  const post = vi.mocked(HttpUtil.post);
  post.mockClear();
  renderWithProviders(
    <OlcRTCMigrationPreparation disabled refresh={vi.fn().mockResolvedValue(undefined)} />,
  );
  expect(
    screen.getByRole<HTMLButtonElement>('button', {
      name: 'Verify engine and prepare migration copy',
    }).disabled,
  ).toBe(true);
  expect(post).not.toHaveBeenCalled();
});
