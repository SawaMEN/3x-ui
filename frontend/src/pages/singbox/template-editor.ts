import { object, type ConfigObject } from './simple-settings';

export type Scope = 'all' | 'outbounds' | 'endpoints' | 'rules' | 'rule_set' | 'dns';
export type JsonDraft = { scope: Scope; text: string; error?: string };

export function editableConfig(config: ConfigObject): ConfigObject {
  const { inbounds: _inbounds, services: _services, ...editable } = config;
  return editable;
}

export function scopeText(config: ConfigObject, scope: Scope) {
  const part =
    scope === 'all'
      ? editableConfig(config)
      : scope === 'dns'
        ? (config.dns ?? {})
        : scope === 'rules' || scope === 'rule_set'
          ? (object(config.route)[scope] ?? [])
          : (config[scope] ?? []);
  return JSON.stringify(part, null, 2);
}

function isObject(value: unknown): value is ConfigObject {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

function checkList(value: unknown, name: string) {
  if (!Array.isArray(value) || !value.every(isObject))
    throw new Error(`В поле ${name} ожидается массив объектов.`);
}

export function parseScope(config: ConfigObject, scope: Scope, text: string): ConfigObject {
  const value: unknown = JSON.parse(text);
  if (scope !== 'all' && scope !== 'dns') {
    checkList(value, scope);
    if (scope === 'rules' || scope === 'rule_set')
      return { ...config, route: { ...object(config.route), [scope]: value } };
    return { ...config, [scope]: value };
  }
  if (!isObject(value)) throw new Error('Ожидается JSON-объект.');
  if (scope === 'all' && ('inbounds' in value || 'services' in value))
    throw new Error(
      'Входящими подключениями и службами управляет панель. Уберите inbounds и services из шаблона.',
    );
  const next = scope === 'dns' ? { ...config, dns: value } : value;
  for (const key of [
    'outbounds',
    'endpoints',
    'certificate_providers',
    'http_clients',
    'network_namespaces',
  ])
    if (key in next) checkList(next[key], key);
  for (const [section, fields] of [
    ['route', ['rules', 'rule_set']],
    ['dns', ['servers', 'rules']],
  ] as const) {
    if (!(section in next)) continue;
    const block = next[section];
    if (!isObject(block)) throw new Error(`В поле ${section} ожидается объект.`);
    for (const key of fields) if (key in block) checkList(block[key], section + '.' + key);
  }
  return next;
}
