import { VETROFF_TRANSPORTS, vetroffOrigin } from '@/schemas/protocols/inbound/vetroff';

export const VETROFF_FIREFOX_OPTIONS = [
  { value: 'firefox-162', label: 'Firefox 162.0.1' },
  { value: 'firefox-158', label: 'Firefox 158' },
];

export function supportsVetroffFirefox(transport: string, tlsBackend: string) {
  return (
    tlsBackend !== 'go' &&
    transport !== 'wss' &&
    VETROFF_TRANSPORTS.some((value) => value === transport)
  );
}

// Only expose recognized display fields. The server validates the complete
// link and checks the installed core before launching the client.
export function vetroffLinkInfo(link: string) {
  if (link.length > 16 * 1024 || !/^vetroff:\/\/[A-Za-z0-9_-]+$/.test(link)) return null;
  try {
    const bytes = atob(link.slice('vetroff://'.length).replaceAll('-', '+').replaceAll('_', '/'));
    const data = JSON.parse(
      new TextDecoder('utf-8', { fatal: true }).decode(
        Uint8Array.from(bytes, (ch) => ch.charCodeAt(0)),
      ),
    );
    const version = data.v;
    if (version !== 1 && version !== 2) return null;
    if (
      !Array.isArray(data.servers) ||
      !data.servers.length ||
      data.servers.length > 8 ||
      typeof data.username !== 'string' ||
      !data.username ||
      /[:\s]/.test(data.username) ||
      typeof data.password !== 'string' ||
      !data.password ||
      (data.bond !== undefined && typeof data.bond !== 'boolean') ||
      (data.discover !== undefined && typeof data.discover !== 'boolean')
    )
      return null;
    const servers = new Set<string>();
    for (const raw of data.servers) {
      const origin = typeof raw === 'string' && vetroffOrigin(raw);
      if (!origin || servers.has(origin)) return null;
      servers.add(origin);
    }
    const transport = VETROFF_TRANSPORTS.find((item) => item === (data.transport ?? 'h2-connect'));
    if (!transport || !['auto', 'go', 'nss'].includes(data.tls ?? 'auto')) return null;
    if (version === 2 && !['tls', 'reality'].includes(data.security)) return null;
    if (
      version === 1 &&
      (data.security !== undefined ||
        data.browser_profile !== undefined ||
        data.reality !== undefined)
    )
      return null;
    if (data.discover && (!data.bond || servers.size !== 1)) return null;
    if (
      data.bond &&
      (data.protocol_policy === 'strict' ||
        data.balance === 'adaptive' ||
        (!data.discover && transport !== 'vat' && servers.size < 2))
    )
      return null;
    const h3 = transport.startsWith('h3-');
    const quic = h3 || transport === 'vat';
    if (version === 1 && quic && data.tls === 'nss') return null;
    const bondUDP = data.bond_udp === true;
    if (data.bond_udp !== undefined && typeof data.bond_udp !== 'boolean') return null;
    if (bondUDP && data.bond !== true) return null;
    if (data.h3_fallback !== undefined && !['none', 'h2'].includes(data.h3_fallback)) return null;
    if (data.h3_fallback === 'h2' && !h3 && transport !== 'vat') return null;
    if (
      transport === 'vat' &&
      (data.bond !== true ||
        data.h3_fallback === 'none' ||
        (data.tls === 'nss' && !data.browser_profile) ||
        (data.security === 'reality' &&
          (!data.reality || data.discover || data.tls === 'go' || data.pin_sha256 || data.sni)) ||
        data.padding ||
        data.adaptive_padding)
    )
      return null;
    const browser =
      data.browser_profile === 'firefox-162.0.1' ? 'firefox-162' : data.browser_profile;
    const firefox = VETROFF_FIREFOX_OPTIONS.find((option) => option.value === browser);
    const supportsBrowser = supportsVetroffFirefox(transport, data.tls ?? 'auto');
    if (browser === null || (browser && (!firefox || !supportsBrowser))) return null;
    return {
      version,
      transport,
      browser: firefox?.label,
      reality: data.security === 'reality',
      // The bundled Linux outbound cannot add a local Neqo override.
      allowBrowser: !firefox && !quic && supportsBrowser,
      allowQUIC:
        transport.startsWith('h3-') && data.tls === 'go' && !firefox && data.security !== 'reality',
      bond: data.bond === true,
      bondUDP,
      fallback: h3 ? (data.h3_fallback as 'none' | 'h2' | undefined) : undefined,
      servers: servers.size,
    };
  } catch {
    return null;
  }
}

// Keep explicit trust material and only reset incompatible overrides.
export function vetroffLinkChange(link: string) {
  const info = vetroffLinkInfo(link);
  if (!info) return { link };
  return {
    link,
    ...(!info.allowBrowser && { browserProfile: '' }),
    ...((!info.allowQUIC || info.fallback) && { h3Fallback: '' }),
    ...(!info.allowQUIC && { quicHandshakeTimeout: '' }),
    ...(info.bond && { enableUDP: info.bondUDP, udpStream: info.bondUDP }),
  };
}
