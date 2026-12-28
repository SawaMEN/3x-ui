import { useRef, useState } from 'react';
import { Button, Empty, Input, Modal, Space, Switch, Table, Tag } from 'antd';
import {
  ArrowDownOutlined,
  ArrowUpOutlined,
  CopyOutlined,
  DeleteOutlined,
  EditOutlined,
  HolderOutlined,
  PlusOutlined,
} from '@ant-design/icons';
import { useMediaQuery } from '@/hooks/useMediaQuery';
import { usePointerRowReorder } from '@/hooks/usePointerRowReorder';
import { isQuickRule } from '@/pages/xray/routing/quick-routing';
import { basicRuleTitle } from './native-routing-basic';
import { routeRuleSummary } from './route-rule';
import type { ConfigObject } from './simple-settings';

type Props = {
  rules: ConfigObject[];
  onChange: (rules: ConfigObject[]) => void;
  onEdit: (index: number | null) => void;
  onTab: (key: string) => void;
};

export default function NativeRules({ rules, onChange, onEdit, onTab }: Props) {
  const { isMobile } = useMediaQuery();
  const [modal, holder] = Modal.useModal();
  const [search, setSearch] = useState('');
  const query = search.trim().toLowerCase();
  const containerRef = useRef<HTMLDivElement>(null);
  const rows = rules
    .map((rule, index) => {
      const comment = String(rule.comment || '');
      const basic = comment.startsWith('panel-basic:') || comment.startsWith('panel-inbound:');
      const quick = isQuickRule(rule, 'sing-box');
      const label = comment.startsWith('panel-inbound:')
        ? 'Входящее · ' + comment.slice('panel-inbound:'.length)
        : basicRuleTitle(comment);
      const target = String(rule.outbound || rule.action || 'route');
      const summary = routeRuleSummary(rule);
      return { rule, index, label, target, summary, basic, quick };
    })
    .filter((row) =>
      [row.summary, row.label, row.target, row.rule.comment]
        .join(' ')
        .toLowerCase()
        .includes(query),
    );
  type Entry = (typeof rows)[number];
  const move = (from: number, to: number) => {
    if (query || from === to || to < 0 || to >= rules.length) return;
    const next = [...rules];
    next.splice(to, 0, ...next.splice(from, 1));
    onChange(next);
  };
  const { drag, onPointerDown } = usePointerRowReorder<number>({
    containerRef,
    disabled: !!query,
    getRowKey: (row) => (row.dataset.rowKey == null ? null : Number(row.dataset.rowKey)),
    onDrop: ({ from, to, after }) => move(from, to + Number(after) - Number(from < to)),
  });
  const dragClass = (index: number) =>
    drag?.from === index
      ? 'core-dragging'
      : drag?.to === index
        ? drag.after
          ? 'core-drop-after'
          : 'core-drop-before'
        : '';
  const position = ({ index }: Entry) => (
    <Space size={4}>
      <Button
        size="small"
        type="text"
        className="core-drag"
        disabled={!!query}
        title="Перетащить правило"
        aria-label={'Перетащить правило ' + (index + 1)}
        onPointerDown={(event) => onPointerDown(index, event)}
        icon={<HolderOutlined />}
      />
      {index + 1}
    </Space>
  );
  const toggle = ({ rule, index }: Entry) => (
    <Switch
      size="small"
      checked={rule.enabled !== false}
      aria-label={'Правило ' + (index + 1)}
      onChange={(enabled) =>
        onChange(rules.map((item, i) => (i === index ? { ...item, enabled } : item)))
      }
    />
  );
  const target = ({ rule, target }: Entry) => (
    <Tag color={rule.outbound ? 'blue' : rule.action === 'reject' ? 'red' : 'default'}>
      {target}
    </Tag>
  );
  const actions = ({ rule, index, basic, quick, label }: Entry) => (
    <Space size={4} wrap>
      <Button
        type="text"
        size="small"
        title="Изменить"
        aria-label={'Изменить правило ' + (index + 1)}
        icon={<EditOutlined />}
        onClick={() => (basic ? onTab('basic') : quick ? onTab('quick') : onEdit(index))}
      />
      <Button
        type="text"
        size="small"
        title="Выше"
        icon={<ArrowUpOutlined />}
        disabled={!!query || !index}
        onClick={() => move(index, index - 1)}
      />
      <Button
        type="text"
        size="small"
        title="Ниже"
        icon={<ArrowDownOutlined />}
        disabled={!!query || index === rules.length - 1}
        onClick={() => move(index, index + 1)}
      />
      <Button
        type="text"
        size="small"
        title="Дублировать"
        icon={<CopyOutlined />}
        disabled={!!(rule.routingListId || rule.routingListCategory)}
        onClick={() => {
          const copy = structuredClone(rule);
          if (basic || quick) copy.comment = 'Копия · ' + label;
          onChange([...rules.slice(0, index + 1), copy, ...rules.slice(index + 1)]);
        }}
      />
      <Button
        type="text"
        size="small"
        danger
        title="Удалить"
        aria-label={'Удалить правило ' + (index + 1)}
        icon={<DeleteOutlined />}
        onClick={() =>
          modal.confirm({
            title: 'Удалить правило №' + (index + 1) + '?',
            content: routeRuleSummary(rule),
            okText: 'Удалить',
            cancelText: 'Отмена',
            okButtonProps: { danger: true },
            onOk: () => onChange(rules.filter((_, i) => i !== index)),
          })
        }
      />
    </Space>
  );
  return (
    <div ref={containerRef}>
      {holder}
      <div className="singbox-list-toolbar">
        <Button type="primary" icon={<PlusOutlined aria-hidden />} onClick={() => onEdit(null)}>
          Добавить правило
        </Button>
        <Input.Search
          style={{ maxWidth: 460 }}
          placeholder="Условие, назначение или комментарий"
          aria-label="Поиск правил маршрутизации"
          allowClear
          value={search}
          onChange={(event) => setSearch(event.target.value)}
        />
      </div>
      <p className="singbox-description">
        {query
          ? 'Очистите поиск, чтобы менять порядок правил.'
          : 'Ядро проверяет правила сверху вниз. Перетаскивайте строки или используйте стрелки. Здесь видны и автоматические правила.'}
      </p>
      {isMobile ? (
        <div className="core-mobile-list">
          {rows.length ? (
            rows.map((entry) => (
              <article
                key={entry.index}
                data-row-key={entry.index}
                className={dragClass(entry.index)}
              >
                <div className="core-mobile-actions">
                  {position(entry)}
                  {target(entry)}
                  {toggle(entry)}
                </div>
                {entry.label && <strong>{entry.label}</strong>}
                {entry.summary}
                {actions(entry)}
              </article>
            ))
          ) : (
            <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="Правил нет" />
          )}
        </div>
      ) : (
        <Table<Entry>
          size="small"
          pagination={false}
          scroll={{ x: 790 }}
          rowKey="index"
          dataSource={rows}
          onRow={(entry) => ({ className: dragClass(entry.index) })}
          columns={[
            { title: '#', width: 68, render: (_, row) => position(row) },
            { title: 'Вкл.', width: 58, render: (_, row) => toggle(row) },
            { title: 'Условия', render: (_, row) => row.summary },
            { title: 'Назначение', width: 150, render: (_, row) => target(row) },
            { title: 'Комментарий', render: (_, row) => row.label || '—' },
            { title: 'Действия', width: 208, render: (_, row) => actions(row) },
          ]}
        />
      )}
    </div>
  );
}
