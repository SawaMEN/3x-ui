import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, expect, it, vi } from 'vitest';
import { MemoryRouter } from 'react-router';
import type { OlcRTCStatus } from '@/api/olcrtc';
import SystemUpdatePanel from '@/pages/settings/SystemUpdatePanel';
import { HttpUtil } from '@/utils';
import { renderWithProviders } from './test-utils';

let installedOpenFlux = false;
let openFluxInstalledVersion = '0.17.1';
let installedVetroff = false;
let installedHysteria = false;
let installedOxiDNS = false;
let olcRTC: Partial<OlcRTCStatus>;
let naiveSupported = true;
let installedNaive = false;
let hysteriaFallback = '';

type TestComponentJob = {
  runId: string;
  key: string;
  operation: string;
  automatic: boolean;
  state: string;
  stage: string;
  startedAt: string;
  finishedAt?: string;
  error?: string;
};
let componentJobs: Record<string, TestComponentJob>;
let autoEnabled: Record<string, boolean>;
let deferredComponent: string;

function maintenanceSnapshot() {
  if (componentJobs.olcrtc?.state === 'running' && !olcRTC.busy) {
    componentJobs.olcrtc = {
      ...componentJobs.olcrtc,
      state: 'success',
      stage: 'complete',
      finishedAt: new Date().toISOString(),
    };
  }
  return {
    enabled: { ...autoEnabled },
    jobs: { ...componentJobs },
    active: Object.values(componentJobs).find((job) => job.state === 'running')?.key,
  };
}

beforeEach(() => {
  installedOpenFlux = false;
  openFluxInstalledVersion = '0.17.1';
  installedVetroff = false;
  installedHysteria = false;
  installedOxiDNS = false;
  olcRTC = { installed: false, supported: true, availableVersion: 'v0.17.0' };
  hysteriaFallback = '';
  naiveSupported = true;
  installedNaive = false;
  componentJobs = {};
  autoEnabled = {};
  deferredComponent = '';
  vi.mocked(HttpUtil.post).mockClear();
  vi.mocked(HttpUtil.get).mockClear();
  vi.mocked(HttpUtil.get).mockImplementation(async (path) => ({
    success: true,
    msg: '',
    obj:
      String(path) === '/panel/api/component-updates'
        ? maintenanceSnapshot()
        : String(path).includes('singbox')
          ? { installed: true, version: '1.13.0' }
          : String(path).includes('/oxidns/status')
            ? {
                installed: installedOxiDNS,
                installedVersion: installedOxiDNS ? 'v1.6.1' : '',
                latestVersion: 'v1.6.1',
                supported: true,
                updateAvailable: false,
              }
            : String(path).includes('externalvpn')
              ? {
                  openflux: {
                    installed: installedOpenFlux,
                    version: installedOpenFlux ? openFluxInstalledVersion : '',
                    latestVersion: '0.17.1',
                    updateAvailable: installedOpenFlux && openFluxInstalledVersion !== '0.17.1',
                    supported: true,
                  },
                  vetroff: { installed: installedVetroff, latestVersion: '0.1.0' },
                  pingtunnel: { installed: false, latestVersion: '2.10' },
                  trusttunnel: { installed: false, latestVersion: '1.1.0' },
                  hysteria2: {
                    installed: installedHysteria,
                    source: !installedHysteria || hysteriaFallback ? 'sing-box' : 'standalone',
                    fallbackReason: hysteriaFallback,
                    latestVersion: '2.13.0',
                    updateAvailable: installedHysteria,
                  },
                }
              : String(path).includes('naiveproxy')
                ? {
                    installed: installedNaive,
                    source: installedNaive ? 'standalone' : 'sing-box',
                    supported: naiveSupported,
                    unsupportedReason: naiveSupported
                      ? undefined
                      : 'Caddy-Naive is not published for linux/arm64',
                    latestVersion: naiveSupported ? '1.0.0' : '',
                  }
                : String(path).endsWith('/olcrtc/status')
                  ? olcRTC
                  : { installed: false, latestVersion: '1.0.0' },
  }));
  vi.mocked(HttpUtil.post).mockImplementation(async (path) => {
    const run = String(path).match(
      /\/component-updates\/([^/]+)\/run\?operation=(install|update)$/,
    );
    if (run) {
      const [, key, operation] = run;
      if (key === 'openflux') {
        installedOpenFlux = true;
        openFluxInstalledVersion = '0.17.1';
      }
      if (key === 'vetroff') installedVetroff = true;
      if (key === 'hysteria2') installedHysteria = true;
      if (key === 'naiveproxy') installedNaive = true;
      if (key === 'oxidns') installedOxiDNS = true;
      if (key === 'olcrtc') {
        olcRTC = { ...olcRTC, busy: true, operation: 'install', stage: 'sources' };
      }
      const running = key === 'olcrtc' || key === deferredComponent;
      const job = {
        runId: 'manual-' + key,
        key,
        operation,
        automatic: false,
        state: running ? 'running' : 'success',
        stage: running ? 'applying' : 'complete',
        startedAt: new Date().toISOString(),
        finishedAt: running ? undefined : new Date().toISOString(),
      };
      componentJobs[key] = job;
      return { success: true, msg: '', obj: job };
    }
    const auto = String(path).match(/\/component-updates\/([^/]+)\/auto\?enabled=(true|false)$/);
    if (auto) {
      autoEnabled[auto[1]] = auto[2] === 'true';
      return { success: true, msg: '', obj: maintenanceSnapshot() };
    }
    if (String(path).endsWith('/oxidns/remove')) installedOxiDNS = false;
    if (String(path).endsWith('/olcrtc/restart')) {
      olcRTC = { ...olcRTC, busy: true, operation: 'restart' };
    }
    if (String(path).endsWith('/components/remove/naiveproxy')) installedNaive = false;
    if (String(path).endsWith('/components/remove/hysteria2')) installedHysteria = false;
    return {
      success: true,
      msg: '',
      obj: String(path).includes('/system/update/')
        ? { supported: true, runningAsRoot: true, canUpdate: true, packages: [] }
        : {},
    };
  });
});

