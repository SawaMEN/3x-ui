import { fireEvent, render, screen } from '@testing-library/react';
import { beforeEach, expect, it, vi } from 'vitest';
import WarpSites from '@/pages/singbox/WarpSites';
import { pauseWarpSites, putWarpSites, readWarpSites } from '@/pages/singbox/warp-sites';
import { HttpUtil } from '@/utils';

const config = putWarpSites({}, readWarpSites({}).form);
const props = { config, onChange: vi.fn(), reserved: [], dirty: false, running: true };
const button = { name: 'Проверить HTTPS' };

beforeEach(() => vi.clearAllMocks());

it('only checks an active saved endpoint, on demand, and reports site failures separately', async () => {
  vi.mocked(HttpUtil.post)
    .mockResolvedValueOnce({ success: true, msg: '', obj: { delay: 18 } })
    .mockResolvedValueOnce({ success: false, msg: 'Ошибка TLS', obj: null })
    .mockResolvedValueOnce({ success: true, msg: '', obj: { delay: 32 } })
    .mockResolvedValueOnce({ success: true, msg: '', obj: { delay: 45 } });
  const { rerender } = render(<WarpSites {...props} />);
  expect(HttpUtil.post).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('button', button));
  expect(await screen.findByText('Выход WARP · 18 мс')).toBeTruthy();
  expect(screen.getByText('Gemini · Ошибка')).toBeTruthy();
  expect(screen.getByText('Ошибка TLS')).toBeTruthy();
  expect(screen.getByText('Gemini API · 32 мс')).toBeTruthy();
  expect(screen.getByText('AI Studio · 45 мс')).toBeTruthy();
  expect(vi.mocked(HttpUtil.post).mock.calls.map((call) => call[1])).toEqual([
    { tag: 'warp-sites', timeout: 10000 },
    { tag: 'warp-sites', timeout: 10000, url: 'https://gemini.google.com/generate_204' },
    {
      tag: 'warp-sites',
      timeout: 10000,
      url: 'https://generativelanguage.googleapis.com/generate_204',
    },
    { tag: 'warp-sites', timeout: 10000, url: 'https://aistudio.google.com/generate_204' },
  ]);
  rerender(<WarpSites {...props} dirty />);
  expect(screen.queryByRole('button', button)).toBeNull();
  expect(screen.queryByText('Выход WARP · 18 мс')).toBeNull();
  rerender(<WarpSites {...props} running={false} />);
  expect(screen.queryByRole('button', button)).toBeNull();
  rerender(<WarpSites {...props} config={pauseWarpSites(config)} />);
  expect(screen.queryByRole('button', button)).toBeNull();
});

it('does not contact Gemini for a custom-only rule', async () => {
  const custom = putWarpSites(config, {
    ...readWarpSites(config).form,
    gemini: false,
    domains: 'sample.net',
  });
  vi.mocked(HttpUtil.post).mockResolvedValueOnce({ success: true, msg: '', obj: { delay: 11 } });
  render(<WarpSites {...props} config={custom} />);
  fireEvent.click(screen.getByRole('button', button));
  expect(await screen.findByText('Выход WARP · 11 мс')).toBeTruthy();
  expect(HttpUtil.post).toHaveBeenCalledTimes(1);
});

it('offers a fix for old rules lacking domain detection without silently changing the draft', () => {
  const old = putWarpSites(config, { ...readWarpSites(config).form, sniff: false });
  render(<WarpSites {...props} config={old} />);
  expect(props.onChange).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('button', { name: 'Включить' }));
  expect(props.onChange).toHaveBeenCalledWith(config);
});
