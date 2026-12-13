import { useCallback, useEffect, useState } from 'react';
import {
  Alert,
  Button,
  Card,
  Empty,
  Flex,
  Input,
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
  QrcodeOutlined,
  ReloadOutlined,
} from '@ant-design/icons';
import { OLCRTC_API } from '@/api/olcrtc';
import { ClipboardManager, HttpUtil } from '@/utils';
import OlcRTCClientForm from './OlcRTCClientForm';
import {
  providerLabel,
  transportLabel,
  type ClientInput,
  type Quota,
  type RoomOptions,
  type Settings,
} from './olcrtc';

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
  clients: {
    id: string;
    running: boolean;
    peerCount: number;
    failedCount: number;
    quota?: Quota;
  }[];
};
type Editor = { id: string; values: ClientInput };
const bytesPerGB = 1024 ** 3;

export default function OlcRTCClients({
  settings,
  legacyEngine = false,
  onChanged,
}: {
  settings: Settings;
  legacyEngine?: boolean;
  onChanged?: () => void;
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
      const result = await HttpUtil.get<LiveSummary>(`${OLCRTC_API}/live`, undefined, {
        silent: true,
      });
      setLive(result.success ? (result.obj ?? null) : null);
    } catch {
      setLive(null);
    }
  }, []);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const result = await HttpUtil.get<Client[]>(`${OLCRTC_API}/clients`, undefined, {
        silent: true,
      });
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
      const response = await HttpUtil.post(
        `${OLCRTC_API}/clients/${encodeURIComponent(id)}/${action}`,
      );
      if (!response.success) throw new Error(response.msg || 'Не удалось изменить подключение.');
      toast.success(
        action === 'delete' ? 'Подключение удалено.' : 'Ключ обновлён. Скопируйте новую ссылку.',
      );
      if (qr) setQr('');
      onChanged?.();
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
        <Input
          aria-label="Поиск подключений"
          placeholder="Найти клиента или сервис"
          allowClear
          value={query}
          onChange={(event) => setQuery(event.target.value)}
          style={{ width: 240 }}
        />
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
        const state = live?.clients.find((item) => item.id === client.id);
        const quota = state?.quota ?? client.quota;
        const usage = quota?.used_bytes ? quota.used_bytes / bytesPerGB : quota?.used_gb;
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
              {(quota || usage) && (
                <Space wrap>
                  {!!quota?.speed_mbps && <Tag>До {quota.speed_mbps} Мбит/с</Tag>}
                  {(usage !== undefined || !!quota?.traffic_gb) && (
                    <Tag>
                      Трафик {(usage ?? 0).toFixed(2)}
                      {quota?.traffic_gb ? ` / ${quota.traffic_gb}` : ''} ГБ
                    </Tag>
                  )}
                  {quota?.expires_at && <Tag>До {quota.expires_at}</Tag>}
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
        <Modal
          open
          title={`Подключение ${editor.id}`}
          onCancel={() => setEditor(null)}
          footer={null}
        >
          <OlcRTCClientForm
            id={editor.id}
            initialValues={editor.values}
            settings={settings}
            legacyEngine={legacyEngine}
            onCancel={() => setEditor(null)}
            onSaved={() => {
              toast.success('Подключение обновлено.');
              setEditor(null);
              onChanged?.();
              void load();
            }}
          />
        </Modal>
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