function renderInstaller(section: 'components' | 'system') {
  renderWithProviders(
    <MemoryRouter>
      <SystemUpdatePanel section={section} />
    </MemoryRouter>,
  );
}

async function openComponents() {
  renderInstaller('components');
  await screen.findByText('Pingtunnel');
  await waitFor(() =>
    expect(
      (card('Sudoku').getByRole('button', { name: /Установить/ }) as HTMLButtonElement).disabled,
    ).toBe(false),
  );
}

function card(name: string) {
  const node = screen.getByText(name).closest('.system-component-card');
  if (!(node instanceof HTMLElement)) throw new Error(`Missing card ${name}`);
  return within(node);
}

it('updates Linux packages without loading or updating optional components', async () => {
  installedHysteria = true;
  renderInstaller('system');
  const update = screen.getByRole('button', {
    name: /Update panel packages & kernel/,
  }) as HTMLButtonElement;
  await waitFor(() => expect(update.disabled).toBe(false));
  fireEvent.click(update);
  fireEvent.click(await screen.findByRole('button', { name: 'OK' }));
  await waitFor(() =>
    expect(HttpUtil.post).toHaveBeenCalledWith(
      '/panel/api/setting/system/update/apply?allPackages=false',
    ),
  );
  await screen.findByText('System packages were updated successfully.');
  expect(HttpUtil.get).not.toHaveBeenCalledWith('/panel/api/server/externalvpn/status');
  expect(HttpUtil.get).not.toHaveBeenCalledWith(
    '/panel/api/olcrtc/status',
    undefined,
    expect.anything(),
  );
  expect(HttpUtil.post).not.toHaveBeenCalledWith(
    '/panel/api/component-updates/hysteria2/run?operation=update',
  );
  expect(screen.queryByText('Pingtunnel')).toBeNull();
});

