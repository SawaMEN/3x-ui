import { describe, expect, it, vi } from 'vitest';
import { render, screen } from '@testing-library/react';
import { FormProvider, useForm } from 'react-hook-form';
import MtprotoMekoStatus from '@/pages/inbounds/form/protocols/MtprotoMekoStatus';
import { HttpUtil } from '@/utils';

function Harness({ profile }: { profile: string }) {
  const methods = useForm({ defaultValues: { port: 34271, settings: { mekoProfile: profile } } });
  return (
    <FormProvider {...methods}>
      <MtprotoMekoStatus />
    </FormProvider>
  );
}

describe('MEKO manual Zapret2 installation', () => {
  const missing = {
    enabled: false,
    applied: false,
    healthy: true,
    ports: [],
    appliedPorts: [],
    verifiedPorts: [],
    provision: { state: 'missing' },
  };

  it.each(['auto', 'zapret2-v2', 'zapret2-v3'])('shows installation path before saving %s', async (profile) => {
    vi.mocked(HttpUtil.get).mockResolvedValue({ success: true, msg: '', obj: missing });
    render(<Harness profile={profile} />);
    await screen.findByText(/Installation and update of components/);
    expect(screen.queryByRole('button', { name: 'Retry MEKO' })).toBeNull();
    expect(HttpUtil.post).not.toHaveBeenCalled();
  });

  it('does not require Zapret2 for classic MEKO', async () => {
    vi.mocked(HttpUtil.get).mockResolvedValue({
      success: true, msg: '',
      obj: { ...missing, enabled: true, applied: true, ports: [34271],
        appliedPorts: [34271], verifiedPorts: [34271], backend: 'nftables',
        desiredProfiles: { 34271: 'meko-v3' }, activeProfiles: { 34271: 'meko-v3' } },
    });
    render(<Harness profile="meko-v3" />);
    await screen.findByText(/applied to TCP port 34271/);
    expect(screen.queryByText(/Installation and update of components/)).toBeNull();
  });
});
