import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Alert, Card, ConfigProvider, Layout, Tabs, message } from 'antd';
import type { TabsProps } from 'antd';
import {
  ApiOutlined,
  AppstoreOutlined,
  ClockCircleOutlined,
  CustomerServiceOutlined,
  LinkOutlined,
  SafetyOutlined,
  UnorderedListOutlined,
} from '@ant-design/icons';

import { ClipboardManager, LanguageManager } from '@/utils';
import { setMessageInstance } from '@/utils/messageBus';
import { useTheme } from '@/hooks/useTheme';
import { partitionProfiles } from './subscriptionProfiles';
import { SubscriptionPings } from './SubLatency';
import SubHeader from './SubHeader';
import SubHero from './SubHero';
import SubLinksTab from './SubLinksTab';
import { telegramProfiles } from './telegramProfiles';
import type { TelegramSubscription } from '@/generated/types';
import {
  buildTelemtEndpoint,
  daysUntil,
  detectPlatform,
  resolveSubStatus,
  sameProfileLinks,
} from './subPageModel';
import './SubPage.css';
import './SubLuna.css';
import LunaBackdrop from './LunaBackdrop';
import { lunaTheme } from './lunaTheme';
import UndergroundBackdrop from './UndergroundBackdrop';
import { undergroundTheme } from './undergroundTheme';
import './SubUnderground.css';

// Keep the first (links) tab eager; load larger, less-used tabs on demand.
const SubAppsTab = lazy(() => import('./SubAppsTab'));
const SubAmneziaWGTab = lazy(() => import('./SubAmneziaWGTab'));
const SubConfigsTab = lazy(() => import('./SubConfigsTab'));
const SubTelegramTab = lazy(() => import('./SubTelegramTab'));

const subData = window.__SUB_PAGE_DATA__ || {};

const sId = subData.sId || '';
const appearance = subData.appearance?.enabled ? subData.appearance : undefined;
const luna = ['luna', 'whitemax'].includes(subData.appearance?.theme ?? '');
const underground = subData.appearance?.theme === 'underground';
const customTheme = luna || underground;
const subTitle = appearance?.title || subData.subTitle || '';
const subSupportUrl = subData.subSupportUrl || '';
const updateHours = Number(subData.subUpdates || 0);
const announce = subData.announce || '';
const linkEmails: string[] = Array.isArray(subData.emails) ? subData.emails : [];
const totalByte = Number(subData.totalByte || 0);
const usedByte =
  Number(subData.usedByte || 0) ||
  Number(subData.downloadByte || 0) + Number(subData.uploadByte || 0);
const expireMs = Number(subData.expire || 0) * 1000;
const clientEmail = [...new Set(linkEmails.filter(Boolean))].join(', ');
const loadedAt = Date.now();

const heroData = {
  status: resolveSubStatus({ enabled: !!subData.enabled, usedByte, totalByte, expireMs }, loadedAt),
  daysLeft: daysUntil(expireMs, loadedAt),
  usedByte,
  totalByte,
  expireMs,
  lastOnlineMs: Number(subData.lastOnline || 0),
  download: subData.download || '0',
  upload: subData.upload || '0',
  used: subData.used || '0',
  total: subData.total || '∞',
  remained: subData.remained || '',
  datepicker: subData.datepicker || 'gregorian',
};

const initialPlatform = detectPlatform(navigator.userAgent, navigator.maxTouchPoints);
const RTL_LANGUAGES = new Set(['fa-IR', 'ar-EG']);

