import { useCallback, useEffect, useState } from 'react';
import {
  Alert,
  Button,
  Card,
  Collapse,
  Empty,
  Flex,
  Form,
  Input,
  InputNumber,
  Modal,
  Popconfirm,
  QRCode,
  Space,
  Spin,
  Tag,
  Typography,
  message,
} from 'antd';
import {
  CopyOutlined,
  DeleteOutlined,
  EditOutlined,
  KeyOutlined,
  PlusOutlined,
  QrcodeOutlined,
  ReloadOutlined,
} from '@ant-design/icons';
import { ClipboardManager, HttpUtil } from '@/utils';
import { ProviderFields, RoomOptionFields } from './OlcRTCFields';
import {
  OLCRTC_API,
  providerLabel,
  transportLabel,
  type ApiResponse,
  type RoomOptions,
  type Settings,
} from './olcrtc';

type Quota = {
  speed_mbps?: number;
  traffic_gb?: number;
  used_bytes?: number;
  used_gb?: number;
  expires_at?: string;
};
type ClientInput = {
  client_id: string;
  carrier: string;
  transport: string;
  room_id: string;
  key: string;
  dns: string;
  name: string;
  quota?: Quota;
  options?: RoomOptions;
};
type Room = {
  name: string;
  carrier: string;
  endpoint: { room_id: string; key: string };
  transport: { type: string };
  dns: string;
  options?: RoomOptions;
  link?: string;
};
type Client = {
  id: string;
  locations: Room[];
  quota?: Quota;
  link: string;
  simpleEditable: boolean;
};
type LiveSummary = {
  runningCount: number;
  peerCount: number;
  clients: { id: string; running: boolean; peerCount: number; failedCount: number }[];
};
type Editor = { id: string | null; values: ClientInput };
const bytesPerGB = 1024 ** 3;

