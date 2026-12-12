export const OLCRTC_API = '/panel/api/olcrtc';

export type ApiResponse<T> = { success?: boolean; msg?: string; obj?: T };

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
