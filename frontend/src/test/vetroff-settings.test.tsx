import { fireEvent, screen } from '@testing-library/react';
import { FormProvider, useForm, useWatch } from 'react-hook-form';
import { describe, expect, it } from 'vitest';
import { vetroffLinkInfo, vetroffLinkChange } from '@/lib/xray/vetroff-profile';
import { createDefaultInboundSettings } from '@/lib/xray/inbound-defaults';
import { VetroffInboundSettingsSchema } from '@/schemas/protocols/inbound/external-vpn';
import { VetroffFields } from '@/pages/inbounds/form/protocols/vetroff';
import { VetroffOptionsSchema } from '@/schemas/protocols/inbound/vetroff';
import { chooseSelectOption, renderWithProviders } from './test-utils';

function VetroffTestForm({ savedVAT = false }: { savedVAT?: boolean }) {
  const form = useForm({
    defaultValues: {
      settings: {
        hostname: 'vpn.example.com',
        certificate: '/cert.pem',
        privateKey: '/key.pem',
        vetroff: VetroffOptionsSchema.parse({
          autoTLS: false,
          transport: 'wss',
          tlsBackend: 'nss',
          http3: false,
          maxConnections: 1234,
          publicServer: 'https://proxy.example.net',
          ...(savedVAT && {
            transport: 'vat',
            http3: true,
            bond: true,
            bondHub: true,
            enableUDP: false,
          }),
        }),
        clients: [{ email: 'alice', password: 'retained-client-password' }],
      },
    },
  });
  const settings = useWatch({ control: form.control, name: 'settings' });
  return (
    <FormProvider {...form}>
      <VetroffFields />
      <output data-testid="vetroff-settings">{JSON.stringify(settings)}</output>
    </FormProvider>
  );
}
function values() {
  return JSON.parse(screen.getByTestId('vetroff-settings').textContent || '{}');
}
describe('Vetroff automatic settings', () => {
  it('accepts empty automatic paths or a complete explicit pair', () => {
    const defaults = VetroffInboundSettingsSchema.parse(createDefaultInboundSettings('vetroff'));
    expect(defaults.vetroff).toMatchObject({
      transport: 'h2-connect',
      browserProfile: 'auto',
      http3: false,
      autoTLS: true,
    });
    const manual = { ...defaults, vetroff: { ...defaults.vetroff, autoTLS: false } };
    expect(VetroffInboundSettingsSchema.safeParse(manual).success).toBe(true);
    expect(
      VetroffInboundSettingsSchema.safeParse({ ...defaults, certificate: '/cert.pem' }).success,
    ).toBe(false);
    expect(
      VetroffInboundSettingsSchema.safeParse({
        ...manual,
        certificate: '/cert.pem',
        privateKey: '/key.pem',
      }).success,
    ).toBe(true);
  });
  it('sets up VAT and restores the previous listener and Bond settings', () => {
    renderWithProviders(<VetroffTestForm />);
    const id = screen.getByRole('combobox', { name: 'Transport' }).id;
    const initial = values();
    chooseSelectOption(id, 'VAT · HTTP/3 ⇄ HTTP/2');
    expect(values()).toMatchObject({
      certificate: '/cert.pem',
      privateKey: '/key.pem',
      clients: [{ password: 'retained-client-password' }],
      vetroff: {
        transport: 'vat',
        tlsBackend: 'nss',
        http3: true,
        h3Listen: '',
        bond: true,
        bondHub: true,
        enableUDP: false,
        maxConnections: 1234,
      },
    });
    chooseSelectOption(id, 'WebSocket (TLS)');
    expect(values()).toEqual(initial);
  });
  it('leaves a saved single-node VAT profile without an invalid one-node Bond', () => {
    renderWithProviders(<VetroffTestForm savedVAT />);
    const id = screen.getByRole('combobox', { name: 'Transport' }).id;
    chooseSelectOption(id, 'WebSocket (TLS)');
    expect(values().vetroff).toMatchObject({
      transport: 'wss',
      bond: false,
      bondHub: false,
      enableUDP: false,
    });
  });
  it('configures HTTP/3 without resetting manual certificates or unrelated settings', () => {
    renderWithProviders(<VetroffTestForm />);
    expect(values().vetroff.browserProfile).toBe('none');
    const transportId = screen.getByRole('combobox', { name: 'Transport' }).id;
    chooseSelectOption(transportId, 'HTTP/3 CONNECT');
    expect(values()).toMatchObject({
      hostname: 'vpn.example.com',
      certificate: '/cert.pem',
      privateKey: '/key.pem',
      clients: [{ password: 'retained-client-password' }],
      vetroff: {
        transport: 'h3-connect',
        http3: true,
        tlsBackend: 'auto',
        autoTLS: false,
        maxConnections: 1234,
        publicServer: 'https://proxy.example.net',
      },
    });
    chooseSelectOption(transportId, 'XHTTP Stream Up');
    expect(values().vetroff).toMatchObject({
      transport: 'xhttp-stream-up',
      http3: false,
      autoTLS: false,
      maxConnections: 1234,
    });
  });
  it('selects a compatible profile when switching transports', () => {
    renderWithProviders(<VetroffTestForm />);
    const transport = screen.getByRole('combobox', { name: 'Transport' }).id;
    const profile = screen.getByRole('combobox', { name: 'Browser profile' }).id;
    chooseSelectOption(transport, 'HTTP/2 CONNECT (recommended)');
    chooseSelectOption(profile, 'Automatic settings');
    expect(screen.getByText(/v2 link and QR code include the Firefox 162.0.1/)).toBeTruthy();
    chooseSelectOption(profile, 'Firefox 158');
    expect(values().vetroff.browserProfile).toBe('firefox-158');
    chooseSelectOption(transport, 'HTTP/3 POST');
    expect(values().vetroff).toMatchObject({
      browserProfile: 'auto',
      http3: true,
      tlsBackend: 'auto',
    });
    expect(screen.getByText(/v1 link has no browser profile/)).toBeTruthy();
    chooseSelectOption(transport, 'XHTTP Stream Up');
    expect(values().vetroff).toMatchObject({ browserProfile: 'auto', http3: false });
    expect(screen.getByText(/v2 link and QR code include the Firefox 162.0.1/)).toBeTruthy();
  });
  it('always shows certificate paths and preserves manual edits without a mode selector', () => {
    renderWithProviders(<VetroffTestForm />);
    expect(screen.queryByRole('combobox', { name: 'TLS certificate' })).toBeNull();
    const certificate = screen.getByPlaceholderText('/etc/ssl/vetroff/fullchain.pem');
    const key = screen.getByPlaceholderText('/etc/ssl/vetroff/privkey.pem');
    expect(values()).toMatchObject({ certificate: '/cert.pem', privateKey: '/key.pem' });
    fireEvent.change(certificate, { target: { value: '/custom/fullchain.pem' } });
    fireEvent.change(key, { target: { value: '/custom/privkey.pem' } });
    expect(values()).toMatchObject({
      certificate: '/custom/fullchain.pem',
      privateKey: '/custom/privkey.pem',
      vetroff: { autoTLS: false },
    });
    fireEvent.change(certificate, { target: { value: '' } });
    fireEvent.change(key, { target: { value: '' } });
    expect(values().vetroff.autoTLS).toBe(true);
    expect(screen.getByPlaceholderText('/etc/ssl/vetroff/fullchain.pem')).toBeTruthy();
  });
  it('shows common controls and keeps an explicit pin visible in automatic mode', () => {
    renderWithProviders(<VetroffTestForm />);
    expect(screen.getByLabelText('UDP relay')).toBeTruthy();
    const autoPin = screen.getByLabelText('Pin certificate public key automatically');
    expect(screen.queryByPlaceholderText('sha256/...')).toBeNull();
    fireEvent.click(autoPin);
    const pin = screen.getByPlaceholderText('sha256/...');
    const explicitPin = 'sha256/AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=';
    fireEvent.change(pin, { target: { value: explicitPin } });
    fireEvent.click(autoPin);
    expect(screen.getByPlaceholderText('sha256/...')).toBeTruthy();
    expect(values().vetroff).toMatchObject({ autoPin: true, pin: explicitPin });
    fireEvent.change(screen.getByPlaceholderText('sha256/...'), { target: { value: '' } });
    expect(screen.queryByPlaceholderText('sha256/...')).toBeNull();
  });
  it('resets only server connection limits', () => {
    renderWithProviders(<VetroffTestForm />);
    fireEvent.click(screen.getByText('Server and transports'));
    fireEvent.click(screen.getByRole('button', { name: 'Reset' }));
    expect(values()).toMatchObject({
      hostname: 'vpn.example.com',
      certificate: '/cert.pem',
      privateKey: '/key.pem',
      clients: [{ password: 'retained-client-password' }],
      vetroff: {
        transport: 'wss',
        tlsBackend: 'nss',
        http3: false,
        autoTLS: false,
        publicServer: 'https://proxy.example.net',
        maxConnections: 512,
        maxTunnels: 256,
      },
    });
  });
  it('clears dependent settings when adaptive padding is disabled', () => {
    renderWithProviders(<VetroffTestForm />);
    fireEvent.click(screen.getByText('Connection profile'));
    const adaptive = screen.getByLabelText('Adaptive padding');
    fireEvent.click(adaptive);
    fireEvent.click(screen.getByLabelText('Adaptive record fragmentation'));
    fireEvent.change(screen.getByPlaceholderText('2ms'), { target: { value: '3ms' } });
    expect(values().vetroff).toMatchObject({
      adaptivePadding: true,
      adaptiveFragmentation: true,
      timingJitter: '3ms',
    });
    fireEvent.click(adaptive);
    expect(values().vetroff).toMatchObject({
      adaptivePadding: false,
      adaptiveFragmentation: false,
      timingJitter: '',
    });
  });
});

