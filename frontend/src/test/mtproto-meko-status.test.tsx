import { describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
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

  it.each(['auto', 'zapret2-v2', 'zapret2-v3', 'zapret2-v3.1', 'zapret2-v6'])(
    'shows installation path before saving %s',
    async (profile) => {
      vi.mocked(HttpUtil.get).mockResolvedValue({ success: true, msg: '', obj: missing });
      vi.mocked(HttpUtil.post).mockClear();
      render(<Harness profile={profile} />);
      await screen.findByText(/Installation and update of components/);
      expect(screen.queryByRole('button', { name: 'Retry MEKO' })).toBeNull();
      expect(HttpUtil.post).not.toHaveBeenCalled();
    },
  );

  const classic = {
    ...missing,
    enabled: true,
    applied: true,
    ports: [34271],
    appliedPorts: [34271],
    verifiedPorts: [34271],
    backend: 'nftables',
    desiredProfiles: { 34271: 'meko-v3' },
    activeProfiles: { 34271: 'meko-v3' },
  };

  it('does not require Zapret2 for classic MEKO', async () => {
    vi.mocked(HttpUtil.get).mockResolvedValue({ success: true, msg: '', obj: classic });
    render(<Harness profile="meko-v3" />);
    await screen.findByText(/applied to TCP port 34271/);
    expect(screen.queryByText(/Installation and update of components/)).toBeNull();
  });

  it('reports the automatic fallback until a manually installed component is applied', async () => {
    const fallback = { ...classic, desiredProfiles: { 34271: 'auto' } };
    vi.mocked(HttpUtil.get).mockResolvedValue({ success: true, msg: '', obj: fallback });
    vi.mocked(HttpUtil.post).mockClear();
    render(<Harness profile="auto" />);
    await screen.findByText(/MEKO V3 fallback is currently active/);

    vi.mocked(HttpUtil.get).mockResolvedValue({
      success: true,
      msg: '',
      obj: {
        ...fallback,
        provision: { state: 'installed' },
        activeProfiles: { 34271: 'zapret2-v6' },
      },
    });
    act(() => window.dispatchEvent(new Event('zapret2:changed')));
    await screen.findByText(/Profile zapret2-v6 applied to TCP port 34271/);
    expect(screen.queryByText(/Installation and update of components/)).toBeNull();
    expect(HttpUtil.post).not.toHaveBeenCalled();
    expect(screen.getByRole('button', { name: 'Retry MEKO' })).toBeTruthy();
  });

  it('does not display successful activation when an explicit Zapret2 profile is missing', async () => {
    vi.mocked(HttpUtil.get).mockResolvedValue({
      success: true,
      msg: '',
      obj: {
        ...classic,
        healthy: false,
        verifiedPorts: [],
        desiredProfiles: { 34271: 'zapret2-v3' },
      },
    });
    render(<Harness profile="zapret2-v3" />);
    await screen.findByText(/Installation and update of components/);
    expect(screen.queryByText(/applied to TCP port 34271/)).toBeNull();
    expect(screen.queryByRole('button', { name: 'Retry MEKO' })).toBeNull();
  });

  it('allows a status refresh without installing the missing component', async () => {
    vi.mocked(HttpUtil.get).mockResolvedValue({ success: true, msg: '', obj: missing });
    vi.mocked(HttpUtil.post).mockClear();
    render(<Harness profile="zapret2-v2" />);
    await screen.findByText(/Installation and update of components/);
    fireEvent.click(screen.getByRole('button', { name: 'Check' }));
    expect(HttpUtil.post).not.toHaveBeenCalled();
  });
});
