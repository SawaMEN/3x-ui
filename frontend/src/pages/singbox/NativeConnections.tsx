import { useState } from 'react';
import {
  Alert,
  Button,
  Dropdown,
  Empty,
  Input,
  Modal,
  Select,
  Space,
  Table,
  Tag,
  message,
} from 'antd';
import {
  CopyOutlined,
  DeleteOutlined,
  EditOutlined,
  ExportOutlined,
  PlusOutlined,
  StarFilled,
  StarOutlined,
} from '@ant-design/icons';
import { useMediaQuery } from '@/hooks/useMediaQuery';
import ManagedNodeRouteOutbounds from '@/pages/xray/outbounds/ManagedNodeRouteOutbounds';
import { object, records, setDefaultOutbound, type ConfigObject } from './simple-settings';
import { outboundProtocolLabel, strings, text } from './outbound-editor-model';
import { isNativeEndpoint } from './native-import';
import { checkedConnections, connectionTags, groupLabels, isGroup } from './native-groups';
import { putConnection, referencePaths, removeConnection } from './config-references';
import { uniqueTag } from './share-links';
import { CheckAll, ConnectionCheck, useConnectionChecks } from './ConnectionChecks';
import SingBoxOutboundModal from './SingBoxOutboundModal';
import OutboundSubscriptions from './OutboundSubscriptions';

const localTypes = new Set([
  'block',
  'direct',
  'bridge',
  'dns',
  'zapret2',
  'masque-server',
  'openvpn-server',
  'tunnel_server',
]);
const isLocal = (item: ConfigObject) => localTypes.has(text(item.type));

export type Removal = { removeTag: string; replacement: string };

type Props = {
  config: ConfigObject;
  onChange: (config: ConfigObject) => void;
  onRemove: (config: ConfigObject, removal: Removal) => void;
  onSubscriptionsChanged: () => void;
  subscriptions: string[];
  issues: string[];
  upstream: boolean;
  groups: boolean;
  dirty: boolean;
  running: boolean;
  busy: boolean;
  onNavigate: (path: string) => void;
};

