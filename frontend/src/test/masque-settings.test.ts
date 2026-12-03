import { describe, expect, it } from 'vitest';
import {
  masqueClientDefaults,
  warpMasqueDefaults,
  migrateLegacyWARPConfig,
} from '@/pages/singbox/masque-settings';
import { outboundProtocolLabel } from '@/pages/singbox/outbound-editor-model';
import { outboundDefaults, outboundErrors } from '@/pages/singbox/simple-settings';

describe('MASQUE native configuration', () => {
  it('creates Cloudflare WARP with native MASQUE defaults in the protocol editor', () => {
    const warp = warpMasqueDefaults('warp-masque');
    expect(warp).toEqual({
      type: 'warp',
      tag: 'warp-masque',
      mode: 'masque',
      profile: { recreate: false },
      masque: { enabled: true, vhttp: 'auto', use_ipv6: false },
    });
    expect(outboundDefaults('warp', 'warp-masque')).toEqual(warp);
    expect(outboundErrors(warp, [])).toEqual([]);
    expect(outboundErrors(warp, ['warp-masque'])).toContain(
      'Это название уже используется другим подключением или туннелем.',
    );
    expect(outboundProtocolLabel('warp')).toBe('Cloudflare WARP (MASQUE)');
    expect(outboundProtocolLabel('masque-client')).toBe('MASQUE Client (CONNECT-IP)');
  });
  it('prevents saving an incomplete CONNECT-IP client', () => {
    const value = masqueClientDefaults('proxy');
    expect(outboundDefaults('masque-client', 'proxy')).toEqual(value);
    expect(outboundErrors(value, [])).toContain('Укажите MASQUE-сервер.');
    expect(outboundErrors({ ...value, server: 'vpn.example.com' }, [])).toEqual([]);
    expect(
      outboundErrors({ ...value, server: 'vpn.example.com', username: 'alice:bob' }, []),
    ).toContain('Имя пользователя MASQUE не может содержать двоеточие.');
    expect(
      outboundErrors({ ...value, server: 'vpn.example.com', tls: { enabled: false } }, []),
    ).toContain('MASQUE требует TLS.');
  });
});

it.each([
  { username: 'alice\nproxy' },
  { username: 123 },
  { version: '3' },
  { version: true },
  { path: '/{unknown}' },
  { path: '/bad path' },
])('rejects a MASQUE client the core cannot use: %j', (patch) => {
  expect(
    outboundErrors({ ...masqueClientDefaults('proxy'), server: 'vpn.example.com', ...patch }, []),
  ).not.toEqual([]);
});

it('migrates old WARP JSON without changing registration, routing or generic MASQUE', () => {
  const profile = { id: 'existing', auth_token: 'token', recreate: false };
  const old = {
    outbounds: [
      { type: 'masque', profile, use_http2: true, unique_identifier: 'stable' },
      { type: 'direct' },
    ],
    endpoints: [{ type: 'masque-client', tag: 'private' }],
  };
  const migrated = migrateLegacyWARPConfig(old);
  expect(migrated).toEqual({
    outbounds: [{ type: 'direct', tag: '1' }],
    endpoints: [
      { type: 'masque-client', tag: 'private' },
      {
        type: 'warp',
        tag: '0',
        mode: 'masque',
        profile,
        unique_identifier: 'stable',
        masque: { enabled: true, vhttp: 'h2' },
      },
    ],
    route: { final: '0' },
  });
  expect(migrateLegacyWARPConfig(migrated)).toBe(migrated);
});