it('installs OlcRTC and starts its service from the Components card', async () => {
  await openComponents();
  const component = card('OlcRTC');
  fireEvent.click(component.getByRole('button', { name: 'Установить' }));
  expect(await component.findByText('Downloading source code')).toBeTruthy();
  expect(HttpUtil.post).toHaveBeenCalledWith(
    '/panel/api/component-updates/olcrtc/run?operation=install',
  );

  olcRTC = {
    ...olcRTC,
    busy: false,
    installed: true,
    managed: true,
    running: false,
    stage: undefined,
  };
  fireEvent.click(
    await component.findByRole('button', { name: 'Start service' }, { timeout: 4000 }),
  );
  expect(await component.findByText('An OlcRTC service operation is in progress')).toBeTruthy();
  expect(HttpUtil.post).toHaveBeenCalledWith('/panel/api/olcrtc/restart', undefined, {
    silent: true,
  });

  olcRTC = { ...olcRTC, busy: false, running: true };
  expect(
    await component.findByRole('button', { name: 'Restart service' }, { timeout: 4000 }),
  ).toBeTruthy();
}, 12000);

it('shows only component cards without the toolbar or enclosing card', async () => {
  await openComponents();
  expect(screen.queryByRole('button', { name: /Update components/ })).toBeNull();
  expect(screen.queryByRole('button', { name: /Check for updates/ })).toBeNull();
  expect(screen.getByText('Sudoku').closest('.system-update-section')).toBeNull();
  expect(screen.queryByText('Panel dependencies')).toBeNull();
  expect(screen.queryByText(/Install optional components individually/)).toBeNull();
  expect(
    vi.mocked(HttpUtil.post).mock.calls.some(([path]) => String(path).includes('/system/update/')),
  ).toBe(false);
});

it('installs Sudoku only through its own install button', async () => {
  await openComponents();
  fireEvent.click(card('Sudoku').getByRole('button', { name: /Установить/ }));
  await waitFor(() =>
    expect(HttpUtil.post).toHaveBeenCalledWith(
      '/panel/api/component-updates/sudoku/run?operation=install',
    ),
  );
});

it.each([
  ['Hysteria2', '/panel/api/component-updates/hysteria2/run?operation=install'],
  ['NaiveProxy', '/panel/api/component-updates/naiveproxy/run?operation=install'],
])('automatically uses %s after installing its separate binary', async (name, endpoint) => {
  await openComponents();
  expect(card(name).getByText(/Currently using the built-in sing-box/)).toBeTruthy();
  fireEvent.click(card(name).getByRole('button', { name: /Установить отдельное ядро/ }));
  await waitFor(() => expect(HttpUtil.post).toHaveBeenCalledWith(endpoint));
  await waitFor(() => expect(card(name).getByText(/Currently using a separate core/)).toBeTruthy());
});

it('hides the install button and explains an unsupported architecture', async () => {
  naiveSupported = false;
  await openComponents();
  expect(card('NaiveProxy').getByText('Caddy-Naive is not published for linux/arm64')).toBeTruthy();
  expect(card('NaiveProxy').queryByRole('button', { name: /Установить/ })).toBeNull();
  expect(card('NaiveProxy').getByText(/Currently using the built-in sing-box/)).toBeTruthy();
});

it('updates installed components without updating Linux packages', async () => {
  installedHysteria = true;
  await openComponents();
  expect(screen.queryByRole('button', { name: /Update components/ })).toBeNull();
  fireEvent.click(card('Hysteria2').getByRole('button', { name: 'Update' }));
  await waitFor(() =>
    expect(HttpUtil.post).toHaveBeenCalledWith(
      '/panel/api/component-updates/hysteria2/run?operation=update',
    ),
  );
  expect(
    vi.mocked(HttpUtil.post).mock.calls.some(([path]) => String(path).includes('/system/update/')),
  ).toBe(false);
});

it('explains native fallback for a preinstalled server with incompatible routing', async () => {
  installedHysteria = true;
  hysteriaFallback = 'standalone Hysteria cannot preserve routing by authenticated user';
  await openComponents();
  expect(card('Hysteria2').getByText(/Currently using the built-in sing-box/)).toBeTruthy();
  expect(card('Hysteria2').getByText(hysteriaFallback)).toBeTruthy();
});

