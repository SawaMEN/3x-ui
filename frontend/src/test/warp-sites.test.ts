import { describe, expect, it } from 'vitest';
import { previewRoute } from '@/pages/singbox/route-preview';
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
        {
          action: 'sniff',
          comment: WARP_SNIFF,
          port: [80, 443],
          sniffer: ['http', 'tls', 'quic'],
          enabled: true,
        },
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

describe('Gemini routing regressions', () => {
  it('recognises the original preset and updates it without losing custom entries or GeoSite', () => {
    const original = [
      'gemini.google.com',
      'aistudio.google.com',
      'generativelanguage.googleapis.com',
      'proactivebackend-pa.googleapis.com',
      'alkalimakersuite-pa.clients6.google.com',
      'makersuite.google.com',
    ];
    const config = {
      endpoints: [warpMasqueDefaults('home')],
      route: {
        rules: [
          {
            comment: WARP_SITES,
            action: 'route',
            outbound: 'home',
            domain_suffix: [...original, 'example.org'],
            routingGeoDomains: ['geosite:youtube'],
          },
        ],
      },
    };
    const { form } = readWarpSites(config);
    expect(form).toMatchObject({ gemini: true, domains: 'example.org', geo: 'geosite:youtube' });
    const next = putWarpSites(config, form);
    const domains = records(object(next.route).rules).find(
      (r) => r.comment === WARP_SITES,
    )?.domain_suffix;
    expect(domains).toEqual(
      expect.arrayContaining([
        ...original,
        'geminiweb-pa.clients.google.com',
        'robinfrontend-pa.googleapis.com',
        'webchannel-alkalimakersuite-pa.clients6.google.com',
        'example.org',
      ]),
    );
    for (const host of [
      'google.com',
      'googleapis.com',
      'gstatic.com',
      'accounts.google.com',
      'youtube.com',
    ]) {
      expect(domains).not.toContain(host);
    }
    expect(warpMatchers({ ...readWarpSites(next).form, gemini: false })).toEqual({
      domain_suffix: ['example.org'],
      routingGeoDomains: ['geosite:youtube'],
    });
    expect(putWarpSites(next, readWarpSites(next).form)).toEqual(next);
  });

  it.each([
    { inbound: ['in-tproxy'] },
    { port: [80] },
    { sniffer: ['http', 'tls'] },
    { network: 'tcp' },
    { enabled: false },
    { invert: true },
  ])('does not treat a limited sniffer as global: %o', (scope) => {
    const rule = { action: 'sniff', ...scope };
    const config = { route: { rules: [rule] } };
    const { form, hasSniff } = readWarpSites(config);
    expect(hasSniff).toBe(false);
    expect(form.sniff).toBe(true);
    const rules = records(object(putWarpSites(config, form).route).rules);
    expect(rules[0]).toEqual(rule);
    expect(rules[1].comment).toBe(WARP_SNIFF);
    expect(rules[2].comment).toBe(WARP_SITES);
  });

  it('ignores a late sniffer and repairs a preset shadowed by a fallback on reapply', () => {
    const acl = { action: 'reject', domain_suffix: ['blocked.test'] };
    const fallback = { inbound: ['mobile'], outbound: 'direct', comment: 'panel-inbound:mobile' };
    const late = { action: 'sniff' };
    const base = { route: { final: 'direct', rules: [acl, fallback, late] } };
    expect(readWarpSites(base).form.sniff).toBe(true);
    const config = putWarpSites({}, preset);
    const stale = {
      ...config,
      route: {
        ...base.route,
        rules: [acl, fallback, ...records(object(config.route).rules), late],
      },
    };
    const next = putWarpSites(stale, readWarpSites(stale).form);
    expect(records(object(next.route).rules)).toEqual([
      acl,
      ...records(object(config.route).rules),
      fallback,
      late,
    ]);
    expect(putWarpSites(next, readWarpSites(next).form)).toEqual(next);
  });

  it('repairs a misplaced managed sniffer and keeps unrelated routes and the inbound scope', () => {
    const config = putWarpSites({}, preset);
    const [sniff, route] = records(object(config.route).rules);
    const scoped = { ...route, inbound: ['mobile'], network: 'tcp' };
    const privateSite = { domain_suffix: 'example.org', outbound: 'direct' };
    const stale = { ...config, route: { rules: [privateSite, scoped, sniff] } };
    const state = readWarpSites(stale);
    expect(state.sniffReady).toBe(false);
    expect(state.earlierRoute).toBe(-1);
    const next = putWarpSites(stale, state.form);
    expect(records(object(next.route).rules)).toEqual([privateSite, sniff, scoped]);
    expect(readWarpSites(next).sniffReady).toBe(true);
    const geoOnly = putWarpSites(next, { ...state.form, gemini: false, geo: 'geosite:youtube' });
    expect(
      records(object(geoOnly.route).rules).find((r) => r.comment === WARP_SITES),
    ).not.toHaveProperty('domain_suffix');
  });

  it('detects an earlier route to Google and refuses to broaden inverted rules', () => {
    const config = putWarpSites({}, preset);
    const [sniff, route] = records(object(config.route).rules);
    const google = { domain_suffix: ['.google.com'], outbound: 'direct' };
    const stale = { ...config, route: { rules: [google, sniff, route] } };
    expect(readWarpSites(stale).earlierRoute).toBe(0);
    const next = putWarpSites(stale, readWarpSites(stale).form);
    expect(records(object(next.route).rules)).toEqual([sniff, route, google]);
    const inverted = { ...config, route: { rules: [sniff, { ...route, invert: true }] } };
    expect(() => putWarpSites(inverted, readWarpSites(inverted).form)).toThrow(/invert/);
  });

  it('previews a named HTTPS destination through sniff and mixed matchers, without guessing IP or GeoSite results', () => {
    const config = putWarpSites(
      { route: { final: 'direct' } },
      { ...preset, geo: 'geosite:youtube' },
    );
    const input = {
      destination: 'gemini.google.com',
      port: 443,
      network: 'tcp',
      inbound: 'mobile',
    };
    expect(previewRoute(config, input)).toEqual({ index: 1, target: 'warp-sites' });
    expect(previewRoute(config, { ...input, network: 'udp' })).toEqual({
      index: 1,
      target: 'warp-sites',
    });
    expect(previewRoute(config, { ...input, destination: '192.0.2.1' }).unknown).toBeTruthy();
    expect(
      previewRoute(config, { ...input, destination: 'notgemini.google.com' }).unknown,
    ).toBeTruthy();
    expect(previewRoute(pauseWarpSites(config), input)).toEqual({ target: 'direct' });
  });
});

