import { Fragment } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Tag } from 'antd';
import { CopyOutlined } from '@ant-design/icons';

import { ClientPing } from '@/components/ClientPing';
import type { ClientPingRoute } from '@/lib/clientPing';
import ConfigBlock from '@/components/clients/ConfigBlock';
import { isPostQuantumLink, wireguardConfigFromLink } from '@/lib/xray/inbound-link';
import { LinkTags, parseLinkParts } from '@/lib/xray/link-label';
import { NodeLatency } from './SubLatency';
import SubQrButton from './SubQrButton';
import { isStandaloneLink, pingtunnelClientJSON } from './standaloneProtocols';

interface SubConfigsTabProps {
  links: string[];
  clientRoutes?: ReadonlyMap<string, ClientPingRoute>;
  nodeMs?: ReadonlyMap<string, number>;
  clientFiles?: SubPageData['clientFiles'];
  onCopy: (value: string, toast?: string) => void;
}

export default function SubConfigsTab({
  links,
  nodeMs,
  clientFiles,
  clientRoutes,
  onCopy,
}: SubConfigsTabProps) {
  const { t } = useTranslation();
  const items = links.map((link, idx) => ({ link, idx }));
  const regular = items.filter(({ link }) => !isStandaloneLink(link));
  const standalone = items.filter(({ link }) => isStandaloneLink(link));

  const groups = [
    { title: t('subscription.coreProtocols'), items: regular },
    { title: t('subscription.standaloneProtocols'), items: standalone },
  ].filter((group) => group.items.length > 0);

  return (
    <div className="sub-rows">
      {links.length > 0 && (
        <div className="sub-configs-bar">
          <Button
            icon={<CopyOutlined aria-hidden />}
            onClick={() => onCopy(links.join('\n'), t('subscription.copyAllConfigsCopied'))}
          >
            {t(clientFiles?.length ? 'subscription.copyOnlyLinks' : 'subscription.copyAllConfigs')}
          </Button>
        </div>
      )}
      {groups.map((group) => (
        <Fragment key={group.title}>
          <h2 className="sub-configs-heading">{group.title}</h2>
          {group.items.map(({ link, idx }) => {
            const parts = parseLinkParts(link);
            const route = clientRoutes?.get(link);
            const rowTitle = parts?.remark || `Link ${idx + 1}`;
            const isWireguardLink = link.startsWith('wireguard://') || link.startsWith('wg://');
            const wireguardConfig = isWireguardLink ? wireguardConfigFromLink(link, rowTitle) : '';
            const pingtunnelConfig = pingtunnelClientJSON(link);
            return (
              <Fragment key={link}>
                <div className="sub-row">
                  {parts ? <LinkTags parts={parts} /> : <Tag className="sub-row-tag">LINK</Tag>}
                  <div className="sub-row-main">
                    <span className="sub-row-title" dir="auto" title={rowTitle}>
                      {rowTitle}
                    </span>
                    {route ? <ClientPing route={route} /> : <NodeLatency ms={nodeMs?.get(link)} />}
                  </div>
                  <div className="sub-row-actions">
                    <Button
                      icon={<CopyOutlined aria-hidden />}
                      onClick={() => onCopy(link)}
                      aria-label={t('copy')}
                      title={t('copy')}
                    />
                    {!isPostQuantumLink(link) && (
                      <SubQrButton value={link} label={rowTitle} onCopy={onCopy} />
                    )}
                  </div>
                </div>
                {wireguardConfig && (
                  <ConfigBlock
                    label={t('pages.clients.wireguardConfig')}
                    text={wireguardConfig}
                    fileName={`${rowTitle || 'peer'}.conf`}
                    qrRemark={rowTitle}
                    tagColor="cyan"
                  />
                )}
                {pingtunnelConfig && (
                  <ConfigBlock
                    label={t('subscription.pingtunnelClientJSON')}
                    text={pingtunnelConfig}
                    fileName="pingtunnel-client.json"
                    qrRemark={rowTitle}
                    tagColor="orange"
                  />
                )}
              </Fragment>
            );
          })}
        </Fragment>
      ))}
      {!!clientFiles?.length && (
        <>
          <h2 className="sub-configs-heading">{t('subscription.jsonProfiles')}</h2>
          {clientFiles.map((file, i) => (
            <div key={`${i}-${file.name}`}>
              <ConfigBlock
                label={file.format}
                name={file.name || `Profile ${i + 1}`}
                text={file.config}
                fileName={`${file.format}-${i + 1}.json`}
                showQr={false}
                tagColor="geekblue"
              />
              {file.clientPing ? (
                <ClientPing route={file.clientPing} />
              ) : (
                <NodeLatency ms={file.nodeMs} />
              )}
            </div>
          ))}
        </>
      )}
    </div>
  );
}
