import { describe, expect, it } from 'vitest';
import { warpMasqueDefaults } from '@/pages/singbox/masque-settings';
import { object, records } from '@/pages/singbox/simple-settings';
import {
  geminiDomains,
  pauseWarpSites,
  putWarpSites,
  readWarpSites,
  warpMatchers,
  WARP_SITES,
  WARP_SNIFF,
} from '@/pages/singbox/warp-sites';

const initial = {
  outbounds: [
    { type: 'direct', tag: 'direct' },
    { type: 'socks', tag: 'warp-sites' },
  ],
  route: {
    final: 'direct',
    rules: [
      { action: 'hijack-dns', protocol: 'dns' },
      { action: 'reject', domain: ['blocked.example'] },
      { action: 'route', ip_is_private: true, outbound: 'direct' },
      { action: 'route', outbound: 'direct' },
    ],
  },
};
const preset = readWarpSites(initial).form;

describe('WARP for selected sites', () => {
  it('creates a single native endpoint and puts Gemini before the default route without changing the existing policy', () => {
    const next = putWarpSites(initial, preset, ['warp-sites-2']);
    const after = readWarpSites(next);
    expect(after.active).toBe(true);
    expect(after.form.tag).toBe('warp-sites-3');
    expect(next.endpoints).toEqual([warpMasqueDefaults('warp-sites-3')]);
    expect(next.route).toEqual({
      final: 'direct',
      rules: [
        ...initial.route.rules.slice(0, 3),
        { action: 'sniff', comment: WARP_SNIFF, port: [80, 443], enabled: true },
        {
          action: 'route',
          comment: WARP_SITES,
          outbound: 'warp-sites-3',
          enabled: true,
          domain_suffix: geminiDomains,
        },
        initial.route.rules[3],
      ],
    });
    expect(geminiDomains).toContain('gemini.google.com');
    expect(geminiDomains).toContain('generativelanguage.googleapis.com');
    expect(geminiDomains).not.toContain('google.com');
    expect(putWarpSites(next, after.form)).toEqual(next);
    expect(initial.route.rules).toHaveLength(4);
  });
  it('reuses an existing WARP registration and sniff action, remembers mixed matchers while paused', () => {
    const endpoint = { type: 'warp', tag: 'custom', profile: { recreate: false, account: 'keep' } };
    const sniff = { action: 'sniff' };
    const config = {
      ...initial,
      endpoints: [endpoint],
      route: { ...initial.route, rules: [sniff, ...initial.route.rules] },
    };
    const form = {
      ...readWarpSites(config).form,
      gemini: false,
      domains: '*.Example.net, example.net\nother.org',
      geo: 'geosite:youtube, ext:sites.dat:my-list',
    };
    const next = putWarpSites(config, form);
    expect(next.endpoints).toEqual([endpoint]);
    const rules = records(object(next.route).rules);
    expect(rules.filter((r) => r.action === 'sniff')).toEqual([sniff]);
    expect(rules.find((r) => r.comment === WARP_SITES)).toMatchObject({
      domain_suffix: ['example.net', 'other.org'],
      routingGeoDomains: ['geosite:youtube', 'ext:sites.dat:my-list'],
      outbound: 'custom',
    });
    const paused = pauseWarpSites(next);
    expect(readWarpSites(paused).active).toBe(false);
    expect(paused.endpoints).toEqual([endpoint]);
    expect(putWarpSites(paused, readWarpSites(paused).form)).toEqual(next);
  });
  it('supports GeoSite alone and never creates a catch-all for an empty selection', () => {
    const form = { ...preset, gemini: false };
    expect(warpMatchers({ ...form, geo: 'geosite:google' })).toEqual({
      routingGeoDomains: ['geosite:google'],
    });
    expect(() => putWarpSites(initial, form)).toThrow();
    for (const domains of [
      '*.',
      '*.com',
      '192.0.2.1',
      'https://example.net',
      'sample.com:443',
      'bad..name',
    ]) {
      expect(() => putWarpSites(initial, { ...form, domains })).toThrow();
    }
    for (const geo of ['geoip:ru', 'ext:../sites.dat:abc', 'geosite:', 'geosite:*']) {
      expect(() => putWarpSites(initial, { ...form, geo })).toThrow();
    }
    expect(() => putWarpSites(initial, { ...preset, tag: 'direct' })).toThrow();
  });
});
