import { GeoTokenInput } from '@/components/geodata';
import { parseTokens } from '@/lib/xray/geoTokens';
import AdvancedTemplate from './AdvancedTemplate';
import CoreDefaults from './CoreDefaults';
import CoreTabs from './CoreTabs';
import NativeRules from './NativeRules';
import RoutePreview from './RoutePreview';
import NativeConnections, { type Removal } from './NativeConnections';
import { checkedConnections, connectionTags } from './native-groups';
import { editableConfig, type JsonDraft } from './template-editor';
import { useCoreNavigation } from './useCoreNavigation';
import { singBoxHealthIssues } from './config-health';
import { prepareRouteRule, routePorts } from './route-rule';
import { useCallback, useEffect, useState } from 'react';
import type { ReactNode } from 'react';
import { useLocation, useNavigate } from 'react-router';
import { useTranslation } from 'react-i18next';
import {
  Alert,
  Button,
  Card,
  ConfigProvider,
  FloatButton,
  Input,
  InputNumber,
  Layout,
  Modal,
  Result,
  Row,
  Col,
  Select,
  Space,
  Spin,
  Switch,
  Tag,
  message,
} from 'antd';
import {
  CodeOutlined,
  ControlOutlined,
  ClockCircleOutlined,
  FileTextOutlined,
  AimOutlined,
  UnorderedListOutlined,
  ThunderboltOutlined,
  BookOutlined,
  SafetyCertificateOutlined,
  ApiOutlined,
  GlobalOutlined,
  SettingOutlined,
  DeleteOutlined,
  PlusOutlined,
  ReloadOutlined,
  SaveOutlined,
} from '@ant-design/icons';

import AdBlockTab from '@/pages/adblock/AdBlockTab';
import GatewayModeControl from '@/pages/settings/GatewayModeControl';
import { SettingListItem } from '@/components/ui';
import AppSidebar from '@/layouts/AppSidebar';
import { HttpUtil } from '@/utils';
import { useTheme } from '@/hooks/useTheme';
import './SingBoxPage.css';
import DnsWorkspace from './DnsWorkspace';
import WarpSites from './WarpSites';
import NativeRoutingBasic from './NativeRoutingBasic';
import { basicRuleTitle } from './native-routing-basic';
import QuickRoutingPanel from '@/pages/xray/routing/QuickRoutingPanel';
import { migrateLegacyWARPConfig } from './masque-settings';
import RoutingCatalogTab from '@/pages/xray/routing/RoutingCatalogTab';
import { catalogAssignedRules, nativeCatalogRule, putNativeCatalogRule } from './catalog-rules';

type SectionKey =
  | 'schema'
  | 'log'
  | 'dns'
  | 'ntp'
  | 'certificate'
  | 'certificate_providers'
  | 'http_clients'
  | 'network_namespaces'
  | 'endpoints'
  | 'outbounds'
  | 'route'
  | 'experimental';

type JsonObject = Record<string, unknown>;
type ConfigMap = JsonObject;
type ApiMsg<T = unknown> = { success?: boolean; msg?: string; obj?: T };

type Snapshot = {
  warnings?: string[];
  inboundTags?: string[];
  subscriptionTags?: string[];
  config: ConfigMap;
  running: boolean;
  version: string;
  configPath: string;
  configSource: 'disk' | 'generated' | string;
  configModified: string;
  managedSections: string[];
};

const sectionFallbacks: Record<SectionKey, unknown> = {
  schema: '',
  log: {},
  dns: { servers: [] },
  ntp: {},
  certificate: {},
  certificate_providers: [],
  http_clients: [],
  network_namespaces: [],
  endpoints: [],
  outbounds: [],
  route: {},
  experimental: {},
};

function asObject(value: unknown): JsonObject {
  return value && typeof value === 'object' && !Array.isArray(value) ? (value as JsonObject) : {};
}

function asObjectArray(value: unknown): JsonObject[] {
  return Array.isArray(value) ? value.map(asObject) : [];
}

function asString(value: unknown): string {
  return typeof value === 'string' ? value : '';
}

function asNumber(value: unknown, fallback = 0): number {
  return typeof value === 'number' && Number.isFinite(value) ? value : fallback;
}

function asBoolean(value: unknown, fallback = false): boolean {
  return typeof value === 'boolean' ? value : fallback;
}

function asStringArray(value: unknown): string[] {
  return Array.isArray(value)
    ? value.filter((item): item is string => typeof item === 'string')
    : [];
}

function prettyJson(value: unknown) {
  return JSON.stringify(value ?? {}, null, 2);
}

function Field({
  label,
  children,
  span = 12,
  hint,
}: {
  label: string;
  children: ReactNode;
  span?: number;
  hint?: string;
}) {
  return (
    <Col xs={24} md={span}>
      <div className="singbox-field">
        <div className="singbox-field-label">{label}</div>
        {hint && <div className="singbox-field-hint">{hint}</div>}
        {children}
      </div>
    </Col>
  );
}

function TextField({
  value,
  onChange,
  placeholder,
}: {
  value: string;
  onChange: (value: string) => void;
  placeholder?: string;
}) {
  return (
    <Input
      value={value}
      placeholder={placeholder}
      onChange={(event) => onChange(event.target.value)}
    />
  );
}

function NumberField({
  value,
  onChange,
  min = 0,
  max,
}: {
  value: number;
  onChange: (value: number) => void;
  min?: number;
  max?: number;
}) {
  return (
    <InputNumber
      style={{ width: '100%' }}
      value={value}
      min={min}
      max={max}
      onChange={(value) => onChange(typeof value === 'number' ? value : 0)}
    />
  );
}

function ToggleField({
  checked,
  onChange,
}: {
  checked: boolean;
  onChange: (value: boolean) => void;
}) {
  return <Switch checked={checked} onChange={onChange} />;
}

function StringListField({
  value,
  onChange,
  placeholder,
}: {
  value: string[];
  onChange: (value: string[]) => void;
  placeholder?: string;
}) {
  return (
    <Input
      value={value.join(', ')}
      placeholder={placeholder}
      onChange={(event) =>
        onChange(
          event.target.value
            .split(',')
            .map((item) => item.trim())
            .filter(Boolean),
        )
      }
    />
  );
}

