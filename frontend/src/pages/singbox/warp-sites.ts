import gemini from '../../../../internal/web/service/warp_gemini.json';
import { parseTokens } from '@/lib/xray/geoTokens';
import { warpMasqueDefaults, warpTransportOptions } from './masque-settings';
import { uniqueTag } from './share-links';
import { object, records, type ConfigObject } from './simple-settings';

export const WARP_SITES = 'panel-basic:warp-sites';
export const WARP_SNIFF = 'panel-basic:warp-sniff';

// Keep the preset independent of the installed GeoSite edition and avoid
// routing unrelated Google properties, sign-in or the entire CDN through WARP.
export const geminiDomains = [...gemini.original, ...gemini.additional];

export interface WarpSitesForm {
  gemini: boolean;
  domains: string;
  geo: string;
  tag: string;
  sniff: boolean;
  transport?: string;
}

export function warpTransport(config: ConfigObject, tag: string) {
  if (!tag) return 'auto';
  const endpoint = records(config.endpoints).find((row) => row.type === 'warp' && row.tag === tag);
  return endpoint?.mode === 'masque' ? String(object(endpoint.masque).vhttp || 'auto') : undefined;
}

function strings(value: unknown): string[] {
  return Array.isArray(value)
    ? value.filter((v): v is string => typeof v === 'string')
    : typeof value === 'string'
      ? [value]
      : [];
}

// A sniff action scoped to the gateway, another listener or just one network
// does not cover both TLS and QUIC for the other clients.
function coversWebTraffic(rule: ConfigObject): boolean {
  if (rule.action !== 'sniff' || rule.enabled === false || rule.invert) return false;
  const fields = [
    'action',
    'enabled',
    'comment',
    'sniffer',
    'port',
    'timeout',
    'override_destination',
    'invert',
  ];
  if (Object.keys(rule).some((key) => !fields.includes(key))) return false;
  const protocols = strings(rule.sniffer);
  if (protocols.length && !['http', 'tls', 'quic'].every((p) => protocols.includes(p)))
    return false;
  if (rule.port == null) return true;
  const ports = Array.isArray(rule.port)
    ? rule.port.map(String)
    : String(rule.port).split(/[,\s]+/);
  return ports.length === 0 || (ports.includes('80') && ports.includes('443'));
}

// A specific route to an unrelated domain need not change position. Leave
// dynamic conditions (GeoSite, IP, regex, etc.) as potential matches.
function mayOverlap(rule: ConfigObject, sites: ConfigObject): boolean {
  const names = strings(rule.domain);
  const suffixes = strings(rule.domain_suffix);
  if ((!names.length && !suffixes.length) || rule.invert || strings(sites.routingGeoDomains).length)
    return true;
  if (
    [
      'domain_regex',
      'domain_keyword',
      'ip_cidr',
      'rule_set',
      'routingGeoDomains',
      'routingGeoIPs',
    ].some((key) => strings(rule[key]).length)
  )
    return true;
  const under = (host: string, suffix: string) => host === suffix || host.endsWith('.' + suffix);
  return strings(sites.domain_suffix).some((site) => {
    const host = site.toLowerCase().replace(/^\./, '');
    return (
      names.some((name) => under(name.toLowerCase(), host)) ||
      suffixes.some((s) => {
        const suffix = s.toLowerCase().replace(/^\./, '');
        return under(host, suffix) || under(suffix, host);
      })
    );
  });
}

function warpPlacement(config: ConfigObject, sites?: ConfigObject) {
  const rules = records(object(config.route).rules);
  const old = rules.find((r) => r.comment === WARP_SITES);
  const sniff = rules.find((r) => r.comment === WARP_SNIFF);
  const others = rules.filter((r) => r.comment !== WARP_SNIFF && r.comment !== WARP_SITES);
  const blocked = new Set(
    records(config.outbounds)
      .filter((r) => r.type === 'block')
      .map((r) => r.tag),
  );
  const firstRoute = others.findIndex((r) => {
    const protocols = strings(r.protocol);
    return (
      r.enabled !== false &&
      (r.action ?? 'route') === 'route' &&
      !blocked.has(r.outbound) &&
      !r.ip_is_private &&
      !(protocols.length === 1 && protocols[0] === 'dns') &&
      mayOverlap(r, sites ?? old ?? { domain_suffix: geminiDomains })
    );
  });
  const oldIndex = old
    ? rules.slice(0, rules.indexOf(old)).filter((r) => r.comment !== WARP_SNIFF).length
    : others.length;
  const index = firstRoute < 0 ? oldIndex : Math.min(oldIndex, firstRoute);
  return {
    old,
    sniff,
    others,
    index,
    earlierRoute: old && index < oldIndex ? rules.indexOf(others[index]) : -1,
    hasSniff: others.slice(0, index).some(coversWebTraffic),
    managedSniffReady:
      !!old && !!sniff && rules.indexOf(sniff) < rules.indexOf(old) && coversWebTraffic(sniff),
  };
}