export default function SubPage() {
  const { t } = useTranslation();
  const { isDark, isUltra, antdThemeConfig } = useTheme();
  const [messageApi, messageContextHolder] = message.useMessage();
  useEffect(() => {
    setMessageInstance(messageApi);
  }, [messageApi]);
  const [lang, setLang] = useState<string>(() => LanguageManager.getLanguage('subscription'));
  const [activeTab, setActiveTab] = useState<string>();
  const [profileData, setProfileData] = useState(subData);
  const [profileDenied, setProfileDenied] = useState(false);
  const profileDeniedRef = useRef(false);
  const telemtEndpoint = profileDenied ? '' : buildTelemtEndpoint(window.location.href, sId);
  const [telemtData, setTelemtData] = useState<Partial<TelegramSubscription>>({});
  const [telemtLoading, setTelemtLoading] = useState(() => Boolean(telemtEndpoint));
  const [telemtError, setTelemtError] = useState(() => !telemtEndpoint);
  const {
    subUrl = '',
    subJsonUrl = '',
    subClashUrl = '',
    subFormatMode,
    telegramRemarks,
  } = profileData;
  const { configLinks, amneziaWGConfigs, nodeMs, clientRoutes } = useMemo(
    () => partitionProfiles(profileData.links, profileData.nodeMs ?? [], profileData.clientRoutes),
    [profileData.links, profileData.nodeMs, profileData.clientRoutes],
  );
  const profiles = useMemo(
    () => telegramProfiles(telemtData, profileData.links ?? [], telegramRemarks),
    [telemtData, profileData.links, telegramRemarks],
  );
  const telegramSource =
    profileData.subPingMode === 'off' ||
    profileData.subPingMode === 'server' ||
    profileData.subPing?.telegram === false
      ? 'off'
      : (profileData.subPing?.source ?? 'both');
  const clientFiles = profileData.clientFiles;
  const configCount = configLinks.length + (clientFiles?.length ?? 0);

  useEffect(() => {
    if (!sId) return;

    let disposed = false;
    let request: AbortController | undefined;
    const refreshProfiles = () => {
      if (disposed || document.hidden || request) return;
      const controller = new AbortController();
      request = controller;
      const timeout = window.setTimeout(() => controller.abort(), 8000);
      const url = new URL(window.location.href);
      url.search = new URLSearchParams({ format: 'page-links' }).toString();
      void fetch(url, { cache: 'no-store', signal: controller.signal })
        .then(async (response) => {
          if (disposed || controller.signal.aborted) return;
          if (response.status === 403 || response.status === 404) {
            if (!profileDeniedRef.current) {
              profileDeniedRef.current = true;
              setProfileDenied(true);
              setTelemtData({});
              setTelemtLoading(false);
              setTelemtError(false);
            }
            setProfileData((previous) => (sameProfileLinks(previous, {}) ? previous : {}));
          } else if (response.ok) {
            const data = (await response.json()) as typeof subData;
            if (!disposed && !controller.signal.aborted && Array.isArray(data.links)) {
              if (profileDeniedRef.current) {
                profileDeniedRef.current = false;
                setTelemtLoading(true);
                setTelemtError(false);
                setProfileDenied(false);
              }
              setProfileData((previous) => (sameProfileLinks(previous, data) ? previous : data));
            }
          }
        })
        .catch(() => {})
        .finally(() => {
          window.clearTimeout(timeout);
          request = undefined;
        });
    };
    const interval = window.setInterval(refreshProfiles, 15000);
    window.addEventListener('focus', refreshProfiles);
    document.addEventListener('visibilitychange', refreshProfiles);
    return () => {
      disposed = true;
      window.clearInterval(interval);
      window.removeEventListener('focus', refreshProfiles);
      document.removeEventListener('visibilitychange', refreshProfiles);
      request?.abort();
    };
  }, []);

  // Standalone Telemt profiles are not returned by page-links. Keep their
  // heartbeat and short-lived host probe in sync while the tab is visible.
  const [telegramRevision, refreshTelegram] = useState(0);
  const hasStandalone = useMemo(() => {
    const links = new Set(profileData.links);
    return profiles.some((p) => !links.has(p.link));
  }, [profiles, profileData.links]);
  useEffect(() => {
    if (!hasStandalone || telegramSource === 'off') return;
    const id = window.setInterval(() => {
      if (!document.hidden) refreshTelegram((n) => n + 1);
    }, 120_000);
    return () => window.clearInterval(id);
  }, [hasStandalone, telegramSource]);

  useEffect(() => {
    if (!telemtEndpoint) return;
    const controller = new AbortController();
    const timeout = window.setTimeout(() => {
      if (!profileDeniedRef.current) {
        setTelemtLoading(false);
        setTelemtError(true);
      }
      controller.abort();
    }, 8000);

    void fetch(telemtEndpoint, {
      method: 'GET',
      cache: 'no-store',
      credentials: 'same-origin',
      signal: controller.signal,
    })
      .then(async (response) => {
        if (!response.ok) {
          throw new Error(`Telemt subscription request failed with ${response.status}`);
        }
        return (await response.json()) as TelegramSubscription;
      })
      .then((data) => {
        if (controller.signal.aborted || profileDeniedRef.current) return;
        setTelemtData(data);
        setTelemtError(false);
      })
      .catch((error: unknown) => {
        if (
          !controller.signal.aborted &&
          !profileDeniedRef.current &&
          !(error instanceof DOMException && error.name === 'AbortError')
        ) {
          setTelemtData({});
          setTelemtError(true);
        }
      })
      .finally(() => {
        window.clearTimeout(timeout);
        if (!controller.signal.aborted) {
          setTelemtLoading(false);
        }
      });

    return () => {
      window.clearTimeout(timeout);
      controller.abort();
    };
  }, [telemtEndpoint, telegramSource, telegramRevision]);

  const onLangChange = useCallback((next: string) => {
    setLang(next);
    LanguageManager.setLanguage(next, 'subscription');
  }, []);

  const copy = useCallback(
    async (value: string, toast?: string) => {
      if (!value) return;
      const ok = await ClipboardManager.copyText(value);
      if (ok) messageApi.success(toast ?? t('copied'));
    },
    [t, messageApi],
  );

  const open = useCallback((url: string) => {
    if (url) window.open(url, '_blank', 'noopener,noreferrer');
  }, []);

  const openAmneziaWG = useCallback(() => setActiveTab('amneziawg'), []);

  const tabs = useMemo(() => {
    const items: NonNullable<TabsProps['items']> = [];
    if (subUrl || subJsonUrl || subClashUrl) {
      items.push({
        key: 'subscription',
        icon: <LinkOutlined aria-hidden />,
        label: t('subscription.tabLinks'),
        children: (
          <SubLinksTab
            subUrl={subUrl}
            subJsonUrl={subJsonUrl}
            subFormatMode={subFormatMode}
            subClashUrl={subClashUrl}
            onCopy={copy}
          />
        ),
      });
    }
    if (amneziaWGConfigs.size > 0) {
      items.push({
        key: 'amneziawg',
        icon: <SafetyOutlined aria-hidden />,
        label: 'AmneziaWG',
        children: (
          <Suspense fallback={<div className="sub-muted">{t('loading')}</div>}>
            <SubAmneziaWGTab configs={amneziaWGConfigs} onCopy={copy} />
          </Suspense>
        ),
      });
    }
    if (subUrl) {
      items.push({
        key: 'apps',
        icon: <AppstoreOutlined aria-hidden />,
        label: t('subscription.tabApps'),
        children: (
          <Suspense fallback={<div className="sub-muted">{t('loading')}</div>}>
            <SubAppsTab
              subUrl={subUrl}
              profileName={subTitle || sId}
              initialPlatform={initialPlatform}
              onOpenAmneziaWG={amneziaWGConfigs.size > 0 ? openAmneziaWG : undefined}
            />
          </Suspense>
        ),
      });
    }
    if (!profileDenied && (profiles.length > 0 || telemtLoading || telemtError)) {
      items.push({
        key: 'telemt',
        icon: <ApiOutlined />,
        label: 'Telegram Proxy',
        children: (
          <Suspense fallback={<div className="sub-muted">{t('loading')}</div>}>
            <SubTelegramTab
              profiles={profiles}
              loading={telemtLoading}
              error={telemtError}
              onCopy={copy}
              onOpen={open}
            />
          </Suspense>
        ),
      });
    }
    if (configCount > 0) {
      items.push({
        key: 'configs',
        icon: <UnorderedListOutlined aria-hidden />,
        label: (
          <>
            {t('subscription.tabConfigs')}
            <span className="sub-tab-count">{configCount}</span>
          </>
        ),
        children: (
          <Suspense fallback={<div className="sub-muted">{t('loading')}</div>}>
            <SubConfigsTab links={configLinks} clientFiles={clientFiles} onCopy={copy} />
          </Suspense>
        ),
      });
    }
    return items;
  }, [
    t,
    copy,
    open,
    openAmneziaWG,
    subUrl,
    subJsonUrl,
    subClashUrl,
    subFormatMode,
    amneziaWGConfigs,
    configLinks,
    clientFiles,
    configCount,
    profiles,
    telemtLoading,
    telemtError,
    profileDenied,
  ]);

  const direction = RTL_LANGUAGES.has(lang) ? 'rtl' : 'ltr';
  const pageClass = [
    'subscription-page',
    (customTheme || isDark) && 'is-dark',
    !customTheme && isUltra && 'is-ultra',
    luna && 'sub-luna',
    underground && 'sub-underground',
  ]
    .filter(Boolean)
    .join(' ');

  const subscriptionStyle = {
    ...(appearance && !customTheme ? { '--sub-accent': appearance.accent } : {}),
    colorScheme: customTheme || isDark ? 'dark' : 'light',
  } as React.CSSProperties;

  return (
    <ConfigProvider
      theme={underground ? undergroundTheme() : luna ? lunaTheme() : antdThemeConfig}
      direction={direction}
    >
      {messageContextHolder}
      <Layout className={pageClass} dir={direction} style={subscriptionStyle}>
        {underground && <UndergroundBackdrop />}
        {luna && <LunaBackdrop />}
        <Layout.Content className="sub-content">
          <Card className="sub-card">
            <SubHeader
              title={subTitle}
              description={appearance?.description}
              isDark={customTheme || isDark}
              isLuna={luna}
              logoURL={appearance?.logoURL}
              sId={sId}
              email={clientEmail}
              lang={lang}
              onLangChange={onLangChange}
            />
            {announce && <Alert type="info" showIcon title={announce} className="sub-announce" />}
            <SubHero {...heroData} lang={lang} />
            <SubscriptionPings
              mode={profileDenied ? 'off' : (profileData.subPingMode ?? 'both')}
              options={profileData.subPing}
              hasSelectedProfiles={
                (configCount > 0 && profileData.subPing?.configs !== false) ||
                (amneziaWGConfigs.size > 0 && profileData.subPing?.amnezia !== false) ||
                (profiles.length > 0 && profileData.subPing?.telegram !== false)
              }
              telegram={profiles}
              showSummary={!!sId}
              routes={clientRoutes}
              nodeMs={nodeMs}
              files={clientFiles}
            >
              {tabs.length > 0 && (
                <Tabs
                  className="sub-tabs"
                  tabBarGutter={16}
                  items={tabs}
                  activeKey={tabs.some(({ key }) => key === activeTab) ? activeTab : tabs[0].key}
                  onChange={setActiveTab}
                />
              )}
            </SubscriptionPings>
            {(updateHours > 0 || subSupportUrl) && (
              <footer className="sub-footer">
                {updateHours > 0 && (
                  <span>
                    <ClockCircleOutlined aria-hidden />
                    {t('subscription.updateInterval', { hours: updateHours })}
                  </span>
                )}
                {subSupportUrl && (
                  <a href={subSupportUrl} target="_blank" rel="noopener noreferrer">
                    <CustomerServiceOutlined aria-hidden />
                    {t('subscription.support')}
                  </a>
                )}
              </footer>
            )}
          </Card>
        </Layout.Content>
      </Layout>
    </ConfigProvider>
  );
}
