import { Select, Switch } from 'antd';
import { SettingListItem } from '@/components/ui';
import {
  object,
  records,
  setDefaultDomainResolver,
  setDefaultOutbound,
  type ConfigObject,
} from './simple-settings';

export default function CoreDefaults({
  config,
  tags,
  onChange,
}: {
  config: ConfigObject;
  tags: string[];
  onChange: (config: ConfigObject) => void;
}) {
  const route = object(config.route);
  const dns = object(config.dns);
  const resolver = route.default_domain_resolver;
  const servers = records(dns.servers);
  const httpClients = records(config.http_clients);
  const options = (items: ConfigObject[]) =>
    items.flatMap(({ tag }) =>
      typeof tag === 'string' && tag ? [{ value: tag, label: tag }] : [],
    );
  const change = (key: string, value: string | boolean | undefined) => {
    const next = { ...route };
    if (value === undefined) delete next[key];
    else next[key] = value;
    onChange({ ...config, route: next });
  };
  return (
    <>
      <SettingListItem
        paddings="small"
        title="Выход по умолчанию"
        description="Используется, если ни одно правило маршрутизации не подошло."
      >
        <Select
          showSearch
          allowClear
          style={{ width: '100%' }}
          value={String(route.final || '') || undefined}
          placeholder={`Первое подключение${tags[0] ? ' · ' + tags[0] : ''}`}
          options={tags.map((value) => ({ value, label: value }))}
          onChange={(value) => onChange(setDefaultOutbound(config, value || ''))}
        />
      </SettingListItem>
      <SettingListItem
        paddings="small"
        title="DNS для адресов серверов"
        description="Разрешает доменные имена исходящих серверов. Настройки отдельных подключений имеют приоритет."
      >
        <Select
          showSearch
          allowClear
          style={{ width: '100%' }}
          value={
            String(typeof resolver === 'string' ? resolver : object(resolver).server || '') ||
            undefined
          }
          placeholder={servers.length ? 'Автоматически' : 'Добавьте сервер в разделе DNS'}
          options={options(servers)}
          onChange={(value) => onChange(setDefaultDomainResolver(config, value || ''))}
        />
      </SettingListItem>
      {(httpClients.length > 0 || !!route.default_http_client) && (
        <SettingListItem
          paddings="small"
          title="HTTP-клиент по умолчанию"
          description="Профили доступны в дополнительных настройках сети."
        >
          <Select
            allowClear
            style={{ width: '100%' }}
            value={String(route.default_http_client || '') || undefined}
            placeholder="Автоматически"
            options={options(httpClients)}
            onChange={(value) => change('default_http_client', value)}
          />
        </SettingListItem>
      )}
      {[
        [
          'auto_detect_interface',
          'Автовыбор сетевого интерфейса',
          'Ядро отслеживает смену основного сетевого подключения.',
        ],
        [
          'find_process',
          'Определять процесс',
          'Для правил, которые учитывают имя процесса или путь к приложению.',
        ],
        [
          'find_neighbor',
          'Определять соседние устройства',
          'Для правил по MAC-адресам устройств локальной сети.',
        ],
      ].map(([field, title, description]) => (
        <SettingListItem key={field} paddings="small" title={title} description={description}>
          <Switch checked={route[field] === true} onChange={(enabled) => change(field, enabled)} />
        </SettingListItem>
      ))}
    </>
  );
}
