import { Alert, Button, Collapse, Flex, Modal, Spin, Tag, Typography } from 'antd';
import { CopyOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';

import { useOlcRTCSettings } from '@/api/olcrtc';
import type { OlcRTCInboundRecord } from '../../../list/types';
import QrPanel from '../../../qr/QrPanel';
import OlcRTCClientForm from './OlcRTCClientForm';
import { providerLabel, transportLabel } from './olcrtc';

export default function OlcRTCConnectionModal({
  record,
  action,
  legacyEngine,
  onClose,
  onSaved,
  onCopy,
}: {
  record: OlcRTCInboundRecord;
  action: 'edit' | 'info' | 'qrcode';
  legacyEngine: boolean;
  onClose: () => void;
  onSaved: () => void;
  onCopy: (value: string) => void;
}) {
  const { t } = useTranslation();
  const settings = useOlcRTCSettings(action === 'edit');
  const client = record.olcRTC;
  const room = client.locations[0];
  const rooms = client.locations
    .map((item, index) => ({
      label: item.name || `${providerLabel(item.carrier)} · ${transportLabel(item.transport.type)}`,
      link: item.link || (index === 0 ? client.link : ''),
    }))
    .filter((item) => item.link);
  if (!rooms.length && client.link) rooms.push({ label: record.remark, link: client.link });

  if (action === 'edit') {
    return (
      <Modal open onCancel={onClose} title={t('pages.inbounds.modifyInbound')} footer={null}>
        {settings.error ? (
          <Alert
            type="error"
            showIcon
            title={settings.error.message}
            action={<Button onClick={() => void settings.refetch()}>{t('refresh')}</Button>}
          />
        ) : settings.data && room ? (
          <OlcRTCClientForm
            id={client.id}
            initialValues={{
              client_id: client.id,
              enable: client.enable !== false,
              carrier: room.carrier,
              transport: room.transport.type,
              room_id: room.endpoint.room_id,
              key: '',
              dns: room.dns,
              name: room.name,
              quota: client.quota,
              options: room.options,
            }}
            settings={settings.data}
            legacyEngine={legacyEngine}
            onCancel={onClose}
            onSaved={onSaved}
          />
        ) : (
          <Spin />
        )}
      </Modal>
    );
  }

  return (
    <Modal
      open
      title={action === 'qrcode' ? t('qrCode') : t('pages.inbounds.inboundInfo')}
      onCancel={onClose}
      width={action === 'qrcode' ? 420 : undefined}
      footer={action === 'qrcode' ? null : <Button onClick={onClose}>{t('close')}</Button>}
    >
      {action === 'qrcode' ? (
        <Collapse
          ghost
          defaultActiveKey={['0']}
          items={rooms.map(({ label, link }, index) => ({
            key: String(index),
            label,
            children: <QrPanel value={link} remark={label} />,
          }))}
        />
      ) : (
        <Flex vertical gap={12}>
          <Typography.Text strong>{client.id}</Typography.Text>
          {!!record.live?.failedCount && (
            <Tag color="warning">
              {t('pages.inbounds.olcrtc.failedRooms', { count: record.live.failedCount })}
            </Tag>
          )}
          {client.locations.map((item, index) => {
            const link = item.link || (index === 0 ? client.link : '');
            return (
              <Flex key={`${item.endpoint.room_id}:${item.transport.type}`} vertical gap={4}>
                {item.name && <Typography.Text strong>{item.name}</Typography.Text>}
                <Typography.Text>
                  {providerLabel(item.carrier)} · {transportLabel(item.transport.type)}
                </Typography.Text>
                <Typography.Text
                  copyable={{ text: item.endpoint.room_id }}
                  style={{ overflowWrap: 'anywhere' }}
                >
                  {item.endpoint.room_id}
                </Typography.Text>
                {link && (
                  <Button icon={<CopyOutlined />} onClick={() => onCopy(link)}>
                    {t('pages.inbounds.olcrtc.connectionLink')}
                  </Button>
                )}
              </Flex>
            );
          })}
        </Flex>
      )}
    </Modal>
  );
}
