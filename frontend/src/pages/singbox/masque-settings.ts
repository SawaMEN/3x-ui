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

export const warpTransportOptions = [
  { value: 'auto', label: 'Автоматически' },
  { value: 'h3', label: 'HTTP/3 — QUIC / UDP' },
  { value: 'h2', label: 'HTTP/2 — TLS / TCP' },
];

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

/** Canonicalize whole JSON templates before submitting or updating the local snapshot. */
export function migrateLegacyWARPConfig(config: ConfigObject): ConfigObject {
  if (!Array.isArray(config.outbounds)) return config;
  const rows = config.outbounds as ConfigObject[];
  const converted = rows.map(migrateLegacyWARP);
  if (!converted.some((row, i) => row !== rows[i])) return config;
  const outbounds: ConfigObject[] = [];
  const endpoints = Array.isArray(config.endpoints)
    ? [...(config.endpoints as ConfigObject[])]
    : [];
  const route: ConfigObject =
    config.route && typeof config.route === 'object' && !Array.isArray(config.route)
      ? { ...(config.route as ConfigObject) }
      : {};
  const used = new Set(endpoints.map((row) => row.tag).filter(Boolean));
  converted.forEach((row, i) => {
    const tagged = { ...row, tag: row.tag || String(i) };
    if (used.has(tagged.tag)) throw new Error('Повторяющийся тег: ' + String(tagged.tag));
    used.add(tagged.tag);
    if (row === rows[i]) outbounds.push(tagged);
    else {
      endpoints.push(tagged);
      if (i === 0 && !route.final) route.final = tagged.tag;
    }
  });
  return { ...config, outbounds, endpoints, ...(Object.keys(route).length ? { route } : {}) };
}
