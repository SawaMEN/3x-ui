import { useTranslation } from 'react-i18next';
import { Button, Dropdown, Tag, type MenuProps } from 'antd';
import {
  CopyOutlined,
  DeleteOutlined,
  EditOutlined,
  InfoCircleOutlined,
  KeyOutlined,
  MoreOutlined,
  QrcodeOutlined,
} from '@ant-design/icons';

import { providerLabel, transportLabel } from '../form/protocols/olcrtc/olcrtc';
import type { OlcRTCAction, OlcRTCInboundRecord } from './types';

export function OlcRTCStatusTag({ record }: { record: OlcRTCInboundRecord }) {
  const { t } = useTranslation();
  const live = record.live;
  if (record.busy) return <Tag color="processing">{t('pages.inbounds.olcrtc.serviceBusy')}</Tag>;
  if (record.statusUnknown || (!live && record.canEdit))
    return <Tag>{t('pages.inbounds.olcrtc.statusUnavailable')}</Tag>;
  if (live?.running && live.peerCountAvailable === false) {
    return <Tag color="processing">{t('pages.inbounds.olcrtc.nativeRunningUnknownPeers')}</Tag>;
  }
  if (live && live.peerCount > 0) {
    return (
      <Tag color="success">{t('pages.inbounds.olcrtc.sessions', { count: live.peerCount })}</Tag>
    );
  }
  return live?.running ? (
    <Tag color="processing">{t('pages.inbounds.olcrtc.waiting')}</Tag>
  ) : (
    <Tag>{t('pages.inbounds.olcrtc.stopped')}</Tag>
  );
}

export function OlcRTCProtocolTags({ record }: { record: OlcRTCInboundRecord }) {
  const carriers = Array.from(
    new Set(record.olcRTC.locations.map((room) => providerLabel(room.carrier))),
  );
  const transports = Array.from(
    new Set(record.olcRTC.locations.map((room) => transportLabel(room.transport.type))),
  );
  return (
    <div className="protocol-tags">
      <Tag color="purple">OlcRTC</Tag>
      {carriers.map((carrier) => (
        <Tag key={carrier}>{carrier}</Tag>
      ))}
      {transports.map((transport) => (
        <Tag key={transport} color="green">
          {transport}
        </Tag>
      ))}
    </div>
  );
}

export function OlcRTCActionsCell({
  record,
  onAction,
}: {
  record: OlcRTCInboundRecord;
  onAction?: (action: OlcRTCAction, record: OlcRTCInboundRecord) => void;
}) {
  const { t } = useTranslation();
  const hasLink = !!record.olcRTC.link || record.olcRTC.locations.some((room) => room.link);
  const items: MenuProps['items'] = [
    {
      key: 'info',
      label: t('pages.inbounds.inboundInfo'),
      icon: <InfoCircleOutlined aria-hidden />,
    },
    { key: 'qrcode', label: t('qrCode'), icon: <QrcodeOutlined aria-hidden />, disabled: !hasLink },
    {
      key: 'copy',
      label: t('pages.inbounds.exportInbound'),
      icon: <CopyOutlined aria-hidden />,
      disabled: !hasLink,
    },
    {
      key: 'rotate-key',
      label: t('pages.inbounds.olcrtc.rotateKey'),
      icon: <KeyOutlined aria-hidden />,
      disabled: !record.canEdit,
    },
    { type: 'divider' },
    {
      key: 'delete',
      label: t('delete'),
      icon: <DeleteOutlined aria-hidden />,
      danger: true,
      disabled: !record.canEdit,
    },
  ];
  return (
    <div className="action-buttons">
      <Button
        type="text"
        size="small"
        style={{ fontSize: 16 }}
        icon={<EditOutlined aria-hidden />}
        aria-label={t('edit')}
        title={
          record.olcRTC.simpleEditable ? t('edit') : t('pages.inbounds.olcrtc.advancedConnection')
        }
        disabled={!record.canEdit || !record.olcRTC.simpleEditable}
        onClick={() => onAction?.('edit', record)}
      />
      <Dropdown
        trigger={['click']}
        menu={{
          items,
          onClick: ({ key }) => onAction?.(key as OlcRTCAction, record),
        }}
      >
        <Button
          type="text"
          size="small"
          style={{ fontSize: 16 }}
          icon={<MoreOutlined aria-hidden />}
          aria-label={t('more')}
        />
      </Dropdown>
    </div>
  );
}