function JsonModal({
  title,
  value,
  onApply,
  buttonText = 'JSON',
}: {
  title: string;
  value: unknown;
  onApply: (value: unknown) => void;
  buttonText?: string;
}) {
  const [open, setOpen] = useState(false);
  const [text, setText] = useState('');
  const [error, setError] = useState('');

  const openEditor = () => {
    setText(prettyJson(value));
    setError('');
    setOpen(true);
  };

  const apply = () => {
    try {
      const parsed: unknown = JSON.parse(text);
      if (
        Array.isArray(value)
          ? !Array.isArray(parsed)
          : !parsed || typeof parsed !== 'object' || Array.isArray(parsed)
      )
        throw new Error(Array.isArray(value) ? 'Ожидается JSON-массив.' : 'Ожидается JSON-объект.');
      onApply(parsed);
      setOpen(false);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  };

  return (
    <>
      <Button icon={<CodeOutlined />} onClick={openEditor}>
        {buttonText}
      </Button>
      <Modal
        open={open}
        title={title}
        width={960}
        okText="Применить"
        cancelText="Отмена"
        onCancel={() => setOpen(false)}
        onOk={apply}
      >
        {error && <Alert type="error" showIcon title={error} style={{ marginBottom: 12 }} />}
        <Input.TextArea
          value={text}
          onChange={(event) => setText(event.target.value)}
          spellCheck={false}
          autoSize={{ minRows: 18, maxRows: 32 }}
          style={{ fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace' }}
        />
      </Modal>
    </>
  );
}

function SectionHeader({
  title,
  description,
  onJson,
  onReset,
}: {
  title: string;
  description?: string;
  onJson?: () => void;
  onReset?: () => void;
}) {
  return (
    <div className="singbox-section-header">
      <div>
        <div className="singbox-section-title">{title}</div>
        {description && <div className="singbox-section-description">{description}</div>}
      </div>
      <Space wrap>
        {onReset && (
          <Button icon={<ReloadOutlined aria-hidden />} onClick={onReset}>
            Сбросить раздел
          </Button>
        )}
        {onJson && (
          <Button icon={<CodeOutlined />} onClick={onJson}>
            Расширенный JSON
          </Button>
        )}
      </Space>
    </div>
  );
}

function ListToolbar({ label, onAdd }: { label: string; onAdd: () => void }) {
  return (
    <div className="singbox-list-toolbar">
      <strong>{label}</strong>
      <Button type="primary" icon={<PlusOutlined />} onClick={onAdd}>
        Добавить
      </Button>
    </div>
  );
}

function CommonListItem({
  item,
  index,
  fields,
  onChange,
  onDelete,
  title,
  children,
}: {
  item: JsonObject;
  index: number;
  fields: Array<{ key: string; label: string; type?: 'number' | 'text' }>;
  onChange: (index: number, patch: JsonObject) => void;
  onDelete: (index: number) => void;
  title: string;
  children?: ReactNode;
}) {
  return (
    <Card size="small" className="singbox-item-card">
      <div className="singbox-item-card-header">
        <strong>{title}</strong>
        <Button danger type="text" icon={<DeleteOutlined />} onClick={() => onDelete(index)} />
      </div>
      <Row gutter={[12, 12]}>
        {fields.map((field) => (
          <Field key={field.key} label={field.label}>
            {field.type === 'number' ? (
              <NumberField
                value={asNumber(item[field.key])}
                onChange={(value) => onChange(index, { [field.key]: value })}
                min={0}
                max={65535}
              />
            ) : (
              <TextField
                value={asString(item[field.key])}
                onChange={(value) => onChange(index, { [field.key]: value })}
              />
            )}
          </Field>
        ))}
      </Row>
      {children && <div className="singbox-item-actions">{children}</div>}
    </Card>
  );
}

function SingBoxRouteRuleModal({
  open,
  value,
  inboundTags,
  outboundTags,
  ruleSetTags,
  onCancel,
  onSave,
}: {
  open: boolean;
  value: JsonObject | null;
  inboundTags: string[];
  outboundTags: string[];
  ruleSetTags: string[];
  onCancel: () => void;
  onSave: (value: JsonObject) => void;
}) {
  const [draft, setDraft] = useState<JsonObject>({});
  const [error, setError] = useState('');
  const catalogManaged =
    typeof draft.routingListId === 'number' || typeof draft.routingListCategory === 'string';
  useEffect(() => {
    if (!open) return;
    const nextDraft = value ? JSON.parse(JSON.stringify(value)) : {};
    for (const key of [
      'domain',
      'domain_suffix',
      'domain_keyword',
      'domain_regex',
      'ip_cidr',
      'source_ip_cidr',
      'protocol',
      'network',
      'inbound',
      'rule_set',
    ]) {
      if (typeof nextDraft[key] === 'string') nextDraft[key] = [nextDraft[key]];
    }
    const timer = window.setTimeout(() => {
      setDraft(nextDraft);
      setError('');
    }, 0);
    return () => window.clearTimeout(timer);
  }, [open, value]);

  const patch = (key: string, nextValue: unknown) => {
    setDraft((current) => {
      const next = { ...current };
      if (
        nextValue === '' ||
        nextValue === undefined ||
        (Array.isArray(nextValue) && nextValue.length === 0)
      )
        delete next[key];
      else next[key] = nextValue;
      return next;
    });
  };

  return (
    <Modal
      open={open}
      width={920}
      title={value ? 'Изменение правила' : 'Новое правило'}
      okText="Сохранить"
      cancelText="Отмена"
      onCancel={onCancel}
      onOk={() => {
        try {
          onSave(prepareRouteRule(draft));
        } catch (error) {
          setError(error instanceof Error ? error.message : String(error));
        }
      }}
    >
      <Alert
        type="info"
        showIcon
        title="Фильтр → назначение"
        description="Правила редактируются так же, как в Xray: условия собираются полями, JSON оставлен для редких параметров."
        style={{ marginBottom: 12 }}
      />
      {error && <Alert type="error" showIcon title={error} style={{ marginBottom: 12 }} />}
      {catalogManaged && (
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 12 }}
          title="Домены и IP управляются каталогом списков"
          description="Содержимое списка изменяется во вкладке «Каталог списков». Назначение и другие условия можно изменить здесь."
        />
      )}
      <Card size="small">
        <Row gutter={[12, 14]}>
          <Field label="Исходящее подключение">
            <Select
              allowClear
              style={{ width: '100%' }}
              disabled={!!draft.action && draft.action !== 'route'}
              value={asString(draft.outbound) || undefined}
              options={outboundTags.map((v) => ({ value: v, label: v }))}
              onChange={(v) => patch('outbound', v)}
            />
          </Field>
          <Field label="Действие">
            <Select
              allowClear
              style={{ width: '100%' }}
              value={asString(draft.action) || 'route'}
              options={[
                { value: 'route', label: 'Через подключение' },
                { value: 'reject', label: 'Блокировать' },
                ...['sniff', 'resolve', 'hijack-dns', 'route-options'].map((value) => ({
                  value,
                  label: value,
                })),
              ]}
              onChange={(v) =>
                setDraft((current) => {
                  const next: JsonObject = { ...current, action: v || 'route' };
                  if (next.action !== 'route') delete next.outbound;
                  return next;
                })
              }
            />
          </Field>
          <Field label="Комментарий" span={24}>
            <Input
              value={basicRuleTitle(asString(draft.comment))}
              disabled={asString(draft.comment).startsWith('panel-basic:')}
              onChange={(e) => patch('comment', e.target.value)}
              placeholder="Telegram через proxy"
            />
          </Field>
        </Row>
      </Card>
      <div className="singbox-rule-condition-editor">
        <div className="singbox-section-description">Условия правила</div>
        <Card size="small">
          <Row gutter={[12, 14]}>
            <Field label="Точные домены">
              <Select
                mode="tags"
                tokenSeparators={[',', '\n']}
                disabled={catalogManaged}
                style={{ width: '100%' }}
                value={asStringArray(draft.domain)}
                onChange={(v) => patch('domain', v)}
                placeholder="example.com"
              />
            </Field>
            <Field label="Домены и поддомены">
              <Select
                mode="tags"
                tokenSeparators={[',', '\n']}
                disabled={catalogManaged}
                style={{ width: '100%' }}
                value={asStringArray(draft.domain_suffix)}
                onChange={(v) => patch('domain_suffix', v)}
              />
            </Field>
            {!catalogManaged && (
              <>
                <Field label="GeoSite / geofile — домены">
                  <GeoTokenInput
                    kind="domain"
                    value={asStringArray(draft.routingGeoDomains).join(', ')}
                    onChange={(v) => patch('routingGeoDomains', parseTokens(v))}
                    placeholder="geosite:youtube, ext:geosite_RU.dat:ru-available-only-inside"
                  />
                </Field>
                <Field label="GeoIP / geofile — IP назначения">
                  <GeoTokenInput
                    kind="ip"
                    value={asStringArray(draft.routingGeoIPs).join(', ')}
                    onChange={(v) => patch('routingGeoIPs', parseTokens(v))}
                    placeholder="geoip:ru, ext:geoip_RU.dat:ru"
                  />
                </Field>
                <Field label="GeoIP / geofile — IP источника">
                  <GeoTokenInput
                    kind="ip"
                    value={asStringArray(draft.routingGeoSourceIPs).join(', ')}
                    onChange={(v) => patch('routingGeoSourceIPs', parseTokens(v))}
                    placeholder="geoip:private"
                  />
                </Field>
              </>
            )}
            <Field label="Ключевые слова доменов">
              <Select
                mode="tags"
                tokenSeparators={[',', '\n']}
                disabled={catalogManaged}
                style={{ width: '100%' }}
                value={asStringArray(draft.domain_keyword)}
                onChange={(v) => patch('domain_keyword', v)}
              />
            </Field>
            <Field label="Регулярные выражения доменов">
              <Select
                mode="tags"
                tokenSeparators={[',', '\n']}
                disabled={catalogManaged}
                style={{ width: '100%' }}
                value={asStringArray(draft.domain_regex)}
                onChange={(v) => patch('domain_regex', v)}
              />
            </Field>
            <Field label="IP / CIDR">
              <Select
                mode="tags"
                tokenSeparators={[',', '\n']}
                disabled={catalogManaged}
                style={{ width: '100%' }}
                value={asStringArray(draft.ip_cidr)}
                onChange={(v) => patch('ip_cidr', v)}
              />
            </Field>
            <Field label="IP источника / CIDR">
              <Select
                mode="tags"
                tokenSeparators={[',', '\n']}
                style={{ width: '100%' }}
                value={asStringArray(draft.source_ip_cidr)}
                onChange={(v) => patch('source_ip_cidr', v)}
              />
            </Field>
            <Field label="Порты назначения">
              <Input
                value={routePorts(draft)}
                onChange={(e) =>
                  setDraft((current) => {
                    const next: JsonObject = { ...current, port: e.target.value };
                    delete next.port_range;
                    return next;
                  })
                }
                placeholder="80, 443, 1000:2000"
              />
            </Field>
            <Field label="Порты источника">
              <Input
                value={routePorts(draft, true)}
                onChange={(e) =>
                  setDraft((current) => {
                    const next: JsonObject = { ...current, source_port: e.target.value };
                    delete next.source_port_range;
                    return next;
                  })
                }
              />
            </Field>
            <Field label="Протокол">
              <Select
                mode="multiple"
                style={{ width: '100%' }}
                value={asStringArray(draft.protocol)}
                options={['http', 'tls', 'quic', 'dns', 'bittorrent'].map((v) => ({
                  value: v,
                  label: v,
                }))}
                onChange={(v) => patch('protocol', v)}
              />
            </Field>
            <Field label="Сеть">
              <Select
                mode="multiple"
                style={{ width: '100%' }}
                value={asStringArray(draft.network)}
                options={['tcp', 'udp'].map((v) => ({ value: v, label: v }))}
                onChange={(v) => patch('network', v)}
              />
            </Field>
            <Field label="Входящие подключения">
              <Select
                mode="multiple"
                style={{ width: '100%' }}
                value={asStringArray(draft.inbound)}
                options={inboundTags.map((v) => ({ value: v, label: v }))}
                onChange={(v) => patch('inbound', v)}
              />
            </Field>
            <Field label="Наборы правил">
              <Select
                mode="multiple"
                style={{ width: '100%' }}
                value={asStringArray(draft.rule_set)}
                options={ruleSetTags.map((v) => ({ value: v, label: v }))}
                onChange={(v) => patch('rule_set', v)}
              />
            </Field>
          </Row>
        </Card>
        <div className="singbox-inline-actions">
          <JsonModal
            title="Правило — JSON"
            value={draft}
            onApply={(next) => setDraft(asObject(next))}
            buttonText="Редактировать JSON"
          />
        </div>
      </div>
    </Modal>
  );
}

export default function SingBoxPage({ upstream = false }: { upstream?: boolean }) {
  const { t } = useTranslation();
  const [messageApi, contextHolder] = message.useMessage();
  const [modalApi, modalContextHolder] = Modal.useModal();
  const { antdThemeConfig, isDark, isUltra } = useTheme();
  const location = useLocation();
  const navigate = useNavigate();
  const [snapshot, setSnapshot] = useState<Snapshot | null>(null);
  const [config, setConfig] = useState<ConfigMap>({});
  const sectionSlug =
    location.pathname === '/outbound'
      ? 'outbound'
      : location.pathname === '/routing'
        ? 'routing'
        : location.hash.replace(/^#/, '');
  // Legacy deep links remain valid, with no second layer of section tabs.
  const aliases: Record<string, string> = {
    groups: 'balancer',
    endpoints: 'outbound',
    certificates: 'advanced',
    network: 'advanced',
  };
  const sectionKeys = new Set([
    'basic',
    'balancer',
    'dns',
    'routing',
    'outbound',
    'adblock',
    'gateway',
    'advanced',
  ]);
  const routingTab = new URLSearchParams(location.search).get('routingTab');
  const resolvedSection =
    routingTab === 'adblock' ? 'adblock' : aliases[sectionSlug] || sectionSlug;
  const activeSection = sectionKeys.has(resolvedSection) ? resolvedSection : 'basic';
  const showAdvanced = activeSection === 'advanced';
  const utilitySection = activeSection === 'gateway' || activeSection === 'adblock';
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [fetchError, setFetchError] = useState('');
  const SECTION_LABELS: Record<string, ReactNode> = {
    basic: t('pages.singBox.sections.basic'),
    balancer: t('pages.xray.Balancers'),
    dns: 'DNS',
    routing: t('pages.singBox.sections.route'),
    outbound: t('pages.singBox.sections.outbounds'),
    adblock: 'AdBlock',
    gateway: 'Режим шлюза',
    advanced: t('pages.singBox.sections.advanced'),
  };

  const [jsonDraft, setJsonDraft] = useState<JsonDraft | null>(null);
  const [removal, setRemoval] = useState<Removal | undefined>();
  const initialAdvancedTab =
    sectionSlug === 'certificates' ? 'cert' : sectionSlug === 'network' ? 'network' : 'json';
  const [advancedTab, setAdvancedTab] = useState(initialAdvancedTab);
  const [saveError, setSaveError] = useState('');
  const [routeRuleModalOpen, setRouteRuleModalOpen] = useState(false);
  const [editingRouteRule, setEditingRouteRule] = useState<number | null>(null);
  const activeRoutingTab =
    routingTab && ['basic', 'rules', 'quick', 'catalog', 'tester'].includes(routingTab)
      ? routingTab
      : 'basic';
  const selectRoutingTab = (nextTab: string) => {
    const next = new URLSearchParams(location.search);
    next.set('routingTab', nextTab);
    navigate(
      { pathname: location.pathname, search: next.toString(), hash: location.hash },
      { replace: true, preventScrollReset: true },
    );
  };
  const [lastSection, setLastSection] = useState(activeSection);
  if (lastSection !== activeSection) {
    setLastSection(activeSection);
    setRouteRuleModalOpen(false);
    setJsonDraft(null);
    setAdvancedTab(initialAdvancedTab);
  }

  const sectionValue = useCallback((key: SectionKey, source: ConfigMap) => {
    const sourceKey = key === 'schema' ? '$schema' : key;
    return source[sourceKey] ?? sectionFallbacks[key];
  }, []);

  const refresh = useCallback(async () => {
    setLoading(true);
    setFetchError('');
    try {
      const msg = (await HttpUtil.get('/panel/api/setting/singbox/config')) as ApiMsg<Snapshot>;
      if (!msg?.success || !msg.obj?.config) {
        throw new Error(msg?.msg || 'Не удалось загрузить настройки sing-box');
      }
      const editable = editableConfig(msg.obj.config);
      setSnapshot({
        ...msg.obj,
        config: editable,
        subscriptionTags: msg.obj.subscriptionTags ?? [],
        inboundTags: msg.obj.inboundTags ?? connectionTags(asObjectArray(msg.obj.config.inbounds)),
      });
      setConfig(editable);
      setJsonDraft(null);
      setRemoval(undefined);
      setSaveError('');
    } catch (error) {
      setFetchError(error instanceof Error ? error.message : String(error));
    } finally {
      setLoading(false);
    }
  }, [setConfig, setSnapshot]);

  useEffect(() => {
    const initial = window.setTimeout(() => void refresh(), 0);
    return () => window.clearTimeout(initial);
  }, [refresh]);

  const updateSection = useCallback(
    (key: SectionKey, value: unknown) => {
      setConfig((current) => ({
        ...current,
        [key === 'schema' ? '$schema' : key]: value,
      }));
    },
    [setConfig],
  );

  const patchSection = useCallback(
    (key: SectionKey, patch: JsonObject) => {
      setConfig((current) => {
        const currentValue = asObject(current[key]);
        return {
          ...current,
          [key]: { ...currentValue, ...patch },
        };
      });
    },
    [setConfig],
  );

  const save = async () => {
    if (saving || loading || jsonDraft?.error) return;
    try {
      setSaveError('');
      const next = checkedConnections(editableConfig(migrateLegacyWARPConfig(config)));
      if (removal) {
        const tags = connectionTags(
          [...asObjectArray(next.outbounds), ...asObjectArray(next.endpoints)],
          snapshot?.subscriptionTags,
        );
        if (tags.includes(removal.removeTag))
          throw new Error(
            'В черновике снова используется удаляемое название. Отмените удаление или измените название.',
          );
        if (removal.replacement && !tags.includes(removal.replacement))
          throw new Error(
            'Выбранная замена переименована или удалена. Восстановите её перед сохранением.',
          );
      }
      if (asObjectArray(next.endpoints).some((item) => item.type === 'warp')) {
        const experimental = asObject(next.experimental);
        const cache = { ...asObject(experimental.cache_file) };
        cache.enabled = true;
        cache.store_warp_config ??= cache.store_masque_config ?? true;
        if (!asObjectArray(next.outbounds).some((item) => item.type === 'masque'))
          delete cache.store_masque_config;
        next.experimental = { ...experimental, cache_file: cache };
      }

      setSaving(true);
      const msg = (await HttpUtil.post('/panel/api/setting/singbox/config', {
        config: JSON.stringify(next),
        ...removal,
      })) as ApiMsg;
      if (!msg?.success) throw new Error(msg?.msg || 'Не удалось сохранить настройки sing-box');
      // The backend has already validated and published the applied settings.
      // A follow-up GET immediately reruns expensive config generation.
      setSnapshot((current) => (current ? { ...current, config: next } : current));
      // Edits made during an in-flight save must remain unsaved instead of
      // being overwritten by the response from an earlier revision.
      setConfig((current) => (current === config ? next : current));
      setRemoval(undefined);
      setJsonDraft((current) => (current === jsonDraft ? null : current));
      messageApi.success(t('pages.singBox.saved'));
    } catch (error) {
      setSaveError(error instanceof Error ? error.message : String(error));
    } finally {
      setSaving(false);
    }
  };

  const reset = async () => {
    setSaving(true);
    try {
      const msg = (await HttpUtil.post('/panel/api/setting/singbox/config/reset')) as ApiMsg;
      if (!msg?.success)
        throw new Error(msg?.msg || 'Не удалось вернуть сгенерированные настройки');
      messageApi.success(t('pages.singBox.resetDone'));
      await refresh();
    } catch (error) {
      messageApi.error(error instanceof Error ? error.message : String(error));
    } finally {
      setSaving(false);
    }
  };

  const renderLog = () => {
    const value = asObject(sectionValue('log', config));
    return (
      <>
        <SettingListItem title="Вести журнал">
          <Switch
            checked={!asBoolean(value.disabled)}
            onChange={(enabled) => patchSection('log', { disabled: !enabled })}
          />
        </SettingListItem>
        <SettingListItem
          title="Уровень журнала"
          description="Отладку включайте на время поиска ошибки."
        >
          <Select
            aria-label="Подробность журнала"
            style={{ width: '100%' }}
            value={asString(value.level) || 'info'}
            options={['trace', 'debug', 'info', 'warn', 'error', 'fatal', 'panic'].map((level) => ({
              label: level,
              value: level,
            }))}
            onChange={(level) => patchSection('log', { level })}
          />
        </SettingListItem>
        <SettingListItem
          title="Файл журнала"
          description="Оставьте пустым для вывода в системный журнал."
        >
          <TextField
            value={asString(value.output)}
            onChange={(output) => patchSection('log', { output })}
          />
        </SettingListItem>
        <SettingListItem title="Добавлять время к записям">
          <Switch
            checked={asBoolean(value.timestamp)}
            onChange={(timestamp) => patchSection('log', { timestamp })}
          />
        </SettingListItem>
      </>
    );
  };

  const renderNtp = () => {
    const value = asObject(sectionValue('ntp', config));
    return (
      <>
        <Row gutter={[12, 16]}>
          <Field label="Включено">
            <ToggleField
              checked={asBoolean(value.enabled)}
              onChange={(next) => patchSection('ntp', { enabled: next })}
            />
          </Field>
          <Field label="NTP-сервер">
            <TextField
              value={asString(value.server)}
              onChange={(next) => patchSection('ntp', { server: next })}
            />
          </Field>
          <Field label="Порт">
            <NumberField
              value={asNumber(value.server_port, 123)}
              onChange={(next) => patchSection('ntp', { server_port: next })}
              max={65535}
            />
          </Field>
          <Field label="Интервал">
            <TextField
              value={asString(value.interval)}
              onChange={(next) => patchSection('ntp', { interval: next })}
              placeholder="30m"
            />
          </Field>
          <Field label="DNS для NTP">
            <Select
              style={{ width: '100%' }}
              showSearch
              allowClear
              placeholder="По умолчанию"
              value={
                asString(value.domain_resolver) ||
                asString(asObject(value.domain_resolver).server) ||
                undefined
              }
              options={connectionTags(asObjectArray(asObject(config.dns).servers)).map((value) => ({
                value,
                label: value,
              }))}
              onChange={(server) =>
                patchSection('ntp', {
                  domain_resolver:
                    server && typeof value.domain_resolver === 'object'
                      ? { ...asObject(value.domain_resolver), server }
                      : server,
                })
              }
            />
          </Field>
          <Field label="Исходящее подключение">
            <Select
              style={{ width: '100%' }}
              showSearch
              allowClear
              placeholder="Напрямую"
              value={asString(value.detour) || undefined}
              options={outboundTags.map((value) => ({ value, label: value }))}
              onChange={(detour) => patchSection('ntp', { detour })}
            />
          </Field>
        </Row>
        <div className="singbox-json-action">
          <JsonModal
            title="NTP — расширенный JSON"
            value={value}
            onApply={(next) => updateSection('ntp', asObject(next))}
          />
        </div>
      </>
    );
  };

  const renderCertificate = () => {
    const value = asObject(sectionValue('certificate', config));
    return (
      <>
        <SectionHeader title="Сертификаты" description="Доверенные CA и пути к сертификатам." />
        <Card>
          <Row gutter={[12, 16]}>
            <Field label="Хранилище">
              <Select
                style={{ width: '100%' }}
                value={asString(value.store) || 'system'}
                options={['system', 'mozilla', 'chrome', 'none'].map((v) => ({
                  label: v,
                  value: v,
                }))}
                onChange={(next) => patchSection('certificate', { store: next })}
              />
            </Field>
            <Field label="Каталог сертификатов" span={24}>
              <StringListField
                value={asStringArray(value.certificate_directory_path)}
                onChange={(next) =>
                  patchSection('certificate', { certificate_directory_path: next })
                }
              />
            </Field>
            <Field label="Пути сертификатов" span={24}>
              <StringListField
                value={asStringArray(value.certificate_path)}
                onChange={(next) => patchSection('certificate', { certificate_path: next })}
              />
            </Field>
          </Row>
        </Card>
        <div className="singbox-json-action">
          <JsonModal
            title="Сертификаты — расширенный JSON"
            value={value}
            onApply={(next) => updateSection('certificate', asObject(next))}
          />
        </div>
      </>
    );
  };

  const renderCertificateProviders = () => {
    const items = asObjectArray(sectionValue('certificate_providers', config));
    return (
      <>
        <SectionHeader
          title="Провайдеры сертификатов"
          description="ACME, Tailscale и Cloudflare Origin CA."
        />
        <Card className="singbox-list-card">
          <ListToolbar
            label="Провайдеры"
            onAdd={() =>
              updateSection('certificate_providers', [
                ...items,
                { type: 'acme', tag: `cert-${items.length + 1}`, domain: [] },
              ])
            }
          />
          <Space orientation="vertical" style={{ width: '100%' }} size={12}>
            {items.map((item, index) => (
              <Card size="small" className="singbox-item-card" key={`cert-provider-${index}`}>
                <div className="singbox-item-card-header">
                  <strong>{asString(item.tag) || `Провайдер #${index + 1}`}</strong>
                  <Button
                    danger
                    type="text"
                    icon={<DeleteOutlined />}
                    onClick={() =>
                      updateSection(
                        'certificate_providers',
                        items.filter((_, i) => i !== index),
                      )
                    }
                  />
                </div>
                <Row gutter={[12, 12]}>
                  <Field label="Тип">
                    <Select
                      style={{ width: '100%' }}
                      value={asString(item.type) || 'acme'}
                      options={['acme', 'tailscale', 'cloudflare-origin-ca'].map((v) => ({
                        label: v,
                        value: v,
                      }))}
                      onChange={(next) => {
                        const nextItems = [...items];
                        nextItems[index] = { ...item, type: next };
                        updateSection('certificate_providers', nextItems);
                      }}
                    />
                  </Field>
                  <Field label="Tag">
                    <TextField
                      value={asString(item.tag)}
                      onChange={(next) => {
                        const nextItems = [...items];
                        nextItems[index] = { ...item, tag: next };
                        updateSection('certificate_providers', nextItems);
                      }}
                    />
                  </Field>
                  <Field label="Домены">
                    <StringListField
                      value={asStringArray(item.domain)}
                      onChange={(next) => {
                        const nextItems = [...items];
                        nextItems[index] = { ...item, domain: next };
                        updateSection('certificate_providers', nextItems);
                      }}
                    />
                  </Field>
                  <Field label="Email">
                    <TextField
                      value={asString(item.email)}
                      onChange={(next) => {
                        const nextItems = [...items];
                        nextItems[index] = { ...item, email: next };
                        updateSection('certificate_providers', nextItems);
                      }}
                    />
                  </Field>
                  <Field label="Data directory">
                    <TextField
                      value={asString(item.data_directory)}
                      onChange={(next) => {
                        const nextItems = [...items];
                        nextItems[index] = { ...item, data_directory: next };
                        updateSection('certificate_providers', nextItems);
                      }}
                    />
                  </Field>
                  <Field label="Provider">
                    <TextField
                      value={asString(item.provider)}
                      onChange={(next) => {
                        const nextItems = [...items];
                        nextItems[index] = { ...item, provider: next };
                        updateSection('certificate_providers', nextItems);
                      }}
                    />
                  </Field>
                </Row>
                <div className="singbox-item-actions">
                  <JsonModal
                    title={`${asString(item.tag) || 'Провайдер'} — JSON`}
                    value={item}
                    onApply={(next) => {
                      const nextItems = [...items];
                      nextItems[index] = asObject(next);
                      updateSection('certificate_providers', nextItems);
                    }}
                  />
                </div>
              </Card>
            ))}
          </Space>
        </Card>
      </>
    );
  };

  const renderHttpClients = () => {
    const items = asObjectArray(sectionValue('http_clients', config));
    const updateItem = (index: number, patch: JsonObject) => {
      const next = [...items];
      next[index] = { ...next[index], ...patch };
      updateSection('http_clients', next);
    };
    return (
      <>
        <SectionHeader
          title="HTTP-клиенты"
          description="Общие HTTP-клиенты для удалённых rule-set и служебных запросов."
        />
        <Card className="singbox-list-card">
          <ListToolbar
            label="HTTP-клиенты"
            onAdd={() =>
              updateSection('http_clients', [
                ...items,
                { tag: `http-${items.length + 1}`, engine: 'go', version: 2 },
              ])
            }
          />
          <Space orientation="vertical" style={{ width: '100%' }} size={12}>
            {items.map((item, index) => {
              const tls = asObject(item.tls);
              return (
                <Card size="small" className="singbox-item-card" key={`http-client-${index}`}>
                  <div className="singbox-item-card-header">
                    <strong>{asString(item.tag) || `HTTP-клиент #${index + 1}`}</strong>
                    <Button
                      danger
                      type="text"
                      icon={<DeleteOutlined />}
                      onClick={() =>
                        updateSection(
                          'http_clients',
                          items.filter((_, i) => i !== index),
                        )
                      }
                    />
                  </div>
                  <Row gutter={[12, 12]}>
                    <Field label="Tag">
                      <TextField
                        value={asString(item.tag)}
                        onChange={(next) => updateItem(index, { tag: next })}
                      />
                    </Field>
                    <Field label="Engine">
                      <Select
                        style={{ width: '100%' }}
                        value={asString(item.engine) || 'go'}
                        options={['go', 'apple'].map((v) => ({ label: v, value: v }))}
                        onChange={(next) => updateItem(index, { engine: next })}
                      />
                    </Field>
                    <Field label="HTTP version">
                      <NumberField
                        value={asNumber(item.version, 2)}
                        min={1}
                        max={3}
                        onChange={(next) => updateItem(index, { version: next })}
                      />
                    </Field>
                    <Field label="Disable fallback">
                      <ToggleField
                        checked={asBoolean(item.disable_version_fallback)}
                        onChange={(next) => updateItem(index, { disable_version_fallback: next })}
                      />
                    </Field>
                    <Field label="TLS server name">
                      <TextField
                        value={asString(tls.server_name)}
                        onChange={(next) =>
                          updateItem(index, { tls: { ...tls, server_name: next } })
                        }
                      />
                    </Field>
                    <Field label="TLS insecure">
                      <ToggleField
                        checked={asBoolean(tls.insecure)}
                        onChange={(next) => updateItem(index, { tls: { ...tls, insecure: next } })}
                      />
                    </Field>
                    <Field label="Headers">
                      <JsonModal
                        title={`${asString(item.tag) || 'HTTP-клиент'} — Headers`}
                        value={item.headers || {}}
                        onApply={(next) => updateItem(index, { headers: asObject(next) })}
                      />
                    </Field>
                  </Row>
                  <div className="singbox-item-actions">
                    <JsonModal
                      title={`${asString(item.tag) || 'HTTP-клиент'} — JSON`}
                      value={item}
                      onApply={(next) => updateItem(index, asObject(next))}
                    />
                  </div>
                </Card>
              );
            })}
          </Space>
        </Card>
      </>
    );
  };

  const renderNamespaces = () => {
    const items = asObjectArray(sectionValue('network_namespaces', config));
    return (
      <>
        <SectionHeader
          title="Сетевые пространства"
          description="Linux network namespaces для tun, listen и dial."
        />
        <Card className="singbox-list-card">
          <ListToolbar
            label="Namespaces"
            onAdd={() =>
              updateSection('network_namespaces', [
                ...items,
                { type: 'default', tag: `ns-${items.length + 1}` },
              ])
            }
          />
          <Space orientation="vertical" style={{ width: '100%' }} size={12}>
            {items.map((item, index) => (
              <CommonListItem
                key={`namespace-${index}`}
                item={item}
                index={index}
                title={asString(item.tag) || `Namespace #${index + 1}`}
                fields={[{ key: 'tag', label: 'Tag' }]}
                onChange={(i, patch) => {
                  const next = [...items];
                  next[i] = { ...next[i], ...patch };
                  updateSection('network_namespaces', next);
                }}
                onDelete={(i) =>
                  updateSection(
                    'network_namespaces',
                    items.filter((_, j) => j !== i),
                  )
                }
              >
                <Select
                  style={{ width: 180 }}
                  value={asString(item.type) || 'default'}
                  options={['default', 'unshare'].map((v) => ({ label: v, value: v }))}
                  onChange={(next) => {
                    const nextItems = [...items];
                    nextItems[index] = { ...nextItems[index], type: next };
                    updateSection('network_namespaces', nextItems);
                  }}
                />
              </CommonListItem>
            ))}
          </Space>
          {items.length > 0 && (
            <div className="singbox-inline-extra">
              <JsonModal
                title="Namespaces — JSON"
                value={items}
                onApply={(next) => updateSection('network_namespaces', asObjectArray(next))}
              />
            </div>
          )}
        </Card>
      </>
    );
  };

  const renderExperimental = () => {
    const value = asObject(sectionValue('experimental', config));
    const cacheFile = asObject(value.cache_file);
    const clash = asObject(value.clash_api);
    const patchNested = (key: string, patch: JsonObject) =>
      patchSection('experimental', { [key]: { ...asObject(value[key]), ...patch } });
    return (
      <>
        <SectionHeader title="Experimental" description="Кэш-файл и совместимые API." />
        <Row gutter={[12, 12]}>
          <Col xs={24} lg={12}>
            <Card title="Cache file">
              <Row gutter={[12, 12]}>
                <Field label="Включён" span={24}>
                  <ToggleField
                    checked={asBoolean(cacheFile.enabled)}
                    onChange={(next) => patchNested('cache_file', { enabled: next })}
                  />
                </Field>
                <Field label="Path" span={24}>
                  <TextField
                    value={asString(cacheFile.path)}
                    onChange={(next) => patchNested('cache_file', { path: next })}
                  />
                </Field>
                <Field label="Cache ID" span={24}>
                  <TextField
                    value={asString(cacheFile.cache_id)}
                    onChange={(next) => patchNested('cache_file', { cache_id: next })}
                  />
                </Field>
                <Field label="Store fakeip">
                  <ToggleField
                    checked={asBoolean(cacheFile.store_fakeip)}
                    onChange={(next) => patchNested('cache_file', { store_fakeip: next })}
                  />
                </Field>
                <Field label="Store DNS">
                  <ToggleField
                    checked={asBoolean(cacheFile.store_dns)}
                    onChange={(next) => patchNested('cache_file', { store_dns: next })}
                  />
                </Field>
              </Row>
              <div className="singbox-item-actions">
                <JsonModal
                  title="Cache file — JSON"
                  value={cacheFile}
                  onApply={(next) =>
                    patchSection('experimental', { ...value, cache_file: asObject(next) })
                  }
                />
              </div>
            </Card>
          </Col>
          <Col xs={24} lg={12}>
            <Card title="Clash API">
              <Row gutter={[12, 12]}>
                <Field label="External controller" span={24}>
                  <TextField
                    value={asString(clash.external_controller)}
                    onChange={(next) => patchNested('clash_api', { external_controller: next })}
                  />
                </Field>
                <Field label="External UI" span={24}>
                  <TextField
                    value={asString(clash.external_ui)}
                    onChange={(next) => patchNested('clash_api', { external_ui: next })}
                  />
                </Field>
                <Field label="Secret" span={24}>
                  <Input.Password
                    value={asString(clash.secret)}
                    onChange={(event) => patchNested('clash_api', { secret: event.target.value })}
                  />
                </Field>
                <Field label="Allow private network">
                  <ToggleField
                    checked={asBoolean(clash.access_control_allow_private_network)}
                    onChange={(next) =>
                      patchNested('clash_api', { access_control_allow_private_network: next })
                    }
                  />
                </Field>
              </Row>
              <div className="singbox-item-actions">
                <JsonModal
                  title="Clash API — JSON"
                  value={clash}
                  onApply={(next) =>
                    patchSection('experimental', { ...value, clash_api: asObject(next) })
                  }
                />
              </div>
            </Card>
          </Col>
          <Col xs={24}>
            <Card title="V2Ray API">
              <Row gutter={[12, 12]}>
                <Field label="Listen" span={24}>
                  <Input value="127.0.0.1:10086" readOnly />
                  <p>Панель управляет API статистики и списками пользователей автоматически.</p>
                </Field>
              </Row>
            </Card>
          </Col>
        </Row>
      </>
    );
  };

  const renderSchema = () => (
    <Card>
      <SectionHeader
        title="Schema"
        description="URL JSON Schema, используемая для подсказок и проверки структуры конфигурации."
        onReset={() => updateSection('schema', sectionFallbacks.schema)}
      />
      <TextField
        value={asString(sectionValue('schema', config))}
        onChange={(next) => updateSection('schema', next)}
        placeholder="https://sing-box.sagernet.org/schema.json"
      />
    </Card>
  );

  const renderCertificates = () => (
    <Space orientation="vertical" size={12} style={{ width: '100%' }}>
      {renderCertificate()}
      {renderCertificateProviders()}
    </Space>
  );

  const renderNetwork = () => (
    <Space orientation="vertical" size={12} style={{ width: '100%' }}>
      {renderHttpClients()}
      {renderNamespaces()}
    </Space>
  );

  const route = asObject(config.route);
  const rules = asObjectArray(route.rules);
  const outboundTags = connectionTags(
    [...asObjectArray(config.outbounds), ...asObjectArray(config.endpoints)],
    snapshot?.subscriptionTags,
  );
  const inboundTags = snapshot?.inboundTags || [];
  const updateRules = (next: JsonObject[]) => patchSection('route', { rules: next });

  const healthIssues = [
    ...new Set([
      ...(snapshot?.warnings || []),
      ...singBoxHealthIssues(config, snapshot?.subscriptionTags || []),
    ]),
  ];
  const dirty =
    !!snapshot &&
    (!!removal || !!jsonDraft?.error || JSON.stringify(snapshot.config) !== JSON.stringify(config));
  const blocker = useCoreNavigation(dirty, !!jsonDraft?.error);
  const sectionBody = (() => {
    switch (activeSection) {
      case 'dns':
        return (
          <DnsWorkspace
            config={config}
            onChange={setConfig}
            subscriptionTags={snapshot?.subscriptionTags}
          />
        );
      case 'routing':
        return (
          <CoreTabs
            key="routing"
            activeKey={activeRoutingTab}
            onChange={selectRoutingTab}
            items={[
              {
                key: 'basic',
                icon: <ControlOutlined aria-hidden />,
                label: 'Базовые правила',
                children: (
                  <>
                    {!upstream && (
                      <WarpSites
                        config={config}
                        onChange={setConfig}
                        reserved={[...outboundTags, ...inboundTags]}
                        dirty={dirty}
                        running={!!snapshot?.running}
                      />
                    )}
                    <NativeRoutingBasic
                      config={config}
                      onChange={setConfig}
                      subscriptionTags={snapshot?.subscriptionTags || []}
                      inboundTags={inboundTags}
                    />
                  </>
                ),
              },
              {
                key: 'rules',
                icon: <UnorderedListOutlined aria-hidden />,
                label: 'Правила',
                children: (
                  <NativeRules
                    rules={rules}
                    onChange={updateRules}
                    onTab={selectRoutingTab}
                    onEdit={(index) => {
                      setEditingRouteRule(index);
                      setRouteRuleModalOpen(true);
                    }}
                  />
                ),
              },
              {
                key: 'quick',
                icon: <ThunderboltOutlined aria-hidden />,
                label: 'Быстрый маршрут',
                children: (
                  <QuickRoutingPanel
                    engine="sing-box"
                    rules={rules}
                    inboundTags={inboundTags}
                    outboundTags={outboundTags}
                    onChange={updateRules}
                  />
                ),
              },
              {
                key: 'catalog',
                icon: <BookOutlined aria-hidden />,
                label: 'Каталог готовых списков',
                children: (
                  <RoutingCatalogTab
                    outboundTags={outboundTags}
                    assignedRules={catalogAssignedRules(rules)}
                    onAssign={(selection, outbound) =>
                      updateRules(
                        putNativeCatalogRule(rules, nativeCatalogRule(selection, outbound)),
                      )
                    }
                  />
                ),
              },
              {
                key: 'tester',
                icon: <AimOutlined aria-hidden />,
                label: 'Проверка маршрута',
                children: <RoutePreview config={config} inboundTags={inboundTags} />,
              },
            ]}
          />
        );
      case 'balancer':
      case 'outbound':
        return (
          <NativeConnections
            key={activeSection}
            groups={activeSection === 'balancer'}
            config={config}
            subscriptions={snapshot?.subscriptionTags || []}
            running={!!snapshot?.running}
            upstream={upstream}
            issues={healthIssues}
            dirty={dirty}
            busy={saving || loading}
            onNavigate={(path) => navigate(path)}
            onChange={setConfig}
            onSubscriptionsChanged={() => void refresh()}
            onRemove={(next, change) => {
              if (removal) throw new Error('Сначала сохраните предыдущее удаление.');
              setRemoval(change);
              setConfig(next);
            }}
          />
        );
      case 'adblock':
        return <AdBlockTab />;
      case 'gateway':
        return <GatewayModeControl />;
      case 'advanced':
        return (
          <CoreTabs
            key="advanced"
            activeKey={advancedTab}
            onChange={(key) => {
              if (jsonDraft?.error) {
                messageApi.warning('Сначала исправьте JSON или верните корректный текст.');
                return;
              }
              setJsonDraft(null);
              setAdvancedTab(key);
            }}
            items={[
              {
                key: 'json',
                icon: <CodeOutlined aria-hidden />,
                label: 'Шаблон JSON',
                children: (
                  <AdvancedTemplate
                    config={config}
                    onChange={setConfig}
                    draft={jsonDraft}
                    onDraft={setJsonDraft}
                  />
                ),
              },
              {
                key: 'cert',
                icon: <SafetyCertificateOutlined aria-hidden />,
                label: 'Сертификаты',
                children: renderCertificates(),
              },
              {
                key: 'network',
                icon: <GlobalOutlined aria-hidden />,
                label: 'Сеть',
                children: renderNetwork(),
              },
              {
                key: 'experimental',
                icon: <ApiOutlined aria-hidden />,
                label: 'Кэш-файл и служебные API',
                children: renderExperimental(),
              },
              {
                key: 'schema',
                icon: <FileTextOutlined aria-hidden />,
                label: 'Схема JSON',
                children: renderSchema(),
              },
            ]}
          />
        );
      default:
        return (
          <CoreTabs
            key="basic"
            items={[
              {
                key: 'general',
                icon: <SettingOutlined aria-hidden />,
                label: t('pages.xray.generalConfigs'),
                children: <CoreDefaults config={config} tags={outboundTags} onChange={setConfig} />,
              },
              {
                key: 'log',
                icon: <FileTextOutlined aria-hidden />,
                label: 'Логирование',
                children: renderLog(),
              },
              {
                key: 'ntp',
                icon: <ClockCircleOutlined aria-hidden />,
                label: 'Время · NTP',
                children: renderNtp(),
              },
            ]}
          />
        );
    }
  })();

  const scrollTarget = () => document.getElementById('content-layout') || window;
  const requestRefresh = () => {
    if (!dirty) {
      void refresh();
      return;
    }
    modalApi.confirm({
      title: 'Отменить несохранённые изменения?',
      content: 'Будут загружены последние сохранённые настройки.',
      okText: 'Отменить изменения',
      cancelText: 'Продолжить настройку',
      onOk: refresh,
    });
  };
  const requestReset = () =>
    modalApi.confirm({
      title: 'Вернуть автоматические настройки sing-box?',
      content:
        'Ручные настройки DNS, исходящих подключений и маршрутизации будут сброшены. Входящие подключения и пользователи сохранятся.',
      okText: 'Сбросить настройки',
      cancelText: 'Отмена',
      okButtonProps: { danger: true },
      onOk: reset,
    });

  return (
    <ConfigProvider theme={antdThemeConfig}>
      {contextHolder}
      {modalContextHolder}
      <Modal
        open={blocker.state === 'blocked'}
        title={jsonDraft?.error ? 'Отменить некорректный ввод JSON?' : 'Покинуть настройки ядра?'}
        okText="Выйти без сохранения"
        okButtonProps={{ danger: true }}
        cancelText="Продолжить настройку"
        onCancel={() => blocker.reset?.()}
        onOk={() => {
          setJsonDraft(null);
          blocker.proceed?.();
        }}
      >
        {jsonDraft?.error
          ? 'Останется последняя корректная версия черновика при переходе между разделами ядра.'
          : 'Несохранённые изменения будут потеряны.'}
      </Modal>
      <Layout
        className={`xray-page singbox-page ${isDark ? 'is-dark ' : ''}${isUltra ? 'is-ultra' : ''}`.trim()}
      >
        <AppSidebar />
        <Layout className="content-shell">
          <Layout.Content id="content-layout" className="content-area">
            <FloatButton.BackTop target={scrollTarget} visibilityHeight={200} />
            <Spin
              spinning={loading && !utilitySection}
              delay={150}
              description={t('loading')}
              size="large"
            >
              {fetchError && !utilitySection ? (
                <Result
                  status="error"
                  title={t('somethingWentWrong')}
                  subTitle={fetchError}
                  extra={
                    <Button type="primary" onClick={() => void refresh()}>
                      {t('check')}
                    </Button>
                  }
                />
              ) : snapshot || utilitySection ? (
                <Space orientation="vertical" size={12} style={{ width: '100%' }}>
                  {(!utilitySection || dirty) && (
                    <Card hoverable className="singbox-toolbar">
                      <div className="core-heading">
                        <strong>
                          {upstream ? 'sing-box' : t('pages.coreSelection.settings')} ·{' '}
                          {SECTION_LABELS[activeSection]}
                        </strong>
                        <Space wrap size={4}>
                          <Tag color={snapshot?.running ? 'success' : 'default'}>
                            {snapshot?.running
                              ? t('pages.singBox.running')
                              : t('pages.singBox.stopped')}
                          </Tag>
                          <Tag>
                            {upstream ? 'sing-box' : 'VetrOFF-Core'} {snapshot?.version}
                          </Tag>
                          {dirty && <Tag color="warning">Есть несохранённые изменения</Tag>}
                        </Space>
                      </div>
                      <Row className="header-row" gutter={[12, 12]}>
                        <Col xs={24} lg={10} className="header-actions">
                          <Space wrap>
                            <Button
                              icon={<SaveOutlined aria-hidden />}
                              type="primary"
                              loading={saving}
                              disabled={!dirty || loading || !!jsonDraft?.error}
                              onClick={save}
                            >
                              {t('pages.singBox.save')}
                            </Button>
                            <Button
                              icon={<ReloadOutlined aria-hidden />}
                              disabled={saving || loading}
                              onClick={requestRefresh}
                            >
                              {t('pages.singBox.refresh')}
                            </Button>
                          </Space>
                        </Col>
                        <Col xs={24} lg={14} className="header-info">
                          <Alert
                            showIcon
                            type={snapshot?.running ? 'warning' : 'info'}
                            title={
                              snapshot?.running
                                ? 'При сохранении панель проверит конфигурацию и перезапустит ядро.'
                                : 'Панель проверит настройки. Они вступят в силу при запуске ядра.'
                            }
                          />
                        </Col>
                      </Row>
                      {removal && (
                        <Alert
                          showIcon
                          type="warning"
                          title={
                            'Будет удалено · ' +
                            removal.removeTag +
                            (removal.replacement ? ' → ' + removal.replacement : '')
                          }
                        />
                      )}
                      {saveError && (
                        <Alert
                          showIcon
                          type="error"
                          title="Настройки не сохранены"
                          description={saveError}
                        />
                      )}
                    </Card>
                  )}

                  {!utilitySection && healthIssues.length > 0 && (
                    <Alert
                      type="warning"
                      showIcon
                      title={'Проверка конфигурации: ' + healthIssues.length + ' предупреждений'}
                      description={
                        <ul className="singbox-issue-list">
                          {healthIssues.slice(0, 8).map((issue) => (
                            <li key={issue}>{issue}</li>
                          ))}
                          {healthIssues.length > 8 && <li>И ещё {healthIssues.length - 8}...</li>}
                        </ul>
                      }
                    />
                  )}

                  <Card hoverable className="singbox-settings-body">
                    {sectionBody}
                    {showAdvanced && (
                      <div
                        className="core-advanced-footer"
                        aria-label={t('pages.singBox.actualTitle')}
                      >
                        <span className="singbox-description">
                          {snapshot?.configSource === 'disk'
                            ? t('pages.singBox.sourceDisk')
                            : t('pages.singBox.sourceGenerated')}{' '}
                          · {snapshot?.configPath} {snapshot?.configModified}
                        </span>
                        <Button danger disabled={saving} onClick={requestReset}>
                          {t('pages.singBox.reset')}
                        </Button>
                      </div>
                    )}
                  </Card>
                </Space>
              ) : (
                <div style={{ minHeight: 200 }} />
              )}
            </Spin>
          </Layout.Content>
        </Layout>
      </Layout>

      <SingBoxRouteRuleModal
        open={routeRuleModalOpen}
        value={
          editingRouteRule == null
            ? null
            : asObjectArray(asObject(sectionValue('route', config)).rules)[editingRouteRule]
        }
        inboundTags={inboundTags}
        outboundTags={outboundTags}
        ruleSetTags={(() => {
          const ruleSet = asObject(sectionValue('route', config)).rule_set;
          return Array.isArray(ruleSet)
            ? ruleSet
                .map(asObject)
                .map((item) => asString(item.tag))
                .filter(Boolean)
            : [];
        })()}
        onCancel={() => setRouteRuleModalOpen(false)}
        onSave={(next) => {
          const routeValue = asObject(sectionValue('route', config));
          const rules = Array.isArray(routeValue.rules) ? routeValue.rules.map(asObject) : [];
          if (editingRouteRule == null) rules.push(next);
          else rules[editingRouteRule] = next;
          updateSection('route', { ...routeValue, rules });
          setRouteRuleModalOpen(false);
        }}
      />
    </ConfigProvider>
  );
}