it.each(['NaiveProxy', 'Hysteria2'])(
  'removes %s through a compact trash action and refreshes native status',
  async (name) => {
    installedNaive = name === 'NaiveProxy';
    installedHysteria = name === 'Hysteria2';
    const key = name === 'NaiveProxy' ? 'naiveproxy' : 'hysteria2';
    await openComponents();
    const button = card(name).getByRole('button', { name: `Удалить ${name}` });
    expect(button.textContent).toBe('');
    fireEvent.click(button);
    expect(HttpUtil.post).not.toHaveBeenCalledWith(`/panel/api/server/components/remove/${key}`);
    fireEvent.click(await screen.findByRole('button', { name: 'Delete' }));
    await waitFor(() =>
      expect(HttpUtil.post).toHaveBeenCalledWith(`/panel/api/server/components/remove/${key}`),
    );
    await waitFor(() =>
      expect(card(name).queryByRole('button', { name: `Удалить ${name}` })).toBeNull(),
    );
    expect(card(name).getByText(/Currently using the built-in sing-box/)).toBeTruthy();
  },
);

it('does not offer removal for missing optional binaries', async () => {
  await openComponents();
  expect(screen.queryByRole('button', { name: /^Удалить / })).toBeNull();
});

it('updates an installed Hysteria server while incompatible inbounds use sing-box', async () => {
  installedHysteria = true;
  hysteriaFallback = 'Cannot preserve per-user routing';
  await openComponents();
  fireEvent.click(card('Hysteria2').getByRole('button', { name: 'Update' }));
  await waitFor(() =>
    expect(HttpUtil.post).toHaveBeenCalledWith(
      '/panel/api/component-updates/hysteria2/run?operation=update',
    ),
  );
});

it('does not treat restored connectivity as confirmation that system updates succeeded', async () => {
  installedHysteria = true;
  renderInstaller('system');
  await waitFor(() =>
    expect(
      (screen.getByRole('button', { name: /Update panel packages & kernel/ }) as HTMLButtonElement)
        .disabled,
    ).toBe(false),
  );
  const originalPost = vi.mocked(HttpUtil.post).getMockImplementation()!;
  vi.mocked(HttpUtil.post).mockImplementation(async (path, ...args) => {
    if (String(path).includes('/system/update/apply'))
      return { success: false, msg: 'Failed to fetch', obj: {} };
    return originalPost(path, ...args);
  });
  fireEvent.click(screen.getByRole('button', { name: /Update panel packages & kernel/ }));
  fireEvent.click(await screen.findByRole('button', { name: 'OK' }));
  await screen.findByText(/Соединение с панелью восстановлено/);
  await waitFor(() =>
    expect(
      screen
        .getByRole('button', { name: /Update panel packages & kernel/ })
        .classList.contains('ant-btn-loading'),
    ).toBe(false),
  );
  expect(HttpUtil.post).not.toHaveBeenCalledWith(
    '/panel/api/component-updates/hysteria2/run?operation=update',
  );
  expect(screen.queryByText('System packages were updated successfully.')).toBeNull();
});

it('manages OxiDNS only as a package; setup is in sing-box DNS', async () => {
  await openComponents();
  expect(card('OxiDNS').getByText(/Your own DNS server/)).toBeTruthy();
  expect(card('OxiDNS').queryByRole('link')).toBeNull();
  fireEvent.click(card('OxiDNS').getByRole('button', { name: 'Установить OxiDNS' }));
  await waitFor(() =>
    expect(HttpUtil.post).toHaveBeenCalledWith(
      '/panel/api/component-updates/oxidns/run?operation=install',
    ),
  );
  await waitFor(() =>
    expect(card('OxiDNS').getByText(/Create and configure it in sing-box/)).toBeTruthy(),
  );
  expect(card('OxiDNS').queryByRole('link')).toBeNull();
  fireEvent.click(card('OxiDNS').getByRole('button', { name: 'Удалить OxiDNS' }));
  fireEvent.click(await screen.findByRole('button', { name: 'Delete' }));
  await waitFor(() => expect(HttpUtil.post).toHaveBeenCalledWith('/panel/api/oxidns/remove'));
  expect(card('OxiDNS').queryByRole('link')).toBeNull();
  expect(card('DNSTT').queryByRole('link')).toBeNull();
});

