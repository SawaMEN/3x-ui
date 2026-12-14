import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Alert, Button, Flex, Spin, Collapse, Typography } from 'antd';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';

import { OLCRTC_API, olcRTCSettingsKey, useOlcRTCSettings, type OlcRTCStatus } from '@/api/olcrtc';
import { HttpUtil } from '@/utils';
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
  refreshStatus: () => Promise<unknown>;
  onSaved: () => void;
  onCancel: () => void;
}) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const settings = useOlcRTCSettings(status?.installed === true);
  const startService = useMutation({
    mutationFn: async () => {
      const response = await HttpUtil.post(`${OLCRTC_API}/restart`, undefined, { silent: true });
      if (!response.success) {
        throw new Error(response.msg || t('pages.settings.olcrtc.restartFailed'));
      }
    },
    onSettled: async () => {
      await refreshStatus();
    },
  });
  const busy = Boolean(status?.busy || startService.isPending);
  const canStart = Boolean(
    status?.installed && status.managed && status.supported && !status.running && !statusError,
  );
  const componentsLink = (
    <Link to="/settings#advanced/components">{t('pages.settings.advanced.components')}</Link>
  );
  const serviceNotice = (
    <Alert
      type={statusError ? 'error' : 'info'}
      showIcon
      title={
        statusError?.message ||
        t(
          busy
            ? 'pages.inbounds.olcrtc.serviceBusy'
            : status?.installed
              ? 'pages.inbounds.olcrtc.serviceStopped'
              : 'pages.inbounds.olcrtc.notInstalled',
        )
      }
      action={
        busy ? undefined : (
          <Flex gap={8} wrap align="center">
            {canStart && (
              <Button type="primary" size="small" onClick={() => startService.mutate()}>
                {t('pages.settings.olcrtc.start')}
              </Button>
            )}
            {componentsLink}
            <Button size="small" onClick={() => void refreshStatus()}>
              {t('refresh')}
            </Button>
          </Flex>
        )
      }
    />
  );

  if (!status && !statusError) return <Spin />;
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
  const ready = status.running && !busy && !statusError;

  return (
    <Flex vertical gap={12}>
      {(startService.error || status.error) && (
        <Alert type="error" showIcon title={startService.error?.message || status.error} />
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
            <Button size="small" onClick={() => void refreshStatus()}>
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
