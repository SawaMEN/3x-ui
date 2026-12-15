import { Alert, Button, Flex, Tag, Typography } from 'antd';
import { useTranslation } from 'react-i18next';

import type { OlcRTCStatus } from '@/api/olcrtc';

export default function OlcRTCMigrationNotice({
  check,
  refresh,
}: {
  check: NonNullable<OlcRTCStatus['migrationCheck']>;
  refresh: () => Promise<unknown>;
}) {
  const { t } = useTranslation();
  const unavailableMessage = {
    sourceUnavailable: 'pages.inbounds.olcrtc.migrationSourceUnavailable',
    legacyLayout: 'pages.inbounds.olcrtc.migrationLegacyLayout',
    nativeMetadata: 'pages.inbounds.olcrtc.migrationNativeMetadata',
    invalidConfiguration: 'pages.inbounds.olcrtc.migrationInvalidConfiguration',
  } as const;

  const checks = [
    { label: 'pages.inbounds.olcrtc.migrationCheckRooms', count: check.advanced },
    { label: 'pages.inbounds.olcrtc.migrationCheckEntries', count: check.invalid },
  ] as const;

  return (
    <Alert
      type={check.available && check.configCompatible ? 'info' : 'warning'}
      showIcon
      title={t('pages.inbounds.olcrtc.migrationCheck')}
      description={
        <Flex vertical gap={4}>
          <Typography.Text>
            {check.available
              ? t('pages.inbounds.olcrtc.migrationSummary', {
                  clients: check.clients,
                  rooms: check.locations,
                  advanced: check.advanced,
                  limited: check.limited,
                  inactive: check.inactive,
                  invalid: check.invalid,
                })
              : t(
                  (check.reason && unavailableMessage[check.reason]) ||
                    'pages.inbounds.olcrtc.migrationUnavailable',
                )}
          </Typography.Text>
          {check.available &&
            check.limited > 0 &&
            check.speed !== undefined &&
            check.traffic !== undefined &&
            check.expiry !== undefined && (
              <Typography.Text>
                {t('pages.inbounds.olcrtc.migrationQuotaBreakdown', {
                  speed: check.speed,
                  traffic: check.traffic,
                  expiry: check.expiry,
                })}
              </Typography.Text>
            )}
          {check.available && (
            <Flex vertical gap={4}>
              {checks.map(({ label, count }) => (
                <Flex key={label} justify="space-between" align="center" gap={8} wrap>
                  <Typography.Text>{t(label)}</Typography.Text>
                  <Tag color={count === 0 ? 'success' : 'warning'}>
                    {count === 0
                      ? t('pages.inbounds.olcrtc.migrationCheckPassed')
                      : t('pages.inbounds.olcrtc.migrationCheckBlocked', { count })}
                  </Tag>
                </Flex>
              ))}
            </Flex>
          )}
          {check.copyState && (
            <Flex justify="space-between" align="center" gap={8} wrap>
              <Typography.Text>{t('pages.inbounds.olcrtc.migrationCopyCheck')}</Typography.Text>
              <Tag color={check.copyState === 'current' ? 'success' : 'warning'}>
                {t(`pages.inbounds.olcrtc.migrationCopy_${check.copyState}`)}
              </Tag>
            </Flex>
          )}
          <Flex justify="space-between" align="center" gap={8} wrap>
            <Typography.Text>{t('pages.inbounds.olcrtc.migrationCheckRuntime')}</Typography.Text>
            <Tag color={check.configCompatible ? 'blue' : 'warning'}>
              {t(
                check.configCompatible
                  ? 'pages.inbounds.olcrtc.migrationCheckAvailable'
                  : 'pages.inbounds.olcrtc.migrationCheckPending',
              )}
            </Tag>
          </Flex>
          <Typography.Text>{t('pages.inbounds.olcrtc.migrationRuntimePending')}</Typography.Text>
        </Flex>
      }
      action={
        <Button size="small" onClick={() => void refresh()}>
          {t('refresh')}
        </Button>
      }
    />
  );
}
