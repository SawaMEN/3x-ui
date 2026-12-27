import { describe, expect, it } from 'vitest';
import { checkedConnections, connectionCycle, connectionTags } from '@/pages/singbox/native-groups';
import { previewRoute } from '@/pages/singbox/route-preview';
import { parseScope, scopeText } from '@/pages/singbox/template-editor';
import { selectDnsServer } from '@/pages/singbox/simple-settings';
import { removeConnection } from '@/pages/singbox/config-references';

describe('native editor scopes', () => {
  const config = {
    inbounds: [{ tag: 'managed' }],
    services: [{ type: 'api' }],
    outbounds: [{ tag: 'direct', type: 'direct' }],
    endpoints: [{ tag: 'wg', type: 'wireguard' }],
    route: {
      final: 'wg',
      custom: true,
      rule_set: [{ tag: 'sites' }],
      rules: [{ outbound: 'direct' }],
    },
    dns: { servers: [{ tag: 'dns', type: 'local' }] },
  };
  it('keeps panel-owned sections out of the editor and rejects manual injection', () => {
    const full = JSON.parse(scopeText(config, 'all'));
    expect(full.inbounds).toBeUndefined();
    expect(full.services).toBeUndefined();
    expect(full.route).toEqual(config.route);
    expect(() => parseScope(config, 'all', '{"services":[]}')).toThrow('services');
    expect(() => parseScope(config, 'all', '{"inbounds":[]}')).toThrow('inbounds');
  });
  it('can change nested rules without replacing other settings', () => {
    const next = parseScope(config, 'rules', '[{"action":"reject"}]');
    expect(next).toEqual({ ...config, route: { ...config.route, rules: [{ action: 'reject' }] } });
    expect(JSON.parse(scopeText(next, 'rule_set'))).toEqual(config.route.rule_set);
    expect(JSON.parse(scopeText(next, 'rules'))).toEqual([{ action: 'reject' }]);
    expect(parseScope(config, 'endpoints', '[]')).toEqual({ ...config, endpoints: [] });
    expect(parseScope(config, 'dns', '{}')).toEqual({ ...config, dns: {} });
  });
  it.each([
    ['all', '[]'],
    ['outbounds', '[1]'],
    ['endpoints', '{}'],
    ['dns', '{"servers":{}}'],
    ['all', '{"route":{"rules":[null]}}'],
    ['rules', '['],
  ] as const)('rejects invalid %s text %s', (scope, text) => {
    expect(() => parseScope(config, scope, text)).toThrow();
  });
  it('follows DNS selection while preserving custom resolver options', () => {
    const first = {
      ...config,
      route: {
        ...config.route,
        default_domain_resolver: { server: 'dns', strategy: 'prefer_ipv4' },
      },
    };
    expect(selectDnsServer(first, 'next').route.default_domain_resolver).toEqual({
      server: 'next',
      strategy: 'prefer_ipv4',
    });
    expect(
      selectDnsServer({ ...first, route: { default_domain_resolver: 'dedicated' } }, 'next').route
        .default_domain_resolver,
    ).toBe('dedicated');
  });
});

describe('native outbound dependencies', () => {
  const group = { tag: 'auto', type: 'urltest', outbounds: ['wg', 'sub-a'] };
  const tunnel = { tag: 'wg', type: 'wireguard', detour: 'proxy' };
  it('detects loops passing through an endpoint and an ordinary outbound', () => {
    const config = {
      outbounds: [group, { tag: 'proxy', type: 'socks', detour: 'auto' }],
      endpoints: [tunnel],
    };
    expect(connectionCycle(config)).toEqual(['auto', 'wg', 'proxy', 'auto']);
    expect(() => checkedConnections(config)).toThrow('auto → wg → proxy → auto');
    expect(group.outbounds).toEqual(['wg', 'sub-a']);
  });
  it('permits shared nodes and deduplicates subscription tags', () => {
    expect(
      connectionCycle({
        outbounds: [group, { tag: 'fallback', type: 'selector', outbounds: ['wg', 'auto'] }],
        endpoints: [tunnel],
      }),
    ).toBeNull();
    expect(connectionTags([group, tunnel], ['wg', 'sub-a'])).toEqual(['auto', 'wg', 'sub-a']);
  });
  it('prevents a replacement from making a group depend on itself', () => {
    const config = { outbounds: [group], endpoints: [tunnel] };
    expect(() => checkedConnections(removeConnection(config, 1, 'auto'))).toThrow('auto → auto');
  });
});

describe('routing preview', () => {
  const input = { destination: 'WWW.Example.com.', port: 443, network: 'tcp', inbound: 'office' };
  const route = {
    final: 'direct',
    rules: [
      { enabled: false, action: 'reject' },
      {
        domain_suffix: 'example.com',
        network: ['tcp'],
        port_range: ['440:450'],
        inbound: ['office'],
        outbound: 'selected',
      },
      { ip_cidr: ['192.0.2.0/24'], action: 'reject' },
    ],
  };
  it('respects disabled rules, ranges, input and domain boundaries', () => {
    expect(previewRoute({ route }, input)).toEqual({ index: 1, target: 'selected' });
    expect(previewRoute({ route }, { ...input, destination: 'notexample.com' })).toMatchObject({
      index: 2,
      unknown: expect.any(String),
    });
    expect(previewRoute({ route }, { ...input, destination: '192.0.2.255' })).toEqual({
      index: 2,
      target: 'Блокировка',
    });
    expect(previewRoute({ route }, { ...input, destination: '192.0.3.0' })).toEqual({
      target: 'direct',
    });
  });
  it('does not guess results that require runtime data', () => {
    expect(previewRoute({ route }, { ...input, inbound: '' })).toMatchObject({
      index: 1,
      unknown: expect.any(String),
    });
    expect(
      previewRoute(
        { route: { rules: [{ rule_set: ['news'], outbound: 'proxy' }, ...route.rules] } },
        input,
      ),
    ).toEqual({ index: 0, unknown: 'Условие rule_set' });
    expect(
      previewRoute(
        { route: { rules: [{ network: ['udp'], rule_set: ['news'] }, ...route.rules] } },
        input,
      ),
    ).toEqual({ index: 2, target: 'selected' });
  });
});
