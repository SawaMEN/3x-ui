import { useState } from 'react';
import { fireEvent, screen } from '@testing-library/react';
import { MemoryRouter, useLocation } from 'react-router';
import { describe, expect, it, vi } from 'vitest';

import { AllSetting } from '@/models/setting';
import SubscriptionGeneralTab from '@/pages/settings/SubscriptionGeneralTab';
import { chooseSelectOption, renderWithProviders } from './test-utils';

function ProfileSettingsHarness({ initial }: { initial?: unknown }) {
  const [allSetting, setAllSetting] = useState(() => new AllSetting(initial));

  return (
    <>
      <SubscriptionGeneralTab
        allSetting={allSetting}
        updateSetting={(patch) =>
          setAllSetting((current) => new AllSetting({ ...current, ...patch }))
        }
      />
      <output data-testid="profile-settings">
        {allSetting.subProfileMode}|{allSetting.subProfileUrl}
      </output>
    </>
  );
}

function LocationProbe() {
  const location = useLocation();
  return (
    <output data-testid="location">
      {location.pathname}
      {location.search}
      {location.hash}
    </output>
  );
}

describe('SubscriptionGeneralTab', () => {
  it('lets the operator select the ping scope independently of profile links and branding', () => {
    const updateSetting = vi.fn();
    const renderTab = (allSetting: AllSetting) => (
      <MemoryRouter>
        <SubscriptionGeneralTab allSetting={allSetting} updateSetting={updateSetting} />
      </MemoryRouter>
    );
    const page = renderWithProviders(renderTab(new AllSetting()));
    fireEvent.click(screen.getByRole('button', { name: 'Profile' }));
    expect(screen.getByText('Subscription server and nodes')).toBeTruthy();
    for (const [label, mode] of [
      ['Subscription server only', 'server'],
      ['Nodes only', 'nodes'],
      ['Disabled', 'off'],
    ]) {
      chooseSelectOption('sub-ping-mode', label);
      expect(updateSetting).toHaveBeenLastCalledWith({ subPingMode: mode });
    }
    page.rerender(renderTab(new AllSetting({ subPingMode: 'off' })));
    expect(screen.getByText(/sends no ping requests/)).toBeTruthy();
    chooseSelectOption('sub-ping-mode', 'Subscription server and nodes');
    expect(updateSetting).toHaveBeenLastCalledWith({ subPingMode: 'both' });
  });

  it('keeps the protocol toggles independent and previews each style without probing', () => {
    const updateSetting = vi.fn();
    renderWithProviders(
      <MemoryRouter initialEntries={['/?subscriptionTab=ping']}>
        <SubscriptionGeneralTab allSetting={new AllSetting()} updateSetting={updateSetting} />
      </MemoryRouter>,
    );
    for (const [name, key] of [
      ['AmneziaWG', 'subPingAmneziaEnable'],
      ['Telegram Proxy', 'subPingTelegramEnable'],
      ['Other configs', 'subPingConfigsEnable'],
    ]) {
      fireEvent.click(screen.getByRole('switch', { name }));
      expect(updateSetting).toHaveBeenLastCalledWith({ [key]: false });
    }
    for (const [label, style] of [
      ['Gauge', 'gauge'],
      ['Pulse', 'pulse'],
      ['Minimal', 'minimal'],
      ['Signal', 'signal'],
    ]) {
      const tile = screen.getByRole('button', { name: label });
      expect(tile.textContent).toContain('42 ms');
      fireEvent.click(tile);
      expect(updateSetting).toHaveBeenLastCalledWith({ subPingStyle: style });
    }
    chooseSelectOption('sub-ping-source', 'Panel only');
    expect(updateSetting).toHaveBeenLastCalledWith({ subPingSource: 'panel' });
    chooseSelectOption('sub-ping-method', 'Average of three requests');
    expect(updateSetting).toHaveBeenLastCalledWith({ subPingMethod: 'average' });
    chooseSelectOption('sub-ping-interval', 'On open and manually');
    expect(updateSetting).toHaveBeenLastCalledWith({ subPingInterval: 0 });
  });

  it('saves the subscription theme while custom branding is disabled and loads legacy WhiteMax as Luna', () => {
    const updateSetting = vi.fn();
    const page = renderWithProviders(
      <MemoryRouter>
        <SubscriptionGeneralTab
          allSetting={
            new AllSetting({ subAppearanceTheme: 'whitemax', subAppearanceEnable: false })
          }
          updateSetting={updateSetting}
        />
      </MemoryRouter>,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Profile' }));
    expect(screen.getByText('Luna')).toBeTruthy();
    chooseSelectOption('sub-appearance-theme', 'Light');
    expect(updateSetting).toHaveBeenCalledWith({ subAppearanceTheme: 'light' });
    chooseSelectOption('sub-appearance-theme', 'Underground');
    expect(updateSetting).toHaveBeenCalledWith({ subAppearanceTheme: 'underground' });
    page.unmount();
  });

  it('selects and reloads the saved subscription node ordering mode', () => {
    const updateSetting = vi.fn();
    const { unmount } = renderWithProviders(
      <MemoryRouter>
        <SubscriptionGeneralTab allSetting={new AllSetting()} updateSetting={updateSetting} />
      </MemoryRouter>,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Client information' }));
    expect(screen.getByText('Inbound order (default)')).toBeTruthy();
    chooseSelectOption('sub-host-sort-mode', 'Hosts order');
    expect(updateSetting).toHaveBeenCalledWith({ subHostSortMode: 'hosts-first' });
    unmount();
    renderWithProviders(
      <MemoryRouter>
        <SubscriptionGeneralTab
          allSetting={new AllSetting({ subHostSortMode: 'hosts-first' })}
          updateSetting={updateSetting}
        />
      </MemoryRouter>,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Client information' }));
    expect(screen.getByText('Hosts order')).toBeTruthy();
  });
  it('switches profile modes without losing the custom URL and warns only for the built-in page', () => {
    const storedUrl = 'https://example.com/profile/{{SUB_ID}}';
    const editedUrl = 'https://example.com/account/{{SUB_ID}}';
    const warning =
      'This page exposes subscription URLs and node configurations, including for Happ encrypted subscriptions.';

    renderWithProviders(
      <MemoryRouter initialEntries={['/settings#subscription']}>
        <ProfileSettingsHarness initial={{ subProfileMode: 'none', subProfileUrl: storedUrl }} />
      </MemoryRouter>,
    );

    fireEvent.click(screen.getByRole('button', { name: 'Profile' }));
    expect(screen.getByRole('combobox', { name: 'Profile page' })).toBeTruthy();
    expect(screen.getByTestId('profile-settings').textContent).toBe(`none|${storedUrl}`);
    expect(screen.queryByDisplayValue(storedUrl)).toBeNull();
    expect(screen.queryByText(warning)).toBeNull();

    chooseSelectOption('sub-profile-mode', 'Built-in subscription page');
    expect(screen.getByTestId('profile-settings').textContent).toBe(`builtin|${storedUrl}`);
    expect(screen.getByText(warning)).toBeTruthy();
    expect(screen.queryByDisplayValue(storedUrl)).toBeNull();

    chooseSelectOption('sub-profile-mode', 'Custom website');
    expect(screen.queryByText(warning)).toBeNull();
    fireEvent.change(screen.getByDisplayValue(storedUrl), { target: { value: editedUrl } });
    expect(screen.getByTestId('profile-settings').textContent).toBe(`custom|${editedUrl}`);

    chooseSelectOption('sub-profile-mode', 'No link');
    expect(screen.getByTestId('profile-settings').textContent).toBe(`none|${editedUrl}`);
    expect(screen.queryByDisplayValue(editedUrl)).toBeNull();
    expect(screen.queryByText(warning)).toBeNull();

    chooseSelectOption('sub-profile-mode', 'Custom website');
    expect(screen.getByTestId('profile-settings').textContent).toBe(`custom|${editedUrl}`);
    expect(screen.getByDisplayValue(editedUrl)).toBeTruthy();
  });

  it('opens a legacy custom profile URL with custom mode selected', () => {
    const storedUrl = 'https://example.com/profile/{{SUB_ID}}';

    renderWithProviders(
      <MemoryRouter initialEntries={['/settings#subscription']}>
        <ProfileSettingsHarness initial={{ subProfileUrl: storedUrl }} />
      </MemoryRouter>,
    );

    fireEvent.click(screen.getByRole('button', { name: 'Profile' }));
    expect(screen.getByRole('combobox', { name: 'Profile page' })).toBeTruthy();
    expect(screen.getByText('Custom website')).toBeTruthy();
    expect(screen.getByDisplayValue(storedUrl)).toBeTruthy();
    expect(screen.getByTestId('profile-settings').textContent).toBe(`custom|${storedUrl}`);
  });

  it('keeps the stored subscription port when the field is cleared', () => {
    const updateSetting = vi.fn();

    renderWithProviders(
      <MemoryRouter initialEntries={['/settings#subscription']}>
        <SubscriptionGeneralTab
          allSetting={new AllSetting({ subPort: 2096 })}
          updateSetting={updateSetting}
        />
      </MemoryRouter>,
    );

    fireEvent.click(screen.getByRole('button', { name: 'Local subscription server' }));
    const portInput = screen.getByDisplayValue('2096');
    fireEvent.change(portInput, { target: { value: '' } });
    fireEvent.blur(portInput);

    expect(updateSetting).not.toHaveBeenCalled();
    expect((portInput as HTMLInputElement).value).toBe('2096');
  });

  it('forwards typed subscription ports unchanged', () => {
    const updateSetting = vi.fn();

    renderWithProviders(
      <MemoryRouter initialEntries={['/settings#subscription']}>
        <SubscriptionGeneralTab
          allSetting={new AllSetting({ subPort: 2096 })}
          updateSetting={updateSetting}
        />
      </MemoryRouter>,
    );

    fireEvent.click(screen.getByRole('button', { name: 'Local subscription server' }));
    fireEvent.change(screen.getByDisplayValue('2096'), { target: { value: '8443' } });

    expect(updateSetting).toHaveBeenCalledWith({
      subPort: 8443,
      subURI: '',
      subJsonURI: '',
      subClashURI: '',
    });
  });

  it('repairs saved 2096 URLs after the listener port was changed earlier', () => {
    const updateSetting = vi.fn();
    renderWithProviders(
      <MemoryRouter initialEntries={['/settings#subscription']}>
        <SubscriptionGeneralTab
          allSetting={
            new AllSetting({
              subPort: 8443,
              subURI: 'https://sub.example.com:2096/sub/',
              subJsonURI: 'https://sub.example.com:2096/json/',
              subClashURI: 'https://proxy.example.com/clash/',
            })
          }
          updateSetting={updateSetting}
        />
      </MemoryRouter>,
    );

    fireEvent.click(screen.getByRole('button', { name: 'Local subscription server' }));
    fireEvent.click(screen.getByRole('button', { name: 'Replace 2096 with current port' }));
    expect(updateSetting).toHaveBeenCalledWith({
      subURI: 'https://sub.example.com:8443/sub/',
      subJsonURI: 'https://sub.example.com:8443/json/',
      subClashURI: 'https://proxy.example.com/clash/',
    });
  });

  it('moves subscription links with the listener while preserving reverse proxy ports', () => {
    const updateSetting = vi.fn();
    renderWithProviders(
      <MemoryRouter initialEntries={['/settings#subscription']}>
        <SubscriptionGeneralTab
          allSetting={
            new AllSetting({
              subPort: 2096,
              subURI: 'https://sub.example.com:2096/sub/',
              subJsonURI: 'https://sub.example.com:2096/json/',
              subClashURI: 'https://proxy.example.com:443/clash/',
            })
          }
          updateSetting={updateSetting}
        />
      </MemoryRouter>,
    );

    fireEvent.click(screen.getByRole('button', { name: 'Local subscription server' }));
    fireEvent.change(screen.getByDisplayValue('2096'), { target: { value: '8443' } });
    expect(updateSetting).toHaveBeenCalledWith({
      subPort: 8443,
      subURI: 'https://sub.example.com:8443/sub/',
      subJsonURI: 'https://sub.example.com:8443/json/',
      subClashURI: 'https://proxy.example.com:443/clash/',
    });
  });

  it('uses router navigation to open subscription format settings', () => {
    const allSetting = new AllSetting({ subClashEnable: true });

    renderWithProviders(
      <MemoryRouter initialEntries={['/settings#subscription']}>
        <SubscriptionGeneralTab allSetting={allSetting} updateSetting={vi.fn()} />
        <LocationProbe />
      </MemoryRouter>,
    );

    fireEvent.click(screen.getByRole('button', { name: 'Subscription formats' }));

    expect(screen.getByTestId('location').textContent).toBe(
      '/settings?subscriptionTab=formats#subscription',
    );
  });

  it('opens the old formats bookmark with the JSON and Clash controls in one section', () => {
    renderWithProviders(
      <MemoryRouter initialEntries={['/settings#subscription-formats']}>
        <ProfileSettingsHarness />
      </MemoryRouter>,
    );

    expect(
      screen.getByRole('button', { name: 'Subscription formats' }).getAttribute('aria-current'),
    ).toBe('page');
    const clash = screen.getAllByRole('switch', { name: 'Enable Clash / Mihomo' });
    expect(clash).toHaveLength(1);
    fireEvent.click(clash[0]);
    expect(
      screen.getByRole('switch', { name: 'Enable Clash / Mihomo' }).getAttribute('aria-checked'),
    ).toBe('true');
    expect(screen.queryByRole('textbox', { name: 'Public subscription address' })).toBeNull();
  });

  it.each([false, true])(
    'updates the Happ link gate from its own tab when stored as %s',
    (enabled) => {
      const updateSetting = vi.fn();

      renderWithProviders(
        <MemoryRouter initialEntries={['/settings#subscription']}>
          <SubscriptionGeneralTab
            allSetting={new AllSetting({ happLinkEnable: enabled })}
            updateSetting={updateSetting}
          />
        </MemoryRouter>,
      );

      fireEvent.click(screen.getByRole('button', { name: 'Apps' }));
      expect(
        screen.getByRole('tab', { name: /Routing & Rules/ }).getAttribute('aria-selected'),
      ).toBe('true');
      expect(screen.queryByRole('switch', { name: 'Encrypted subscription links' })).toBeNull();
      fireEvent.click(screen.getByRole('tab', { name: /Subscription Links/ }));
      const linkSwitch = screen.getByRole('switch', { name: 'Encrypted subscription links' });
      expect(linkSwitch.getAttribute('aria-checked')).toBe(String(enabled));
      expect(updateSetting).not.toHaveBeenCalled();
      fireEvent.click(linkSwitch);

      expect(updateSetting).toHaveBeenCalledExactlyOnceWith({ happLinkEnable: !enabled });
    },
  );

  it('opens the Happ link tab from the QR settings deep link without enabling generation', () => {
    const updateSetting = vi.fn();

    renderWithProviders(
      <MemoryRouter initialEntries={['/settings?subscriptionTab=happ&happTab=links#subscription']}>
        <SubscriptionGeneralTab
          allSetting={new AllSetting({ happLinkEnable: false })}
          updateSetting={updateSetting}
        />
        <LocationProbe />
      </MemoryRouter>,
    );

    expect(screen.getByRole('tab', { name: /Happ/ }).getAttribute('aria-selected')).toBe('true');
    expect(
      screen.getByRole('tab', { name: /Subscription Links/ }).getAttribute('aria-selected'),
    ).toBe('true');
    expect(
      screen
        .getByRole('switch', { name: 'Encrypted subscription links' })
        .getAttribute('aria-checked'),
    ).toBe('false');
    expect(screen.getByTestId('location').textContent).toBe(
      '/settings?subscriptionTab=happ&happTab=links#subscription',
    );
    expect(updateSetting).not.toHaveBeenCalled();
  });

  it.each(['', '&happTab=unknown'])(
    'keeps the routing default for a general Happ deep link %s',
    (query) => {
      const updateSetting = vi.fn();

      renderWithProviders(
        <MemoryRouter initialEntries={['/settings?subscriptionTab=happ' + query + '#subscription']}>
          <SubscriptionGeneralTab allSetting={new AllSetting()} updateSetting={updateSetting} />
        </MemoryRouter>,
      );

      expect(screen.getByRole('tab', { name: /Happ/ }).getAttribute('aria-selected')).toBe('true');
      expect(
        screen.getByRole('tab', { name: /Routing & Rules/ }).getAttribute('aria-selected'),
      ).toBe('true');
      expect(screen.queryByRole('switch', { name: 'Encrypted subscription links' })).toBeNull();
      expect(updateSetting).not.toHaveBeenCalled();
    },
  );
});
