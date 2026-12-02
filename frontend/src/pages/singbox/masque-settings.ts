import type { ConfigObject } from './simple-settings';

export const MASQUE_PATH = '/.well-known/masque/ip/{target}/{ipproto}/';

export function masqueClientDefaults(tag: string): ConfigObject {
  return {
    type: 'masque-client',
    tag,
    server_port: 443,
    version: 3,
    path: MASQUE_PATH,
    mtu: 1280,
    system: false,
    tls: { enabled: true },
  };
}

// WARP registration is handled by the native VetrOFF endpoint.
export function warpMasqueDefaults(tag: string): ConfigObject {
  return {
    type: 'warp',
    tag,
    mode: 'masque',
    profile: { recreate: false },
    masque: { enabled: true, vhttp: 'auto', use_ipv6: false },
  };
}

export function migrateLegacyWARP(value: ConfigObject): ConfigObject {
  if (
    value.type !== 'masque' ||
    value.device != null ||
    !value.profile ||
    typeof value.profile !== 'object' ||
    Array.isArray(value.profile)
  )
    return value;
  const next = { ...value };
  const masque: ConfigObject = {
    enabled: true,
    vhttp: value.vhttp || (value.use_http2 === true ? 'h2' : 'auto'),
  };
  for (const key of [
    'tls',
    'use_ipv6',
    'udp_keepalive_period',
    'udp_initial_packet_size',
    'reconnect_delay',
    'server_name',
  ]) {
    if (key in next) masque[key] = next[key];
    delete next[key];
  }
  delete next.use_http2;
  delete next.vhttp;
  delete next.device;
  return { ...next, type: 'warp', mode: 'masque', masque };
}
