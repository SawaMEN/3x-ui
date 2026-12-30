import type { ClientPingRoute } from '@/lib/clientPing';
import { amneziawgConfigFromLink } from '@/lib/xray/inbound-link';
import { isTelegramProxyLink } from './telegramProfiles';

export function pingProfileGroup(link: string) {
  if (/^(?:vpn|amneziawg|awg):\/\//i.test(link)) return 'amnezia';
  if (isTelegramProxyLink(link)) return 'telegram';
  return 'configs';
}

// The page is an inventory, independent of the import format chosen by an app.
// Endpoints with identical remarks are distinct. Only collapse exact repeats.
export function partitionProfiles(
  links: string[] = [],
  latency: number[] = [],
  routes: SubPageData['clientRoutes'] = [],
) {
  const clientRoutes = new Map<string, ClientPingRoute>();
  const nodeMs = new Map<string, number>();
  const amneziaWGConfigs = new Map<string, string>();
  const configs = new Set<string>();
  for (const [index, raw] of links.entries()) {
    for (const line of raw.split(/\r?\n/)) {
      const link = line.trim();
      if (!link || configs.has(link) || amneziaWGConfigs.has(link)) continue;
      // Keep measurements for profiles with a dedicated tab, too.
      if (latency[index] > 0) nodeMs.set(link, latency[index]);
      const route = routes?.[index];
      if (route) clientRoutes.set(link, route);
      const group = pingProfileGroup(link);
      if (group === 'telegram') continue;
      if (group === 'amnezia') {
        // vpn:// may already be a compressed Amnezia VPN access key.
        amneziaWGConfigs.set(link, amneziawgConfigFromLink(link));
        continue;
      }
      configs.add(link);
    }
  }
  return { configLinks: Array.from(configs), amneziaWGConfigs, nodeMs, clientRoutes };
}