it('installs VetroffProxy from its component card and refreshes installed status', async () => {
  await openComponents();
  fireEvent.click(card('VetroffProxy').getByRole('button', { name: /Установить/ }));
  await waitFor(() =>
    expect(HttpUtil.post).toHaveBeenCalledWith(
      '/panel/api/component-updates/vetroff/run?operation=install',
    ),
  );
  await waitFor(() =>
    expect(card('VetroffProxy').queryByRole('button', { name: /Установить/ })).toBeNull(),
  );
});

it('keeps OpenFlux uninstalled until its component install button is clicked', async () => {
  await openComponents();
  expect(card('OpenFlux').getByRole('button', { name: /Установить/ })).toBeTruthy();
  expect(
    vi
      .mocked(HttpUtil.post)
      .mock.calls.some(([path]) => String(path).includes('/component-updates/openflux/run')),
  ).toBe(false);
  fireEvent.click(card('OpenFlux').getByRole('button', { name: /Установить/ }));
  await waitFor(() =>
    expect(HttpUtil.post).toHaveBeenCalledWith(
      '/panel/api/component-updates/openflux/run?operation=install',
    ),
  );
  await waitFor(() => expect(card('OpenFlux').getAllByText('0.17.1')).toHaveLength(2));
});

it('updates OpenFlux to the available release from the component card', async () => {
  installedOpenFlux = true;
  openFluxInstalledVersion = '0.3.0';
  await openComponents();
  fireEvent.click(card('OpenFlux').getByRole('button', { name: 'Update' }));
  await waitFor(() =>
    expect(HttpUtil.post).toHaveBeenCalledWith(
      '/panel/api/component-updates/openflux/run?operation=update',
    ),
  );
  await waitFor(() =>
    expect(card('OpenFlux').queryByRole('button', { name: 'Update' })).toBeNull(),
  );
});

it('shows a short useful description in every component card, including on mobile', async () => {
  await openComponents();
  const cards = document.querySelectorAll('.system-component-card');
  expect(cards.length).toBe(12); // Includes the optional official Zapret2 component.
  for (const card of cards) {
    const copy = card.querySelector('.system-component-description');
    expect(copy?.textContent?.length).toBeGreaterThan(25);
    expect(copy?.textContent?.length).toBeLessThan(180);
    expect(copy?.closest('details')).toBeNull();
  }
  expect(card('OpenFlux').getByText(/Web MAX, Telemost/)).toBeTruthy();
  expect(card('Pingtunnel').getByText(/ICMP/)).toBeTruthy();
});

it('shows actual component stages, errors and completion independently of the request', async () => {
  deferredComponent = 'sudoku';
  await openComponents();
  fireEvent.click(card('Sudoku').getByRole('button', { name: /Установить/ }));
  expect(await card('Sudoku').findByText(/Running installer/)).toBeTruthy();
  expect(card('Sudoku').getByRole('progressbar').getAttribute('aria-valuenow')).toBe('33');
  expect(
    (card('Pingtunnel').getByRole('button', { name: /Установить/ }) as HTMLButtonElement).disabled,
  ).toBe(true);
  componentJobs.sudoku = {
    ...componentJobs.sudoku,
    state: 'failed',
    stage: 'applying',
    error: 'Test installer failure',
    finishedAt: new Date().toISOString(),
  };
  expect(
    await card('Sudoku').findByText('Test installer failure', {}, { timeout: 5000 }),
  ).toBeTruthy();
}, 10000);

