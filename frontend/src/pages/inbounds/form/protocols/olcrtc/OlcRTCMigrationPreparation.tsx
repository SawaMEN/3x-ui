import { useMutation } from '@tanstack/react-query';
import { Alert, Button, Flex, Popconfirm, Typography } from 'antd';
import { useTranslation } from 'react-i18next';

import { OLCRTC_API } from '@/api/olcrtc';
import { HttpUtil } from '@/utils';

type PreparationResult = {
  engineVerified: boolean;
  configCompatible: boolean;
  clients: number;
  locations: number;
};

export default function OlcRTCMigrationPreparation({ disabled }: { disabled: boolean }) {
  const { t } = useTranslation();
  const preparation = useMutation({
    mutationFn: async () => {
      const response = await HttpUtil.post<PreparationResult>(
        `${OLCRTC_API}/migration/prepare`,
        undefined,
        { silent: true },
      );
      if (!response.success || !response.obj?.engineVerified) {
        throw new Error(response.msg || t('pages.inbounds.olcrtc.migrationPreparationFailed'));
      }
      return response.obj;
    },
  });

  return (
    <Flex vertical gap={8}>
      <Typography.Text type="secondary">
        {t('pages.inbounds.olcrtc.migrationPreparationHint')}
      </Typography.Text>
      <Popconfirm
        title={t('pages.inbounds.olcrtc.migrationPrepareConfirm')}
        onConfirm={() => preparation.mutate()}
      >
        <Button disabled={disabled || preparation.isPending} loading={preparation.isPending}>
          {t('pages.inbounds.olcrtc.migrationPrepare')}
        </Button>
      </Popconfirm>
      {preparation.data && (
        <Alert
          type="success"
          showIcon
          title={t('pages.inbounds.olcrtc.migrationPrepared', {
            clients: preparation.data.clients,
            rooms: preparation.data.locations,
          })}
          description={t('pages.inbounds.olcrtc.migrationPreparedHint')}
        />
      )}
      {preparation.error && <Alert type="error" showIcon title={preparation.error.message} />}
    </Flex>
  );
}