export default function NativeConnections({
  config,
  onChange,
  onRemove,
  onSubscriptionsChanged,
  subscriptions,
  issues,
  upstream,
  groups,
  dirty,
  running,
  busy,
  onNavigate,
}: Props) {
  const [api, holder] = message.useMessage();
  const [modal, modalHolder] = Modal.useModal();
  const [search, setSearch] = useState('');
  const [filter, setFilter] = useState('');
  const [editor, setEditor] = useState<{ index: number | null; type: string } | null>(null);
  const [subscription, setSubscription] = useState<string | null>(null);
  const { isMobile } = useMediaQuery();
  const checks = useConnectionChecks(config);
  const items = [...records(config.outbounds), ...records(config.endpoints)];
  const tags = connectionTags(items, subscriptions);
  const suggested = connectionTags(
    items.filter((row) => !isGroup(row) && !isLocal(row)),
    subscriptions,
  );
  const current = text(object(config.route).final) || text(records(config.outbounds)[0]?.tag);
  const entries = items
    .map((item, index) => ({ item, index }))
    .filter(({ item }) => isGroup(item) === groups);
  const rows = entries.filter(
    ({ item }) =>
      (!filter || item.type === filter) &&
      [item.tag, item.type, item.server, ...strings(item.outbounds)]
        .join(' ')
        .toLowerCase()
        .includes(search.trim().toLowerCase()),
  );
  type Entry = (typeof rows)[number];
  const canCheck = (item: ConfigObject) =>
    !!item.tag &&
    !dirty &&
    !busy &&
    running &&
    !isLocal(item) &&
    !issues.some((issue) => issue.includes('"' + item.tag + '"'));
  const checkTags = rows.filter(({ item }) => canCheck(item)).map(({ item }) => text(item.tag));
  function update(next: ConfigObject) {
    try {
      onChange(checkedConnections(next));
      setEditor(null);
      setFilter('');
      setSearch('');
    } catch (error) {
      api.error(error instanceof Error ? error.message : String(error));
    }
  }
  function openSubscriptions(url = '') {
    if (dirty || busy) {
      api.warning(
        'Сначала сохраните или отмените правки ядра. Изменения подписок применяются отдельно.',
      );
      return;
    }
    setEditor(null);
    setSubscription(url);
  }
  function confirmRemove({ item, index }: Entry) {
    const tag = text(item.tag);
    const paths = referencePaths(config, 'connection', tag);
    const choices = tags.filter((t) => t !== tag);
    const needsTarget = paths.length > 0 || current === tag;
    let replacement = '';
    modal.confirm({
      title: 'Удалить ' + tag + '?',
      content: (
        <Space orientation="vertical" style={{ width: '100%' }}>
          {paths.length > 0 && <span>Связанные настройки · {paths.join(', ')}</span>}
          {current === tag && <span>Сейчас это выход по умолчанию.</span>}
          <span>
            Замена применяется к правилам, группам и узлам при сохранении. За один раз можно
            заменить одно подключение.
          </span>
          <Select
            allowClear
            showSearch
            aria-label="Замена удаляемого подключения"
            placeholder={needsTarget ? 'Выберите замену' : 'Без замены'}
            style={{ width: '100%' }}
            options={choices.map((value) => ({ value, label: value }))}
            onChange={(value) => {
              replacement = value || '';
            }}
          />
        </Space>
      ),
      okButtonProps: { danger: true },
      okText: 'Удалить из черновика',
      cancelText: 'Отмена',
      onOk: async () => {
        try {
          if (needsTarget && !replacement) throw new Error('Для этого подключения нужна замена.');
          const next = checkedConnections(
            removeConnection(config, index, replacement, subscriptions),
          );
          onRemove(next, { removeTag: tag, replacement });
        } catch (error) {
          api.error(error instanceof Error ? error.message : String(error));
          throw error;
        }
      },
    });
  }
  function exportRows() {
    const blob = new Blob(
      [JSON.stringify(groups ? entries.map((row) => row.item) : items, null, 2)],
      { type: 'application/json' },
    );
    const url = URL.createObjectURL(blob);
    const anchor = document.createElement('a');
    anchor.href = url;
    anchor.download = groups ? 'singbox-groups.json' : 'singbox-outbounds.json';
    anchor.click();
    URL.revokeObjectURL(url);
  }
  const name = ({ item }: Entry) => (
    <Space wrap size={4}>
      <Tag color="blue">{text(item.tag) || 'Без названия'}</Tag>
      {current === item.tag && <Tag color="success">По умолчанию</Tag>}
      {isNativeEndpoint(item) && <Tag>Туннель</Tag>}
    </Space>
  );
  const protocol = ({ item }: Entry) =>
    groups ? groupLabels[text(item.type)] : outboundProtocolLabel(text(item.type));
  const destination = ({ item }: Entry) => {
    if (groups)
      return (
        <Space orientation="vertical" size={2}>
          <span>{strings(item.outbounds).join(' · ') || 'Нет участников'}</span>
          <span className="singbox-description">
            {item.type === 'urltest'
              ? `Интервал ${item.interval || '3m'} · допуск ${item.tolerance ?? 50} мс`
              : item.type === 'balancer'
                ? text(item.strategy) || 'round-robin'
                : 'Выбран по умолчанию · ' +
                  (text(item.default) || strings(item.outbounds)[0] || '—')}
          </span>
        </Space>
      );
    if (item.type === 'warp' || item.type === 'masque')
      return 'Cloudflare WARP · ' + (text(object(item.masque).vhttp) || 'авто');
    return (
      <Space wrap>
        {item.server
          ? text(item.server) + (item.server_port ? ':' + item.server_port : '')
          : 'Локальный'}
        {object(item.tls).enabled === true && <Tag color="green">TLS</Tag>}
      </Space>
    );
  };
  const check = ({ item }: Entry) =>
    isLocal(item) ? (
      '—'
    ) : (
      <ConnectionCheck checks={checks} tag={text(item.tag)} disabled={!canCheck(item)} />
    );
  const actions = (entry: Entry) => {
    const { index, item } = entry;
    const tag = text(item.tag);
    return (
      <Space size={4} wrap>
        <Button
          size="small"
          type="text"
          icon={<EditOutlined />}
          aria-label="Изменить"
          title="Изменить"
          onClick={() => setEditor({ index, type: text(item.type) })}
        />
        <Button
          size="small"
          type="text"
          title="Выбрать по умолчанию"
          aria-label={'Выбрать по умолчанию ' + tag}
          disabled={!tag || current === tag}
          icon={current === tag ? <StarFilled /> : <StarOutlined />}
          onClick={() => onChange(setDefaultOutbound(config, tag))}
        />
        <Button
          size="small"
          type="text"
          title="Дублировать"
          aria-label={'Дублировать ' + tag}
          icon={<CopyOutlined />}
          onClick={() =>
            update(
              putConnection(config, null, {
                ...structuredClone(item),
                tag: uniqueTag(tag + '-copy', tags),
              }),
            )
          }
        />
        <Button
          size="small"
          type="text"
          danger
          icon={<DeleteOutlined />}
          title="Удалить"
          aria-label={'Удалить ' + tag}
          disabled={!tag || busy}
          onClick={() => confirmRemove(entry)}
        />
      </Space>
    );
  };
  const add = (type: string) => setEditor({ type, index: null });
  const noRows = (
    <Empty
      image={Empty.PRESENTED_IMAGE_SIMPLE}
      description={
        entries.length
          ? 'Совпадений нет'
          : groups
            ? 'Нет групп подключений'
            : 'Нет исходящих подключений'
      }
    />
  );
  return (
    <>
      {holder}
      {modalHolder}
      <div className="singbox-section-header">
        <div>
          <div className="singbox-section-title">
            {groups ? 'Балансировка и выбор выхода' : 'Исходящие подключения'} · {entries.length}
          </div>
          <div className="singbox-section-description">
            {groups
              ? 'Группу можно выбрать в правилах маршрутизации или назначить выходом по умолчанию.'
              : 'Серверы и туннели. Звезда назначает выход по умолчанию.'}
          </div>
        </div>
        <Space wrap>
          {groups ? (
            <>
              <Button
                type="primary"
                icon={<PlusOutlined aria-hidden />}
                onClick={() => add('urltest')}
              >
                По задержке
              </Button>
              <Button onClick={() => add('selector')}>Ручной выбор</Button>
              {!upstream && <Button onClick={() => add('balancer')}>Распределение нагрузки</Button>}
            </>
          ) : (
            <>
              <Button
                type="primary"
                icon={<PlusOutlined aria-hidden />}
                aria-label="Добавить outbound"
                onClick={() => add('vless')}
              >
                Добавить подключение
              </Button>
              <Button disabled={busy} onClick={() => openSubscriptions()}>
                Подписки
              </Button>
              {!upstream && <Button onClick={() => add('warp')}>WARP</Button>}
            </>
          )}
        </Space>
      </div>
      {groups && !suggested.length && (
        <Alert
          showIcon
          type="info"
          title="Добавьте сервер, туннель или подписку для автоматического подбора участников."
          action={<Button onClick={() => onNavigate('/outbound')}>К исходящим</Button>}
        />
      )}
      <div className="core-filter-bar">
        <Input.Search
          allowClear
          aria-label={groups ? 'Поиск групп' : 'Поиск исходящих подключений'}
          placeholder={groups ? 'Название или участник' : 'Название, протокол или адрес'}
          value={search}
          onChange={(e) => setSearch(e.target.value)}
        />
        <Select
          allowClear
          aria-label="Фильтр по типу"
          placeholder="Все типы"
          value={filter || undefined}
          onChange={(value) => setFilter(value || '')}
          options={[...new Set(entries.map(({ item }) => text(item.type)))].map((value) => ({
            value,
            label: groupLabels[value] || outboundProtocolLabel(value),
          }))}
        />
        <CheckAll tags={checkTags} checks={checks} />
        <Dropdown
          menu={{
            items: [
              {
                key: 'export',
                icon: <ExportOutlined />,
                label: groups ? 'Экспорт групп в JSON' : 'Экспорт всех подключений в JSON',
                onClick: exportRows,
              },
              {
                key: 'other',
                label: groups ? 'К исходящим' : 'К балансировщикам',
                onClick: () => onNavigate(groups ? '/outbound' : '/singbox#balancer'),
              },
              {
                key: 'json',
                label: 'Редактор JSON',
                onClick: () => onNavigate('/singbox#advanced'),
              },
            ],
          }}
        >
          <Button>Ещё</Button>
        </Dropdown>
      </div>
      {(!running || dirty) && (
        <p className="singbox-description">
          {!running
            ? 'Для проверки подключений запустите ядро.'
            : 'Для проверки подключений и изменения подписок сохраните черновик.'}
        </p>
      )}
      {isMobile ? (
        <div className="core-mobile-list">
          {rows.length
            ? rows.map((entry) => (
                <article key={entry.index}>
                  {name(entry)}
                  <strong>{protocol(entry)}</strong>
                  {destination(entry)}
                  <div className="core-mobile-actions">
                    {check(entry)}
                    {actions(entry)}
                  </div>
                </article>
              ))
            : noRows}
        </div>
      ) : (
        <Table<Entry>
          size="small"
          rowKey="index"
          dataSource={rows}
          locale={{ emptyText: noRows }}
          pagination={rows.length > 25 ? { pageSize: 25, showSizeChanger: false } : false}
          scroll={{ x: 770 }}
          columns={[
            { title: 'Название', render: (_, entry) => name(entry) },
            { title: groups ? 'Выбор' : 'Протокол', render: (_, entry) => protocol(entry) },
            { title: groups ? 'Участники' : 'Адрес', render: (_, entry) => destination(entry) },
            { title: 'Проверка', width: 145, render: (_, entry) => check(entry) },
            { title: 'Действия', width: 172, render: (_, entry) => actions(entry) },
          ]}
        />
      )}
      {!groups && (
        <ManagedNodeRouteOutbounds
          engine="sing-box"
          final={text(object(config.route).final)}
          rules={records(object(config.route).rules)}
        />
      )}
      {subscription !== null && (
        <OutboundSubscriptions
          open
          initialURL={subscription}
          onClose={() => setSubscription(null)}
          replacementTags={tags}
          onTagsChanged={onSubscriptionsChanged}
        />
      )}
      {editor && (
        <SingBoxOutboundModal
          open
          initialType={editor.type}
          upstream={upstream}
          suggestedMembers={suggested}
          groupsOnly={groups}
          value={editor.index === null ? null : items[editor.index]}
          existingTags={tags}
          onSubscriptionURL={openSubscriptions}
          onCancel={() => setEditor(null)}
          onSave={(next, additional = []) => {
            try {
              update(putConnection(config, editor.index, next, additional));
            } catch (error) {
              api.error(error instanceof Error ? error.message : String(error));
            }
          }}
        />
      )}
    </>
  );
}
