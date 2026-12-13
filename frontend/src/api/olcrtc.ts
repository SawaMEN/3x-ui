import { useQuery } from '@tanstack/react-query';
import { HttpUtil } from '@/utils';

export const OLCRTC_API = '/panel/api/olcrtc';

export type OlcRTCStatus = {
  installed: boolean;
  managed: boolean;
  running: boolean;
  installedVersion: string;
  availableVersion: string;
  updateAvailable: boolean;
  supported: boolean;
  unsupportedReason?: string;
  busy: boolean;
  operation?: 'install' | 'update' | 'remove' | 'restart';
  stage?: string;
  error?: string;
  engineVersion: string;
  clientVersion: string;
  needsMigration: boolean;
  migrationCheck?: {
    available: boolean;
    configCompatible: boolean;
    clients: number;
    locations: number;
    advanced: number;
    limited: number;
    inactive: number;
    invalid: number;
  };
};

export function useOlcRTCStatus(enabled: boolean) {
  return useQuery<OlcRTCStatus>({
    queryKey: ['olcrtc', 'status'],
    enabled,
    retry: false,
    refetchOnMount: 'always',
    refetchInterval: ({ state }) => (state.data?.busy ? 2000 : false),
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
