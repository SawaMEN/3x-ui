import { fireEvent, render, screen, within } from '@testing-library/react';
import { expect, test, vi } from 'vitest';

import OlcRTCMigrationNotice from '@/pages/inbounds/form/protocols/olcrtc/OlcRTCMigrationNotice';
import type { OlcRTCStatus } from '@/api/olcrtc';

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, values?: { count?: number }) =>
      values?.count === undefined ? key : key + ': ' + values.count,
  }),
}));

const compatible: NonNullable<OlcRTCStatus['migrationCheck']> = {
  available: true,
  configCompatible: true,
  clients: 1,
  locations: 1,
  advanced: 0,
  limited: 0,
  inactive: 0,
  invalid: 0,
};

test('shows passed configuration checks and reports compatible runtime migration', () => {
  const refresh = vi.fn().mockResolvedValue(undefined);
  render(<OlcRTCMigrationNotice check={compatible} refresh={refresh} />);
  const notice = within(screen.getByRole('alert'));
  expect(notice.getAllByText('pages.inbounds.olcrtc.migrationCheckPassed')).toHaveLength(2);
  expect(notice.getByText('pages.inbounds.olcrtc.migrationCheckAvailable')).toBeTruthy();
  fireEvent.click(notice.getByRole('button', { name: 'refresh' }));
  expect(refresh).toHaveBeenCalledOnce();
});

test('distinguishes blocked checks and unavailable diagnostics', () => {
  const refresh = vi.fn().mockResolvedValue(undefined);
  const { rerender } = render(
    <OlcRTCMigrationNotice
      check={{ ...compatible, configCompatible: false, advanced: 2 }}
      refresh={refresh}
    />,
  );
  expect(screen.getAllByText('pages.inbounds.olcrtc.migrationCheckPassed')).toHaveLength(1);
  expect(screen.getByText('pages.inbounds.olcrtc.migrationCheckBlocked: 2')).toBeTruthy();
  rerender(
    <OlcRTCMigrationNotice
      check={{ ...compatible, available: false, configCompatible: false, reason: 'nativeMetadata' }}
      refresh={refresh}
    />,
  );
  expect(screen.queryByText('pages.inbounds.olcrtc.migrationCheckPassed')).toBeNull();
  expect(screen.getByText('pages.inbounds.olcrtc.migrationNativeMetadata')).toBeTruthy();
  expect(screen.getByText('pages.inbounds.olcrtc.migrationCheckPending')).toBeTruthy();
});

test('distinguishes copy freshness from configuration compatibility and activation checks', () => {
  const refresh = vi.fn().mockResolvedValue(undefined);
  const { rerender } = render(
    <OlcRTCMigrationNotice check={{ ...compatible, copyState: 'current' }} refresh={refresh} />,
  );
  expect(screen.getByText('pages.inbounds.olcrtc.migrationCopy_current')).toBeTruthy();
  expect(screen.getByText('pages.inbounds.olcrtc.migrationCheckAvailable')).toBeTruthy();
  expect(screen.getByText('pages.inbounds.olcrtc.migrationRuntimePending')).toBeTruthy();
  rerender(
    <OlcRTCMigrationNotice check={{ ...compatible, copyState: 'required' }} refresh={refresh} />,
  );
  expect(screen.getByText('pages.inbounds.olcrtc.migrationCopy_required')).toBeTruthy();
  expect(screen.getByText('pages.inbounds.olcrtc.migrationCheckAvailable')).toBeTruthy();
  rerender(
    <OlcRTCMigrationNotice check={{ ...compatible, copyState: 'unavailable' }} refresh={refresh} />,
  );
  expect(screen.getByText('pages.inbounds.olcrtc.migrationCopy_unavailable')).toBeTruthy();
  expect(screen.getByText('pages.inbounds.olcrtc.migrationCheckAvailable')).toBeTruthy();
  rerender(
    <OlcRTCMigrationNotice
      check={{ ...compatible, copyState: 'current', configCompatible: false, advanced: 1 }}
      refresh={refresh}
    />,
  );
  expect(screen.getByText('pages.inbounds.olcrtc.migrationCopy_current')).toBeTruthy();
  expect(screen.getByText('pages.inbounds.olcrtc.migrationCheckPending')).toBeTruthy();
});
