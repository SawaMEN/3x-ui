import { z } from 'zod';

export const VETROFF_TCP = [
  'auto',
  'bbr',
  'bbr3',
  'cubic',
  'reno',
  'vegas',
  'westwood',
  'htcp',
] as const;
export const VETROFF_QUIC = [
  'auto',
  'cubic',
  'cubic-hystart',
  'cubic-search',
  'newreno',
  'newreno-hystart',
  'newreno-search',
  'bbr',
  'bbr-conservative',
  'bbr-aggressive',
  'brutal',
  'brutal-fixed',
  'vegas',
  'prague',
] as const;

export function vetroffNeedsRate(profile: string) {
  return profile === 'brutal' || profile === 'brutal-fixed';
}
export function vetroffQUICSupported(profile: string, neqo: boolean) {
  if (profile === 'prague') return !neqo;
  if (profile === 'cubic' || profile.endsWith('-hystart') || profile.endsWith('-search'))
    return neqo;
  return true;
}

export const VETROFF_TRANSPORTS = [
  'h2-connect',
  'h2-post',
  'h3-connect',
  'h3-post',
  'vat',
  'wss',
  'xhttp-stream-one',
  'xhttp-stream-up',
  'xhttp-packet-up',
] as const;
export const VetroffUserPolicySchema = z.object({
  email: z.string().default(''),
  maxRequests: z.number().int().min(1).max(4096).default(128),
  maxTunnels: z.number().int().min(1).max(4096).default(32),
  requestsPerSecond: z.number().min(0.1).max(10000).default(100),
  burst: z.number().int().min(1).max(20000).default(200),
  udpPacketsPerSecond: z.number().int().min(0).max(1000000).default(0),
  quotaBytes: z.number().int().min(0).max(Number.MAX_SAFE_INTEGER).default(0),
});
const message = (key: string) => 'pages.inbounds.form.vetroffOptions.' + key;
const pin = z
  .string()
  .trim()
  .refine(
    (value) => !value || /^sha256\/[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]=$/.test(value),
    message('invalidPin'),
  )
  .default('');
