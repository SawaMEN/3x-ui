import { ObjectUtil } from '@/utils';
import type {
  SubProfileMode,
  SubHostSortMode,
  SubPingMode,
  SubPingMethod,
  SubPingStyle,
  SubPingSource,
  SubscriptionTheme,
} from '@/schemas/setting';

export class AllSetting {
  coreType: 'xray' | 'sing-box' | 'sing-box-upstream' = 'sing-box';
  webListen = '';
  webDomain = '';
  webPort = 2053;
  webCertFile = '';
  webKeyFile = '';
  rootRedirectEnable = false;
  rootRedirectURL = 'https://www.wikipedia.org/';
  subTelegramLocalEnable = true;
  subTelegramRemoteEnable = true;
  subTelegramWebEnable = true;
  subPingMode: SubPingMode = 'both';
  subPingSource: SubPingSource = 'both';
  subPingMethod: SubPingMethod = 'median';
  subPingStyle: SubPingStyle = 'signal';
  subPingInterval = 60;
  subPingAmneziaEnable = true;
  subPingTelegramEnable = true;
  subPingConfigsEnable = true;
  subAppearanceTheme: SubscriptionTheme = 'classic';
  subAppearanceEnable = false;
  subAppearanceTitle = '';
  subAppearanceDescription = '';
  subAppearanceLogoURL = '';
  subAppearanceAccent = '#808080';
  subPublicURL = '';
  subAllowedDomains = '';
  subRestrictDomains = false;
  subCDNEnable = false;
  webBasePath = '/';
  sessionMaxAge = 360;
  trustedProxyCIDRs = '127.0.0.1/32,::1/128';
  realityScanCandidates =
    'www.cloudflare.com:443,www.microsoft.com:443,www.amazon.com:443,aws.amazon.com:443,www.samsung.com:443,www.nvidia.com:443,www.amd.com:443,www.intel.com:443,www.sony.com:443,dl.google.com:443';
  ipLimitAllowlist = '';
  panelOutbound = '';
  pageSize = 25;
  expireDiff = 0;
  trafficDiff = 0;
  remarkTemplate = '{{INBOUND}}-{{EMAIL}}|📊{{TRAFFIC_LEFT}}|⏳{{DAYS_LEFT}}D';
  subShowIdentityOnAllLinks = false;
  subInfoNodeEnable = false;
  subHostSortMode: SubHostSortMode = 'inbound-first';
  subCalendarExpireInclusive = false;
  subExpiredTemplate = '⛔ {{EMAIL}} | Expired: {{EXPIRE_DATE}}';
  subTrafficDepletedTemplate =
    '🚫 {{EMAIL}} | Traffic Depleted | {{TRAFFIC_USED}}/{{TRAFFIC_TOTAL}}';
  datepicker: 'gregorian' | 'jalalian' = 'gregorian';
  tgBotEnable = false;
  tgBotToken = '';
  tgBotAPIServer = '';
  tgBotChatId = '';
  tgRunTime = '@daily';
  tgBotBackup = false;
  tgCpu = 80;
  tgMemory = 80;
  tgLang = 'en-US';
  twoFactorEnable = false;
  twoFactorToken = '';
  xrayTemplateConfig = '';
  happLinkEnable = false;
  subEnable = true;
  subFormatMode = 'both';
  subDefaultFormat = 'auto';
  subJsonEnable = false;
  subJsonAutoDetect = false;
  subJsonAlwaysArray = false;
  subJsonUserAgentRegex = '';
  subClashAutoDetect = false;
  subClashUserAgentRegex = '';
  subTitle = '';
  subSupportUrl = '';
  subProfileMode: SubProfileMode = 'none';
  subProfileUrl = '';
  subAnnounce = '';
  subEnableRouting = false;
  subRoutingRules = '';
  subIncyEnableRouting = false;
  subIncyRoutingRules = '';
  subListen = '';
  subPort = 2096;
  subPath = '/sub/';
  subJsonPath = '/json/';
  subClashEnable = false;
  subClashPath = '/clash/';
  subDomain = '';
  externalTrafficInformEnable = false;
  externalTrafficInformURI = '';
  restartXrayOnClientDisable = true;
  subCertFile = '';
  subKeyFile = '';
  subUpdates = 12;
  subEncrypt = true;
  subURI = '';
  subJsonURI = '';
  subClashURI = '';
  subClashEnableRouting = false;
  subClashRules = '';
  subClashRemoteDNS = false;
  subJsonMux = '';
  subJsonRules = '';
  subJsonRoutingRules = '';
  subJsonDns = '';
  subJsonFinalMask = '';
  subJsonObservatory = '';
  subThemeDir = '';
  subHideSettings = false;
  subHappAutoDetect = false;
  subHappProviderId = '';
  subHappNewUrl = '';
  subHappFallbackUrl = '';
  subHappSubInfoColor = 'blue';
  subHappSubInfoText = '';
  subHappSubInfoButtonText = '';
  subHappSubInfoButtonLink = '';
  subHappSubExpire = false;
  subHappSubExpireButtonLink = '';
  subHappNotificationExpire = false;
  subHappNoLimit = false;
  subHappAlwaysHwid = false;
  subHappTunMode = '';
  subHappTunType = '';
  subHappExcludeRoutes = '';
  subHappExcludeApns = false;
  subHappColorProfile = '';
  subHappPingType = '';
  subHappAutoConnect = false;
  subHappAutoConnectType = 'lowestdelay';
  subHappPerAppMode = 'off';
  subHappPerAppList = '';

