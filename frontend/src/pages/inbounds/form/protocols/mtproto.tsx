import { useEffect } from 'react';
import TelemtNaiveSelect from '@/pages/telemt/TelemtNaiveSelect';
import { useTranslation } from 'react-i18next';
import { Alert, Collapse, Input, InputNumber, Select, Switch } from 'antd';
import { useFormContext, useWatch } from 'react-hook-form';

import { FormField } from '@/components/form/rhf';
import SniSearchInput from '../security/SniSearchInput';
import { useTelemtOutboundTags } from '@/api/queries/useOutboundTags';
import MtprotoWebStatus from './MtprotoWebStatus';
import { completeTelemtWebSettings, TelemtWebProxyRequestSchema } from '@/schemas/telemt-web';
import MtprotoMekoStatus from './MtprotoMekoStatus';
import TelemtWebSiteFields from '@/pages/telemt/TelemtWebSiteFields';
import TelemtWebGuide, { telemtWebFieldHelp } from '@/pages/telemt/TelemtWebGuide';

export default function MtprotoFields({
  inboundId,
  nodeId,
}: {
  inboundId?: number;
  nodeId?: number | null;
}) {
  const { t, i18n } = useTranslation();
  const { control, getValues, setValue } = useFormContext();
  const ru = i18n.resolvedLanguage?.startsWith('ru') ?? false;
  const help = telemtWebFieldHelp[ru ? 'ru' : 'en'];
  const webDomain = useWatch({ control, name: 'settings.webProxy.domain' }) as string | undefined;
  const webProxyEnabled = useWatch({ control, name: 'settings.webProxy.enabled' }) as
    | boolean
    | undefined;
  const webFrontend = useWatch({ control, name: 'settings.webProxy.frontend' });
  const webAliases = useWatch({ control, name: 'settings.webProxy.aliases' }) as
    | string[]
    | undefined;
  const sharedIngressEnabled = useWatch({
    control,
    name: 'settings.webProxy.sharedIngress.enabled',
  });
  useEffect(() => {
    if (!webProxyEnabled) return;
    const saved = getValues('settings.webProxy') as Parameters<typeof completeTelemtWebSettings>[0];
    const completed = completeTelemtWebSettings(saved);
    if (JSON.stringify(saved) !== JSON.stringify(completed)) {
      setValue('settings.webProxy', completed, { shouldValidate: true });
    }
  }, [webProxyEnabled, getValues, setValue]);
  const mekoEnabled = useWatch({ control, name: 'settings.mekoFix' }) as boolean | undefined;
  const mekoProfile = useWatch({ control, name: 'settings.mekoProfile' }) ?? 'meko-v3';
  const routeThroughXray = useWatch({ control, name: 'settings.routeThroughXray' }) as
    | boolean
    | undefined;
  const primaryOutbound = useWatch({ control, name: 'settings.outboundTag' }) as string | undefined;
  const proxyProtocolEnabled = useWatch({ control, name: 'settings.proxyProtocolListener' });
  const legacyFronting = useWatch({ control, name: 'settings.domainFronting' });
  const { data: outboundTags, isFetching: outboundTagsLoading } = useTelemtOutboundTags(
    Boolean(routeThroughXray && !webProxyEnabled),
    nodeId,
  );
  const routeThroughXrayHint = i18n.resolvedLanguage?.startsWith('ru')
    ? 'Направляет трафик MTProto через выбранное ядро. Оставьте поле «Исходящее» пустым и выберите тег этого входящего в правилах маршрутизации, чтобы применить их к Telemt.'
    : 'Routes MTProto traffic through the selected core. Leave Outbound empty and match this inbound’s tag in Routing to apply rules to Telemt.';

  return (
    <>
      <FormField
        name={['settings', 'showOnParent']}
        label={t('pages.inbounds.form.telemtShowOnParent')}
        extra={t('pages.inbounds.form.telemtShowOnParentHint')}
        valueProp="checked"
        transform={{ input: (value) => value ?? true }}
      >
        <Switch />
      </FormField>
      <FormField
        name={['settings', 'showInSubscription']}
        label={t('pages.inbounds.form.telemtShowInSubscription')}
        extra={t('pages.inbounds.form.telemtShowInSubscriptionHint')}
        valueProp="checked"
        transform={{ input: (value) => value ?? true }}
      >
        <Switch />
      </FormField>
      <FormField
        name={['settings', 'webProxy', 'enabled']}
        label={`${t('menu.telemt')} · WEB Proxy (HTTPS)`}
        tooltip={
          i18n.resolvedLanguage?.startsWith('ru')
            ? 'Входящий MTProto создаёт и автоматически запускает WEB Proxy через HTTPS. Отдельно включать Telemt не требуется.'
            : 'This MTProto inbound automatically provisions the HTTPS WEB Proxy. No separate Telemt toggle is needed.'
        }
        valueProp="checked"
      >
        <Switch />
      </FormField>
      {webProxyEnabled && (
        <>
          <Alert
            type="info"
            showIcon
            title={
              i18n.resolvedLanguage?.startsWith('ru')
                ? 'WEB Proxy: внешний TCP-порт 443 — автоматически'
                : 'WEB Proxy: public TCP port 443 — automatic'
            }
            description={
              i18n.resolvedLanguage?.startsWith('ru')
                ? 'Можно использовать домен панели или отдельный домен. A/AAAA должны указывать на этот сервер. Панель автоматически установит HTTPS-сервер, получит сертификат и настроит локальный Telemt. Если сама панель или другой сервис занимает 443, сначала перенесите его на другой порт; для панели и WEB допустим один домен с разными портами. Для выпуска и продления сертификата через HTTP нужен доступный снаружи TCP 80; для работы — TCP 443. Разрешите их в firewall сервера и хостера. Поддерживается один WEB inbound на локальном сервере.'
                : 'Use the panel domain or a separate domain with A/AAAA pointing to this server. HTTPS frontend, certificate and loopback backend are configured automatically. Move the panel or another service off port 443 first if necessary; the same domain can serve the panel on another port. HTTP certificate issuance and renewal need public TCP 80; proxy traffic needs TCP 443. Allow these ports in host and provider firewalls. One local WEB inbound is supported.'
            }
          />
          <MtprotoWebStatus
            key={`${nodeId ?? 0}:${inboundId ?? 0}`}
            inboundId={inboundId}
            nodeId={nodeId}
          />
          <TelemtWebGuide domain={webDomain} />
          <TelemtWebSiteFields prefix="settings.webProxy.site" />
          <FormField
            name={['settings', 'webProxy', 'domain']}
            label="Домен WEB Proxy"
            rules={{
              validate: (value) =>
                TelemtWebProxyRequestSchema.shape.domain.safeParse(value).success ||
                (i18n.resolvedLanguage?.startsWith('ru')
                  ? 'Укажите домен без https://, порта и пути, например web.example.com'
                  : 'Enter a domain without scheme, port or path, e.g. web.example.com'),
            }}
          >
            <Input placeholder="web.example.com" />
          </FormField>
          <FormField
            name={['settings', 'webProxy', 'aliases']}
            label={ru ? 'Дополнительные WEB-домены' : 'Additional WEB domains'}
            extra={
              ru
                ? 'До 7 дополнительных доменов. Требуется один готовый SAN/wildcard TLS-сертификат, покрывающий все имена.'
                : 'Up to 7 domains. One existing SAN/wildcard TLS certificate must cover all hostnames.'
            }
          >
            <Select mode="tags" tokenSeparators={[',', ' ']} placeholder="web2.example.com" />
          </FormField>
          <Collapse
            items={[
              {
                key: 'retry-jitter',
                label: ru
                  ? 'Повторные HTTP-запросы (Telemt 3.5.16+)'
                  : 'HTTP retry jitter (Telemt 3.5.16+)',
                children: (
                  <>
                    <FormField
                      name={['settings', 'webProxy', 'retryJitter', 'enabled']}
                      label={ru ? 'Случайная задержка повторов' : 'Random retry delay'}
                      valueProp="checked"
                    >
                      <Switch />
                    </FormField>
                    <FormField
                      name={['settings', 'webProxy', 'retryJitter', 'minMs']}
                      label={ru ? 'Минимум, мс' : 'Minimum, ms'}
                    >
                      <InputNumber min={0} max={30000} style={{ width: '100%' }} />
                    </FormField>
                    <FormField
                      name={['settings', 'webProxy', 'retryJitter', 'maxMs']}
                      label={ru ? 'Максимум, мс' : 'Maximum, ms'}
                    >
                      <InputNumber min={0} max={30000} style={{ width: '100%' }} />
                    </FormField>
                  </>
                ),
              },
            ]}
          />
          <FormField
            name={['settings', 'webProxy', 'basePath']}
            label={ru ? 'Скрытый URL-путь (необязательно)' : 'Hidden URL path (optional)'}
            extra={
              ru
                ? 'Оставьте пустым для прежних ссылок. Например: app/sync. Изменение пути требует обновить ссылки клиентов.'
                : 'Leave blank to keep existing links. Example: app/sync. Changing the path requires updating client links.'
            }
          >
            <Input placeholder="app/sync" />
          </FormField>
          <FormField
            name={['settings', 'webProxy', 'frontend']}
            label={ru ? 'Сервер HTTPS (frontend)' : 'HTTPS server (frontend)'}
            extra={help.frontend}
          >
            <Select
              options={['nginx', 'caddy', 'haproxy'].map((value) => ({ value, label: value }))}
            />
          </FormField>
          {webFrontend && (
            <>
              <FormField
                name={['settings', 'webProxy', 'sharedIngress', 'enabled']}
                label={ru ? 'Общий HTTPS-вход на порту 443' : 'Shared HTTPS ingress on port 443'}
                extra={
                  ru
                    ? 'Панель и подписки должны слушать локальные порты. Укажите отдельные URL-пути.'
                    : 'Bind the panel and subscriptions to loopback and use separate URL paths.'
                }
                valueProp="checked"
              >
                <Switch />
              </FormField>
              {sharedIngressEnabled && (
                <FormField
                  name={['settings', 'webProxy', 'sharedIngress', 'inboundIds']}
                  label={ru ? 'Входящие TLS/SNI-подключения' : 'TLS/SNI inbounds'}
                  extra={
                    ru
                      ? 'Выберите локальные TCP-подключения с TLS или REALITY для публикации на 443. Для каждого нужен уникальный SNI. Занятый TCP 443 требует подтверждённого переноса.'
                      : 'Select local TCP inbounds with TLS or REALITY and unique SNIs for public port 443. Inbounds already on TCP 443 require confirmed migration. Nginx/Caddy use a separate TCP/SNI dispatcher.'
                  }
                >
                  <TelemtNaiveSelect
                    nodeId={nodeId}
                    webHosts={[webDomain || '', ...(webAliases || [])]}
                  />
                </FormField>
              )}
            </>
          )}
          <FormField
            name={['settings', 'webProxy', 'carrier']}
            label={ru ? 'Основной транспорт (WEB carrier)' : 'Primary transport (WEB carrier)'}
            extra={help.carrier}
          >
            <Select
              options={['https', 'https-lanes', 'websocket', 'websocket-lanes'].map((value) => ({
                value,
                label: value,
              }))}
            />
          </FormField>
          <FormField
            name={['settings', 'webProxy', 'carriers']}
            label={ru ? 'Приоритет транспортов' : 'Transport priority'}
            extra={help.carriers}
          >
            <Select
              mode="multiple"
              options={['https', 'https-lanes', 'websocket', 'websocket-lanes'].map((value) => ({
                value,
                label: value,
              }))}
            />
          </FormField>
        </>
      )}
      {!webProxyEnabled && (
        <>
          <FormField
            name={['settings', 'mekoFix']}
            label="Fix by MEKO"
            tooltip={
              i18n.resolvedLanguage?.startsWith('ru')
                ? 'Применить выбранный профиль только к TCP-порту этого обычного MTProto-прокси. На другие порты и WEB Proxy правила не распространяются.'
                : 'Apply the selected profile only to this ordinary MTProto inbound TCP port. Other ports and WEB Proxy are unaffected.'
            }
            valueProp="checked"
          >
            <Switch />
          </FormField>
          {mekoEnabled && (
            <>
              <FormField
                name={['settings', 'mekoProfile']}
                label={ru ? 'Профиль защиты' : 'Protection profile'}
                transform={{ input: (value) => value ?? 'meko-v3' }}
                extra={
                  ru
                    ? 'Авто использует установленный Zapret2 v2 или резервный MEKO V3. Для установки Zapret2 откройте «Дополнительные настройки → Установка и обновление компонентов».'
                    : 'Auto uses installed Zapret2 v2 or the MEKO V3 fallback. Install Zapret2 in Advanced settings → Installation and update of components.'
                }
              >
                <Select
                  options={[
                    { value: 'auto', label: ru ? 'Авто — рекомендуемый' : 'Auto — recommended' },
                    {
                      value: 'meko-v3',
                      label: ru
                        ? 'Классический SYN-лимитер (MEKO V3)'
                        : 'Classic SYN limiter (MEKO V3)',
                    },
                    {
                      value: 'zapret2-v2',
                      label: ru
                        ? 'Zapret2 · контроль TCP-окна (v2)'
                        : 'Zapret2 · TCP window control (v2)',
                    },
                    {
                      value: 'zapret2-v3',
                      label: ru ? 'Zapret2 · PAWS (v3)' : 'Zapret2 · PAWS (v3)',
                    },
                  ]}
                />
              </FormField>
              <MtprotoMekoStatus />
              {(mekoProfile === 'meko-v3' || mekoProfile === 'auto') && (
                <Collapse
                  items={[
                    {
                      key: 'meko-limits',
                      label: i18n.resolvedLanguage?.startsWith('ru')
                        ? 'Лимиты защиты — настроены автоматически'
                        : 'Protection limits — configured automatically',
                      children: (
                        <>
                          <FormField
                            name={['settings', 'mekoRatePerMinute']}
                            label={
                              i18n.resolvedLanguage?.startsWith('ru')
                                ? 'Лимит SYN на IP (в минуту)'
                                : 'SYN limit per IP (per minute)'
                            }
                            tooltip={
                              i18n.resolvedLanguage?.startsWith('ru')
                                ? 'Для этого порта. Если пусто, используется общий лимит (обычно 54/мин). Слишком низкий лимит может затруднить подключение через NAT.'
                                : 'Only this port. If empty, use the global limit (normally 54/min). Low limits may prevent connections behind NAT.'
                            }
                          >
                            <InputNumber
                              min={1}
                              max={60000}
                              placeholder="54"
                              style={{ width: '100%' }}
                            />
                          </FormField>
                          <FormField
                            name={['settings', 'mekoBurst']}
                            label={
                              i18n.resolvedLanguage?.startsWith('ru')
                                ? 'Допустимый всплеск SYN (burst)'
                                : 'Allowed SYN burst'
                            }
                          >
                            <InputNumber
                              min={1}
                              max={1000}
                              placeholder="1"
                              style={{ width: '100%' }}
                            />
                          </FormField>
                          <FormField
                            name={['settings', 'mekoIosRatePerMinute']}
                            label={
                              i18n.resolvedLanguage?.startsWith('ru')
                                ? 'iOS SYN на IP (в минуту)'
                                : 'iOS SYN per IP (per minute)'
                            }
                          >
                            <InputNumber
                              min={1}
                              max={60000}
                              placeholder="900"
                              style={{ width: '100%' }}
                            />
                          </FormField>
                          <FormField
                            name={['settings', 'mekoIosBurst']}
                            label={
                              i18n.resolvedLanguage?.startsWith('ru')
                                ? 'Всплеск SYN для iOS'
                                : 'iOS SYN burst'
                            }
                          >
                            <InputNumber
                              min={1}
                              max={1000}
                              placeholder="30"
                              style={{ width: '100%' }}
                            />
                          </FormField>
                        </>
                      ),
                    },
                  ]}
                />
              )}
            </>
          )}
          <FormField
            name={['settings', 'fakeTlsDomain']}
            label={t('pages.inbounds.form.fakeTlsDomain')}
            tooltip={t('pages.inbounds.form.mtprotoFakeTlsDomainHint')}
          >
            <SniSearchInput purpose="fakeTls" placeholder="www.cloudflare.com" />
          </FormField>
          <FormField
            name={['settings', 'throttleMaxConnections']}
            label={t('pages.inbounds.form.mtgThrottleMaxConnections')}
            tooltip={t('pages.inbounds.form.mtgThrottleMaxConnectionsHint')}
          >
            <InputNumber min={0} placeholder="0" style={{ width: '100%' }} />
          </FormField>
          <FormField
            name={['settings', 'routeThroughXray']}
            label={t('pages.inbounds.form.mtgRouteThroughXray')}
            tooltip={routeThroughXrayHint}
            valueProp="checked"
          >
            <Switch />
          </FormField>
          {routeThroughXray && (
            <>
              <FormField
                name={['settings', 'outboundTag']}
                label={t('pages.inbounds.form.mtgRouteOutbound')}
                tooltip={t('pages.inbounds.form.mtgRouteOutboundHint')}
              >
                <Select
                  id="mtprotoOutboundTag"
                  allowClear
                  showSearch
                  loading={outboundTagsLoading}
                  placeholder={t('pages.inbounds.form.mtgRouteOutboundPlaceholder')}
                  options={(outboundTags ?? []).map((tag) => ({ value: tag, label: tag }))}
                />
              </FormField>
              {primaryOutbound && (
                <FormField
                  name={['settings', 'fallbackOutboundTags']}
                  label={
                    ru
                      ? 'Резервные выходы Telegram (Sing-box)'
                      : 'Fallback Telegram outbounds (Sing-box)'
                  }
                  extra={
                    ru
                      ? 'Необязательно. До 3 резервных outbound. Каждые 2 минуты проверяется HTTPS core.telegram.org через каждый выход. При недоступности основного выбирается живой резервный, после восстановления возвращается основной. Работает только в ядрах Sing-box, не в Xray.'
                      : 'Optional: up to 3 backup outbounds. HTTPS core.telegram.org is checked every 2 minutes per route; available backup is used if primary is down. Returns to primary when it recovers. Sing-box cores only.'
                  }
                >
                  <Select
                    mode="multiple"
                    maxCount={3}
                    showSearch
                    options={(outboundTags ?? [])
                      .filter((tag) => tag !== primaryOutbound)
                      .map((tag) => ({ value: tag, label: tag }))}
                  />
                </FormField>
              )}
            </>
          )}
          <Collapse
            items={[
              {
                key: 'advanced',
                label: t('pages.inbounds.form.telemtAdvanced'),
                children: (
                  <>
                    <FormField
                      name={['settings', 'allowLegacyModes']}
                      label={t('pages.inbounds.form.telemtLegacyModes')}
                      tooltip={t('pages.inbounds.form.telemtLegacyModesHint')}
                      valueProp="checked"
                      transform={{ input: (value) => value ?? true }}
                    >
                      <Switch />
                    </FormField>
                    <FormField
                      name={['settings', 'tlsMask']}
                      label={t('pages.inbounds.form.telemtTlsMask')}
                      tooltip={t('pages.inbounds.form.telemtTlsMaskHint')}
                      valueProp="checked"
                      transform={{ input: (value) => value ?? true }}
                    >
                      <Switch />
                    </FormField>
                    <FormField
                      name={['settings', 'tlsEmulation']}
                      label={t('pages.inbounds.form.telemtTlsEmulation')}
                      tooltip={t('pages.inbounds.form.telemtTlsEmulationHint')}
                      valueProp="checked"
                      transform={{ input: (value) => value ?? true }}
                    >
                      <Switch />
                    </FormField>
                    <FormField
                      name={['settings', 'unknownSniAction']}
                      label={t('pages.inbounds.form.telemtUnknownSniAction')}
                      transform={{ input: (value) => value ?? 'mask' }}
                    >
                      <Select
                        options={['mask', 'drop', 'accept', 'reject_handshake'].map((value) => ({
                          value,
                          label: t(`pages.inbounds.form.telemtSni_${value}`),
                        }))}
                      />
                    </FormField>
                    <FormField
                      name={['settings', 'proxyProtocolListener']}
                      label={t('pages.inbounds.form.mtgProxyProtocolListener')}
                      valueProp="checked"
                    >
                      <Switch />
                    </FormField>
                    {proxyProtocolEnabled && (
                      <FormField
                        name={['settings', 'proxyProtocolTrustedCidrs']}
                        label={t('pages.inbounds.form.telemtTrustedProxies')}
                        tooltip={t('pages.inbounds.form.telemtTrustedProxiesHint')}
                        transform={{ input: (value) => value ?? ['127.0.0.0/8', '::1/128'] }}
                      >
                        <Select mode="tags" tokenSeparators={[',', ' ']} />
                      </FormField>
                    )}
                    <FormField
                      name={['settings', 'preferIp']}
                      label={t('pages.inbounds.form.mtgPreferIp')}
                    >
                      <Select
                        allowClear
                        placeholder={t('pages.inbounds.form.telemtAutoIp')}
                        options={[
                          { value: 'prefer-ipv6', label: 'prefer-ipv6' },
                          { value: 'prefer-ipv4', label: 'prefer-ipv4' },
                          { value: 'only-ipv6', label: 'only-ipv6' },
                          { value: 'only-ipv4', label: 'only-ipv4' },
                        ]}
                      />
                    </FormField>
                    <FormField
                      name={['settings', 'debug']}
                      label={t('pages.inbounds.form.mtgDebug')}
                      valueProp="checked"
                    >
                      <Switch />
                    </FormField>
                    <FormField
                      name={['settings', 'publicIpv4']}
                      label={t('pages.inbounds.form.mtgPublicIpv4')}
                      tooltip={t('pages.inbounds.form.mtgPublicIpHint')}
                    >
                      <Input allowClear placeholder="1.2.3.4" />
                    </FormField>
                    <FormField
                      name={['settings', 'publicIpv6']}
                      label={t('pages.inbounds.form.mtgPublicIpv6')}
                      tooltip={t('pages.inbounds.form.mtgPublicIpHint')}
                    >
                      <Input allowClear placeholder="2001:db8::1" />
                    </FormField>
                    <FormField
                      name={['settings', 'maskHost']}
                      label={t('pages.inbounds.form.telemtMaskHost')}
                      tooltip={t('pages.inbounds.form.telemtMaskHostHint')}
                      transform={{ input: (value) => value ?? legacyFronting?.ip ?? '' }}
                    >
                      <Input allowClear placeholder="nginx.example.com" />
                    </FormField>
                    <FormField
                      name={['settings', 'maskPort']}
                      label={t('pages.inbounds.form.telemtMaskPort')}
                      transform={{ input: (value) => value ?? legacyFronting?.port ?? 443 }}
                    >
                      <InputNumber min={1} max={65535} style={{ width: '100%' }} />
                    </FormField>
                    <FormField
                      name={['settings', 'maskProxyProtocol']}
                      label={t('pages.inbounds.form.telemtMaskProxyProtocol')}
                      transform={{
                        input: (value) => value ?? (legacyFronting?.proxyProtocol ? 1 : 0),
                      }}
                    >
                      <Select
                        options={[
                          { value: 0, label: t('pages.inbounds.form.telemtDisabled') },
                          { value: 1, label: 'PROXY v1' },
                          { value: 2, label: 'PROXY v2' },
                        ]}
                      />
                    </FormField>
                  </>
                ),
              },
            ]}
          />
        </>
      )}
    </>
  );
}