export default function OlcRTCClients({
  settings,
  legacyEngine = false,
}: {
  settings: Settings;
  legacyEngine?: boolean;
}) {
  const [clients, setClients] = useState<Client[]>([]);
  const [live, setLive] = useState<LiveSummary | null>(null);
  const [loading, setLoading] = useState(true);
  const [working, setWorking] = useState<string | null>(null);
  const [editor, setEditor] = useState<Editor | null>(null);
  const [qr, setQr] = useState('');
  const [query, setQuery] = useState('');
  const [error, setError] = useState('');
  const [toast, holder] = message.useMessage();

  const loadLive = useCallback(async () => {
    try {
      const result = (await HttpUtil.get(`${OLCRTC_API}/live`, undefined, {
        silent: true,
      })) as ApiResponse<LiveSummary>;
      setLive(result.success ? (result.obj ?? null) : null);
    } catch {
      setLive(null);
    }
  }, []);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const result = (await HttpUtil.get(`${OLCRTC_API}/clients`, undefined, {
        silent: true,
      })) as ApiResponse<Client[]>;
      if (!result.success) throw new Error(result.msg || 'Не удалось загрузить подключения.');
      setClients(result.obj ?? []);
      setError('');
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setLoading(false);
    }
    void loadLive();
  }, [loadLive]);

  useEffect(() => {
    const initial = window.setTimeout(() => void load(), 0);
    const refresh = window.setInterval(() => {
      if (!document.hidden) void loadLive();
    }, 10000);
    return () => {
      window.clearTimeout(initial);
      window.clearInterval(refresh);
    };
  }, [load, loadLive]);

  const copy = async (value: string) => {
    if (await ClipboardManager.copyText(value)) toast.success('Ссылка скопирована.');
    else toast.error('Не удалось скопировать ссылку.');
  };

  const startCreate = () => {
    const defaults = settings.defaults;
    const provider = settings.providers.find((item) => item.id === defaults.carrier);
    const useSavedProvider = provider && (!legacyEngine || !provider.requiresUpdate);
    setEditor({
      id: null,
      values: {
        client_id: '',
        carrier: useSavedProvider ? defaults.carrier : 'jitsi',
        transport: useSavedProvider ? defaults.transport : 'datachannel',
        room_id: '',
        key: '',
        name: '',
        dns: defaults.dns,
        options: legacyEngine ? {} : defaults.options,
      },
    });
  };

  const edit = (client: Client) => {
    const room = client.locations[0];
    if (!client.simpleEditable || !room) return;
    setEditor({
      id: client.id,
      values: {
        client_id: client.id,
        carrier: room.carrier,
        transport: room.transport.type,
        room_id: room.endpoint.room_id,
        key: '',
        dns: room.dns,
        name: room.name,
        quota: client.quota,
        options: room.options,
      },
    });
  };

  const act = async (id: string, action: 'delete' | 'rotate-key') => {
    setWorking(id);
    try {
      const response = (await HttpUtil.post(
        `${OLCRTC_API}/clients/${encodeURIComponent(id)}/${action}`,
      )) as ApiResponse<unknown>;
      if (!response.success) throw new Error(response.msg || 'Не удалось изменить подключение.');
      toast.success(
        action === 'delete' ? 'Подключение удалено.' : 'Ключ обновлён. Скопируйте новую ссылку.',
      );
      if (qr) setQr('');
      await load();
    } catch (cause) {
      toast.error(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setWorking(null);
    }
  };

  const filter = query.trim().toLowerCase();
  const shown = clients.filter(
    (client) =>
      client.id.toLowerCase().includes(filter) ||
      client.locations.some((room) =>
        [room.name, room.carrier, providerLabel(room.carrier)].some((value) =>
          value.toLowerCase().includes(filter),
        ),
      ),
  );

  return (
    <Flex vertical gap={12}>
      {holder}
      <Flex wrap gap={8} justify="space-between">
        <Space wrap>
          <Button
            type="primary"
            icon={<PlusOutlined aria-hidden />}
            disabled={!!working}
            onClick={startCreate}
          >
            Создать подключение
          </Button>
          <Input
            aria-label="Поиск подключений"
            placeholder="Найти клиента или сервис"
            allowClear
            value={query}
            onChange={(event) => setQuery(event.target.value)}
          />
        </Space>
        <Button icon={<ReloadOutlined aria-hidden />} loading={loading} onClick={() => void load()}>
          Обновить список
        </Button>
      </Flex>
      {error && <Alert type="error" showIcon title={error} />}
      {live && (
        <Space wrap>
          <Tag color="processing">Запущено комнат {live.runningCount}</Tag>
          <Tag>Активных сеансов {live.peerCount}</Tag>
        </Space>
      )}
      {loading && clients.length === 0 && <Spin />}
      {!loading && !error && shown.length === 0 && (
        <Empty description={filter ? 'Подключения не найдены' : 'Подключений пока нет'} />
      )}
      {shown.map((client) => {
        const usage = client.quota?.used_bytes
          ? client.quota.used_bytes / bytesPerGB
          : client.quota?.used_gb;
        const state = live?.clients.find((item) => item.id === client.id);
        const rooms = client.locations;
        return (
          <Card key={client.id} size="small">
            <Flex vertical gap={10}>
              <Flex wrap align="center" justify="space-between" gap={8}>
                <Space wrap>
                  <Typography.Text strong>{client.id}</Typography.Text>
                  {state && (
                    <Tag
                      color={
                        state.peerCount > 0 ? 'success' : state.running ? 'processing' : 'default'
                      }
                    >
                      {state.peerCount > 0
                        ? `Активных сеансов ${state.peerCount}`
                        : state.running
                          ? 'Ожидает подключения'
                          : 'Остановлено'}
                    </Tag>
                  )}
                  {!!state?.failedCount && state.running && (
                    <Tag color="warning">Остановлено комнат {state.failedCount}</Tag>
                  )}
                </Space>
                <Space>
                  <Button
                    size="small"
                    icon={<EditOutlined />}
                    aria-label="Редактировать"
                    title={
                      client.simpleEditable
                        ? 'Редактировать'
                        : 'Клиент использует расширенную конфигурацию'
                    }
                    disabled={!client.simpleEditable || !!working}
                    onClick={() => edit(client)}
                  />
                  <Popconfirm
                    title={`Обновить ключи для ${client.id}?`}
                    description="Клиентам понадобятся новые ссылки."
                    onConfirm={() => act(client.id, 'rotate-key')}
                  >
                    <Button
                      size="small"
                      icon={<KeyOutlined />}
                      aria-label="Обновить ключ"
                      disabled={!!working}
                    />
                  </Popconfirm>
                  <Popconfirm
                    title={`Удалить подключение ${client.id}?`}
                    onConfirm={() => act(client.id, 'delete')}
                  >
                    <Button
                      size="small"
                      danger
                      icon={<DeleteOutlined />}
                      aria-label="Удалить"
                      disabled={!!working}
                    />
                  </Popconfirm>
                </Space>
              </Flex>
              {(client.quota || usage) && (
                <Space wrap>
                  {!!client.quota?.speed_mbps && <Tag>До {client.quota.speed_mbps} Мбит/с</Tag>}
                  {(usage !== undefined || !!client.quota?.traffic_gb) && (
                    <Tag>
                      Трафик {(usage ?? 0).toFixed(2)}
                      {client.quota?.traffic_gb ? ` / ${client.quota.traffic_gb}` : ''} ГБ
                    </Tag>
                  )}
                  {client.quota?.expires_at && <Tag>До {client.quota.expires_at}</Tag>}
                </Space>
              )}
              {rooms.map((room, index) => {
                const link = room.link || (index === 0 ? client.link : '');
                return (
                  <Flex
                    key={`${room.endpoint.room_id}:${room.transport.type}`}
                    wrap
                    gap={8}
                    align="center"
                    justify="space-between"
                  >
                    <Space wrap>
                      {room.name && <Typography.Text>{room.name}</Typography.Text>}
                      <Tag>
                        {providerLabel(room.carrier)} · {transportLabel(room.transport.type)}
                      </Tag>
                    </Space>
                    {link && (
                      <Space>
                        <Button
                          size="small"
                          icon={<CopyOutlined />}
                          onClick={() => void copy(link)}
                        >
                          Ссылка
                        </Button>
                        <Button
                          size="small"
                          icon={<QrcodeOutlined />}
                          aria-label="Показать QR"
                          onClick={() => setQr(link)}
                        />
                      </Space>
                    )}
                  </Flex>
                );
              })}
            </Flex>
          </Card>
        );
      })}
      {editor && (
        <ClientEditor
          editor={editor}
          settings={settings}
          legacyEngine={legacyEngine}
          onClose={() => setEditor(null)}
          onSave={() => {
            toast.success(editor.id ? 'Подключение обновлено.' : 'Подключение создано.');
            setQuery('');
            setEditor(null);
            void load();
          }}
        />
      )}
      {qr && (
        <Modal
          open
          onCancel={() => setQr('')}
          title="Импорт подключения"
          footer={
            <Button type="primary" icon={<CopyOutlined />} onClick={() => void copy(qr)}>
              Скопировать ссылку
            </Button>
          }
        >
          <Flex vertical align="center" gap={12}>
            <QRCode value={qr} size={220} type="svg" color="#000" bgColor="#fff" marginSize={2} />
            <Input.TextArea
              aria-label="Ссылка на подключение"
              readOnly
              value={qr}
              autoSize={{ minRows: 2, maxRows: 4 }}
            />
          </Flex>
        </Modal>
      )}
    </Flex>
  );
}

