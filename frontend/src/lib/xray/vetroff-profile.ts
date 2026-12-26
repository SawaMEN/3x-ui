import { VETROFF_TRANSPORTS } from '@/schemas/protocols/inbound/vetroff';

export const VETROFF_FIREFOX_OPTIONS = [
  { value: 'firefox-162', label: 'Firefox 162.0.1' },
  { value: 'firefox-158', label: 'Firefox 158' },
];

export function supportsVetroffFirefox(transport: string, tlsBackend: string) {
  return tlsBackend !== 'go' && (transport.startsWith('h2-') || transport.startsWith('xhttp-'));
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
    if (
      transport === 'vat' &&
      (data.bond !== true ||
        data.security === 'reality' ||
        data.browser_profile ||
        data.padding ||
        data.adaptive_padding ||
        data.protocol_policy === 'strict' ||
        data.balance === 'adaptive')
    )
      return null;
    const browser =
      data.browser_profile === 'firefox-162.0.1' ? 'firefox-162' : data.browser_profile;
    const firefox = VETROFF_FIREFOX_OPTIONS.find((option) => option.value === browser);
    if (browser && !firefox) return null;
    return {
      version,
      transport,
      browser: firefox?.label,
      reality: data.security === 'reality',
      allowBrowser: !firefox && supportsVetroffFirefox(transport, data.tls ?? 'auto'),
      allowQUIC:
        transport.startsWith('h3-') && data.tls === 'go' && !firefox && data.security !== 'reality',
      bond: data.bond === true,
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
    ...(!info.allowQUIC && { h3Fallback: '', quicHandshakeTimeout: '' }),
    ...(info.bond && { enableUDP: false, udpStream: false }),
  };
}
