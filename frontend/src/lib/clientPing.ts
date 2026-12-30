import type { SubPingMethod } from '@/schemas/setting';

export interface ClientPingRoute {
  hops: string[];
  warp?: boolean;
  conditional?: boolean;
}

// Only the fixed probe on a public HTTPS listener, or the same subscription
// origin for a locally hosted ingress. Never use a share link as a URL.
export function clientPingURL(endpoint: string): URL | undefined {
  try {
    const local = endpoint.startsWith('/.well-known/');
    const url = new URL(endpoint, window.location.origin);
    if (!/^\/\.well-known\/route-ping\/[a-z2-7]{26,64}$/.test(url.pathname)) return;
    if (url.username || url.password || url.search || url.hash) return;
    if (local) return url.origin === location.origin && endpoint === url.pathname ? url : undefined;
    if (!/^https:\/\/[^/?#\\\s]+\/\.well-known\/route-ping\/[a-z2-7]{26,64}$/.test(endpoint))
      return;
    const host = url.hostname;
    if (host.startsWith('[')) {
      if (!/^\[[23][a-f0-9]{3}:/.test(host)) return;
    } else {
      if (
        !host.includes('.') ||
        host.endsWith('.') ||
        /\.(?:local|localhost|internal|lan|home|arpa)$/.test(host)
      )
        return;
      if (
        /^(?:0|10|127|169\.254|172\.(?:1[6-9]|2\d|3[01])|192\.168|100\.(?:6[4-9]|[7-9]\d|1[01]\d|12[0-7])|22[4-9]|2[3-5]\d)\./.test(
          host,
        )
      )
        return;
    }
    return url;
  } catch {
    return;
  }
}

// The browser uses the same estimator for the subscription server and each
// managed node. A failed challenge can never count as a successful sample.
export async function samplePing(
  method: SubPingMethod,
  signal: AbortSignal,
  request: () => Promise<number>,
): Promise<number> {
  const samples: number[] = [];
  for (let i = 0; i < (method === 'single' ? 1 : 3); i++) {
    signal.throwIfAborted();
    samples.push(await request());
  }
  signal.throwIfAborted();
  const ms =
    method === 'average'
      ? samples.reduce((a, b) => a + b, 0) / samples.length
      : method === 'median'
        ? samples.sort((a, b) => a - b)[1]
        : Math.min(...samples);
  return Math.max(1, Math.round(ms));
}

export async function measureClientPing(
  endpoint: string,
  signal: AbortSignal,
  method: SubPingMethod = 'median',
): Promise<number> {
  const url = clientPingURL(endpoint);
  if (!url) throw new Error('Invalid node endpoint');
  return samplePing(method, signal, async () => {
    const nonce = Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) =>
      b.toString(16).padStart(2, '0'),
    ).join('');
    url.search = '?r=' + nonce;
    const start = performance.now();
    const response = await fetch(url.href, {
      signal,
      mode: 'cors',
      credentials: 'omit',
      cache: 'no-store',
      redirect: 'error',
      referrerPolicy: 'no-referrer',
    });
    const elapsed = performance.now() - start;
    if (response.status !== 204 || response.headers.get('X-Client-Ping') !== nonce) {
      throw new Error('Unexpected node response');
    }
    return elapsed;
  });
}

// A zero interval means one initial round and manual refreshes only.
// A hidden tab may defer its first round until it becomes visible.
export function schedulePing(seconds: number, check: () => void, stop: () => boolean) {
  let due = true;
  const start = () => {
    if (document.hidden || (!seconds && !due)) return;
    due = false;
    check();
  };
  const visibility = () => {
    if (document.hidden) {
      if (stop()) due = true;
    } else start();
  };
  const initial = window.setTimeout(start, 0);
  const timer = seconds ? window.setInterval(start, seconds * 1000) : undefined;
  if (seconds) window.addEventListener('online', start);
  document.addEventListener('visibilitychange', visibility);
  return () => {
    stop();
    window.clearTimeout(initial);
    window.clearInterval(timer);
    window.removeEventListener('online', start);
    document.removeEventListener('visibilitychange', visibility);
  };
}

// Probe exits first. A shared node is timed once per round, even when
// referenced by multiple rules, host variants or file-only profiles.
export function clientPingEndpoints(routes: ClientPingRoute[]) {
  const exits = new Set<string>();
  const other = new Set<string>();
  for (const route of routes) {
    const last = route.hops.at(-1);
    if (last) exits.add(last);
  }
  for (const route of routes) {
    for (const hop of route.hops) if (hop && !exits.has(hop)) other.add(hop);
  }
  return [...Array.from(exits).sort(), ...Array.from(other).sort()];
}

export async function runClientPings(
  endpoints: string[],
  signal: AbortSignal,
  report: (endpoint: string, ms: number | null) => void,
  method: SubPingMethod = 'median',
) {
  let index = 0;
  async function worker() {
    while (!signal.aborted && index < endpoints.length) {
      const endpoint = endpoints[index++];
      const controller = new AbortController();
      const cancel = () => controller.abort();
      signal.addEventListener('abort', cancel, { once: true });
      const timeout = window.setTimeout(cancel, 6500);
      try {
        const ms = await measureClientPing(endpoint, controller.signal, method);
        if (!signal.aborted) report(endpoint, controller.signal.aborted ? null : ms);
      } catch {
        if (!signal.aborted) report(endpoint, null);
      } finally {
        window.clearTimeout(timeout);
        signal.removeEventListener('abort', cancel);
      }
    }
  }
  await Promise.all(Array.from({ length: Math.min(4, endpoints.length) }, worker));
}
