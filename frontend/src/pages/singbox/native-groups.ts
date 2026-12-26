import { records, type ConfigObject } from './simple-settings';

export const groupTypes = ['selector', 'urltest', 'balancer'];
export const isGroup = (item: ConfigObject) => groupTypes.includes(String(item.type));
export const groupLabels: Record<string, string> = {
  selector: 'Ручной выбор',
  urltest: 'По задержке',
  balancer: 'Распределение нагрузки',
};

export function connectionTags(items: ConfigObject[], subscriptions: string[] = []) {
  return [
    ...new Set(
      [
        ...items.flatMap((item) => (typeof item.tag === 'string' ? [item.tag] : [])),
        ...subscriptions,
      ].filter(Boolean),
    ),
  ];
}

// Follow both group membership and dialing dependencies. A loop can run through
// an ordinary proxy or tunnel before it reaches the originating group again.
export function connectionCycle(config: ConfigObject): string[] | null {
  const edges = new Map<string, string[]>();
  for (const row of [...records(config.outbounds), ...records(config.endpoints)]) {
    if (typeof row.tag !== 'string' || !row.tag) continue;
    const targets =
      isGroup(row) && Array.isArray(row.outbounds)
        ? row.outbounds.filter((s): s is string => typeof s === 'string')
        : [];
    if (typeof row.detour === 'string' && row.detour) targets.push(row.detour);
    edges.set(row.tag, targets);
  }
  const done = new Set<string>();
  const path = new Map<string, number>();
  function visit(tag: string): string[] | null {
    if (done.has(tag)) return null;
    const index = path.get(tag);
    if (index !== undefined) return [...Array.from(path.keys()).slice(index), tag];
    path.set(tag, path.size);
    for (const next of edges.get(tag) ?? []) {
      const cycle = visit(next);
      if (cycle) return cycle;
    }
    path.delete(tag);
    done.add(tag);
    return null;
  }
  for (const name of edges.keys()) {
    const cycle = visit(name);
    if (cycle) return cycle;
  }
  return null;
}

export function checkedConnections(config: ConfigObject): ConfigObject {
  const cycle = connectionCycle(config);
  if (cycle) throw new Error('Циклическая зависимость подключений: ' + cycle.join(' → '));
  return config;
}
