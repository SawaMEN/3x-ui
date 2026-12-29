import { fireEvent, render, screen, within } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';

import SubAppsTab from '@/pages/sub/SubAppsTab';
import { partitionProfiles } from '@/pages/sub/subscriptionProfiles';
import SubLinksTab from '@/pages/sub/SubLinksTab';
import { ClipboardManager } from '@/utils';
import { renderWithProviders } from './test-utils';

const subUrl = 'https://sub.example.com:8443/sub/abc';

describe('subscription tabs', () => {
  it('keeps multiline profiles, independent transports and matching node latencies', () => {
    const a = 'vless://first@one.example:443#North';
    const b = 'vless://second@two.example:443#North';
    const c = 'vetroff://encoded';
    const d = 'wg://key';
    const route = { hops: ['first', 'last'] };
    const result = partitionProfiles(
      [
        'tg://proxy?server=a',
        a + '\r\n' + b,
        a,
        'vpn://compressed',
        'https://t.me/proxy?server=a',
        c,
        d,
        'awg://key',
        'custom://opaque',
      ],
      [7, 23, 45, 50, 29, 90],
      [null, route, { hops: ['wrong-repeat'] }],
    );
    expect([...result.clientRoutes]).toEqual([
      [a, route],
      [b, route],
    ]);
    expect(result.configLinks).toEqual([a, b, c, d, 'custom://opaque']);
    expect([...result.amneziaWGConfigs.keys()]).toEqual(['vpn://compressed', 'awg://key']);
    expect([...result.nodeMs]).toEqual([
      ['tg://proxy?server=a', 7],
      [a, 23],
      [b, 23],
      ['vpn://compressed', 50],
      ['https://t.me/proxy?server=a', 29],
      [c, 90],
    ]);
  });
  it('shows each AWG profile once in the second tab and gives its QR the native config', async () => {
    const config =
      '[Interface]\nPrivateKey = test\nAddress = 10.1.1.9/32\n# AWG North\n[Peer]\nPublicKey = test\nEndpoint = example.com:443\n';
    const awgLink = `vpn://${Buffer.from(config).toString('base64url')}`;
    const telegram = 'tg://proxy?server=telegram.example&port=443&secret=ee1234';
    const web = 'tg://webproxy?server=telegram-web.example&secret=ee1234';
    vi.stubGlobal('__SUB_PAGE_DATA__', {
      subUrl,
      enabled: true,
      links: ['vless://test@vpn.example:443#Core', awgLink, awgLink, telegram, web],
      clientFiles: [{ name: 'MASQUE West', format: 'sing-box', config: '{"endpoints":[]}' }],
      nodeMs: [41],
    });
    const canvas = vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
    const copy = vi.spyOn(ClipboardManager, 'copyText').mockResolvedValue(true);

    try {
      const [{ default: SubPage }] = await Promise.all([
        import('@/pages/sub/SubPage'),
        import('@/pages/sub/SubAmneziaWGTab'),
        import('@/pages/sub/SubConfigsTab'),
      ]);
      renderWithProviders(<SubPage />);
      const tab = screen.getByRole('tab', { name: 'AmneziaWG' });
      expect(screen.getAllByRole('tab')[1]).toBe(tab);
      fireEvent.click(screen.getByRole('tab', { name: 'Apps' }));
      fireEvent.click(await screen.findByRole('button', { name: /^Configs · Amnezia/ }));
      const profile = await screen.findByText('AWG North');
      expect(screen.getAllByText('AWG North')).toHaveLength(1);
      expect(profile.closest('[aria-expanded]')?.getAttribute('aria-expanded')).toBe('false');
      fireEvent.click(profile);
      expect(profile.closest('[aria-expanded]')?.getAttribute('aria-expanded')).toBe('true');
      const panel = screen.getByRole('tabpanel', { name: 'AmneziaWG' });
      fireEvent.click(within(panel).getByRole('button', { name: 'Copy Amnezia VPN key' }));
      await vi.waitFor(() => expect(copy).toHaveBeenCalledWith(expect.stringMatching(/^vpn:\/\//)));
      expect(copy).not.toHaveBeenCalledWith(awgLink);
      expect(within(panel).getAllByRole('button', { name: 'QR' })).toHaveLength(1);
      fireEvent.click(within(panel).getByRole('button', { name: 'QR' }));
      const dialog = await screen.findByRole('dialog');
      expect(dialog.querySelector('canvas')?.width).toBe(360);
      const text = within(dialog).getByRole<HTMLTextAreaElement>('textbox', { name: 'Configs' });
      expect(text.value).toBe(config);
      fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }));
      fireEvent.click(screen.getByRole('tab', { name: /^Configs/ }));
      const core = await screen.findByRole('tabpanel', { name: /^Configs/ });
      expect(await within(core).findByText('Core', { selector: '.sub-row-title' })).toBeTruthy();
      expect(within(core).queryByText('AWG North')).toBeNull();
      expect(within(core).getAllByRole('button', { name: /^QR$/ })).toHaveLength(1);
      expect(within(core).getByText('MASQUE West')).toBeTruthy();
      expect(within(core).getByText('41 ms')).toBeTruthy();
      fireEvent.click(within(core).getByRole('button', { name: 'Copy all links' }));
      expect(copy).toHaveBeenLastCalledWith('vless://test@vpn.example:443#Core');
      fireEvent.click(screen.getByRole('tab', { name: /Telegram Proxy/ }));
      const telegramTab = screen.getByRole('tabpanel', { name: /Telegram Proxy/ });
      expect(
        await within(telegramTab).findAllByRole('button', { name: 'Open in Telegram' }),
      ).toHaveLength(2);
    } finally {
      canvas.mockRestore();
      copy.mockRestore();
      vi.unstubAllGlobals();
    }
  }, 15_000);

  it('shows the same address in the link, copy action and QR modal', async () => {
    const onCopy = vi.fn();
    const { container } = render(
      <SubLinksTab subUrl={subUrl} subJsonUrl="" subClashUrl="" onCopy={onCopy} />,
    );

    const qrCard = screen.getByRole('region', { name: 'Scan with your phone' });
    expect(container.firstElementChild?.firstElementChild).toBe(qrCard);
    expect(qrCard.querySelector('.sub-qr-code svg')).not.toBeNull();
    expect(
      screen.getAllByRole('link').filter((link) => link.getAttribute('href') === subUrl),
    ).toHaveLength(1);
    expect(within(qrCard).getByRole('button', { name: /^QR$/ })).toBeTruthy();
    fireEvent.click(within(qrCard).getByRole('button', { name: /^copy url$/i }));
    expect(onCopy).toHaveBeenCalledWith(subUrl);

    fireEvent.click(within(qrCard).getByRole('radio', { name: 'All profiles' }));
    const allProfilesUrl = `${subUrl}?format=all`;
    expect(within(qrCard).getByRole('link').getAttribute('href')).toBe(allProfilesUrl);
    fireEvent.click(within(qrCard).getByRole('button', { name: /^copy url$/i }));
    expect(onCopy).toHaveBeenLastCalledWith(allProfilesUrl);
    fireEvent.click(within(qrCard).getByRole('button', { name: /^QR$/ }));
    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByRole<HTMLTextAreaElement>('textbox').value).toBe(allProfilesUrl);
    fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }));

    fireEvent.click(within(qrCard).getByRole('radio', { name: 'Compatible profiles' }));
    expect(within(qrCard).getByRole('link').getAttribute('href')).toBe(subUrl);
  });

  it('starts on the detected platform and updates download links when switched', () => {
    const onOpenAmneziaWG = vi.fn();
    render(
      <SubAppsTab
        subUrl={subUrl}
        profileName="Profile"
        initialPlatform="macos"
        onOpenAmneziaWG={onOpenAmneziaWG}
      />,
    );

    expect(screen.getAllByRole('radio')).toHaveLength(5);
    expect(screen.getByRole('radio', { name: 'macOS', checked: true })).toBeTruthy();
    expect(screen.getByRole('link', { name: 'App Store · Hiddify' }).getAttribute('href')).toMatch(
      /id6596777532\?platform=mac$/,
    );
    expect(screen.getByRole('link', { name: '.dmg · Happ' }).getAttribute('href')).toMatch(
      /Happ\.macOS\.universal\.dmg$/,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Configs · AmneziaWG' }));
    expect(onOpenAmneziaWG).toHaveBeenCalledOnce();

    fireEvent.click(screen.getByRole('radio', { name: 'Windows' }));
    expect(screen.getByRole('radio', { name: 'Windows', checked: true })).toBeTruthy();
    expect(
      screen.getByRole('link', { name: 'Microsoft Store · Hiddify' }).getAttribute('href'),
    ).toBe('https://apps.microsoft.com/detail/9ndgwm32bnxk');
    expect(screen.getByRole('link', { name: '.exe · Hiddify' }).getAttribute('href')).toMatch(
      /Hiddify-Windows-Setup-x64\.exe$/,
    );
    expect(screen.getByRole('link', { name: 'Add · Hiddify' }).getAttribute('href')).toBe(
      `hiddify://import/?url=${encodeURIComponent(subUrl)}#Profile`,
    );
  });

  it('shows the collapsed region guide only on Apple platforms and changes its steps with the platform', () => {
    render(<SubAppsTab subUrl={subUrl} profileName="Profile" initialPlatform="ios" />);

    const guide = screen.getByText('App unavailable in the App Store?').closest('details');
    if (!guide) throw new Error('Apple region details are missing');
    expect(guide.open).toBe(false);
    fireEvent.click(within(guide).getByText('App unavailable in the App Store?'));
    expect(guide.open).toBe(true);
    expect(within(guide).getByText('Open Settings and tap your name.')).toBeTruthy();
    expect(
      within(guide).getByRole('link', { name: 'Apple Support instructions' }).getAttribute('href'),
    ).toBe('https://support.apple.com/en-us/118283');

    fireEvent.click(screen.getByRole('radio', { name: 'macOS' }));
    expect(within(guide).getByText('Open the Apple Music or Apple TV app.')).toBeTruthy();

    fireEvent.click(screen.getByRole('radio', { name: 'Android' }));
    expect(screen.queryByText('App unavailable in the App Store?')).toBeNull();
    expect(screen.getByRole('link', { name: 'Google Play · Hiddify' })).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Google Play · Happ' })).toBeTruthy();
    expect(
      screen.getByRole('link', { name: 'Google Play · Amnezia VPN' }).getAttribute('href'),
    ).toBe('https://play.google.com/store/apps/details?id=org.amnezia.vpn');
    expect(screen.queryByRole('button', { name: 'Configs · Amnezia VPN' })).toBeNull();
  });
});