describe('WARP endpoint settings', () => {
  it('switches MASQUE transport without resetting registration or editing other endpoints', () => {
    const current = {
      ...warpMasqueDefaults('home'),
      profile: { recreate: false, detour: 'alt' },
      masque: { enabled: true, vhttp: 'h3', use_ipv6: true, server_name: 'keep.example' },
    };
    const alt = warpMasqueDefaults('alt');
    const config = { endpoints: [current, alt] };
    const next = putWarpSites(config, { ...readWarpSites(config).form, transport: 'h2' });
    expect(next.endpoints).toEqual([
      { ...current, masque: { ...current.masque, vhttp: 'h2' } },
      alt,
    ]);
    expect(current.masque.vhttp).toBe('h3');
    const separate = putWarpSites(next, { ...readWarpSites(next).form, tag: '', transport: 'h2' });
    expect(records(separate.endpoints)[2]).toMatchObject({
      tag: 'warp-sites',
      masque: { vhttp: 'h2' },
    });
    expect(() =>
      putWarpSites(config, { ...readWarpSites(config).form, transport: 'invalid' }),
    ).toThrow();
  });

  it('preserves a rejection outbound before the rule and reuses an adequate web sniffer', () => {
    const rules = [
      { action: 'sniff', sniffer: ['tls', 'http', 'quic'], port: [443, 80] },
      { outbound: 'deny', domain: ['blocked.example'] },
      { outbound: 'direct' },
    ];
    const config = { outbounds: [{ tag: 'deny', type: 'block' }], route: { rules } };
    expect(readWarpSites(config).hasSniff).toBe(true);
    const next = putWarpSites(config, readWarpSites(config).form);
    expect(records(object(next.route).rules)).toEqual([
      rules[0],
      rules[1],
      expect.objectContaining({ comment: WARP_SITES }),
      rules[2],
    ]);
  });
});
