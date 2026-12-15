import { useNavigate } from 'react-router';
import { OLCRTC_API, useOlcRTCStatus } from '@/api/olcrtc';
import OlcRTCMigrationNotice from '@/pages/inbounds/form/protocols/olcrtc/OlcRTCMigrationNotice';
import OlcRTCMigrationPreparation from '@/pages/inbounds/form/protocols/olcrtc/OlcRTCMigrationPreparation';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Alert,
  Button,
  Card,
  Checkbox,
  Descriptions,
  Pagination,
  Popconfirm,
  Progress,
  Space,
  Switch,
  Table,
  Tag,
  Typography,
  Tooltip,
  message,
} from 'antd';
import {
  CloudDownloadOutlined,
  DownloadOutlined,
  DeleteOutlined,
  PoweroffOutlined,
  ReloadOutlined,
} from '@ant-design/icons';

import { HttpUtil } from '@/utils';
import { useMediaQuery } from '@/hooks/useMediaQuery';
import './SystemUpdatePanel.css';

type SystemUpdatePackage = {
  name: string;
  installedVersion: string;
  availableVersion: string;
  installed: boolean;
  required: boolean;
  kernel: boolean;
  updateAvailable: boolean;
};

type DependencyKey =
  | 'naiveproxy'
  | 'zapret2'
  | 'hysteria2'
  | 'sudoku'
  | 'pingtunnel'
  | 'vetroff'
  | 'openflux'
  | 'trusttunnel'
  | 'oxidns'
  | 'dnstt'
  | 'olcrtc'
  | 'telemt';

const COMPONENT_UPDATES_API = '/panel/api/component-updates';

type ComponentJob = {
  runId: string;
  key: DependencyKey;
  operation: 'install' | 'update';
  automatic: boolean;
  state: 'running' | 'success' | 'failed' | 'skipped';
  stage: 'checking' | 'applying' | 'verifying' | 'complete';
  error?: string;
  detail?: string;
  startedAt: string;
  finishedAt?: string;
};

type ComponentMaintenance = {
  enabled: Partial<Record<DependencyKey, boolean>>;
  jobs: Partial<Record<DependencyKey, ComponentJob>>;
  active?: DependencyKey;
};

// Progress is based on completed server milestones, not elapsed time or
// invented download percentages. OlcRTC additionally exposes native stages.
const componentStagePercent: Record<ComponentJob['stage'], number> = {
  checking: 0,
  applying: 33,
  verifying: 67,
  complete: 100,
};

type DependencyStatus = {
  key: DependencyKey;
  label: string;
  installed: boolean;
  installedVersion: string;
  availableVersion: string;
  updateAvailable: boolean;
  prerelease?: boolean;
  source?: 'sing-box' | 'standalone';
  fallbackReason?: string;
  mixed?: boolean;
  error?: string;
  supported?: boolean;
  unsupportedReason?: string;
  busy?: boolean;
  running?: boolean;
  ready?: boolean;
  readinessReason?: string;
  activeOutbounds?: number;
  statusPending?: boolean;
  statusFailed?: boolean;
};

type ExternalVPNBinaryStatus = {
  source?: string;
  fallbackReason?: string;
  installed?: boolean;
  version?: string;
  latestVersion?: string;
  updateAvailable?: boolean;
  error?: string;
  supported?: boolean;
  unsupportedReason?: string;
  running?: boolean;
  ready?: boolean;
  readinessReason?: string;
  activeOutbounds?: number;
  installedVersion?: string;
};

type ExternalVPNStatus = {
  openflux?: ExternalVPNBinaryStatus;
  hysteria2?: ExternalVPNBinaryStatus;
  pingtunnel?: ExternalVPNBinaryStatus;
  trusttunnel?: ExternalVPNBinaryStatus;
  vetroff?: ExternalVPNBinaryStatus;
};

const componentLabels: Record<DependencyKey, string> = {
  naiveproxy: 'NaiveProxy',
  hysteria2: 'Hysteria2',
  sudoku: 'Sudoku',
  pingtunnel: 'Pingtunnel',
  trusttunnel: 'TrustTunnel',
  vetroff: 'VetroffProxy',
  openflux: 'OpenFlux',
  zapret2: 'Zapret2',
  oxidns: 'OxiDNS',
  dnstt: 'DNSTT',
  telemt: 'Telemt · MTProto',
  olcrtc: 'OlcRTC',
};

const bundledKeys = ['naiveproxy', 'hysteria2'] as const;
const componentKeys = Object.keys(componentLabels) as DependencyKey[];

function pendingComponent(
  key: DependencyKey,
  source?: DependencyStatus['source'],
): DependencyStatus {
  return {
    key,
    label: componentLabels[key],
    installed: false,
    installedVersion: '',
    availableVersion: '',
    updateAvailable: false,
    statusPending: true,
    source,
  };
}

function binaryComponent(
  key: DependencyKey,
  data: ExternalVPNBinaryStatus | undefined,
  error?: string,
  source?: DependencyStatus['source'],
): DependencyStatus {
  return {
    ...pendingComponent(key, source),
    installed: data?.installed === true,
    installedVersion: data?.installedVersion || data?.version || '',
    availableVersion: data?.latestVersion || '',
    updateAvailable: data?.updateAvailable === true,
    supported: data?.supported,
    unsupportedReason: data?.unsupportedReason,
    fallbackReason: data?.fallbackReason,
    mixed: data?.source === 'mixed',
    error: data?.error || error,
    running: data?.running,
    ready: data?.ready,
    readinessReason: data?.readinessReason,
    activeOutbounds: data?.activeOutbounds,
    statusPending: false,
    statusFailed: !data,
  };
}

const olcRTCInstallStages = [
  'packages',
  'toolchain',
  'sources',
  'dependencies-server',
  'build-server',
  'dependencies-manager',
  'build-manager',
  'deploy',
  'config',
  'service',
  'health',
  'complete',
] as const;

type SystemUpdateStatus = {
  distribution: string;
  version: string;
  packageManager: string;
  supported: boolean;
  runningAsRoot: boolean;
  packages: SystemUpdatePackage[];
  kernel: {
    runningVersion: string;
    updateAvailable: boolean;
    availableVersion: string;
    packageNames: string[];
    rebootRequired: boolean;
  };
  updatesAvailable: boolean;
  missingPackages: boolean;
  canUpdate: boolean;
  allPackages: boolean;
  notes: string[];
};

type SystemUpdateResult = {
  updated: boolean;
  rebootRequired: boolean;
  output: string;
  error: string;
};

type SystemCleanupResult = {
  freedBytes: number;
  removedFiles: number;
  actions: string[];
  warnings: string[];
};

type ApiMsg<T = unknown> = { success?: boolean; msg?: string; obj?: T };

function formatCacheSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 Б';
  const units = ['Б', 'КБ', 'МБ', 'ГБ', 'ТБ'];
  let value = bytes;
  let index = 0;
  while (value >= 1024 && index < units.length - 1) {
    value /= 1024;
    index++;
  }
  return `${value.toFixed(index === 0 ? 0 : 1)} ${units[index]}`;
}

const isDependencyInstallable = (dependency: DependencyStatus) =>
  dependency.source === 'standalone' ||
  dependency.key === 'zapret2' ||
  dependency.key === 'sudoku' ||
  dependency.key === 'oxidns' ||
  dependency.key === 'dnstt' ||
  dependency.key === 'pingtunnel' ||
  dependency.key === 'vetroff' ||
  dependency.key === 'openflux' ||
  dependency.key === 'trusttunnel' ||
  dependency.key === 'olcrtc' ||
  dependency.key === 'telemt';

const dependencyNeedsAction = (dependency: DependencyStatus) => {
  // Installation remains possible when the version endpoint is unreachable.
  if (
    dependency.key === 'vetroff' ||
    dependency.key === 'telemt' ||
    dependency.key === 'olcrtc' ||
    dependency.key === 'zapret2'
  ) {
    return !dependency.installed || dependency.updateAvailable;
  }
  if (!dependency.availableVersion) return false;
  if (isDependencyInstallable(dependency)) {
    return !dependency.installed || dependency.updateAvailable;
  }
  return dependency.installed && dependency.updateAvailable;
};

function waitForUpdateRecovery(delayMs: number): Promise<void> {
  return new Promise((resolve) => {
    window.setTimeout(resolve, delayMs);
  });
}

function isTransientFetchFailure(message: string): boolean {
  return /failed to fetch|networkerror|network error|load failed/i.test(message);
}

function normalizeSystemUpdate(value: unknown): SystemUpdateStatus {
  const raw =
    value && typeof value === 'object' && !Array.isArray(value)
      ? (value as Record<string, unknown>)
      : {};
  const kernel =
    raw.kernel && typeof raw.kernel === 'object' ? (raw.kernel as Record<string, unknown>) : {};
  const packages = Array.isArray(raw.packages) ? raw.packages : [];
  return {
    distribution: typeof raw.distribution === 'string' ? raw.distribution : '',
    version: typeof raw.version === 'string' ? raw.version : '',
    packageManager: typeof raw.packageManager === 'string' ? raw.packageManager : '',
    supported: raw.supported !== false,
    runningAsRoot: raw.runningAsRoot === true,
    packages: packages
      .filter((item) => item && typeof item === 'object')
      .map((item) => {
        const row = item as Record<string, unknown>;
        return {
          name: typeof row.name === 'string' ? row.name : '',
          installedVersion: typeof row.installedVersion === 'string' ? row.installedVersion : '',
          availableVersion: typeof row.availableVersion === 'string' ? row.availableVersion : '',
          installed: row.installed === true,
          required: row.required === true,
          kernel: row.kernel === true,
          updateAvailable: row.updateAvailable === true,
        };
      }),
    kernel: {
      runningVersion: typeof kernel.runningVersion === 'string' ? kernel.runningVersion : '',
      updateAvailable: kernel.updateAvailable === true,
      availableVersion: typeof kernel.availableVersion === 'string' ? kernel.availableVersion : '',
      packageNames: Array.isArray(kernel.packageNames)
        ? kernel.packageNames.filter((item): item is string => typeof item === 'string')
        : [],
      rebootRequired: kernel.rebootRequired === true,
    },
    updatesAvailable: raw.updatesAvailable === true,
    missingPackages: raw.missingPackages === true,
    canUpdate: raw.canUpdate === true,
    allPackages: raw.allPackages === true,
    notes: Array.isArray(raw.notes)
      ? raw.notes.filter((item): item is string => typeof item === 'string')
      : [],
  };
}

function normalizeSystemUpdateResult(value: unknown): SystemUpdateResult {
  const raw =
    value && typeof value === 'object' && !Array.isArray(value)
      ? (value as Record<string, unknown>)
      : {};
  return {
    updated: raw.updated === true,
    rebootRequired: raw.rebootRequired === true,
    output: typeof raw.output === 'string' ? raw.output : '',
    error: typeof raw.error === 'string' ? raw.error : '',
  };
}

