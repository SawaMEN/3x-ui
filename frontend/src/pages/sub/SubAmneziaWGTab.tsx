import { useTranslation } from 'react-i18next';
import { Button, message, Tooltip } from 'antd';
import { KeyOutlined } from '@ant-design/icons';

import { buildAmneziaVpnProfile } from '../clients/amneziaVpnProfile';
import ConfigBlock from '@/components/clients/ConfigBlock';
import { parseLinkParts } from '@/lib/xray/link-label';
import SubQrButton from './SubQrButton';
import { ProfilePing } from './SubLatency';

// Maximum byte payload of a single QR code at error correction level L.
const MAX_QR_BYTES = 2953;

interface SubAmneziaWGTabProps {
  configs: ReadonlyMap<string, string>;
  onCopy: (value: string) => void;
}

export default function SubAmneziaWGTab({ configs, onCopy }: SubAmneziaWGTabProps) {
  const { t } = useTranslation();
  const [api, holder] = message.useMessage();
  const encoder = new TextEncoder();

  return (
    <div className="sub-rows">
      {holder}
      {Array.from(configs, ([link, config], index) => {
        const fileBase = `awg-${index + 1}`;
        const name = parseLinkParts(link)?.remark || fileBase;

        if (!config) {
          return (
            <div key={link}>
              <ConfigBlock
                label="Amnezia"
                name={name}
                text={link}
                fileName={`${fileBase}.txt`}
                showQr={false}
                tagColor="purple"
              />
              <ProfilePing profile={link} />
            </div>
          );
        }
        const copyKey = async () => {
          try {
            const profile = await buildAmneziaVpnProfile(config, name);
            onCopy(profile.link);
          } catch {
            api.error(t('subscription.amneziaKeyError'));
          }
        };
        return (
          <div key={link}>
            <ConfigBlock
              label="AWG"
              name={name}
              text={config}
              fileName={`${fileBase}.conf`}
              qrAction={
                <>
                  <Tooltip title={t('subscription.amneziaKey')}>
                    <Button
                      size="small"
                      type="primary"
                      icon={<KeyOutlined aria-hidden />}
                      aria-label={t('subscription.amneziaKey')}
                      onClick={copyKey}
                    >
                      vpn://
                    </Button>
                  </Tooltip>
                  {encoder.encode(config).length <= MAX_QR_BYTES && (
                    <SubQrButton value={config} label={name} onCopy={onCopy} nativeConfig />
                  )}
                </>
              }
              tagColor="purple"
            />
            <ProfilePing profile={link} />
          </div>
        );
      })}
    </div>
  );
}
