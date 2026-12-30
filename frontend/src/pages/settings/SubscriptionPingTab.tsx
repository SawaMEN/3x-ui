import { useState } from 'react';
import { Alert, Button, Card, Select, Slider, Switch, Typography } from 'antd';
import { CheckCircleFilled, RightOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import type { AllSetting } from '@/models/setting';
import { SettingListItem } from '@/components/ui';
import PingBadge from '@/components/PingBadge';
import {
  SubPingModeSchema,
  SubPingSourceSchema,
  SubPingMethodSchema,
  SubPingStyleSchema,
  subPingIntervals,
} from '@/schemas/setting';

type Props = {
  allSetting: AllSetting;
  updateSetting: (patch: Partial<AllSetting>) => void;
};

export function PingModeSetting({
  allSetting,
  updateSetting,
  onOpen,
}: Props & { onOpen?: () => void }) {
  const { t } = useTranslation();
  return (
    <SettingListItem
      paddings="small"
      title={t('pages.settings.subPingMode')}
      description={
        <>
          <div>{t(`pages.settings.subPingDescription.${allSetting.subPingMode}`)}</div>
          {onOpen && (
            <Button type="link" size="small" style={{ paddingInline: 0 }} onClick={onOpen}>
              {t('pages.settings.ping.open')} <RightOutlined aria-hidden />
            </Button>
          )}
        </>
      }
    >
      <Select
        id="sub-ping-mode"
        aria-label={t('pages.settings.subPingMode')}
        value={allSetting.subPingMode}
        style={{ width: '100%' }}
        options={SubPingModeSchema.options.map((value) => ({
          value,
          label: t(`pages.settings.subPingOptions.${value}`),
        }))}
        onChange={(value) => updateSetting({ subPingMode: value })}
      />
    </SettingListItem>
  );
}

export default function SubscriptionPingTab({ allSetting, updateSetting }: Props) {
  const { t } = useTranslation();
  const label = (key: string) => t('pages.settings.ping.' + key);
  const [preview, setPreview] = useState(42);
  const {
    subPingMode: mode,
    subPingSource: source,
    subPingMethod: method,
    subPingStyle: style,
  } = allSetting;
  const nodes = mode === 'nodes' || mode === 'both';
  const switches = [
    ['subPingAmneziaEnable', 'amnezia'],
    ['subPingTelegramEnable', 'telegram'],
    ['subPingConfigsEnable', 'configs'],
  ] as const;
  const anyProfile = switches.some(([key]) => allSetting[key]);
  const browser =
    mode === 'server' || mode === 'both' || (nodes && source !== 'panel' && anyProfile);
  return (
    <div className="subscription-settings-stack">
      <Card className="subscription-settings-card">
        <PingModeSetting allSetting={allSetting} updateSetting={updateSetting} />
        {nodes && (
          <>
            <div className="ping-settings-group">
              <div className="ping-settings-heading">{label('profiles')}</div>
              <div className="ping-settings-profiles">
                {switches.map(([key, name]) => (
                  <div className="ping-settings-toggle" key={key}>
                    <span>{label(name)}</span>
                    <Switch
                      aria-label={label(name)}
                      checked={allSetting[key]}
                      onChange={(value) => updateSetting({ [key]: value })}
                    />
                  </div>
                ))}
              </div>
              {!anyProfile && <Alert showIcon type="info" title={label('none')} />}
            </div>
            {anyProfile && (
              <SettingListItem
                paddings="small"
                title={label('source')}
                description={label('sourceHelp.' + source)}
              >
                <Select
                  id="sub-ping-source"
                  aria-label={label('source')}
                  value={source}
                  style={{ width: '100%' }}
                  options={SubPingSourceSchema.options.map((value) => ({
                    value,
                    label: label('sources.' + value),
                  }))}
                  onChange={(value) => updateSetting({ subPingSource: value })}
                />
              </SettingListItem>
            )}
          </>
        )}
        {browser && (
          <>
            <SettingListItem
              paddings="small"
              title={label('method')}
              description={label('methodHelp.' + method)}
            >
              <Select
                id="sub-ping-method"
                aria-label={label('method')}
                value={method}
                style={{ width: '100%' }}
                options={SubPingMethodSchema.options.map((value) => ({
                  value,
                  label: t('subscription.pingMethods.' + value),
                }))}
                onChange={(value) => updateSetting({ subPingMethod: value })}
              />
            </SettingListItem>
            <SettingListItem
              paddings="small"
              title={label('interval')}
              description={label('intervalHelp')}
            >
              <Select
                id="sub-ping-interval"
                aria-label={label('interval')}
                value={allSetting.subPingInterval}
                style={{ width: '100%' }}
                options={subPingIntervals.map((value) => ({
                  value,
                  label: value
                    ? t('subscription.pingEvery', { seconds: value })
                    : t('subscription.pingOnce'),
                }))}
                onChange={(value) => updateSetting({ subPingInterval: value })}
              />
            </SettingListItem>
          </>
        )}
      </Card>
      {(browser || (nodes && anyProfile)) && (
        <Card className="subscription-settings-card">
          <div className="ping-settings-group">
            <div className="ping-preview-heading">
              <div>
                <div className="ping-settings-heading">{label('look')}</div>
                <Typography.Text type="secondary">{label('previewHint')}</Typography.Text>
              </div>
              <div className="ping-preview-slider">
                <Slider
                  aria-label={label('preview')}
                  min={1}
                  max={450}
                  value={preview}
                  onChange={setPreview}
                  tooltip={{ formatter: (ms) => ms + ' ' + t('subscription.pingUnit') }}
                />
              </div>
            </div>
            <div className="ping-preview-grid" role="group" aria-label={label('look')}>
              {SubPingStyleSchema.options.map((value) => (
                <button
                  key={value}
                  type="button"
                  className="ping-preview-tile"
                  aria-pressed={style === value}
                  aria-label={label('styles.' + value)}
                  onClick={() => updateSetting({ subPingStyle: value })}
                >
                  {style === value && (
                    <CheckCircleFilled className="ping-preview-selected" aria-hidden />
                  )}
                  <PingBadge variant={value} ms={preview} />
                  <span>{label('styles.' + value)}</span>
                </button>
              ))}
            </div>
          </div>
        </Card>
      )}
    </div>
  );
}