export function vetroffOrigin(raw: string): string | undefined {
  if (!/^https:\/\/[^/?#@\s\\]+\/?$/.test(raw) || /:\/?$/.test(raw) || !URL.canParse(raw)) return;
  const u = new URL(raw);
  if (u.port !== '0' && u.pathname === '/') return u.origin;
}
const origin = z
  .string()
  .trim()
  .refine((value) => !!vetroffOrigin(value), message('invalidOrigin'));
const optionalOrigin = z.union([z.literal(''), origin]).default('');
export const VetroffOptionsSchema = z
  .object({
    security: z.enum(['tls', 'reality']).default('tls'),
    autoTLS: z.boolean().default(true),
    autoPin: z.boolean().default(true),
    transport: z.enum(VETROFF_TRANSPORTS).default('h2-connect'),
    tlsBackend: z.enum(['auto', 'go', 'nss']).default('auto'),
    browserProfile: z
      .enum(['auto', 'none', 'firefox-162', 'firefox-162.0.1', 'firefox-158'])
      .default('auto'),
    http3: z.boolean().default(false),
    tcpCongestion: z.enum(VETROFF_TCP).default('auto'),
    quicCongestion: z.enum(VETROFF_QUIC).default('auto'),
    brutalMbps: z.number().int().min(0).max(10000).default(0),
    h3Fallback: z.enum(['', 'none', 'h2']).default(''),
    enableUDP: z.boolean().default(true),
    h3Listen: z.string().default(''),
    xhttpPath: z.string().default(''),
    xhttpHost: z.string().default(''),
    protocolPolicy: z.enum(['builtin', 'strict']).default('builtin'),
    padding: z.boolean().default(false),
    adaptivePadding: z.boolean().default(false),
    adaptiveFragmentation: z.boolean().default(false),
    trafficShaping: z.boolean().default(false),
    timingJitter: z.string().default(''),
    probeKey: z.union([z.literal(''), z.string().regex(/^[A-Za-z0-9_-]{43}$/)]).default(''),
    maxTunnels: z.number().int().min(1).max(65536).default(256),
    maxConnections: z.number().int().min(1).max(65536).default(512),
    webRoot: z.string().default(''),
    allowPrivate: z.boolean().default(false),
    egressProxy: z.string().default(''),
    egressDNS: z.string().default(''),
    publicServer: optionalOrigin,
    fallbackServers: z.array(origin).max(7).default([]),
    pin,
    balance: z.enum(['failover', 'round-robin', 'least-active', 'adaptive']).default('failover'),
    bond: z.boolean().default(false),
    discover: z.boolean().default(false),
    pipeline: z.enum(['auto', '4', '8']).default('auto'),
    connectTimeout: z.string().min(1).default('15s'),
    attemptTimeout: z.string().min(1).default('5s'),
    bondHub: z.boolean().default(false),
    bondUpstream: optionalOrigin,
    bondCA: z.string().default(''),
    bondSNI: z.string().default(''),
    bondPin: pin,
    nodes: z
      .array(
        z.object({
          url: origin,
          weight: z.number().int().min(1).max(100).default(100),
          disabled: z.boolean().default(false),
          sni: z.string().default(''),
          pin,
        }),
      )
      .max(8)
      .default([]),
    attemptsPerSecond: z.number().min(0.1).max(10000).default(200),
    attemptBurst: z.number().int().min(1).max(20000).default(400),
    accessMaxRequests: z.number().int().min(1).max(65536).default(1024),
    userPolicy: VetroffUserPolicySchema.default(() => VetroffUserPolicySchema.parse({})),
    userPolicies: z.array(VetroffUserPolicySchema).max(1024).default([]),
  })
  .superRefine((v, ctx) => {
    const issue = (path: (string | number)[], key: string) =>
      ctx.addIssue({ code: 'custom', path, message: message(key) });
    if (v.quicCongestion !== 'auto' && !v.http3) issue(['quicCongestion'], 'congestion.needH3');
    if (!vetroffQUICSupported(v.quicCongestion, v.security === 'reality'))
      issue(['quicCongestion'], 'congestion.unsupported');
    if (vetroffNeedsRate(v.quicCongestion) && !v.brutalMbps)
      issue(['brutalMbps'], 'congestion.invalidRate');
    if (
      v.transport === 'vat' &&
      (!v.bond || !v.http3 || v.padding || v.adaptivePadding || v.protocolPolicy === 'strict')
    )
      issue(['transport'], 'vatConflict');
    if (v.security === 'reality') {
      if (v.transport === 'wss' || v.tlsBackend === 'go' || v.discover || v.webRoot)
        issue(['security'], 'realityCompatibility');
      if (v.egressProxy.includes('@')) issue(['egressProxy'], 'realityProxy');
    }
    if (v.browserProfile.startsWith('firefox-') && (v.transport === 'wss' || v.tlsBackend === 'go'))
      issue(['browserProfile'], 'browserUnavailable');
    if (v.bond && !v.discover && v.transport !== 'vat' && !v.fallbackServers.length)
      issue(['fallbackServers'], 'bondNeedsNode');
    if (v.bond && !v.bondHub && !v.bondUpstream) issue(['bondUpstream'], 'relayRequired');
    if (v.bondUpstream) {
      if (v.userPolicy.quotaBytes) issue(['userPolicy', 'quotaBytes'], 'relayQuota');
      v.userPolicies.forEach((policy, i) => {
        if (policy.quotaBytes) issue(['userPolicies', i, 'quotaBytes'], 'relayQuota');
      });
    }
    const seen = new Set<string>();
    for (const raw of [v.publicServer, ...v.fallbackServers]) {
      const origin = vetroffOrigin(raw);
      if (!origin) continue;
      if (seen.has(origin)) issue(['fallbackServers'], 'duplicateServer');
      seen.add(origin);
    }
    seen.clear();
    if (v.nodes.length && v.nodes.every((n) => n.disabled))
      issue(['nodes', 0, 'disabled'], 'activeNode');
    v.nodes.forEach(({ url }, i) => {
      const origin = vetroffOrigin(url);
      if (!origin) return;
      if (seen.has(origin)) issue(['nodes', i, 'url'], 'duplicateServer');
      seen.add(origin);
    });
  });
export type VetroffOptions = z.infer<typeof VetroffOptionsSchema>;