describe('Vetroff outbound link settings', () => {
  function makeLink(fields: Record<string, unknown>) {
    return (
      'vetroff://' +
      btoa(JSON.stringify({ username: 'alice', password: 'private-value', ...fields }))
        .replaceAll('+', '-')
        .replaceAll('/', '_')
        .replace(/=+$/, '')
    );
  }
  it('keeps VAT transport selection automatic and disables UDP relay', () => {
    const link = makeLink({ v: 1, transport: 'vat', bond: true });
    expect(vetroffLinkInfo(link)).toMatchObject({
      transport: 'vat',
      bond: true,
      allowQUIC: false,
      allowBrowser: false,
    });
    expect(vetroffLinkChange(link)).toMatchObject({
      enableUDP: false,
      udpStream: false,
      h3Fallback: '',
      quicHandshakeTimeout: '',
    });
    expect(vetroffLinkInfo(makeLink({ v: 1, transport: 'vat' }))).toBeNull();
  });
  it('reads only display fields and clears incompatible overrides', () => {
    const link = makeLink({
      v: 2,
      security: 'tls',
      browser_profile: 'firefox-162.0.1',
      transport: 'xhttp-stream-up',
    });
    expect(vetroffLinkInfo(link)).toEqual({
      version: 2,
      transport: 'xhttp-stream-up',
      browser: 'Firefox 162.0.1',
      reality: false,
      allowBrowser: false,
      allowQUIC: false,
      bond: false,
    });
    expect(vetroffLinkChange(link)).toEqual({
      link,
      browserProfile: '',
      h3Fallback: '',
      quicHandshakeTimeout: '',
    });
    const h3 = makeLink({ v: 1, transport: 'h3-connect', tls: 'go' });
    expect(vetroffLinkChange(h3)).toEqual({ link: h3, browserProfile: '' });
    const bond = makeLink({ v: 1, bond: true });
    expect(vetroffLinkChange(bond)).toMatchObject({ enableUDP: false, udpStream: false });
  });
  it('preserves local settings while the link is incomplete or unsupported', () => {
    for (const link of [
      'vetroff://...',
      makeLink({ v: 1, security: 'tls' }),
      makeLink({ v: 2, security: 'unknown' }),
      makeLink({ v: 5 }),
    ]) {
      expect(vetroffLinkInfo(link)).toBeNull();
      expect(vetroffLinkChange(link)).toEqual({ link });
    }
  });
});
