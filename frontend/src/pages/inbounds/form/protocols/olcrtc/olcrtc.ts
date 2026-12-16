export type Provider = {
  id: string;
  transports: string[];
  udpTransports?: string[];
  ghostlaneTransport?: string;
  roomExample: string;
  automaticRoom?: boolean;
  requiresUpdate?: boolean;
};

export type RoomOptions = { udp?: boolean; sessionMinutes?: number };

export type Defaults = {
  carrier: string;
  transport: string;
  dns: string;
  jitsiBaseUrl: string;
  options: RoomOptions;
};

export type Settings = { defaults: Defaults; providers: Provider[] };

const providerLabels: Record<string, string> = {
  jitsi: 'Jitsi Meet',
  salutejazz: 'Салют Jazz',
  vkcalls: 'VK Звонки',
  mtslink: 'МТС Линк',
  dion: 'DION',
  ktalk: 'Контур.Толк',
  telemost: 'Яндекс Телемост',
  wbstream: 'WB Stream',
};

const transportLabels: Record<string, string> = {
  datachannel: 'DataChannel',
  vp8channel: 'VP8',
  seichannel: 'H.264 SEI',
  videochannel: 'VideoChannel',
};

export const providerLabel = (id: string) => providerLabels[id] ?? id;
export const transportLabel = (id: string) => transportLabels[id] ?? id;

export type Quota = {
  speed_mbps?: number;
  traffic_gb?: number;
  used_bytes?: number;
  used_gb?: number;
  expires_at?: string;
};
export type ClientInput = {
  client_id: string;
  enable?: boolean;
  carrier: string;
  transport: string;
  room_id: string;
  key: string;
  dns: string;
  name: string;
  quota?: Quota;
  options?: RoomOptions;
};

export type Room = {
  name: string;
  carrier: string;
  endpoint: { room_id: string };
  transport: { type: string };
  dns: string;
  options?: RoomOptions;
  link?: string;
};

export type Client = {
  id: string;
  enable?: boolean;
  locations: Room[];
  quota?: Quota;
  link: string;
  simpleEditable: boolean;
};

export type LiveClient = {
  id: string;
  running: boolean;
  speedUp?: number;
  speedDown?: number;
  speedAvailable?: boolean;
  peerCount: number;
  peerCountAvailable?: boolean;
  failedCount: number;
  quota?: Quota;
};

export type LiveSummary = {
  clients: LiveClient[];
};

export const bytesPerGB = 1024 ** 3;