export function readWarpSites(config: ConfigObject) {
  const tags = records(config.endpoints)
    .filter((row) => row.type === 'warp' && typeof row.tag === 'string' && row.tag)
    .map((row) => String(row.tag));
  const { old: rule, sniff, hasSniff, managedSniffReady, earlierRoute } = warpPlacement(config);
  const domains = strings(rule?.domain_suffix);
  const useGemini = !rule || gemini.original.every((name) => domains.includes(name));
  const tag = String(rule?.outbound ?? '');
  const form: WarpSitesForm = {
    gemini: useGemini,
    tag: tags.includes(tag) ? tag : (tags[0] ?? ''),
    domains: domains.filter((d) => !useGemini || !geminiDomains.includes(d)).join('\n'),
    geo: strings(rule?.routingGeoDomains).join(', '),
    sniff: !hasSniff && (!rule || (!!sniff && (rule.enabled === false || sniff.enabled !== false))),
  };
  return {
    form,
    tags,
    configured: !!rule,
    active: !!rule && rule.enabled !== false,
    hasSniff,
    sniffReady: hasSniff || managedSniffReady,
    earlierRoute,
    missing: !!rule && !tags.includes(tag),
  };
}

function siteDomain(raw: string): string {
  const domain = raw
    .trim()
    .toLowerCase()
    .replace(/^\*?\./, '')
    .replace(/\.$/, '');
  const labels = domain.split('.');
  if (
    labels.length < 2 ||
    domain.length > 253 ||
    /^\d+$/.test(labels.at(-1) ?? '') ||
    labels.some((label) => !/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(label))
  )
    throw new Error('Укажите домен без протокола, пути и порта. Например, example.org');
  return domain;
}

export function warpMatchers(form: WarpSitesForm) {
  const domains = new Set(form.gemini ? geminiDomains : []);
  for (const raw of form.domains.split(/[\s,;]+/).filter(Boolean)) domains.add(siteDomain(raw));
  const geo = [...new Set(parseTokens(form.geo))];
  for (const token of geo) {
    if (
      !/^(?:geosite:|ext:[\w-][\w.-]*\.dat:)[a-z0-9_][a-z0-9_.-]*(?:@!?[a-z0-9_.-]+)*$/i.test(token)
    )
      throw new Error(
        'Выберите категорию в базе GeoSite или укажите geosite:имя либо ext:файл.dat:имя.',
      );
  }
  if (!domains.size && !geo.length)
    throw new Error('Выберите Gemini, укажите хотя бы один домен или категорию GeoSite.');
  return {
    ...(domains.size ? { domain_suffix: [...domains] } : {}),
    ...(geo.length ? { routingGeoDomains: geo } : {}),
  };
}

// Preserve existing ACLs, DNS handling, private destinations and route.final.
// Place a new site rule before broad routes, including an inbound's default exit.
export function putWarpSites(
  config: ConfigObject,
  form: WarpSitesForm,
  reserved: string[] = [],
): ConfigObject {
  const matchers = warpMatchers(form);
  const endpoints = records(config.endpoints);
  if (form.tag && !endpoints.some((row) => row.type === 'warp' && row.tag === form.tag))
    throw new Error('Выбранное подключение WARP больше не существует.');
  const tag =
    form.tag ||
    uniqueTag('warp-sites', [
      ...reserved,
      ...[...endpoints, ...records(config.outbounds)].map((item) => String(item.tag)),
    ]);
  if (!form.tag) endpoints.push(warpMasqueDefaults(tag));
  if (form.transport && form.transport !== warpTransport(config, form.tag)) {
    const i = endpoints.findIndex((row) => row.type === 'warp' && row.tag === tag);
    const endpoint = endpoints[i];
    if (
      endpoint?.mode !== 'masque' ||
      !warpTransportOptions.some((item) => item.value === form.transport)
    )
      throw new Error('Проверьте транспорт WARP.');
    endpoints[i] = { ...endpoint, masque: { ...object(endpoint.masque), vhttp: form.transport } };
  }
  const route = object(config.route);
  const { old, others, index, hasSniff } = warpPlacement(config, matchers);
  if (old?.invert)
    throw new Error('В правиле WARP задано обратное условие. Проверьте параметр invert в JSON.');
  const managed: ConfigObject[] = [];
  if (form.sniff && !hasSniff)
    managed.push({
      comment: WARP_SNIFF,
      action: 'sniff',
      port: [80, 443],
      sniffer: ['http', 'tls', 'quic'],
      enabled: true,
    });
  // Keep manually added scope (inbound, users, networks) when repairing the preset.
  const scope = { ...old };
  delete scope.domain_suffix;
  delete scope.routingGeoDomains;
  managed.push({
    ...scope,
    comment: WARP_SITES,
    action: 'route',
    outbound: tag,
    enabled: true,
    ...matchers,
  });
  others.splice(index, 0, ...managed);
  return {
    ...config,
    endpoints,
    route: { ...route, rules: others },
  };
}

export function pauseWarpSites(config: ConfigObject): ConfigObject {
  const route = object(config.route);
  const rules = records(route.rules).map((r) =>
    r.comment === WARP_SITES || r.comment === WARP_SNIFF ? { ...r, enabled: false } : r,
  );
  return { ...config, route: { ...route, rules } };
}