it('stores automatic updates only for installed independent components', async () => {
  installedHysteria = true;
  await openComponents();
  expect(card('Sudoku').queryByRole('checkbox', { name: 'Automatic updates' })).toBeNull();
  const checkbox = await card('Hysteria2').findByRole('checkbox', { name: 'Automatic updates' });
  await waitFor(() => expect((checkbox as HTMLInputElement).disabled).toBe(false));
  fireEvent.click(checkbox);
  await waitFor(() =>
    expect(HttpUtil.post).toHaveBeenCalledWith(
      '/panel/api/component-updates/hysteria2/auto?enabled=true',
    ),
  );
  await waitFor(() => expect((checkbox as HTMLInputElement).checked).toBe(true));
  fireEvent.click(checkbox);
  await waitFor(() =>
    expect(HttpUtil.post).toHaveBeenCalledWith(
      '/panel/api/component-updates/hysteria2/auto?enabled=false',
    ),
  );
  await waitFor(() => expect((checkbox as HTMLInputElement).checked).toBe(false));
});

it('renders all twelve cards immediately even if an upstream status request is slow', async () => {
  const originalGet = vi.mocked(HttpUtil.get).getMockImplementation()!;
  let resolveExternal = () => {};
  const externalDelay = new Promise<void>((resolve) => {
    resolveExternal = resolve;
  });
  vi.mocked(HttpUtil.get).mockImplementation(async (path, ...args) => {
    if (String(path).includes('/externalvpn/status')) await externalDelay;
    return originalGet(path, ...args);
  });
  renderInstaller('components');
  try {
    expect(document.querySelectorAll('.system-component-card')).toHaveLength(12);
    expect(card('Pingtunnel').getByText('Checking status…')).toBeTruthy();
    await waitFor(() =>
      expect(
        (card('Sudoku').getByRole('button', { name: /Установить/ }) as HTMLButtonElement).disabled,
      ).toBe(false),
    );
    expect(
      (card('Pingtunnel').getByRole('button', { name: /Установить/ }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);
  } finally {
    resolveExternal();
  }
  await waitFor(() =>
    expect(
      (card('Pingtunnel').getByRole('button', { name: /Установить/ }) as HTMLButtonElement)
        .disabled,
    ).toBe(false),
  );
});

it('keeps other cards usable if one status request rejects', async () => {
  const originalGet = vi.mocked(HttpUtil.get).getMockImplementation()!;
  vi.mocked(HttpUtil.get).mockImplementation(async (path, ...args) => {
    if (String(path).includes('/externalvpn/status')) throw new Error('Upstream timeout');
    return originalGet(path, ...args);
  });
  await openComponents();
  expect(await card('Pingtunnel').findByText('Upstream timeout')).toBeTruthy();
  expect(card('Pingtunnel').getByText('Status unavailable')).toBeTruthy();
  expect(document.querySelectorAll('.system-component-card')).toHaveLength(12);
});

it('shows configuration migration assessment without starting a migration', async () => {
  olcRTC = {
    installed: true,
    managed: true,
    running: true,
    supported: true,
    migrationCheck: {
      available: true,
      configCompatible: false,
      clients: 1234,
      locations: 1234,
      advanced: 0,
      limited: 1,
      inactive: 0,
      invalid: 0,
    },
  };
  await openComponents();
  const component = card('OlcRTC');
  expect(await component.findByText(/1234/)).toBeTruthy();
  expect(component.getByRole('alert').className).toContain('ant-alert-warning');
  expect(HttpUtil.post).not.toHaveBeenCalled();
});

it('shows separate recorded engine and Manager versions without launching an update', async () => {
  olcRTC = {
    installed: true,
    managed: true,
    running: true,
    supported: true,
    updateAvailable: true,
    revisions: {
      engineRevision: 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
      engineRecordedVersion: 'aaaaaaaa',
      engineUpdateAvailable: true,
      managerRevision: 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb',
      managerPatch: 'panel-v5',
      managerUpdateAvailable: false,
    },
  };
  await openComponents();
  const component = card('OlcRTC');
  const engine = await component.findByText('OlcRTC Engine');
  const manager = component.getByText('Manager', { exact: true });
  expect(engine.parentElement?.textContent).toContain('aaaaaaaa');
  expect(engine.parentElement?.textContent).toContain('Updates available');
  expect(manager.parentElement?.textContent).toContain('bbbbbbbb / panel-v5');
  expect(manager.parentElement?.querySelector('.ant-tag-success')).toBeTruthy();
  expect(HttpUtil.post).not.toHaveBeenCalled();
});
