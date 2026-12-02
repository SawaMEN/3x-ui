import { fireEvent, screen } from '@testing-library/react';
import { FormProvider, useForm, useWatch } from 'react-hook-form';
import { describe, expect, it } from 'vitest';
import { createDefaultInboundSettings } from '@/lib/xray/inbound-defaults';
import { VetroffInboundSettingsSchema } from '@/schemas/protocols/inbound/external-vpn';
import { VetroffFields } from '@/pages/inbounds/form/protocols/vetroff';
import { VetroffOptionsSchema } from '@/schemas/protocols/inbound/vetroff';
import { chooseSelectOption, renderWithProviders } from './test-utils';

function VetroffTestForm() {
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
  it('requires local certificate paths only in manual TLS mode', () => {
    const defaults = VetroffInboundSettingsSchema.parse(createDefaultInboundSettings('vetroff'));
    expect(defaults.vetroff).toMatchObject({
      transport: 'h2-connect',
      http3: false,
      autoTLS: true,
    });
    const manual = { ...defaults, vetroff: { ...defaults.vetroff, autoTLS: false } };
    expect(VetroffInboundSettingsSchema.safeParse(manual).success).toBe(false);
    expect(
      VetroffInboundSettingsSchema.safeParse({
        ...manual,
        certificate: '/cert.pem',
        privateKey: '/key.pem',
      }).success,
    ).toBe(true);
  });
  it('configures HTTP/3 without resetting manual certificates or unrelated settings', () => {
    renderWithProviders(<VetroffTestForm />);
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
      autoTLS: false,
      maxConnections: 1234,
    });
  });
  it('shows certificate files only in manual mode and retains them while switching', () => {
    renderWithProviders(<VetroffTestForm />);
    const tlsId = screen.getByRole('combobox', { name: 'TLS certificate' }).id;
    expect(screen.getByPlaceholderText('/etc/ssl/vetroff/fullchain.pem')).toBeTruthy();
    chooseSelectOption(tlsId, 'Choose automatically');
    expect(screen.queryByPlaceholderText('/etc/ssl/vetroff/fullchain.pem')).toBeNull();
    expect(values().vetroff.autoTLS).toBe(true);
    chooseSelectOption(tlsId, 'Use certificate files');
    expect(values()).toMatchObject({ certificate: '/cert.pem', privateKey: '/key.pem' });
    expect(screen.getByPlaceholderText('/etc/ssl/vetroff/fullchain.pem')).toBeTruthy();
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
