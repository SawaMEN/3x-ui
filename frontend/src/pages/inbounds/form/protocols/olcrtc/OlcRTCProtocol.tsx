import { useQueryClient } from '@tanstack/react-query';
import { Alert, Button, Flex, Spin, Collapse, Typography } from 'antd';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';

import { olcRTCSettingsKey, useOlcRTCSettings, type OlcRTCStatus } from '@/api/olcrtc';
import OlcRTCClientForm from './OlcRTCClientForm';
import OlcRTCDefaults from './OlcRTCDefaults';

export default function OlcRTCProtocol({
  status,
  statusError,
  refreshStatus,
  onSaved,
  onCancel,
}: {
  status?: OlcRTCStatus;
  statusError?: Error | null;
  refreshStatus: () => void;
  onSaved: () => void;
  onCancel: () => void;
}) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const settings = useOlcRTCSettings(status?.installed === true);
  const componentsLink = (
    <Link to="/settings#advanced/components">{t('pages.settings.advanced.components')}</Link>
  );
  const serviceNotice = (
    <Alert
      type="info"
      showIcon
      title={t(
        status?.busy
          ? 'pages.inbounds.olcrtc.serviceBusy'
          : status?.installed
            ? 'pages.inbounds.olcrtc.serviceStopped'
            : 'pages.inbounds.olcrtc.notInstalled',
      )}
      action={
        status?.busy ? undefined : (
          <Flex gap={8} wrap align="center">
            {componentsLink}
            <Button size="small" onClick={refreshStatus}>
              {t('refresh')}
            </Button>
          </Flex>
        )
      }
    />
  );

  if (!status?.installed) return serviceNotice;
  const data = settings.data;
  if (!data) {
    return settings.error ? (
      <Alert
        type="error"
        showIcon
        title={settings.error.message}
        action={<Button onClick={() => void settings.refetch()}>{t('refresh')}</Button>}
      />
    ) : (
      <Spin />
    );
  }

  const selectedProvider = data.providers.find((item) => item.id === data.defaults.carrier);
  const legacyEngine = status.updateAvailable || !status.managed;
  const useSavedProvider = selectedProvider && (!legacyEngine || !selectedProvider.requiresUpdate);
  const ready = status.running && !status.busy;

  return (
    <Flex vertical gap={12}>
      {statusError && (
        <Alert
          type="warning"
          showIcon
          title={statusError.message}
          action={<Button onClick={refreshStatus}>{t('refresh')}</Button>}
        />
      )}
      {status.migrationCheck && (
        <Alert
          type="warning"
          showIcon
          title={t('pages.inbounds.olcrtc.migrationCheck')}
          description={
            <Flex vertical gap={4}>
              <Typography.Text>
                {status.migrationCheck.available
                  ? t('pages.inbounds.olcrtc.migrationSummary', {
                      clients: status.migrationCheck.clients,
                      rooms: status.migrationCheck.locations,
                      advanced: status.migrationCheck.advanced,
                      limited: status.migrationCheck.limited,
                      inactive: status.migrationCheck.inactive,
                      invalid: status.migrationCheck.invalid,
                    })
                  : t('pages.inbounds.olcrtc.migrationUnavailable')}
              </Typography.Text>
              <Typography.Text>
                {t('pages.inbounds.olcrtc.migrationRuntimePending')}
              </Typography.Text>
            </Flex>
          }
          action={
            <Button size="small" onClick={refreshStatus}>
              {t('refresh')}
            </Button>
          }
        />
      )}
      {status.clientVersion && (
        <Typography.Link
          href={`https://github.com/ghostlane-project/ghostlane/releases/tag/${status.clientVersion}`}
          target="_blank"
          rel="noreferrer"
        >
          {t('pages.inbounds.olcrtc.downloadClient', { version: status.clientVersion })}
        </Typography.Link>
      )}
      {ready ? (
        <OlcRTCClientForm
          initialValues={{
            client_id: '',
            carrier: useSavedProvider ? data.defaults.carrier : 'jitsi',
            transport: useSavedProvider ? data.defaults.transport : 'datachannel',
            room_id: '',
            key: '',
            name: '',
            dns: data.defaults.dns,
            options: legacyEngine ? {} : data.defaults.options,
          }}
          settings={data}
          legacyEngine={legacyEngine}
          onCancel={onCancel}
          onSaved={onSaved}
        />
      ) : (
        serviceNotice
      )}
      <Collapse
        items={[
          {
            key: 'defaults',
            label: t('pages.inbounds.olcrtc.defaults'),
            children: (
              <OlcRTCDefaults
                settings={data}
                onSaved={(next) => queryClient.setQueryData(olcRTCSettingsKey, next)}
              />
            ),
          },
        ]}
      />
    </Flex>
  );
}
