import { useQuery } from '@tanstack/react-query';
import { HttpUtil } from '@/utils';

import type { Client, LiveSummary, Settings } from '@/pages/inbounds/form/protocols/olcrtc/olcrtc';
export const OLCRTC_API = '/panel/api/olcrtc';

export type OlcRTCStatus = {
  native?: boolean;
  migrationPending?: boolean;
  installed: boolean;
  managed: boolean;
  running: boolean;
  installedVersion: string;
  availableVersion: string;
  updateAvailable: boolean;
  supported: boolean;
  unsupportedReason?: string;
  busy: boolean;
  operation?: 'install' | 'update' | 'remove' | 'restart' | 'migrate';
  stage?: string;
  error?: string;
  engineVersion: string;
  revisions?: {
    engineRevision: string;
    engineRecordedVersion: string;
    engineUpdateAvailable: boolean;
    managerRevision: string;
    managerPatch?: string;
    managerUpdateAvailable: boolean;
  };
  clientVersion: string;
  needsMigration: boolean;
  migrationCheck?: {
    available: boolean;
    configCompatible: boolean;
    reason?: 'sourceUnavailable' | 'legacyLayout' | 'nativeMetadata' | 'invalidConfiguration';
    clients: number;
    locations: number;
    advanced: number;
    limited: number;
    speed?: number;
    traffic?: number;
    expiry?: number;
    inactive: number;
    invalid: number;
    copyState?: 'required' | 'current' | 'unavailable';
  };
};

export function useOlcRTCStatus(enabled: boolean) {
  return useQuery<OlcRTCStatus>({
    queryKey: ['olcrtc', 'status'],
    enabled,
    retry: false,
    refetchOnMount: 'always',
    refetchInterval: ({ state }) => (state.data?.busy ? 2000 : 10000),
    queryFn: async ({ signal }) => {
      const response = await HttpUtil.get<OlcRTCStatus>(`${OLCRTC_API}/status`, undefined, {
        silent: true,
        signal,
      });
      if (!response.success || !response.obj) {
        throw new Error(response.msg || 'OlcRTC status unavailable');
      }
      return response.obj;
    },
  });
}

export function useOlcRTCClients(enabled: boolean) {
  return useQuery({
    queryKey: ['olcrtc', 'clients'],
    enabled,
    retry: false,
    refetchInterval: 10000,
    queryFn: async ({ signal }) => {
      const response = await HttpUtil.get<Client[]>(`${OLCRTC_API}/clients`, undefined, {
        silent: true,
        signal,
      });
      if (!response.success || !response.obj)
        throw new Error(response.msg || 'OlcRTC connections unavailable');
      return response.obj;
    },
  });
}

export function useOlcRTCLive(enabled: boolean) {
  return useQuery({
    queryKey: ['olcrtc', 'live'],
    enabled,
    retry: false,
    refetchInterval: 10000,
    queryFn: async ({ signal }) => {
      const response = await HttpUtil.get<LiveSummary>(`${OLCRTC_API}/live`, undefined, {
        silent: true,
        signal,
      });
      if (!response.success || !response.obj)
        throw new Error(response.msg || 'OlcRTC metrics unavailable');
      return response.obj;
    },
  });
}

export const olcRTCSettingsKey = ['olcrtc', 'settings'] as const;

export function useOlcRTCSettings(enabled: boolean) {
  return useQuery({
    queryKey: olcRTCSettingsKey,
    enabled,
    retry: false,
    queryFn: async ({ signal }) => {
      const response = await HttpUtil.get<Settings>(`${OLCRTC_API}/settings`, undefined, {
        silent: true,
        signal,
      });
      if (!response.success || !response.obj)
        throw new Error(response.msg || 'OlcRTC settings unavailable');
      return response.obj;
    },
  });
}