  timeLocation = 'Local';

  ldapEnable = false;
  ldapHost = '';
  ldapPort = 389;
  ldapUseTLS = false;
  ldapInsecureSkipVerify = false;
  ldapBindDN = '';
  ldapPassword = '';
  ldapBaseDN = '';
  ldapUserFilter = '(objectClass=person)';
  ldapUserAttr = 'mail';
  ldapVlessField = 'vless_enabled';
  ldapSyncCron = '@every 1m';
  ldapFlagField = '';
  ldapTruthyValues = 'true,1,yes,on';
  ldapInvertFlag = false;
  ldapInboundTags = '';
  ldapAutoCreate = false;
  ldapAutoDelete = false;
  ldapDefaultTotalGB = 0;
  ldapDefaultExpiryDays = 0;
  ldapDefaultLimitIP = 0;
  tgEnabledEvents = 'login.attempt,cpu.high';
  smtpEnable = false;
  smtpHost = '';
  smtpPort = 587;
  smtpUsername = '';
  smtpPassword = '';
  smtpFrom = '';
  smtpFromName = '';
  smtpTo = '';
  smtpEncryptionType = 'starttls';
  smtpEnabledEvents = 'login.attempt,cpu.high';
  smtpCpu = 80;
  smtpMemory = 80;
  outboundDownThreshold = 3;
  nodeDownThreshold = 1;
  hasTgBotToken = false;
  hasTwoFactorToken = false;
  hasLdapPassword = false;
  hasApiToken = false;
  hasWarpSecret = false;
  hasNordSecret = false;
  hasSmtpPassword = false;
  clearTgBotToken = false;
  clearLdapPassword = false;
  clearSmtpPassword = false;

  constructor(data?: unknown) {
    if (data != null) {
      ObjectUtil.cloneProps(this, data);
      if ((data as { subAppearanceTheme?: string }).subAppearanceTheme === 'whitemax') {
        this.subAppearanceTheme = 'luna';
      }
    }
    // Legacy settings with a custom URL retain it until an explicit mode is saved.
    if (
      typeof data === 'object' &&
      data !== null &&
      (!('subProfileMode' in data) || data.subProfileMode === undefined) &&
      this.subProfileUrl.trim() !== ''
    ) {
      this.subProfileMode = 'custom';
    }
    const cpu = Math.round(Number(this.tgCpu));
    this.tgCpu = Number.isFinite(cpu) ? Math.min(100, Math.max(0, cpu)) : 80;
    const threshold = Math.round(Number(this.outboundDownThreshold));
    this.outboundDownThreshold = Number.isFinite(threshold)
      ? Math.min(100, Math.max(1, threshold))
      : 3;
    const nodeThreshold = Math.round(Number(this.nodeDownThreshold));
    this.nodeDownThreshold = Number.isFinite(nodeThreshold)
      ? Math.min(100, Math.max(1, nodeThreshold))
      : 1;
  }

  equals(other: AllSetting): boolean {
    return ObjectUtil.equals(this, other);
  }
}
