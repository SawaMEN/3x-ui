import type { ReactNode } from 'react';
import { Form } from 'antd';
import { screen } from '@testing-library/react';
import { FormProvider, useForm } from 'react-hook-form';
import { describe, expect, it } from 'vitest';
import i18next from 'i18next';

import MtprotoFields from '@/pages/inbounds/form/protocols/mtproto';
import { renderWithProviders } from './test-utils';

function Harness({ children }: { children: ReactNode }) {
  const methods = useForm({ defaultValues: { settings: { routeThroughXray: true } } });
  return (
    <FormProvider {...methods}>
      <Form>{children}</Form>
    </FormProvider>
  );
}

describe('mtproto routing', () => {
  it('uses the general routing section instead of a separate outbound picker', () => {
    const { container } = renderWithProviders(
      <Harness>
        <MtprotoFields />
      </Harness>,
    );
    expect(container.querySelector('#mtprotoOutboundTag')).toBeNull();
    expect(screen.getByText(i18next.t('pages.inbounds.form.mtgRouteThroughXrayHint'))).toBeTruthy();
  });
});