export default function SystemUpdatePanel({ section }: { section: 'components' | 'system' }) {
  const navigate = useNavigate();
  const componentsOnly = section === 'components';
  const { t } = useTranslation();
  const {
    data: olcRTC,
    error: olcRTCError,
    refetch: refetchOlcRTC,
  } = useOlcRTCStatus(componentsOnly);
  const { isMobile } = useMediaQuery();
  const [messageApi, contextHolder] = message.useMessage();
  const [systemUpdateBusy, setSystemUpdateBusy] = useState(false);
  const [systemUpdate, setSystemUpdate] = useState<SystemUpdateStatus | null>(null);
  const [systemUpdateResult, setSystemUpdateResult] = useState<SystemUpdateResult | null>(null);
  const [cleanupResult, setCleanupResult] = useState<SystemCleanupResult | null>(null);
  const [includeAllPackages, setIncludeAllPackages] = useState(false);
  const [packagePage, setPackagePage] = useState(1);
  const [bundledDependencies, setBundledDependencies] = useState<DependencyStatus[]>(() =>
    componentKeys
      .filter((key) => key !== 'olcrtc')
      .map((key) =>
        pendingComponent(
          key,
          bundledKeys.some((bundled) => bundled === key) ? 'sing-box' : 'standalone',
        ),
      ),
  );
  const [standaloneDependencies, setStandaloneDependencies] = useState<DependencyStatus[]>(() =>
    bundledKeys.map((key) => pendingComponent(key, 'standalone')),
  );
  const dependencyLoadSequence = useRef(0);
  const dependencies = useMemo(() => {
    const rows = bundledDependencies.map((dependency) => {
      const standalone = standaloneDependencies.find((row) => row.key === dependency.key);
      if (standalone?.installed && standalone.source !== 'sing-box') return standalone;
      return standalone?.fallbackReason
        ? { ...dependency, fallbackReason: standalone.fallbackReason }
        : dependency;
    });
    rows.push({
      ...pendingComponent('olcrtc', 'standalone'),
      installed: olcRTC?.installed === true,
      installedVersion: olcRTC?.installedVersion || '',
      availableVersion: olcRTC?.availableVersion || '',
      updateAvailable: olcRTC?.updateAvailable === true,
      supported: olcRTC?.supported,
      unsupportedReason: olcRTC?.unsupportedReason,
      busy: olcRTC?.busy,
      error: olcRTC?.error || olcRTCError?.message,
      statusPending: !olcRTC && !olcRTCError,
      statusFailed: !olcRTC && Boolean(olcRTCError),
    });
    return rows;
  }, [bundledDependencies, standaloneDependencies, olcRTC, olcRTCError]);
  const [dependencyBusy, setDependencyBusy] = useState<DependencyKey | null>(null);
  const [maintenance, setMaintenance] = useState<ComponentMaintenance | null>(null);
  const [maintenanceError, setMaintenanceError] = useState('');
  const [autoSaving, setAutoSaving] = useState<DependencyKey | null>(null);
  const maintenanceSequence = useRef(0);
  const finishedJobs = useRef<Partial<Record<DependencyKey, string>>>({});
  const componentBusy = dependencyBusy !== null || Boolean(maintenance?.active || olcRTC?.busy);

  const loadDependencyUpdates = useCallback(async () => {
    const sequence = ++dependencyLoadSequence.current;
    const merge = (previous: DependencyStatus[], updates: DependencyStatus[]) =>
      previous.map((row) => updates.find((update) => update.key === row.key) || row);
    const setRows = (updates: DependencyStatus[], standalone = false) => {
      if (sequence !== dependencyLoadSequence.current) return;
      const setter = standalone ? setStandaloneDependencies : setBundledDependencies;
      setter((previous) => merge(previous, updates));
    };

    // Each response updates its own cards. A slow or rejected release request
    // must not delay or hide the other components.
    const request = async <T,>(
      fetchStatus: () => Promise<ApiMsg<T>>,
      apply: (data: T | undefined, error?: string) => void,
    ) => {
      let response: ApiMsg<T>;
      try {
        response = await fetchStatus();
      } catch (error) {
        apply(undefined, error instanceof Error ? error.message : String(error));
        return;
      }
      apply(response?.success ? response.obj : undefined, response?.msg);
    };

    const single = (key: DependencyKey, path: string, timeout?: number, standalone = false) =>
      request<ExternalVPNBinaryStatus>(
        () =>
          HttpUtil.get(path, undefined, {
            silent: true,
            ...(timeout ? { timeout } : {}),
          }) as Promise<ApiMsg<ExternalVPNBinaryStatus>>,
        (data, error) =>
          setRows(
            [
              binaryComponent(
                key,
                data,
                error,
                standalone && data?.installed && data.source === 'sing-box'
                  ? 'sing-box'
                  : 'standalone',
              ),
            ],
            standalone,
          ),
      );

    await Promise.all([
      request<{ installed?: boolean; version?: string }>(
        () =>
          HttpUtil.get('/panel/api/setting/singbox/status') as Promise<
            ApiMsg<{ installed?: boolean; version?: string }>
          >,
        (core, error) =>
          setRows(
            bundledKeys.map((key) => ({
              ...pendingComponent(key, 'sing-box'),
              installed: core?.installed === true,
              installedVersion: core?.version || '',
              statusPending: false,
              statusFailed: !core,
              error,
            })),
          ),
      ),
      single('sudoku', '/panel/api/setting/sudoku/status'),
      single('naiveproxy', '/panel/api/naiveproxy/status', undefined, true),
      single('oxidns', '/panel/api/oxidns/status?check=true', 26000),
      single('dnstt', '/panel/api/dnstt/status'),
      single('zapret2', '/panel/api/setting/zapret2/status'),
      single('telemt', '/panel/api/telemt/status'),
      request<ExternalVPNStatus>(
        () =>
          HttpUtil.get('/panel/api/server/externalvpn/status') as Promise<
            ApiMsg<ExternalVPNStatus>
          >,
        (external, error) => {
          setRows(
            (['pingtunnel', 'trusttunnel', 'vetroff', 'openflux'] as const).map((key) =>
              binaryComponent(key, external?.[key], error, 'standalone'),
            ),
          );
          const hysteria = external?.hysteria2;
          setRows(
            [
              binaryComponent(
                'hysteria2',
                hysteria,
                error,
                hysteria?.installed && hysteria.source === 'sing-box' ? 'sing-box' : 'standalone',
              ),
            ],
            true,
          );
        },
      ),
    ]);
  }, []);

  const checkSystemUpdates = useCallback(async () => {
    setSystemUpdateBusy(true);
    try {
      if (componentsOnly) {
        await loadDependencyUpdates();
        return;
      }
      const msg = (await HttpUtil.post(
        `/panel/api/setting/system/update/check?allPackages=${includeAllPackages}`,
      )) as ApiMsg<unknown>;
      if (!msg?.success) throw new Error(msg?.msg || t('pages.settings.swap.updateFailed'));
      setSystemUpdate(normalizeSystemUpdate(msg.obj));
      setSystemUpdateResult(null);
    } catch (error) {
      messageApi.error(error instanceof Error ? error.message : String(error));
    } finally {
      setSystemUpdateBusy(false);
    }
  }, [includeAllPackages, loadDependencyUpdates, messageApi, componentsOnly, t]);

  const invalidateMaintenance = useCallback(() => {
    maintenanceSequence.current++;
  }, []);

  const refreshMaintenance = useCallback(async () => {
    const sequence = ++maintenanceSequence.current;
    try {
      const response = (await HttpUtil.get(COMPONENT_UPDATES_API, undefined, {
        silent: true,
      })) as ApiMsg<ComponentMaintenance>;
      if (sequence !== maintenanceSequence.current) return;
      if (!response?.success || !response.obj?.jobs || !response.obj?.enabled) {
        setMaintenanceError(response?.msg || 'Component maintenance status unavailable');
        return;
      }
      const next = response.obj;
      setMaintenance(next);
      setMaintenanceError('');
      if (next.active === 'olcrtc') void refetchOlcRTC();
      const completed = Object.values(next.jobs).filter((job): job is ComponentJob =>
        Boolean(job && job.state !== 'running' && finishedJobs.current[job.key] !== job.runId),
      );
      for (const job of completed) finishedJobs.current[job.key] = job.runId;
      if (completed.length > 0) {
        await Promise.all([loadDependencyUpdates(), refetchOlcRTC()]);
        for (const job of completed) {
          if (
            job.state === 'success' &&
            ['oxidns', 'dnstt', 'telemt', 'zapret2'].includes(job.key)
          ) {
            window.dispatchEvent(new Event(job.key + ':changed'));
          }
        }
      }
    } catch (error) {
      if (sequence === maintenanceSequence.current) {
        setMaintenanceError(error instanceof Error ? error.message : String(error));
      }
    }
  }, [loadDependencyUpdates, refetchOlcRTC]);

  useEffect(() => {
    if (!componentsOnly) return;
    let stopped = false;
    let timer: number | undefined;
    const poll = async () => {
      await refreshMaintenance();
      if (!stopped) timer = window.setTimeout(() => void poll(), 2000);
    };
    void poll();
    return () => {
      stopped = true;
      if (timer !== undefined) window.clearTimeout(timer);
      invalidateMaintenance();
    };
  }, [componentsOnly, refreshMaintenance, invalidateMaintenance]);

  const setComponentAuto = async (key: DependencyKey, enabled: boolean) => {
    setAutoSaving(key);
    try {
      const response = (await HttpUtil.post(
        COMPONENT_UPDATES_API + '/' + key + '/auto?enabled=' + enabled,
      )) as ApiMsg<ComponentMaintenance>;
      if (!response?.success || !response.obj) {
        throw new Error(response?.msg || t('pages.settings.swap.componentMaintenance.saveFailed'));
      }
      // Ignore a GET started before the preference was saved.
      maintenanceSequence.current++;
      const saved = response.obj;
      setMaintenance((previous) => (previous ? { ...previous, enabled: saved.enabled } : saved));
      void refreshMaintenance();
    } catch (error) {
      messageApi.error(error instanceof Error ? error.message : String(error));
    } finally {
      setAutoSaving(null);
    }
  };

  const updateDependency = async (dependency: DependencyStatus) => {
    if (dependency.statusPending || dependency.statusFailed || !dependencyNeedsAction(dependency))
      return;
    setDependencyBusy(dependency.key);
    try {
      const operation = dependency.installed ? 'update' : 'install';
      const response = (await HttpUtil.post(
        COMPONENT_UPDATES_API + '/' + dependency.key + '/run?operation=' + operation,
      )) as ApiMsg<ComponentJob>;
      if (!response?.success || !response.obj?.runId) {
        throw new Error(response?.msg || t('pages.settings.swap.componentMaintenance.startFailed'));
      }
      const job = response.obj;
      maintenanceSequence.current++;
      setMaintenance((previous) => ({
        enabled: previous?.enabled || {},
        jobs: { ...previous?.jobs, [job.key]: job },
        active: job.state === 'running' ? job.key : undefined,
      }));
      messageApi.info(t('pages.settings.swap.componentMaintenance.started'));
      if (dependency.key === 'olcrtc') void refetchOlcRTC();
      await refreshMaintenance();
    } catch (error) {
      messageApi.error(error instanceof Error ? error.message : String(error));
      void refreshMaintenance();
    } finally {
      setDependencyBusy(null);
    }
  };

  const removeDependency = async (dependency: DependencyStatus) => {
    setDependencyBusy(dependency.key);
    try {
      const response = (await HttpUtil.post(
        dependency.key === 'zapret2'
          ? '/panel/api/setting/zapret2/remove'
          : dependency.key === 'telemt'
            ? '/panel/api/telemt/remove'
            : dependency.key === 'olcrtc'
              ? `${OLCRTC_API}/remove`
              : dependency.key === 'oxidns'
                ? '/panel/api/oxidns/remove'
                : dependency.key === 'dnstt'
                  ? '/panel/api/dnstt/remove'
                  : `/panel/api/server/components/remove/${dependency.key}`,
      )) as ApiMsg<unknown>;
      if (!response?.success)
        throw new Error(response?.msg || `Не удалось удалить ${dependency.label}`);
      messageApi.success(
        dependency.key === 'olcrtc'
          ? t('pages.settings.olcrtc.removeStarted')
          : dependency.key === 'telemt'
            ? 'Telemt удалён. Сохранённые настройки не изменены.'
            : dependency.key === 'oxidns'
              ? 'OxiDNS удалён, собственный DNS отключён, настройки и служебные файлы очищены.'
              : dependency.key === 'dnstt'
                ? 'DNSTT остановлен, удалён вместе с ключами и настройками.'
                : `${dependency.label}: компонент удалён.`,
      );
      if (maintenance?.enabled[dependency.key]) await setComponentAuto(dependency.key, false);
      if (dependency.key === 'olcrtc') await refetchOlcRTC();
      else await loadDependencyUpdates();
      if (dependency.key === 'oxidns') window.dispatchEvent(new Event('oxidns:changed'));
      if (dependency.key === 'dnstt') window.dispatchEvent(new Event('dnstt:changed'));
      if (dependency.key === 'telemt') window.dispatchEvent(new Event('telemt:changed'));
      if (dependency.key === 'zapret2') window.dispatchEvent(new Event('zapret2:changed'));
    } catch (error) {
      messageApi.error(error instanceof Error ? error.message : String(error));
    } finally {
      setDependencyBusy(null);
    }
  };

  const restartOlcRTC = async () => {
    setDependencyBusy('olcrtc');
    try {
      const response = await HttpUtil.post(`${OLCRTC_API}/restart`, undefined, { silent: true });
      if (!response.success) {
        throw new Error(response.msg || t('pages.settings.olcrtc.restartFailed'));
      }
      await refetchOlcRTC();
    } catch (error) {
      messageApi.error(error instanceof Error ? error.message : String(error));
    } finally {
      setDependencyBusy(null);
    }
  };

  const migrateOlcRTC = async () => {
    setDependencyBusy('olcrtc');
    try {
      const response = await HttpUtil.post(`${OLCRTC_API}/migration/activate`, undefined, {
        silent: true,
      });
      if (!response.success) {
        throw new Error(response.msg || t('pages.settings.olcrtc.migrationActivateFailed'));
      }
      await refetchOlcRTC();
    } catch (error) {
      messageApi.error(error instanceof Error ? error.message : String(error));
    } finally {
      setDependencyBusy(null);
    }
  };

  const recoverSystemUpdateStatus = useCallback(async (): Promise<SystemUpdateStatus | null> => {
    const delays = [0, 1000, 2000, 4000, 6000];

    for (const delay of delays) {
      if (delay > 0) {
        await waitForUpdateRecovery(delay);
      }

      const status = await HttpUtil.get(
        `/panel/api/setting/system/update/status?allPackages=${includeAllPackages}`,
        undefined,
        {
          silent: true,
          timeout: 15000,
        },
      );
      if (status.success) {
        const normalized = normalizeSystemUpdate(status.obj);
        setSystemUpdate(normalized);
        return normalized;
      }
    }

    return null;
  }, [includeAllPackages]);

  const applySystemUpdates = async () => {
    setSystemUpdateBusy(true);
    try {
      if (!componentsOnly) {
        const systemMsg = (await HttpUtil.post(
          `/panel/api/setting/system/update/apply?allPackages=${includeAllPackages}`,
        )) as ApiMsg<unknown>;
        if (!systemMsg?.success) {
          const result = normalizeSystemUpdateResult(systemMsg?.obj);
          setSystemUpdateResult(result);

          const errorMessage =
            systemMsg?.msg || result.error || t('pages.settings.swap.updateFailed');
          if (isTransientFetchFailure(errorMessage)) {
            const recoveredStatus = await recoverSystemUpdateStatus();
            if (recoveredStatus !== null) {
              messageApi.warning(
                'Соединение с панелью восстановлено. Завершение системного обновления не подтверждено; повторите проверку состояния.',
              );
              return;
            }
          }

          throw new Error(errorMessage);
        }

        if (systemMsg?.success) {
          setSystemUpdateResult(normalizeSystemUpdateResult(systemMsg?.obj));
        }
      }
      await recoverSystemUpdateStatus();
      messageApi.success(t('pages.settings.swap.updateDone'));
    } catch (error) {
      messageApi.error(error instanceof Error ? error.message : String(error));
    } finally {
      setSystemUpdateBusy(false);
      setDependencyBusy(null);
    }
  };

  const cleanupSystemCaches = async () => {
    setSystemUpdateBusy(true);
    setCleanupResult(null);
    try {
      const response = (await HttpUtil.post('/panel/api/setting/system/update/cleanup', undefined, {
        timeout: 200000,
      })) as ApiMsg<SystemCleanupResult>;
      if (!response?.success || !response.obj) {
        throw new Error(response?.msg || t('pages.settings.swap.cleanupFailed'));
      }
      const result = response.obj;
      setCleanupResult(result);
      // Pacman also purges sync metadata; old update listings may now be stale.
      // Do not immediately re-fetch caches that the user just cleared.
      setSystemUpdate(null);
      setSystemUpdateResult(null);
      const summary = t('pages.settings.swap.cleanupDone', {
        size: formatCacheSize(result.freedBytes),
        files: result.removedFiles,
      });
      if (result.warnings?.length) {
        messageApi.warning('Очистка выполнена частично. Подробности показаны ниже.');
      } else {
        messageApi.success(summary);
      }
    } catch (error) {
      messageApi.error(error instanceof Error ? error.message : String(error));
    } finally {
      setSystemUpdateBusy(false);
    }
  };

  const rebootSystem = async () => {
    setSystemUpdateBusy(true);
    try {
      const response = (await HttpUtil.post('/panel/api/setting/system/update/reboot')) as ApiMsg<{
        rebooting?: boolean;
      }>;
      if (!response?.success) {
        throw new Error(response?.msg || t('pages.settings.swap.rebootFailed'));
      }

      messageApi.info(t('pages.settings.swap.rebootStarted'));
      window.setTimeout(() => window.location.reload(), 8000);
    } catch (error) {
      messageApi.error(error instanceof Error ? error.message : String(error));
    } finally {
      setSystemUpdateBusy(false);
    }
  };

  useEffect(() => {
    const timer = window.setTimeout(() => {
      void checkSystemUpdates();
    }, 0);
    return () => window.clearTimeout(timer);
  }, [checkSystemUpdates]);

  const systemUpdateRows = useMemo(
    () =>
      (systemUpdate?.packages ?? [])
        .filter((item) => systemUpdate?.allPackages || item.required || item.kernel)
        .map((item) => ({
          ...item,
          key: item.kernel ? 'kernel:' + item.name : 'package:' + item.name,
        }))
        .sort((a, b) => {
          if (a.updateAvailable !== b.updateAvailable) return a.updateAvailable ? -1 : 1;
          if (a.kernel !== b.kernel) return a.kernel ? -1 : 1;
          return a.name.localeCompare(b.name);
        }),
    [systemUpdate],
  );

  const rebootRequired =
    Boolean(systemUpdate?.kernel.rebootRequired) || Boolean(systemUpdateResult?.rebootRequired);
  const allPackagesMode = systemUpdate?.allPackages ?? includeAllPackages;
  const isArch = systemUpdate?.packageManager === 'pacman';
  const renderPackageStatus = (row: SystemUpdatePackage) => (
    <Space size={4} wrap>
      <Tag color={row.kernel ? 'geekblue' : 'blue'}>
        {row.kernel
          ? t('pages.settings.swap.kernelPackage')
          : row.required
            ? t('pages.settings.swap.dependency')
            : t('pages.settings.swap.otherPackage')}
      </Tag>
      {row.updateAvailable && (
        <Tag color="warning">{t('pages.settings.swap.updatesAvailable')}</Tag>
      )}
      {!row.installed && <Tag color="error">{t('pages.settings.swap.notInstalled')}</Tag>}
    </Space>
  );

  return (
    <div className="system-update-content">
      {contextHolder}
      {!componentsOnly && (
        <div className="system-update-actions">
          <Button
            block={isMobile}
            icon={<ReloadOutlined />}
            onClick={() => void checkSystemUpdates()}
            loading={systemUpdateBusy}
            disabled={dependencyBusy !== null}
          >
            {t('pages.settings.swap.checkUpdates')}
          </Button>
          <Tooltip title={t('pages.settings.swap.cleanupHint')}>
            <Popconfirm
              title={t('pages.settings.swap.cleanupConfirm')}
              description={t('pages.settings.swap.cleanupDescription')}
              okText={t('pages.settings.swap.cleanupCache')}
              cancelText={t('cancel')}
              onConfirm={() => void cleanupSystemCaches()}
              disabled={
                systemUpdateBusy || dependencyBusy !== null || systemUpdate?.runningAsRoot === false
              }
            >
              <Button
                block={isMobile}
                icon={<DeleteOutlined />}
                loading={systemUpdateBusy}
                disabled={
                  systemUpdateBusy ||
                  dependencyBusy !== null ||
                  systemUpdate?.runningAsRoot === false
                }
              >
                {t('pages.settings.swap.cleanupCache')}
              </Button>
            </Popconfirm>
          </Tooltip>
          {rebootRequired && (
            <Button
              danger
              block={isMobile}
              icon={<PoweroffOutlined />}
              onClick={() => void rebootSystem()}
              loading={systemUpdateBusy}
              disabled={!systemUpdate?.runningAsRoot || dependencyBusy !== null}
            >
              {t('pages.settings.swap.rebootSystem')}
            </Button>
          )}
          <Popconfirm
            title={t(
              allPackagesMode
                ? 'pages.settings.swap.updateAllConfirm'
                : 'pages.settings.swap.updateConfirm',
            )}
            onConfirm={() => void applySystemUpdates()}
            disabled={
              !systemUpdate?.supported ||
              !systemUpdate?.runningAsRoot ||
              systemUpdateBusy ||
              dependencyBusy !== null ||
              !systemUpdate?.canUpdate
            }
          >
            <Button
              type="primary"
              block={isMobile}
              icon={<CloudDownloadOutlined />}
              loading={systemUpdateBusy}
              disabled={
                !systemUpdate?.supported ||
                !systemUpdate?.runningAsRoot ||
                dependencyBusy !== null ||
                !systemUpdate?.canUpdate
              }
            >
              {t(
                allPackagesMode
                  ? 'pages.settings.swap.updateAllNow'
                  : 'pages.settings.swap.updateNow',
              )}
            </Button>
          </Popconfirm>
        </div>
      )}
      {!componentsOnly && cleanupResult && (
        <Alert
          showIcon
          type={cleanupResult.warnings?.length ? 'warning' : 'success'}
          title={t('pages.settings.swap.cleanupDone', {
            size: formatCacheSize(cleanupResult.freedBytes),
            files: cleanupResult.removedFiles,
          })}
          description={
            cleanupResult.warnings?.length
              ? cleanupResult.warnings.join('; ')
              : t('pages.settings.swap.cleanupFinished')
          }
        />
      )}
      {componentsOnly && maintenanceError && (
        <Alert
          type="warning"
          showIcon
          title={t('pages.settings.swap.componentMaintenance.unavailable')}
          description={maintenanceError}
        />
      )}
      {componentsOnly ? (
        <div className="system-component-grid">
          {dependencies.map((dependency) => {
            const standalone = standaloneDependencies.find((row) => row.key === dependency.key);
            const action = standalone || dependency;
            const job = maintenance?.jobs[dependency.key];
            const olcRTCState = dependency.key === 'olcrtc' ? olcRTC : undefined;
            const olcRTCStage = olcRTCInstallStages.findIndex(
              (stage) => stage === olcRTCState?.stage,
            );
            const statusPending = action.statusPending === true;
            const statusFailed = action.statusFailed === true;
            const canAutoUpdate =
              action.installed &&
              !statusPending &&
              !statusFailed &&
              action.supported !== false &&
              olcRTCState?.managed !== false;
            const actionLabel =
              !action.installed && isDependencyInstallable(action)
                ? dependency.key === 'oxidns'
                  ? 'Установить OxiDNS'
                  : dependency.key === 'dnstt'
                    ? 'Установить DNSTT'
                    : standalone
                      ? 'Установить отдельное ядро'
                      : 'Установить'
                : action.updateAvailable
                  ? t('pages.settings.swap.updateComponent')
                  : t('pages.settings.swap.upToDate');
            return (
              <Card
                key={dependency.key}
                size="small"
                className="system-component-card"
                title={dependency.label}
                extra={
                  statusPending ? (
                    <Tag>{t('pages.settings.swap.componentStatusChecking')}</Tag>
                  ) : statusFailed ? (
                    <Tag color="warning">{t('pages.settings.swap.componentStatusUnavailable')}</Tag>
                  ) : dependency.updateAvailable ? (
                    <Tag color="warning">{t('pages.settings.swap.updatesAvailable')}</Tag>
                  ) : dependency.installed ? (
                    <Tag color="success">{t('pages.settings.swap.upToDate')}</Tag>
                  ) : (
                    <Tag>{t('pages.settings.swap.notInstalled')}</Tag>
                  )
                }
              >
                {dependency.fallbackReason && (
                  <Alert
                    type="warning"
                    showIcon
                    title="Для совместимости используется sing-box"
                    description={dependency.fallbackReason}
                    style={{ marginBottom: 10 }}
                  />
                )}
                {statusFailed && !action.error && (
                  <Alert
                    type="warning"
                    showIcon
                    title={t('pages.settings.swap.componentStatusUnavailable')}
                  />
                )}
                {action.error && (
                  <Alert
                    type="warning"
                    showIcon
                    title={action.error}
                    style={{ marginBottom: 10 }}
                  />
                )}
                {dependency.key === 'zapret2' &&
                  dependency.installed &&
                  dependency.ready === false && (
                    <Alert
                      type="warning"
                      showIcon
                      title="Zapret2 установлен, но пока не готов к маршрутизации"
                      description={
                        dependency.readinessReason ||
                        'Не удалось подтвердить необходимые права и nftables.'
                      }
                      style={{ marginBottom: 10 }}
                    />
                  )}
                <Typography.Paragraph type="secondary" className="system-component-description">
                  {t(`pages.settings.swap.componentDescriptions.${dependency.key}`)}
                </Typography.Paragraph>
                {olcRTCState?.installed && (
                  <Space wrap>
                    <Tag color={olcRTCState.running ? 'success' : 'warning'}>
                      {t(
                        olcRTCState.running
                          ? 'pages.settings.olcrtc.running'
                          : 'pages.inbounds.olcrtc.serviceStopped',
                      )}
                    </Tag>
                    {olcRTCState.native && !olcRTCState.migrationPending && (
                      <Tag color="blue">{t('pages.settings.olcrtc.nativeRuntime')}</Tag>
                    )}
                    {olcRTCState.managed === false && (
                      <Tag>{t('pages.settings.olcrtc.externalInstallation')}</Tag>
                    )}
                  </Space>
                )}
                {olcRTCState?.needsMigration && (
                  <Alert
                    type="info"
                    showIcon
                    title={t(
                      olcRTCState.migrationPending
                        ? 'pages.settings.olcrtc.migrationInterrupted'
                        : 'pages.settings.olcrtc.migrationNativeAvailable',
                    )}
                    action={
                      <Popconfirm
                        title={t('pages.settings.olcrtc.migrationActivateConfirm')}
                        onConfirm={() => void migrateOlcRTC()}
                      >
                        <Button
                          type="primary"
                          size="small"
                          loading={olcRTCState.busy || dependencyBusy === 'olcrtc'}
                          disabled={
                            componentBusy ||
                            !olcRTCState.managed ||
                            !olcRTCState.supported ||
                            (!olcRTCState.migrationPending &&
                              !olcRTCState.migrationCheck?.configCompatible)
                          }
                        >
                          {t('pages.settings.olcrtc.migrationActivate')}
                        </Button>
                      </Popconfirm>
                    }
                  />
                )}
                {olcRTCState?.migrationCheck && !olcRTCError && (
                  <OlcRTCMigrationNotice
                    check={olcRTCState.migrationCheck}
                    refresh={refetchOlcRTC}
                  />
                )}
                {olcRTCState?.migrationCheck?.available && !olcRTCError && (
                  <OlcRTCMigrationPreparation
                    disabled={olcRTCState.busy || olcRTCState.migrationCheck.invalid !== 0}
                    refresh={refetchOlcRTC}
                  />
                )}
                {job && (
                  <div aria-live="polite">
                    <Space wrap size={4}>
                      <Tag color={job.automatic ? 'blue' : 'default'}>
                        {t(
                          'pages.settings.swap.componentMaintenance.' +
                            (job.automatic ? 'automatic' : 'manual'),
                        )}
                      </Tag>
                      <Typography.Text strong>
                        {t('pages.settings.swap.componentMaintenance.' + job.operation)}
                      </Typography.Text>
                    </Space>
                    {job.state === 'running' ? (
                      <>
                        <Typography.Paragraph style={{ marginBottom: 4 }}>
                          {t('pages.settings.swap.componentMaintenance.stages.' + job.stage)}
                        </Typography.Paragraph>
                        {!(olcRTCState?.busy && olcRTCStage >= 0) && (
                          <Progress status="active" percent={componentStagePercent[job.stage]} />
                        )}
                      </>
                    ) : job.state === 'failed' ? (
                      <>
                        <Progress status="exception" percent={componentStagePercent[job.stage]} />
                        <Alert
                          type="error"
                          showIcon
                          title={t('pages.settings.swap.componentMaintenance.failed')}
                          description={job.error}
                        />
                      </>
                    ) : (
                      <>
                        <Progress status="success" percent={100} />
                        <Typography.Text type="secondary">
                          {t(
                            'pages.settings.swap.componentMaintenance.' +
                              (job.state === 'success'
                                ? 'finished'
                                : 'skipped.' + (job.detail || 'up-to-date')),
                          )}
                        </Typography.Text>
                      </>
                    )}
                    {job.finishedAt && (
                      <Typography.Paragraph type="secondary" style={{ marginBottom: 4 }}>
                        {t('pages.settings.swap.componentMaintenance.lastRun')}:{' '}
                        {new Date(job.finishedAt).toLocaleString()}
                      </Typography.Paragraph>
                    )}
                  </div>
                )}
                {olcRTCState?.busy && (
                  <div aria-live="polite">
                    <Typography.Text>
                      {t(
                        olcRTCState.stage
                          ? `pages.settings.olcrtc.stages.${olcRTCState.stage}`
                          : 'pages.inbounds.olcrtc.serviceBusy',
                      )}
                    </Typography.Text>
                    {olcRTCStage >= 0 && (
                      <Progress
                        status="active"
                        percent={Math.round(((olcRTCStage + 1) / olcRTCInstallStages.length) * 100)}
                      />
                    )}
                  </div>
                )}
                {dependency.key === 'zapret2' && dependency.installed && (
                  <Typography.Text type="secondary" className="system-component-source">
                    {dependency.running
                      ? `Обработка активна · маршрутов: ${dependency.activeOutbounds ?? 0}`
                      : 'Обработка остановлена'}
                  </Typography.Text>
                )}
                {(dependency.key === 'naiveproxy' || dependency.key === 'hysteria2') && (
                  <Typography.Text type="secondary" className="system-component-source">
                    {t(
                      dependency.mixed
                        ? 'pages.settings.swap.componentSourceMixed'
                        : dependency.source === 'sing-box'
                          ? 'pages.settings.swap.componentSourceBundled'
                          : 'pages.settings.swap.componentSourceStandalone',
                    )}
                  </Typography.Text>
                )}
                <div className="system-component-meta">
                  <div>
                    <Typography.Text type="secondary">
                      {t('pages.settings.swap.installedVersion')}
                    </Typography.Text>
                    <Typography.Text strong>
                      {dependency.installed ? dependency.installedVersion || '—' : '—'}
                    </Typography.Text>
                  </div>
                  <div>
                    <Typography.Text type="secondary">
                      {t('pages.settings.swap.availableVersion')}
                    </Typography.Text>
                    <Typography.Text strong>{dependency.availableVersion || '—'}</Typography.Text>
                  </div>
                </div>
                {olcRTCState?.revisions && !olcRTCError && !olcRTCState.busy && (
                  <div className="system-component-meta">
                    <div>
                      <Typography.Text type="secondary">OlcRTC Engine</Typography.Text>
                      <Typography.Text strong title={olcRTCState.revisions.engineRevision}>
                        {olcRTCState.revisions.engineRecordedVersion}
                      </Typography.Text>
                      <Tag
                        color={olcRTCState.revisions.engineUpdateAvailable ? 'warning' : 'success'}
                      >
                        {t(
                          olcRTCState.revisions.engineUpdateAvailable
                            ? 'pages.settings.swap.updatesAvailable'
                            : 'pages.settings.swap.upToDate',
                        )}
                      </Tag>
                    </div>
                    {!olcRTCState.native && (
                      <div>
                        <Typography.Text type="secondary">Manager</Typography.Text>
                        <Typography.Text strong title={olcRTCState.revisions.managerRevision}>
                          {olcRTCState.revisions.managerRevision.slice(0, 8)}
                          {olcRTCState.revisions.managerPatch
                            ? ` / ${olcRTCState.revisions.managerPatch}`
                            : ''}
                        </Typography.Text>
                        <Tag
                          color={
                            olcRTCState.revisions.managerUpdateAvailable ? 'warning' : 'success'
                          }
                        >
                          {t(
                            olcRTCState.revisions.managerUpdateAvailable
                              ? 'pages.settings.swap.updatesAvailable'
                              : 'pages.settings.swap.upToDate',
                          )}
                        </Tag>
                      </div>
                    )}
                  </div>
                )}
                {standalone &&
                  !standalone.installed &&
                  !standalone.statusPending &&
                  !standalone.statusFailed && (
                    <Typography.Paragraph type="secondary" className="system-component-description">
                      Отдельное ядро: {standalone.availableVersion || '—'}
                    </Typography.Paragraph>
                  )}
                {canAutoUpdate && (
                  <Tooltip title={t('pages.settings.swap.componentMaintenance.autoHint')}>
                    <Checkbox
                      checked={maintenance?.enabled[dependency.key] === true}
                      disabled={!maintenance || autoSaving !== null || componentBusy}
                      onChange={(event) =>
                        void setComponentAuto(dependency.key, event.target.checked)
                      }
                    >
                      {t('pages.settings.swap.componentMaintenance.autoUpdate')}
                    </Checkbox>
                  </Tooltip>
                )}
                <Space wrap className="system-component-actions">
                  {olcRTCState?.installed &&
                    olcRTCState.managed &&
                    olcRTCState.supported &&
                    !olcRTCState.migrationPending && (
                      <Button
                        size="small"
                        icon={<ReloadOutlined aria-hidden />}
                        disabled={componentBusy || olcRTCState.busy}
                        onClick={() => void restartOlcRTC()}
                      >
                        {t(
                          olcRTCState.running
                            ? 'pages.settings.olcrtc.restart'
                            : 'pages.settings.olcrtc.start',
                        )}
                      </Button>
                    )}
                  {dependency.key === 'zapret2' && dependency.installed && (
                    <Button size="small" onClick={() => navigate('/outbound')}>
                      Настроить
                    </Button>
                  )}
                  {action.supported === false ? (
                    <Alert
                      type="info"
                      showIcon
                      title="Установка недоступна"
                      description={
                        action.unsupportedReason ||
                        'Для этой архитектуры нет официального бинарника.'
                      }
                    />
                  ) : (
                    <Tooltip title={actionLabel}>
                      <Button
                        size="small"
                        aria-label={actionLabel}
                        icon={action.installed ? <ReloadOutlined /> : <DownloadOutlined />}
                        loading={
                          dependencyBusy === dependency.key ||
                          action.busy === true ||
                          job?.state === 'running'
                        }
                        disabled={
                          statusPending ||
                          statusFailed ||
                          (!action.updateAvailable &&
                            !(isDependencyInstallable(action) && !action.installed)) ||
                          (!action.availableVersion &&
                            !(
                              (action.key === 'telemt' ||
                                action.key === 'olcrtc' ||
                                action.key === 'zapret2') &&
                              (!action.installed || action.updateAvailable)
                            )) ||
                          componentBusy ||
                          action.busy === true
                        }
                        onClick={() => void updateDependency(action)}
                      />
                    </Tooltip>
                  )}
                  {action.installed &&
                    !statusFailed &&
                    !statusPending &&
                    olcRTCState?.managed !== false && (
                      <Popconfirm
                        title={`Удалить ${action.label}?`}
                        description={
                          dependency.key === 'olcrtc'
                            ? t('pages.settings.olcrtc.removeConfirm')
                            : dependency.key === 'telemt'
                              ? 'Остановит и удалит Telemt. Сначала удалите MTProto входящие; настройки Telemt сохранятся.'
                              : dependency.key === 'oxidns'
                                ? 'Собственный DNS будет отключён. sing-box вернётся к прежнему DNS.'
                                : dependency.key === 'dnstt'
                                  ? 'DNSTT будет остановлен, а ключи и настройки удалены без возможности восстановления.'
                                  : standalone
                                    ? 'Входящие подключения переключатся на встроенный sing-box.'
                                    : 'Активные подключения этого протокола необходимо сначала отключить.'
                        }
                        okText={t('delete')}
                        cancelText={t('cancel')}
                        onConfirm={() => removeDependency(action)}
                      >
                        <Tooltip title={`Удалить ${action.label}`}>
                          <Button
                            size="small"
                            danger
                            aria-label={`Удалить ${action.label}`}
                            icon={<DeleteOutlined />}
                            disabled={componentBusy || action.busy === true}
                          />
                        </Tooltip>
                      </Popconfirm>
                    )}
                </Space>
              </Card>
            );
          })}
        </div>
      ) : !systemUpdate ? (
        <Alert type="info" showIcon title={t('pages.settings.swap.checkUpdates')} />
      ) : (
        <div className="system-update-content">
          <Space wrap>
            <Switch
              checked={allPackagesMode}
              disabled={isArch || systemUpdateBusy || dependencyBusy !== null}
              onChange={(checked) => {
                setIncludeAllPackages(checked);
                setPackagePage(1);
                setSystemUpdate(null);
                setSystemUpdateResult(null);
              }}
            />
            <Typography.Text>{t('pages.settings.swap.allPackagesOption')}</Typography.Text>
          </Space>
          {isArch && (
            <Alert type="info" showIcon title={t('pages.settings.swap.archFullUpgradeNote')} />
          )}
          <Descriptions
            size="small"
            bordered
            column={{ xs: 1, sm: 2, lg: 3 }}
            className="system-update-overview"
          >
            <Descriptions.Item label={t('pages.settings.swap.distro')}>
              {systemUpdate.distribution} {systemUpdate.version}
            </Descriptions.Item>
            <Descriptions.Item label={t('pages.settings.swap.packageManager')}>
              {systemUpdate.packageManager}
            </Descriptions.Item>
            <Descriptions.Item label={t('pages.settings.swap.currentKernel')}>
              {systemUpdate.kernel.runningVersion || '—'}
            </Descriptions.Item>
          </Descriptions>

          {!systemUpdate.supported && (
            <Alert type="error" showIcon title={t('pages.settings.swap.unsupportedSystemUpdate')} />
          )}
          {!systemUpdate.runningAsRoot && (
            <Alert type="error" showIcon title={t('pages.settings.swap.notRoot')} />
          )}
          {!isArch && (
            <Alert type="info" showIcon title={t('pages.settings.swap.systemUpdateNote')} />
          )}
          {systemUpdate.missingPackages && (
            <Alert type="warning" showIcon title={t('pages.settings.swap.missingPackages')} />
          )}
          {systemUpdate.updatesAvailable ? (
            <Alert
              type="warning"
              showIcon
              title={t('pages.settings.swap.updatesAvailable')}
              description={
                systemUpdate.kernel.updateAvailable
                  ? t('pages.settings.swap.rebootAfterKernel')
                  : undefined
              }
            />
          ) : (
            !systemUpdate.missingPackages && (
              <Alert type="success" showIcon title={t('pages.settings.swap.noUpdates')} />
            )
          )}

          {rebootRequired && (
            <Alert
              type="warning"
              showIcon
              title={t('pages.settings.swap.rebootRequired')}
              description={t('pages.settings.swap.rebootAfterKernel')}
            />
          )}

          <Card
            size="small"
            title={t('pages.settings.swap.systemPackagesTitle')}
            className="system-update-section"
          >
            {isMobile ? (
              <div className="system-package-list">
                {systemUpdateRows.slice((packagePage - 1) * 20, packagePage * 20).map((row) => (
                  <Card key={row.key} size="small" className="system-package-card">
                    <Typography.Text strong>{row.name}</Typography.Text>
                    <div className="system-package-meta">
                      <span>
                        {t('pages.settings.swap.installedVersion')}:&nbsp;
                        {row.installed
                          ? row.installedVersion || '—'
                          : t('pages.settings.swap.notInstalled')}
                      </span>
                      <span>
                        {t('pages.settings.swap.availableVersion')}:&nbsp;
                        {row.availableVersion || '—'}
                      </span>
                    </div>
                    {renderPackageStatus(row)}
                  </Card>
                ))}
                {systemUpdateRows.length > 20 && (
                  <Pagination
                    simple
                    current={packagePage}
                    total={systemUpdateRows.length}
                    pageSize={20}
                    onChange={setPackagePage}
                  />
                )}
              </div>
            ) : (
              <Table
                size="small"
                pagination={systemUpdateRows.length > 20 ? { pageSize: 20 } : false}
                rowKey="key"
                dataSource={systemUpdateRows}
                columns={[
                  {
                    title: t('pages.settings.swap.device'),
                    dataIndex: 'name',
                    key: 'name',
                  },
                  {
                    title: t('pages.settings.swap.installedVersion'),
                    key: 'installedVersion',
                    render: (_: unknown, row: SystemUpdatePackage) =>
                      row.installed
                        ? row.installedVersion || '—'
                        : t('pages.settings.swap.notInstalled'),
                  },
                  {
                    title: t('pages.settings.swap.availableVersion'),
                    key: 'availableVersion',
                    render: (_: unknown, row: SystemUpdatePackage) => row.availableVersion || '—',
                  },
                  {
                    title: t('pages.settings.swap.status'),
                    key: 'status',
                    render: (_: unknown, row: SystemUpdatePackage) => renderPackageStatus(row),
                  },
                ]}
              />
            )}
          </Card>

          {systemUpdate.kernel.updateAvailable && (
            <Alert
              type="warning"
              showIcon
              title={
                t('pages.settings.swap.availableKernel') +
                ': ' +
                (systemUpdate.kernel.availableVersion ||
                  systemUpdate.kernel.packageNames.join(', '))
              }
            />
          )}

          {systemUpdate.notes.map((note) => (
            <Alert key={note} type="info" showIcon title={note} />
          ))}

          {systemUpdateResult?.output && (
            <Card size="small" title={t('pages.settings.swap.updateOutput')}>
              <Typography.Text code>
                <pre className="system-update-output">{systemUpdateResult.output}</pre>
              </Typography.Text>
            </Card>
          )}
        </div>
      )}
    </div>
  );
}
