import { parseTokens } from '@/lib/xray/geoTokens';
import { warpMasqueDefaults } from './masque-settings';
import { uniqueTag } from './share-links';
import { object, records, type ConfigObject } from './simple-settings';

export const WARP_SITES = 'panel-basic:warp-sites';
export const WARP_SNIFF = 'panel-basic:warp-sniff';

// Keep the preset independent of the installed GeoSite edition and avoid
// routing unrelated Google properties, sign-in or the entire CDN through WARP.
export const geminiDomains = [
  'gemini.google.com',
  'aistudio.google.com',
  'generativelanguage.googleapis.com',
  'proactivebackend-pa.googleapis.com',
  'alkalimakersuite-pa.clients6.google.com',
  'makersuite.google.com',
];

export interface WarpSitesForm {
  gemini: boolean;
  domains: string;
  geo: string;
  tag: string;
  sniff: boolean;
}

function strings(value: unknown): string[] {
  return Array.isArray(value)
    ? value.filter((v): v is string => typeof v === 'string')
    : typeof value === 'string'
      ? [value]
      : [];
}

export function readWarpSites(config: ConfigObject) {
  const tags = records(config.endpoints)
    .filter((row) => row.type === 'warp' && typeof row.tag === 'string' && row.tag)
    .map((row) => String(row.tag));
  const rules = records(object(config.route).rules);
  const rule = rules.find((r) => r.comment === WARP_SITES);
  const domains = strings(rule?.domain_suffix);
  const gemini = !rule || geminiDomains.every((name) => domains.includes(name));
  const tag = String(rule?.outbound ?? '');
  const managedSniff = rules.some((r) => r.comment === WARP_SNIFF);
  const hasSniff = rules.some(
    (r) => r.action === 'sniff' && r.enabled !== false && r.comment !== WARP_SNIFF,
  );
  const form: WarpSitesForm = {
    gemini,
    tag: tags.includes(tag) ? tag : (tags[0] ?? ''),
    domains: domains.filter((d) => !gemini || !geminiDomains.includes(d)).join('\n'),
    geo: strings(rule?.routingGeoDomains).join(', '),
    sniff: managedSniff || (!rule && !hasSniff),
  };
  return {
    form,
    tags,
    configured: !!rule,
    active: !!rule && rule.enabled !== false,
    hasSniff,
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
  const { tags } = readWarpSites(config);
  if (form.tag && !tags.includes(form.tag))
    throw new Error('Выбранное подключение WARP больше не существует.');
  const endpoints = records(config.endpoints);
  const tag =
    form.tag ||
    uniqueTag('warp-sites', [
      ...reserved,
      ...[...endpoints, ...records(config.outbounds)].map((item) => String(item.tag)),
    ]);
  const route = object(config.route);
  const rules = records(route.rules).filter((r) => r.comment !== WARP_SNIFF);
  const old = rules.findIndex((r) => r.comment === WARP_SITES);
  const others = rules.filter((r) => r.comment !== WARP_SITES);
  const firstRoute = others.findIndex(
    (r) =>
      r.enabled !== false &&
      (r.action ?? 'route') === 'route' &&
      !r.ip_is_private &&
      r.protocol !== 'dns' &&
      !(Array.isArray(r.protocol) && r.protocol.includes('dns')),
  );
  const index = old >= 0 ? old : firstRoute < 0 ? others.length : firstRoute;
  const managed: ConfigObject[] = [];
  if (form.sniff)
    managed.push({ comment: WARP_SNIFF, action: 'sniff', port: [80, 443], enabled: true });
  managed.push({ comment: WARP_SITES, action: 'route', outbound: tag, enabled: true, ...matchers });
  others.splice(index, 0, ...managed);
  return {
    ...config,
    ...(form.tag ? {} : { endpoints: [...endpoints, warpMasqueDefaults(tag)] }),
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
