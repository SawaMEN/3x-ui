import { useQuery } from '@tanstack/react-query';
import { HttpUtil } from '@/utils';

const SERVER_PROTOCOLS = new Set(['fptn', 'openflux', 'trusttunnel', 'vetroff']);
const SHARED_PROTOCOLS = new Set([
  'vless',
  'vmess',
  'trojan',
  'shadowsocks',
  'anytls',
  'naive',
  'naiveproxy',
  'shadowtls',
  'masque',
  'trusttunnel',
  'vetroff',
]);

export function sharedLoopbackLink(inbound?: { protocol?: string; listen?: string } | null) {
  const listen = inbound?.listen?.trim();
  return (
    !!listen &&
    (listen === '::1' || listen === '127.0.0.1' || /^127\./.test(listen)) &&
    SHARED_PROTOCOLS.has(inbound?.protocol ?? '')
  );
}

export function usesServerLinks(inbound?: { protocol?: string; listen?: string } | null) {
  return SERVER_PROTOCOLS.has(inbound?.protocol ?? '') || sharedLoopbackLink(inbound);
}

export async function fetchScopedLinks(id: number, email?: string) {
  const query = email ? 'email=' + encodeURIComponent(email) : 'all=1';
  const response = await HttpUtil.get(`/panel/api/inbounds/get/${id}/links?${query}`);
  if (!response?.success) throw new Error(response?.msg || 'Cannot export connection');
  return (Array.isArray(response.obj) ? response.obj : []).filter(
    (link): link is string => typeof link === 'string',
  );
}

export function useServerLinks(
  open: boolean,
  id?: number,
  protocol?: string,
  email?: string,
  shared = false,
) {
  return useQuery({
    queryKey: ['inbound-server-links', id, protocol, email, shared],
    enabled: open && !!id && (shared || (!!email && SERVER_PROTOCOLS.has(protocol ?? ''))),
    queryFn: async () => {
      if (!id) return [];
      return (await fetchScopedLinks(id, email)).map((link) => ({ link, remark: protocol ?? '' }));
    },
    staleTime: 0,
    gcTime: 0,
  });
}
