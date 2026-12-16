import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Dropdown, Space, Switch, Tag, type MenuProps } from 'antd';
import {
  CopyOutlined,
  DeleteOutlined,
  EditOutlined,
  ExportOutlined,
  InfoCircleOutlined,
  KeyOutlined,
  MoreOutlined,
  QrcodeOutlined,
} from '@ant-design/icons';

import { providerLabel, transportLabel } from '../form/protocols/olcrtc/olcrtc';
import type { InboundSpeedEntry, OlcRTCAction, OlcRTCInboundRecord } from './types';

export function OlcRTCStatusTag({ record }: { record: OlcRTCInboundRecord }) {
  const { t } = useTranslation();
  const live = record.live;
  const [now, setNow] = useState(() => Date.now());
  const expiryTime = record.expiryTime;

  useEffect(() => {
    if (expiryTime <= 0) return;
    let timer: number;
    const refresh = () => {
      const current = Date.now();
      setNow(current);
      if (current < expiryTime) {
        timer = window.setTimeout(refresh, Math.min(expiryTime - current, 60_000));
      }
    };
    timer = window.setTimeout(refresh, 0);
    return () => window.clearTimeout(timer);
  }, [expiryTime]);

  if (record.busy) return <Tag color="processing">{t('pages.inbounds.olcrtc.serviceBusy')}</Tag>;
  if (!record.enable) return <Tag>{t('disabled')}</Tag>;
  if (record.expiryTime > 0 && record.expiryTime <= now)
    return <Tag color="red">{t('expired', { defaultValue: 'Expired' })}</Tag>;
  if (record.total > 0 && record.up + record.down >= record.total)
    return <Tag color="red">{t('depleted')}</Tag>;
  if (live && live.failedCount > 0 && !live.running)
    return (
      <Tag color="warning">
        {t('pages.inbounds.olcrtc.failedRooms', { count: live.failedCount })}
      </Tag>
    );
  if (record.statusUnknown || (!live && record.serviceRunning))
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
    <Tag title={!record.serviceRunning ? t('pages.inbounds.olcrtc.serviceStopped') : undefined}>
      {t('pages.inbounds.olcrtc.stopped')}
    </Tag>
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
      key: 'export',
      label: t('pages.inbounds.export'),
      icon: <ExportOutlined aria-hidden />,
      disabled: !hasLink,
    },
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

export function OlcRTCEnableCell({
  record,
  onAction,
}: {
  record: OlcRTCInboundRecord;
  onAction?: (action: OlcRTCAction, record: OlcRTCInboundRecord) => void;
}) {
  const { t } = useTranslation();
  return (
    <Space orientation="vertical" align="center" size={4}>
      <Switch
        size="small"
        aria-label={t('pages.inbounds.enable')}
        checked={record.enable}
        loading={record.busy}
        disabled={!record.canEdit || !onAction}
        onChange={(enabled) => onAction?.(enabled ? 'enable' : 'disable', record)}
      />
      <OlcRTCStatusTag record={record} />
    </Space>
  );
}

export function olcRTCWireSpeed(record: OlcRTCInboundRecord): InboundSpeedEntry | undefined {
  const live = record.live;
  if (!live?.running || !live.speedAvailable || record.busy || record.statusUnknown) return;
  return { up: live.speedUp ?? 0, down: live.speedDown ?? 0 };
}
