import { fireEvent, screen } from '@testing-library/react';
import { FormProvider, useForm, useWatch } from 'react-hook-form';
import { describe, expect, it } from 'vitest';
import { vetroffLinkInfo, vetroffLinkChange } from '@/lib/xray/vetroff-profile';
import { createDefaultInboundSettings } from '@/lib/xray/inbound-defaults';
import { VetroffInboundSettingsSchema } from '@/schemas/protocols/inbound/external-vpn';
import VetroffOutboundEditor from '@/pages/xray/outbounds/VetroffOutboundEditor';
import { VetroffFields } from '@/pages/inbounds/form/protocols/vetroff';
import { VetroffOptionsSchema } from '@/schemas/protocols/inbound/vetroff';
import { chooseSelectOption, makeTestQueryClient, renderWithProviders } from './test-utils';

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
            tlsBackend: 'auto',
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
  it('validates sender rates, backend and transport before saving', () => {
    const valid = (overrides: Record<string, unknown>) =>
      VetroffOptionsSchema.safeParse({ http3: true, quicCongestion: 'brutal', ...overrides })
        .success;
    for (const brutalMbps of [0, -1, 10001, 1.2, '10', null])
      expect(valid({ brutalMbps })).toBe(false);
    for (const brutalMbps of [1, 20, 10000]) expect(valid({ brutalMbps })).toBe(true);
    expect(valid({ quicCongestion: 'cubic-search' })).toBe(false);
    expect(valid({ quicCongestion: 'cubic-search', security: 'reality' })).toBe(true);
    expect(valid({ quicCongestion: 'prague', security: 'reality' })).toBe(false);
    expect(valid({ quicCongestion: 'bbr', http3: false })).toBe(false);
    expect(valid({ quicCongestion: 'brutal-fixed', brutalMbps: 20 })).toBe(true);
    expect(valid({ quicCongestion: 'brutal:20' })).toBe(false);
    expect(valid({ tcpCongestion: 'brutal', quicCongestion: 'auto' })).toBe(false);
  });
  it('keeps TCP independent of H3 and removes stale targets when HTTP/3 is disabled', () => {
    renderWithProviders(<VetroffTestForm />);
    const id = (name: string) => screen.getByRole('combobox', { name }).id;
    chooseSelectOption(id('TCP profile'), 'Reno');
    chooseSelectOption(id('Transport'), 'HTTP/3 CONNECT');
    chooseSelectOption(id('QUIC profile'), 'Brutal');
    expect(screen.getByText('Enter a whole number from 1 to 10,000 Mbps.')).toBeTruthy();
    fireEvent.change(screen.getByRole('spinbutton', { name: 'Brutal target, Mbps' }), {
      target: { value: '27' },
    });
    expect(values().vetroff).toMatchObject({
      tcpCongestion: 'reno',
      quicCongestion: 'brutal',
      brutalMbps: 27,
    });
    chooseSelectOption(id('Transport'), 'WebSocket (TLS)');
    expect(values().vetroff).toMatchObject({
      tcpCongestion: 'reno',
      quicCongestion: 'auto',
      brutalMbps: 0,
    });
  });
  it('limits automatic domain selection to the current node and preserves typed names', () => {
    const queryClient = makeTestQueryClient();
    queryClient.setDefaultOptions({ queries: { staleTime: Infinity } });
    queryClient.setQueryData(
      ['settings', 'managed-sni'],
      [
        { name: '*.test', source: 'panel', certFile: '/wild', keyFile: '/key' },
        { name: 'expired.test', source: 'panel', certFile: '/old', keyFile: '/key', expiresAt: 1 },
        { name: 'local.test', source: 'panel', certFile: '/cert', keyFile: '/key' },
        { name: 'remote.test', source: 'remote', nodeId: 5, expiresAt: Date.now() / 1000 + 3600 },
      ],
    );
    function NodeForm() {
      const form = useForm({
        defaultValues: {
          nodeId: 0,
          settings: { hostname: '', vetroff: VetroffOptionsSchema.parse({}) },
        },
      });
      return (
        <FormProvider {...form}>
          <button onClick={() => form.setValue('nodeId', 5)}>Remote</button>
          <button onClick={() => form.setValue('nodeId', 0)}>Local</button>
          <VetroffFields />
        </FormProvider>
      );
    }
    renderWithProviders(<NodeForm />, { queryClient });
    expect(screen.getByDisplayValue('local.test')).toBeTruthy();
    fireEvent.click(screen.getByText('Remote'));
    fireEvent.change(screen.getByDisplayValue('remote.test'), { target: { value: 'my.test' } });
    fireEvent.click(screen.getByText('Local'));
    expect(screen.getByDisplayValue('my.test')).toBeTruthy();
  });
  it('keeps file drafts private to their node and clears stale managed paths on SNI edits', () => {
    const queryClient = makeTestQueryClient();
    queryClient.setDefaultOptions({ queries: { staleTime: Infinity } });
    queryClient.setQueryData(
      ['settings', 'managed-sni'],
      [{ name: 'other.test', source: 'remote', nodeId: 8, expiresAt: Date.now() / 1000 + 3600 }],
    );
    function ManagedForm() {
      const form = useForm({
        defaultValues: {
          nodeId: 3,
          settings: {
            hostname: 'saved.test',
            certificate: '/saved/cert',
            privateKey: '/saved/key',
            vetroff: VetroffOptionsSchema.parse({ autoTLS: true }),
          },
        },
      });
      const settings = useWatch({ control: form.control, name: 'settings' });
      return (
        <FormProvider {...form}>
          <button onClick={() => form.setValue('nodeId', 8)}>Switch node</button>
          <VetroffFields />
          <output data-testid="vetroff-settings">{JSON.stringify(settings)}</output>
        </FormProvider>
      );
    }
    renderWithProviders(<ManagedForm />, { queryClient });
    fireEvent.click(screen.getByText('Switch node'));
    expect(values()).toMatchObject({
      hostname: 'other.test',
      certificate: '',
      privateKey: '',
      vetroff: { autoTLS: true },
    });
    fireEvent.change(screen.getByDisplayValue('other.test'), { target: { value: 'chosen.test' } });
    expect(values()).toMatchObject({ hostname: 'chosen.test', certificate: '', privateKey: '' });
    fireEvent.click(screen.getByRole('radio', { name: 'Manual files' }));
    expect(values()).toMatchObject({
      certificate: '',
      privateKey: '',
      vetroff: { autoTLS: false },
    });
  });
  it('restores edited manual paths when switching back from the node source', () => {
    renderWithProviders(<VetroffTestForm />);
    expect(screen.getByRole('button', { name: 'Find SNI' })).toBeTruthy();
    fireEvent.click(screen.getByRole('radio', { name: 'From node' }));
    expect(values()).toMatchObject({ certificate: '', privateKey: '', vetroff: { autoTLS: true } });
    fireEvent.click(screen.getByRole('radio', { name: 'Manual files' }));
    expect(values()).toMatchObject({
      certificate: '/cert.pem',
      privateKey: '/key.pem',
      vetroff: { autoTLS: false },
    });
  });
  it('separates REALITY SNI from TLS files and switches incompatible WebSocket to H2', () => {
    renderWithProviders(<VetroffTestForm />);
    fireEvent.click(screen.getByRole('radio', { name: 'REALITY' }));
    expect(values()).toMatchObject({
      certificate: '',
      privateKey: '',
      vetroff: {
        security: 'reality',
        autoTLS: false,
        autoPin: false,
        transport: 'h2-connect',
        pin: '',
      },
    });
    expect(screen.queryByRole('radio', { name: 'From node' })).toBeNull();
    expect(screen.queryByPlaceholderText('/etc/ssl/vetroff/fullchain.pem')).toBeNull();
    expect(screen.getByRole('button', { name: 'Find SNI' })).toBeTruthy();
    fireEvent.change(screen.getByLabelText('Server name (SNI)'), {
      target: { value: 'separate.test' },
    });
    expect(screen.getByText('vetroff:// · v2')).toBeTruthy();
    fireEvent.click(screen.getByRole('radio', { name: 'TLS' }));
    expect(values()).toMatchObject({
      hostname: 'vpn.example.com',
      certificate: '/cert.pem',
      privateKey: '/key.pem',
      vetroff: { security: 'tls', autoTLS: false, transport: 'wss' },
    });
    fireEvent.click(screen.getByRole('radio', { name: 'REALITY' }));
    expect(values().hostname).toBe('separate.test');
  });
  it('keeps VAT for REALITY and never downgrades a profile without Firefox to v1', () => {
    renderWithProviders(<VetroffTestForm savedVAT />);
    fireEvent.click(screen.getByRole('radio', { name: 'REALITY' }));
    expect(values().vetroff).toMatchObject({
      transport: 'vat',
      http3: true,
      bond: true,
      bondHub: true,
    });
    const id = screen.getByRole('combobox', { name: 'Browser profile' }).id;
    chooseSelectOption(id, 'No browser profile');
    expect(screen.getByText('vetroff:// · v2')).toBeTruthy();
    fireEvent.click(screen.getByRole('radio', { name: 'TLS' }));
    expect(values().vetroff).toMatchObject({
      transport: 'vat',
      http3: true,
      bond: true,
      bondHub: true,
    });
  });
  it('requires a valid name but no TLS paths for REALITY and rejects conflicting options', () => {
    const valid = {
      hostname: 'any.example',
      vetroff: { security: 'reality', autoTLS: false, autoPin: false },
    };
    expect(VetroffInboundSettingsSchema.safeParse(valid).success).toBe(true);
    for (const hostname of [
      '',
      '1.2.3.4',
      'bad..test',
      '*.test',
      'https://other.test',
      'domain.test:443',
    ]) {
      expect(VetroffInboundSettingsSchema.safeParse({ ...valid, hostname }).success).toBe(false);
    }
    for (const fields of [
      { tlsBackend: 'go' },
      { transport: 'vat' },
      { transport: 'wss' },
      { discover: true },
      { webRoot: '/var/www' },
      { egressProxy: 'socks5://user:pass@127.0.0.1:1080' },
    ]) {
      expect(VetroffOptionsSchema.safeParse({ ...valid.vetroff, ...fields }).success).toBe(false);
    }
  });
  it('accepts empty automatic paths or a complete explicit pair', () => {
    const defaults = VetroffInboundSettingsSchema.parse(createDefaultInboundSettings('vetroff'));
    expect(defaults.vetroff).toMatchObject({
      transport: 'h2-connect',
      browserProfile: 'auto',
      http3: false,
      autoTLS: true,
    });
    const manual = { ...defaults, vetroff: { ...defaults.vetroff, autoTLS: false } };
    expect(VetroffInboundSettingsSchema.safeParse(manual).success).toBe(false);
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
        tlsBackend: 'auto',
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
    expect(values().vetroff.browserProfile).toBe('auto');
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
  it('reserves HTTP/2 only for a shared HTTP/3 listener and honors explicit opt-out', () => {
    renderWithProviders(<VetroffTestForm />);
    const transport = screen.getByRole('combobox', { name: 'Transport' }).id;
    chooseSelectOption(transport, 'HTTP/3 CONNECT');
    const fallback = screen.getByRole('combobox', { name: 'HTTP/3 fallback' }).id;
    expect(screen.getByText('HTTP/3 → HTTP/2')).toBeTruthy();
    chooseSelectOption(fallback, 'Off');
    expect(values().vetroff.h3Fallback).toBe('none');
    expect(screen.queryByText('HTTP/3 → HTTP/2')).toBeNull();
    chooseSelectOption(fallback, 'HTTP/2');
    fireEvent.click(screen.getByText('Server and transports'));
    const listen = screen.getByLabelText('HTTP/3 IP:port (empty = inbound address)');
    fireEvent.change(listen, { target: { value: '0.0.0.0:8444' } });
    expect(values().vetroff.h3Fallback).toBe('');
    expect(screen.queryByText('HTTP/3 → HTTP/2')).toBeNull();
    fireEvent.change(listen, { target: { value: '' } });
    expect(screen.getByText('HTTP/3 → HTTP/2')).toBeTruthy();
    chooseSelectOption(transport, 'WebSocket (TLS)');
    expect(screen.queryByRole('combobox', { name: 'HTTP/3 fallback' })).toBeNull();
    expect(values().vetroff.http3).toBe(false);
  });
  it('keeps Firefox selectable across HTTP/3 and VAT until switching to WebSocket', () => {
    renderWithProviders(<VetroffTestForm />);
    const transport = screen.getByRole('combobox', { name: 'Transport' }).id;
    chooseSelectOption(transport, 'HTTP/2 CONNECT (recommended)');
    fireEvent.click(screen.getByText('Connection profile'));
    const profile = screen.getByRole('combobox', { name: 'Browser profile' }).id;
    expect(screen.getByText('Firefox 162.0.1')).toBeTruthy();
    chooseSelectOption(profile, 'Firefox 158');
    expect(values().vetroff.browserProfile).toBe('firefox-158');
    chooseSelectOption(transport, 'HTTP/3 POST');
    expect(values().vetroff).toMatchObject({
      browserProfile: 'firefox-158',
      http3: true,
      tlsBackend: 'auto',
    });
    const selectBrowser = (name: string) =>
      chooseSelectOption(screen.getByRole('combobox', { name: 'Browser profile' }).id, name);
    selectBrowser('Firefox 162.0.1');
    chooseSelectOption(transport, 'VAT · HTTP/3 ⇄ HTTP/2');
    expect(values().vetroff).toMatchObject({ browserProfile: 'firefox-162', bond: true });
    selectBrowser('Firefox 158');
    chooseSelectOption(transport, 'HTTP/3 CONNECT');
    expect(values().vetroff).toMatchObject({ browserProfile: 'firefox-158', bond: false });
    selectBrowser('Firefox 162.0.1');
    chooseSelectOption(transport, 'XHTTP Stream Up');
    expect(values().vetroff).toMatchObject({ browserProfile: 'firefox-162', http3: false });
    chooseSelectOption(transport, 'WebSocket (TLS)');
    expect(values().vetroff.browserProfile).toBe('auto');
    expect(screen.queryByRole('combobox', { name: 'Browser profile' })).toBeNull();
  });
  it('lets a saved VAT inbound opt in to Firefox or stay on v1', () => {
    renderWithProviders(<VetroffTestForm savedVAT />);
    fireEvent.click(screen.getByText('Connection profile'));
    const profile = screen.getByRole('combobox', { name: 'Browser profile' }).id;
    expect(screen.queryByText('Firefox 162.0.1')).toBeNull();
    chooseSelectOption(profile, 'Firefox 158');
    expect(values().vetroff.browserProfile).toBe('firefox-158');
    chooseSelectOption(profile, 'No browser profile');
    expect(values().vetroff.browserProfile).toBe('none');
  });
  it('opens the TLS section for explicit paths and preserves manual edits', () => {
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
    expect(values().vetroff.autoTLS).toBe(false);
    fireEvent.click(screen.getByRole('radio', { name: 'From node' }));
    expect(values().vetroff.autoTLS).toBe(true);
    expect(screen.queryByPlaceholderText('/etc/ssl/vetroff/fullchain.pem')).toBeNull();
  });
  it('shows common controls and keeps an explicit pin visible in automatic mode', () => {
    renderWithProviders(<VetroffTestForm />);
    expect(screen.getByLabelText('UDP relay')).toBeTruthy();
    fireEvent.click(screen.getByText('Certificate pinning (SPKI)'));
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
  it('selects discovery and keeps combined padding and UDP on Bond', () => {
    renderWithProviders(<VetroffTestForm />);
    fireEvent.click(screen.getByText('Connection profile'));
    fireEvent.click(screen.getByLabelText('Adaptive padding'));
    fireEvent.click(screen.getByLabelText('Initial-record padding'));
    fireEvent.click(screen.getByText('Multi-server and Bond'));
    const role = screen.getByRole('combobox', { name: 'Server mode' });
    chooseSelectOption(role.id, 'Bond · discover nodes');
    expect(values().vetroff).toMatchObject({
      bond: true,
      bondHub: true,
      discover: true,
      padding: true,
      adaptivePadding: true,
      enableUDP: true,
    });
    chooseSelectOption(role.id, 'Single server or failover');
    expect(values().vetroff).toMatchObject({ bond: false, bondHub: false, discover: false });
  });
  it('checks duplicate origins and invalid modes before submit', () => {
    for (const bad of [
      { fallbackServers: ['https://a.example', 'https://A.example:443/'] },
      { publicServer: 'bad' },
      { pin: 'bad' },
      { bond: true, bondHub: true },
      { bond: true, discover: true, bondHub: false },
    ])
      expect(VetroffOptionsSchema.safeParse(bad).success).toBe(false);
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
      btoa(
        JSON.stringify({
          username: 'alice',
          password: 'private-value',
          servers: ['https://vpn.test'],
          ...fields,
        }),
      )
        .replaceAll('+', '-')
        .replaceAll('/', '_')
        .replace(/=+$/, '')
    );
  }
  it('offers only applicable sender controls for outbound HTTP/3 and submits the target separately', () => {
    const link = makeLink({ v: 1, transport: 'h3-post', tls: 'go', h3_fallback: 'none' });
    const patches: Record<string, unknown>[] = [];
    renderWithProviders(
      <VetroffOutboundEditor
        settings={{ link, quicCongestion: 'brutal-fixed', brutalMbps: 5 }}
        update={(values) => patches.push(values)}
      />,
    );
    expect(screen.queryByRole('combobox', { name: 'TCP profile' })).toBeNull();
    fireEvent.change(screen.getByRole('spinbutton', { name: 'Brutal target, Mbps' }), {
      target: { value: '12' },
    });
    expect(patches.at(-1)).toEqual({ brutalMbps: 12 });
    chooseSelectOption(
      screen.getByRole('combobox', { name: 'QUIC profile' }).id,
      'BBR · Conservative',
    );
    expect(patches.at(-1)).toEqual({ quicCongestion: 'bbr-conservative', brutalMbps: 0 });
  });
  it('shows a private outbound summary and flags incomplete or duplicate endpoints', () => {
    const link = makeLink({ v: 1, transport: 'vat', bond: true });
    const view = renderWithProviders(
      <VetroffOutboundEditor settings={{ link }} update={() => {}} />,
    );
    expect(screen.getByLabelText('Connection link').getAttribute('type')).toBe('password');
    expect(screen.getByText(/Servers · 1 .*VAT/)).toBeTruthy();
    expect(view.container.textContent).not.toContain('private-value');
    expect(view.container.textContent).not.toContain('alice');
    expect(view.container.textContent).not.toContain(link);
    for (const bad of [
      { servers: [] },
      { servers: ['https://A.test', 'https://a.test:443/'] },
      { servers: ['https://user@a.test'] },
      { password: '' },
      { bond: true },
      { discover: true },
    ])
      expect(vetroffLinkInfo(makeLink({ v: 1, ...bad }))).toBeNull();
  });
  it('requires explicit Bond UDP permission for VAT', () => {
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
    const udp = makeLink({ v: 1, transport: 'vat', bond: true, bond_udp: true });
    expect(vetroffLinkChange(udp)).toMatchObject({
      enableUDP: true,
      udpStream: true,
      h3Fallback: '',
      quicHandshakeTimeout: '',
    });
    expect(vetroffLinkInfo(makeLink({ v: 1, transport: 'vat' }))).toBeNull();
  });
  it('reads Firefox QUIC links without enabling Go-only overrides', () => {
    const profile = { v: 2, security: 'tls', browser_profile: 'firefox-158', tls: 'auto' };
    for (const transport of ['h3-connect', 'h3-post', 'vat']) {
      const fields = { ...profile, transport, bond: transport === 'vat' };
      expect(vetroffLinkInfo(makeLink(fields))).toMatchObject({
        transport,
        browser: 'Firefox 158',
        allowQUIC: false,
        allowBrowser: false,
      });
      expect(vetroffLinkInfo(makeLink({ ...fields, tls: 'go' }))).toBeNull();
      expect(vetroffLinkInfo(makeLink({ ...fields, v: 1 }))).toBeNull();
    }
    expect(vetroffLinkInfo(makeLink({ ...profile, transport: 'wss' }))).toBeNull();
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
      bondUDP: false,
      servers: 1,
      fallback: undefined,
    });
    expect(vetroffLinkChange(link)).toEqual({
      link,
      browserProfile: '',
      h3Fallback: '',
      quicHandshakeTimeout: '',
    });
    const h3 = makeLink({ v: 1, transport: 'h3-connect', tls: 'go' });
    expect(vetroffLinkChange(h3)).toEqual({ link: h3, browserProfile: '' });
    const bond = makeLink({ v: 1, bond: true, discover: true });
    expect(vetroffLinkChange(bond)).toMatchObject({ enableUDP: false, udpStream: false });
  });
  it('imports Bond UDP and respects link-level recovery settings', () => {
    const link = makeLink({
      v: 1,
      transport: 'h3-connect',
      tls: 'go',
      bond: true,
      discover: true,
      bond_udp: true,
      h3_fallback: 'h2',
    });
    expect(vetroffLinkInfo(link)).toMatchObject({ bondUDP: true, fallback: 'h2' });
    expect(vetroffLinkChange(link)).toMatchObject({
      enableUDP: true,
      udpStream: true,
      h3Fallback: '',
    });
    for (const fields of [
      { bond_udp: true },
      { transport: 'vat', bond: true, bond_udp: 'true' },
      { transport: 'vat', bond: true, h3_fallback: 'none' },
      { transport: 'h2-connect', h3_fallback: 'h2' },
    ]) {
      expect(vetroffLinkInfo(makeLink({ v: 1, ...fields }))).toBeNull();
    }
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
