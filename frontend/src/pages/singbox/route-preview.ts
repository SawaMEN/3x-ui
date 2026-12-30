import { object, records, type ConfigObject } from './simple-settings';

type Query = { destination: string; port: number; network: string; inbound: string };
type Result = { index?: number; target?: string; unknown?: string };
const list = (v: unknown) => (Array.isArray(v) ? v : v == null ? [] : [v]).map(String);
const supported = new Set([
  'action',
  'outbound',
  'enabled',
  'comment',
  'type',
  'invert',
  'inbound',
  'network',
  'port',
  'port_range',
  'domain',
  'domain_suffix',
  'domain_keyword',
  'routingGeoDomains',
  'ip_cidr',
]);

function ipv4(value: string) {
  const parts = value.split('.');
  if (parts.length !== 4 || parts.some((p) => !/^\d{1,3}$/.test(p) || Number(p) > 255)) return null;
  return parts.reduce((n, octet) => n * 256 + Number(octet), 0);
}

// A preview of the editable rules, never a request to the Xray routing API.
// Stop at the first possible match that would require runtime data.
export function previewRoute(config: ConfigObject, input: Query): Result {
  const route = object(config.route);
  const target = input.destination.trim().toLowerCase().replace(/\.$/, '');
  const ip = ipv4(target);
  const rules = records(route.rules);
  for (const [index, rule] of rules.entries()) {
    if (rule.enabled === false) continue;
    // Sniffing provides a hostname and continues rule evaluation. A named
    // query supplies that hostname already. An IP alone cannot predict SNI.
    if (rule.action === 'sniff' && ip === null && !target.includes(':')) continue;
    const uncertain = (unknown: string) => ({ index, unknown });
    if (rule.type === 'logical') return uncertain('Логическое правило');
    const network = list(rule.network);
    const inbound = list(rule.inbound);
    const ports = list(rule.port);
    const ranges = list(rule.port_range);
    const matchPort =
      !(ports.length || ranges.length) ||
      ports.includes(String(input.port)) ||
      ranges.some((range) => {
        const [from, to] = range.split(':');
        return input.port >= Number(from || 1) && input.port <= Number(to || 65535);
      });
    const staticMatch =
      (!network.length || network.includes(input.network)) &&
      matchPort &&
      (!inbound.length || !input.inbound || inbound.includes(input.inbound));
    let matches = staticMatch;
    if (staticMatch) {
      if (inbound.length && !input.inbound) return uncertain('Укажите входящее подключение');
      const unsupported = Object.keys(rule).find(
        (key) =>
          !supported.has(key) &&
          rule[key] != null &&
          (!Array.isArray(rule[key]) || rule[key].length > 0),
      );
      if (unsupported) return uncertain('Условие ' + unsupported);
      const domains = list(rule.domain);
      const suffixes = list(rule.domain_suffix);
      const words = list(rule.domain_keyword);
      const cidrs = list(rule.ip_cidr);
      const geoDomains = list(rule.routingGeoDomains);
      if (domains.length || suffixes.length || words.length || cidrs.length || geoDomains.length) {
        matches =
          ip === null &&
          !target.includes(':') &&
          (domains.some((d) => target === d.toLowerCase()) ||
            suffixes.some((s) => {
              const suffix = s.toLowerCase();
              return suffix.startsWith('.')
                ? target.endsWith(suffix)
                : target === suffix || target.endsWith('.' + suffix);
            }) ||
            words.some((w) => target.includes(w.toLowerCase())));
        if (!matches && cidrs.length) {
          if (ip === null)
            return uncertain('Для IP-правила нужен IPv4-адрес или разрешение имени ядром');
          for (const cidr of cidrs) {
            const [base, bits = '32'] = cidr.split('/');
            const address = ipv4(base);
            if (address === null || !/^\d+$/.test(bits) || Number(bits) > 32)
              return uncertain('Проверка сети ' + cidr);
            const size = 2 ** (32 - Number(bits));
            if (Math.floor(address / size) === Math.floor(ip / size)) matches = true;
          }
        }
        // GeoSite is expanded into the same group of OR-ed domain matchers.
        if (!matches && geoDomains.length) return uncertain('Условие GeoSite');
      }
    }
    if (rule.invert ? matches : !matches) continue;
    if (rule.action === 'reject') return { index, target: 'Блокировка' };
    if ((rule.action || 'route') === 'route' && typeof rule.outbound === 'string' && rule.outbound)
      return { index, target: rule.outbound };
    return uncertain('Действие ' + String(rule.action || 'route'));
  }
  const fallback = route.final || records(config.outbounds)[0]?.tag;
  return fallback ? { target: String(fallback) } : { unknown: 'Нет явного выхода по умолчанию' };
}