function ClientEditor({
  editor,
  settings,
  legacyEngine,
  onClose,
  onSave,
}: {
  editor: Editor;
  settings: Settings;
  legacyEngine: boolean;
  onClose: () => void;
  onSave: () => void;
}) {
  const [form] = Form.useForm<ClientInput>();
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const carrier = Form.useWatch('carrier', form) ?? editor.values.carrier;
  const transport = Form.useWatch('transport', form) ?? editor.values.transport;
  const provider = settings.providers.find((item) => item.id === carrier);
  const id = editor.id;

  const save = async (value: ClientInput) => {
    setSaving(true);
    setError('');
    try {
      const path = id
        ? `${OLCRTC_API}/clients/${encodeURIComponent(id)}/update`
        : `${OLCRTC_API}/clients`;
      const response = (await HttpUtil.post(path, value)) as ApiResponse<ClientInput>;
      if (!response.success) throw new Error(response.msg || 'Не удалось сохранить подключение.');
      onSave();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Modal
      open
      title={id ? `Подключение ${id}` : 'Новое подключение'}
      onCancel={saving ? undefined : onClose}
      footer={[
        <Button key="cancel" disabled={saving} onClick={onClose}>
          Отмена
        </Button>,
        <Button key="save" type="primary" loading={saving} onClick={() => form.submit()}>
          {id ? 'Сохранить' : 'Создать'}
        </Button>,
      ]}
    >
      {error && <Alert type="error" showIcon title={error} style={{ marginBottom: 12 }} />}
      <Form<ClientInput>
        form={form}
        initialValues={editor.values}
        layout="vertical"
        disabled={saving}
        onFinish={(value) => void save(value)}
      >
        <Form.Item name="client_id" label="Имя клиента">
          <Input
            disabled={id !== null}
            maxLength={64}
            placeholder="Автоматически"
            autoComplete="off"
          />
        </Form.Item>
        <ProviderFields
          providers={settings.providers}
          provider={provider}
          transport={transport}
          legacyEngine={legacyEngine}
          onProviderChange={() => form.setFieldValue('room_id', '')}
        />
        <Form.Item
          name="room_id"
          label="Комната"
          extra={
            provider?.automaticRoom
              ? carrier === 'jitsi'
                ? 'Пустое поле создаёт случайный адрес на настроенном сервере Jitsi.'
                : 'Пустое поле создаёт новую комнату в Салют Jazz.'
              : 'Вставьте ссылку или идентификатор существующей комнаты.'
          }
          rules={provider?.automaticRoom ? [] : [{ required: true, message: 'Укажите комнату' }]}
        >
          <Input autoComplete="off" maxLength={512} placeholder={provider?.roomExample} />
        </Form.Item>
        <Collapse
          items={[
            {
              key: 'settings',
              label: 'Настройки комнаты',
              forceRender: true,
              children: (
                <>
                  <Form.Item name="name" label="Название в клиентском приложении">
                    <Input placeholder="Main" maxLength={128} />
                  </Form.Item>
                  <Form.Item name="key" label="Ключ шифрования">
                    <Input.Password
                      autoComplete="new-password"
                      maxLength={64}
                      placeholder={id ? 'Текущий ключ' : 'Автоматически'}
                    />
                  </Form.Item>
                  <Form.Item name="dns" label="DNS сервера">
                    <Input placeholder={settings.defaults.dns} />
                  </Form.Item>
                  {!legacyEngine && (
                    <RoomOptionFields
                      udpAvailable={provider?.udpTransports?.includes(transport) === true}
                    />
                  )}
                </>
              ),
            },
            {
              key: 'quota',
              label: 'Лимиты',
              forceRender: true,
              children: (
                <Space wrap>
                  <Form.Item name={['quota', 'speed_mbps']} label="Скорость, Мбит/с">
                    <InputNumber min={0} max={1000000} precision={0} placeholder="Без лимита" />
                  </Form.Item>
                  <Form.Item name={['quota', 'traffic_gb']} label="Трафик, ГБ">
                    <InputNumber min={0} max={1000000} precision={0} placeholder="Без лимита" />
                  </Form.Item>
                  <Form.Item name={['quota', 'expires_at']} label="Действует до">
                    <Input type="date" />
                  </Form.Item>
                </Space>
              ),
            },
          ]}
        />
      </Form>
    </Modal>
  );
}
