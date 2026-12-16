import { useState } from 'react';
import { Alert, Button, Flex, Input, Modal, QRCode, Select, Spin, Tag, Typography } from 'antd';
import { CopyOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';

import { useOlcRTCSettings } from '@/api/olcrtc';
import type { OlcRTCInboundRecord } from '../../../list/types';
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
  const [selectedRoom, setSelectedRoom] = useState(0);
  const client = record.olcRTC;
  const room = client.locations[0];
  const rooms = client.locations
    .map((item, index) => ({
      label: item.name || `${providerLabel(item.carrier)} · ${transportLabel(item.transport.type)}`,
      link: item.link || (index === 0 ? client.link : ''),
    }))
    .filter((item) => item.link);
  const qr = rooms[selectedRoom]?.link ?? rooms[0]?.link ?? client.link;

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
      footer={<Button onClick={onClose}>{t('close')}</Button>}
    >
      {action === 'qrcode' ? (
        <Flex vertical align="center" gap={12}>
          {rooms.length > 1 && (
            <Select
              aria-label={t('pages.inbounds.olcrtc.room')}
              value={selectedRoom}
              onChange={setSelectedRoom}
              options={rooms.map(({ label }, value) => ({ label, value }))}
              style={{ width: '100%' }}
            />
          )}
          {qr && (
            <>
              <QRCode value={qr} size={220} type="svg" color="#000" bgColor="#fff" marginSize={2} />
              <Input.TextArea
                aria-label={t('pages.inbounds.olcrtc.connectionLink')}
                readOnly
                value={qr}
                autoSize={{ minRows: 2, maxRows: 4 }}
              />
              <Button icon={<CopyOutlined />} onClick={() => onCopy(qr)}>
                {t('copy')}
              </Button>
            </>
          )}
        </Flex>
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
