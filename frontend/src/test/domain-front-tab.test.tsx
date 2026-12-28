import { MemoryRouter } from 'react-router';
import { AllSetting } from '@/models/setting';
import { HttpUtil, Msg } from '@/utils';
import SubscriptionDomains from '@/pages/settings/SubscriptionDomains';
import { fireEvent, screen, waitFor } from '@testing-library/react';
import { http, HttpResponse, delay } from 'msw';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { setupHttp } from '@/api/http-init';
import DomainFrontTab from '@/pages/settings/DomainFrontTab';
import AdditionalSettingsTab from '@/pages/settings/AdditionalSettingsTab';
import { defaultDomainConfig, defaultDomain, DomainConfigFormSchema } from '@/schemas/domain-front';
import type { DomainConfigForm } from '@/schemas/domain-front';
import { server } from './msw/server';
import './setup.msw';
import { chooseSelectOption, renderWithProviders } from './test-utils';

function fixture(existing = false) {
  const config: DomainConfigForm = {
    ...defaultDomainConfig,
    enabled: true,
    acceptTerms: true,
    email: 'old@example.com',
    subscriptionDomain: 'sub.example.com',
    domains: [{ ...defaultDomain, name: 'sub.example.com', mode: 'sub_link_only' }],
  };
  const status = () => ({
    config,
    running: true,
    existingCertificates: existing
      ? [
          {
            name: 'panel',
            mode: 'auto',
            state: 'valid',
            autoRenew: true,
            source: 'panel',
            renewal: 'acme.sh',
            certFile: '/root/cert/existing/fullchain.pem',
            keyFile: '/root/cert/existing/privkey.pem',
            issuer: 'Installer issuer',
            expiresAt: Math.floor(Date.now() / 1000) + 40 * 86400,
            daysLeft: 40,
            error: '',
          },
        ]
      : [],
    error: '',
    certificates: config.domains.length
      ? [
          {
            name: config.domains[0].name,
            mode: 'auto',
            state: 'valid',
            autoRenew: true,
            issuer: 'Test issuer',
            expiresAt: Math.floor(Date.now() / 1000) + 45 * 86400,
            daysLeft: 45,
            error: '',
            source: 'panel',
            renewal: 'acme.sh',
            certFile: '/root/cert/sub.example.com/fullchain.pem',
            keyFile: '/root/cert/sub.example.com/privkey.pem',
          },
        ]
      : [],
  });
  let applied: DomainConfigForm | undefined;
  let reads = 0;
  const checked: string[] = [];
  server.use(
    http.get('*/panel/api/domains/certificates/events', () =>
      HttpResponse.json({ success: true, obj: [] }),
    ),
    http.get('*/panel/api/domains/certificates', () =>
      HttpResponse.json({
        success: true,
        obj: {
          items: [...status().certificates, ...status().existingCertificates].map((cert) => ({
            id: cert.name,
            name: cert.name,
            names: [cert.name],
            usedBy: ['Subscription'],
            manager: cert.renewal,
            challenge: 'http-01',
            ports: [80],
            source: cert.source,
            state: cert.state,
            issuer: cert.issuer,
            expiresAt: cert.expiresAt,
            daysLeft: cert.daysLeft,
            autoRenew: cert.autoRenew,
            certFile: cert.certFile,
          })),
          firewallEnabled: true,
          firewallBackend: 'nftables',
        },
      }),
    ),
    http.get('*/panel/api/domains/status', () => {
      reads++;
      return HttpResponse.json({ success: true, obj: status() });
    }),
    http.get('*/panel/api/inbounds/options', () =>
      HttpResponse.json({
        success: true,
        obj: [
          {
            id: 12,
            enable: true,
            remark: 'WebSocket',
            network: 'ws',
            security: 'none',
            port: 15001,
            protocol: 'vless',
            tag: 'ws',
            tlsFlowCapable: false,
            ssMethod: '',
          },
        ],
      }),
    ),
    http.post('*/panel/api/domains/preflight', () =>
      HttpResponse.json({
        success: true,
        obj: { ready: true, checkedAt: 1, checks: [] },
      }),
    ),
    http.post('*/panel/api/domains/apply', async ({ request }) => {
      applied = DomainConfigFormSchema.parse(await request.json());
      return HttpResponse.json({ success: true, obj: { ...status(), config: applied } });
    }),
    http.post('*/panel/api/domains/check', async ({ request }) => {
      const body = (await request.json()) as { name: string };
      checked.push(body.name);
      return HttpResponse.json({
        success: true,
        obj: {
          name: body.name,
          addresses: ['203.0.113.8'],
          checkedAt: 1,
          expiresAt: Math.floor(Date.now() / 1000) + 80 * 86400,
          daysLeft: 80,
          issuer: 'CDN edge issuer',
          error: '',
        },
      });
    }),
  );
  return {
    config,
    checked,
    get applied() {
      return applied;
    },
    get reads() {
      return reads;
    },
  };
}

async function openDomainSection(name: 'Domains' | 'Certificates' | 'SNI and nodes' | 'Settings') {
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Add domain' })).toHaveProperty('disabled', false),
  );
  const openDrawer = document.querySelector('.ant-drawer-open .ant-drawer-close');
  if (openDrawer) {
    if (name === 'Settings' && screen.queryByRole('tab', { name: 'Automatic TLS' })) return;
    fireEvent.click(openDrawer);
    await waitFor(() => expect(document.querySelector('.ant-drawer-open')).toBeNull());
  }
  const nav = document.querySelector('.domain-manager-nav')!;
  const button = Array.from(nav.querySelectorAll('button')).find(
    (b) => b.getAttribute('aria-label') === name,
  );
  if (!button) throw new Error('Missing domain section ' + name);
  fireEvent.click(button);
}
async function tool(name: string) {
  fireEvent.click(screen.getByRole('button', { name: 'Checks and refresh' }));
  fireEvent.click(await screen.findByText(name));
}

async function findDomainEmail() {
  await openDomainSection('Settings');
  fireEvent.click(await screen.findByRole('tab', { name: 'Automatic TLS' }));
  return screen.findByDisplayValue('old@example.com');
}

describe('domain and TLS dashboard', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    localStorage.removeItem('xui-domain-auto-check');
    window.X_UI_BASE_PATH = 'http://localhost';
    setupHttp();
  });
  afterEach(() => {
    delete window.X_UI_BASE_PATH;
    setupHttp();
  });
  it('opens the single TLS setup form from a contextual prompt for CertMagic domains', async () => {
    const f = fixture();
    f.config.email = '';
    f.config.acceptTerms = false;
    f.config.domains[0].tls = 'certmagic';
    renderWithProviders(<DomainFrontTab />);
    fireEvent.click(await screen.findByRole('button', { name: 'Configure TLS' }));
    expect(screen.getAllByRole('textbox', { name: 'ACME email' })).toHaveLength(1);
    expect(screen.getAllByRole('checkbox', { name: /Let.s Encrypt/ })).toHaveLength(1);
    expect(screen.queryByRole('combobox', { name: 'Domain validation method' })).toBeNull();
    expect(f.applied).toBeUndefined();
  });

  it('adds a DNS-only certificate with the appropriate defaults and opens DNS setup', async () => {
    const f = fixture();
    renderWithProviders(<DomainFrontTab />);
    await openDomainSection('Certificates');
    fireEvent.click(screen.getByRole('button', { name: 'Add DNS-01 certificate' }));
    fireEvent.change(screen.getByPlaceholderText('sub.example.com'), {
      target: { value: '*.example.org' },
    });
    await waitFor(() =>
      expect(screen.queryByRole('checkbox', { name: 'Use in subscription links' })).toBeNull(),
    );
    fireEvent.click(screen.getByRole('button', { name: 'Done' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Configure DNS-01' }));
    expect(await screen.findByRole('combobox', { name: 'Domain validation method' })).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Save and apply' }));
    await waitFor(() =>
      expect(f.applied?.domains[1]).toMatchObject({
        name: '*.example.org',
        mode: 'cert_only',
        tls: 'certmagic',
        inboundIds: [],
        panel: false,
      }),
    );
    expect(f.applied?.subscriptionDomain).toBe('sub.example.com');
  });

  it('loads DNS credentials only when DNS settings are opened and preserves unsaved values', async () => {
    const f = fixture();
    f.config.dns01Provider = 'cloudflare';
    f.config.dns01Zone = 'example.com';
    let reads = 0;
    server.use(
      http.get('*/panel/api/domains/dns/credential', () => {
        reads++;
        return HttpResponse.json({ success: true, obj: { configured: true } });
      }),
    );
    renderWithProviders(<DomainFrontTab />);
    await openDomainSection('Settings');
    expect(reads).toBe(0);
    fireEvent.click(screen.getByRole('tab', { name: 'DNS-01' }));
    const zone = await screen.findByRole('textbox', { name: 'DNS zone' });
    fireEvent.change(zone, { target: { value: 'edited.example.com' } });
    await waitFor(() => expect(reads).toBe(1));
    await openDomainSection('Domains');
    await openDomainSection('Settings');
    expect(await screen.findByDisplayValue('edited.example.com')).toBeTruthy();
    expect(f.applied).toBeUndefined();
  });

  it.each(['direct', 'cdn', 'sub_link_only'] as const)(
    'offers optional cover site for the existing %s domain',
    async (mode) => {
      const f = fixture();
      f.config.domains[0].mode = mode;
      renderWithProviders(<DomainFrontTab />);
      fireEvent.click(await screen.findByRole('button', { name: 'Edit' }));
      fireEvent.click(await screen.findByRole('tab', { name: 'Cover site' }));
      expect(await screen.findByRole('combobox', { name: 'Cover site catalog' })).toBeTruthy();
      expect(f.applied).toBeUndefined();
    },
  );

  it.each(['shared_sni', 'cert_only', 'wildcard'] as const)(
    'hides the local cover-site editor for %s',
    async (kind) => {
      const f = fixture();
      f.config.subscriptionDomain = '';
      if (kind === 'wildcard') {
        f.config.domains[0].name = '*.example.com';
        f.config.domains[0].mode = 'direct';
      } else {
        f.config.domains[0].mode = kind;
      }
      renderWithProviders(<DomainFrontTab />);
      fireEvent.click(await screen.findByRole('button', { name: 'Edit' }));
      expect(screen.queryByRole('tab', { name: 'Cover site' })).toBeNull();
    },
  );

  it('offers one edit action per cover site and keeps its draft in the editor', async () => {
    const f = fixture();
    f.config.domains[0].mode = 'sni_only';
    f.config.subscriptionDomain = '';
    renderWithProviders(<DomainFrontTab />);
    fireEvent.click(await screen.findByRole('button', { name: 'Edit' }));
    expect(screen.queryByRole('button', { name: 'Change cover site' })).toBeNull();
    fireEvent.click(await screen.findByRole('tab', { name: 'Cover site' }));
    expect(await screen.findByRole('combobox', { name: 'Website template' })).toBeTruthy();
    expect(f.applied).toBeUndefined();
  });

  it.each(['Certificates', 'SNI and nodes'] as const)(
    'receives a cover-site certificate from another node through %s without changing the domain draft',
    async (section) => {
      const f = fixture();
      let nodeReads = 0;
      let enrollment: unknown;
      let fleet: unknown[] = [];
      server.use(
        http.get('*/panel/api/nodes/list', () => {
          nodeReads++;
          return HttpResponse.json({
            success: true,
            obj: [
              {
                id: 2,
                name: 'Germany',
                enable: true,
                scheme: 'https',
                tlsVerifyMode: 'verify',
                status: 'online',
              },
            ],
          });
        }),
        http.get('*/panel/api/domains/cover-sites', () =>
          HttpResponse.json({
            success: true,
            obj: {
              sites: [{ nodeId: 2, domain: 'web.example.org' }],
              nodes: [{ nodeId: 2, nodeName: 'Germany', state: 'ready' }],
            },
          }),
        ),
        http.get('*/panel/api/domains/certificates/fleet', () =>
          HttpResponse.json({ success: true, obj: fleet }),
        ),
        http.post('*/panel/api/domains/certificates/fleet', async ({ request }) => {
          enrollment = await request.json();
          fleet = [
            {
              sourceNodeId: 2,
              domain: 'web.example.org',
              targets: [{ nodeId: 0, state: 'pending', expiresAt: 0 }],
            },
          ];
          return HttpResponse.json({ success: true, obj: fleet });
        }),
      );
      renderWithProviders(<DomainFrontTab />);
      await openDomainSection(section);
      expect(nodeReads).toBe(0);
      fireEvent.click(screen.getByRole('button', { name: 'Use certificate from another node' }));
      const source = await screen.findByRole('combobox', { name: 'Certificate source site' });
      await waitFor(() => expect(source).toHaveProperty('disabled', false));
      fireEvent.mouseDown(source);
      fireEvent.click(await screen.findByText('web.example.org — Germany'));
      expect(enrollment).toBeUndefined();
      fireEvent.click(screen.getByRole('button', { name: 'Connect and update automatically' }));
      await waitFor(() =>
        expect(enrollment).toEqual({
          sourceNodeId: 2,
          domain: 'web.example.org',
          nodeIds: [0],
        }),
      );
      expect(await screen.findByText(/Automatic delivery connected/)).toBeTruthy();
      expect(f.applied).toBeUndefined();
      expect(nodeReads).toBe(1);
    },
  );

  it('shows certificate lifetime, preserves edited settings on refresh and applies the edited configuration', async () => {
    const f = fixture();
    renderWithProviders(<DomainFrontTab />);
    expect((await screen.findAllByText('sub.example.com')).length).toBeGreaterThan(0);
    await openDomainSection('Certificates');
    expect(await screen.findByText(/45 days/)).toBeTruthy();
    const email = await findDomainEmail();
    fireEvent.change(email, { target: { value: 'edited@example.com' } });
    const initialReads = f.reads;
    await tool('Refresh status');
    await waitFor(() => expect(f.reads).toBeGreaterThan(initialReads));
    expect(screen.getByDisplayValue('edited@example.com')).toBeTruthy();
    fireEvent.click(screen.getByText('Save and apply').closest('button')!);
    await waitFor(() => expect(f.applied?.email).toBe('edited@example.com'));
    await waitFor(() =>
      expect(screen.queryByRole('button', { name: 'Save and apply' })).toBeNull(),
    );
  });

  it('shares existing installer certificates and the managed subscription address across settings', async () => {
    const f = fixture(true);
    f.config.domains[0].mode = 'cdn';
    f.config.acceptTerms = false;
    const update = vi.fn();
    renderWithProviders(
      <MemoryRouter>
        <DomainFrontTab />
        <SubscriptionDomains
          allSetting={
            new AllSetting({ subPublicURL: 'https://old.example.com:9443', subCDNEnable: false })
          }
          updateSetting={update}
        />
      </MemoryRouter>,
    );
    await openDomainSection('Certificates');
    expect(await screen.findByText(/Installer issuer/)).toBeTruthy();
    const issuer = await screen.findByText(/Installer issuer/);
    fireEvent.click(issuer.closest('tr')!.querySelector('.ant-table-row-expand-icon')!);
    expect(await screen.findByText('/root/cert/existing/fullchain.pem')).toBeTruthy();
    const address = (await screen.findByRole('textbox', {
      name: 'Public subscription address',
    })) as HTMLInputElement;
    await waitFor(() => expect(address.value).toBe('https://sub.example.com'));
    expect(address.readOnly).toBe(true);
    fireEvent.click(screen.getByRole('button', { name: 'CDN and reverse proxy' }));
    expect(
      screen.getByRole('switch', { name: 'Subscription through CDN' }).getAttribute('aria-checked'),
    ).toBe('true');
    expect(screen.queryByRole('textbox', { name: 'Caddy reverse proxy configuration' })).toBeNull();
    expect(update).not.toHaveBeenCalled();
  });

  it('follows the gateway HTTPS port unless a NAT mapping is explicitly enabled', async () => {
    const f = fixture();
    renderWithProviders(<DomainFrontTab />);
    await findDomainEmail();
    fireEvent.click(screen.getByRole('tab', { name: 'Network and ports' }));
    const gateway = await screen.findByRole('spinbutton', { name: 'HTTPS gateway port' });
    expect(
      screen.queryByRole('spinbutton', { name: 'External HTTPS port (NAT / proxy)' }),
    ).toBeNull();
    fireEvent.change(gateway, { target: { value: '8443' } });
    fireEvent.click(
      screen.getByRole('checkbox', { name: 'Use a different external port (NAT / proxy)' }),
    );
    const external = screen.getByRole('spinbutton', { name: 'External HTTPS port (NAT / proxy)' });
    expect((external as HTMLInputElement).value).toBe('8443');
    fireEvent.change(external, { target: { value: '9443' } });
    fireEvent.change(gateway, { target: { value: '7443' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save and apply' }));
    await waitFor(() => expect(f.applied).toMatchObject({ httpsPort: 7443, publicPort: 9443 }));
  });

  it.each([
    ['certmagic', 'Let’s Encrypt — issue and renew with CertMagic'],
    ['existing', 'Existing — panel, subscription or installer'],
  ])('allows explicitly selecting %s per domain', async (tlsMode, title) => {
    const f = fixture();
    renderWithProviders(<DomainFrontTab />);
    fireEvent.click(await screen.findByRole('button', { name: 'Edit' }));
    await screen.findByRole('dialog');
    fireEvent.click(screen.getByRole('tab', { name: 'TLS and state' }));
    chooseSelectOption('tls', title);
    fireEvent.click(screen.getByRole('button', { name: 'Done' }));
    await waitFor(() =>
      expect(document.querySelector('.domain-config-list')?.textContent).toContain(
        'sub.example.com',
      ),
    );
    fireEvent.click(screen.getByText('Save and apply').closest('button')!);
    await waitFor(() => expect(f.applied?.domains[0].tls).toBe(tlsMode));
  });

  it('suggests a subscription-only domain, explains it and checks it automatically after apply', async () => {
    const f = fixture();
    f.config.domains = [];
    f.config.subscriptionDomain = '';
    renderWithProviders(<DomainFrontTab />);
    await findDomainEmail();
    await openDomainSection('Domains');
    fireEvent.click(screen.getByRole('button', { name: /Add domain/ }));
    fireEvent.click(await screen.findByRole('button', { name: 'Subscription' }));
    const input = screen.getByPlaceholderText('sub.example.com');
    const help = document.querySelector('label[for="name"] .anticon-question-circle');
    expect(help).toBeTruthy();
    fireEvent.mouseEnter(help!);
    expect(await screen.findByText(/Domain name only, such as/)).toBeTruthy();
    fireEvent.mouseLeave(help!);
    expect(
      (screen.getByRole('checkbox', { name: 'Use in subscription links' }) as HTMLInputElement)
        .checked,
    ).toBe(true);
    fireEvent.change(input, { target: { value: 'new.example.com' } });
    fireEvent.click(screen.getByRole('button', { name: 'Done' }));
    await waitFor(() =>
      expect(document.querySelector('.domain-config-list')?.textContent).toContain(
        'new.example.com',
      ),
    );
    fireEvent.click(screen.getByText('Save and apply').closest('button')!);
    await waitFor(() => expect(f.applied?.subscriptionDomain).toBe('new.example.com'));
    expect(f.applied?.domains[0]).toMatchObject({
      mode: 'sub_link_only',
      tls: 'auto',
      panel: false,
      inboundIds: [],
    });
    await waitFor(() => expect(f.checked).toEqual(['new.example.com']));
  });

  it('audits saved domains in bulk and filters the domain table without modifying configuration', async () => {
    const f = fixture();
    f.config.domains.push({ ...defaultDomain, name: 'cdn.example.org', mode: 'cdn' });
    renderWithProviders(<DomainFrontTab />);
    await findDomainEmail();
    await openDomainSection('Domains');
    await tool('Audit all DNS/TLS');
    await waitFor(() =>
      expect(f.checked).toEqual(expect.arrayContaining(['sub.example.com', 'cdn.example.org'])),
    );
    const search = screen.getByRole('searchbox', { name: 'Search domains' });
    fireEvent.change(search, { target: { value: 'cdn.example.org' } });
    await waitFor(() => {
      const table = document.querySelector('.domain-config-list');
      expect(table?.textContent).toContain('cdn.example.org');
      expect(table?.textContent).not.toContain('sub.example.com');
    });
    expect(f.applied).toBeUndefined();
  });

  it('checks the unsaved draft without applying it', async () => {
    const f = fixture();
    renderWithProviders(<DomainFrontTab />);
    await findDomainEmail();
    await tool('Check readiness');
    expect(await screen.findByText('Configuration is ready to apply')).toBeTruthy();
    expect(f.applied).toBeUndefined();
  });

  it('blocks applying an invalid draft reported by the server preflight', async () => {
    const f = fixture();
    server.use(
      http.post('*/panel/api/domains/preflight', () =>
        HttpResponse.json({
          success: true,
          obj: {
            ready: false,
            checkedAt: 1,
            checks: [
              { code: 'telemt_port_conflict', severity: 'error', message: 'TCP 443 is in use' },
            ],
          },
        }),
      ),
    );
    renderWithProviders(<DomainFrontTab />);
    const email = await findDomainEmail();
    fireEvent.change(email, { target: { value: 'next@example.com' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save and apply' }));
    expect(
      (await screen.findAllByText('Configuration contains blocking errors')).length,
    ).toBeGreaterThan(0);
    expect(f.applied).toBeUndefined();
  });

  it('checks DNS automatically without an extra toggle', async () => {
    const f = fixture();
    renderWithProviders(<DomainFrontTab />);
    const email = await findDomainEmail();
    fireEvent.change(email, { target: { value: 'changed@example.com' } });
    expect(screen.queryByRole('switch', { name: 'Check DNS/TLS after apply' })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Save and apply' }));
    await waitFor(() => expect(f.checked).toEqual(['sub.example.com']));
  });

  it('preserves a domain draft when navigating between additional settings tabs', async () => {
    const f = fixture();
    server.use(
      http.get('*/panel/api/setting/cores', () =>
        HttpResponse.json({
          success: true,
          obj: { cores: [{ type: 'sing-box', installed: true, running: true, selected: true }] },
        }),
      ),
      http.get('*/panel/api/server/status', () =>
        HttpResponse.json({ success: true, obj: { core: { running: 'sing-box' } } }),
      ),
    );
    renderWithProviders(
      <MemoryRouter initialEntries={['/settings#advanced/domains']}>
        <AdditionalSettingsTab
          allSetting={new AllSetting()}
          updateSetting={vi.fn()}
          settingsDirty={false}
          saveSettings={vi.fn().mockResolvedValue(true)}
        />
      </MemoryRouter>,
    );
    fireEvent.change(await findDomainEmail(), {
      target: { value: 'draft@example.com' },
    });
    fireEvent.click(screen.getByRole('tab', { name: /Proxy Core/ }));
    await screen.findByText('Running');
    fireEvent.click(screen.getByRole('tab', { name: /Domains and TLS/ }));
    await openDomainSection('Settings');
    expect(screen.getByDisplayValue('draft@example.com')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Save and apply' }));
    await waitFor(() => expect(f.applied?.email).toBe('draft@example.com'));
  });

  it('searches neighboring websites without enabling redirects or changing settings', async () => {
    fixture();
    // Isolate the result-rendering behavior from HTTP transport details.
    const recommend = vi.spyOn(HttpUtil, 'post').mockResolvedValueOnce(
      new Msg(true, '', {
        checkedAt: 123,
        recommended: 'https://ya.ru/',
        sites: [
          {
            url: 'https://ya.ru/',
            available: true,
            status: 200,
            pathStatus: 200,
            latencyMs: 42,
            sniLatencyMs: 19,
          },
          {
            url: 'https://www.wikipedia.org/',
            available: false,
            status: 0,
            pathStatus: 0,
            latencyMs: 0,
            sniLatencyMs: 0,
            error: 'unreachable',
          },
        ],
      }),
    );
    const update = vi.fn();
    const save = vi.fn().mockResolvedValue(true);
    renderWithProviders(
      <MemoryRouter>
        <DomainFrontTab
          allSetting={new AllSetting({ rootRedirectEnable: false, rootRedirectURL: '' })}
          updateSetting={update}
          saveSettings={save}
        />
      </MemoryRouter>,
    );
    await openDomainSection('Settings');
    fireEvent.click(screen.getByRole('tab', { name: 'Redirect' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Find neighboring websites' }));
    expect(await screen.findByText(/Fastest website: https:\/\/ya.ru\//)).toBeTruthy();
    expect(update).not.toHaveBeenCalled();
    expect(save).not.toHaveBeenCalled();
    const choose = screen.getAllByRole('button', { name: 'Choose' });
    expect((choose[0] as HTMLButtonElement).disabled).toBe(false);
    expect((choose[1] as HTMLButtonElement).disabled).toBe(true);
    fireEvent.click(choose[0]);
    expect(update).toHaveBeenCalledWith({ rootRedirectURL: 'https://ya.ru/' });
    expect(update).not.toHaveBeenCalledWith(expect.objectContaining({ rootRedirectEnable: true }));
    expect(save).not.toHaveBeenCalled();
    expect(recommend).toHaveBeenCalledWith(
      '/panel/api/domains/recommend',
      {},
      expect.objectContaining({ silent: true, timeout: 75_000 }),
    );
  });

  it('does not enable redirect if no destination is reachable', async () => {
    fixture();
    const recommend = vi.spyOn(HttpUtil, 'post').mockResolvedValueOnce(
      new Msg(true, '', {
        checkedAt: 123,
        recommended: '',
        sites: [
          {
            url: 'https://ya.ru/',
            available: false,
            status: 0,
            pathStatus: 0,
            latencyMs: 0,
            sniLatencyMs: 0,
          },
        ],
      }),
    );
    const update = vi.fn();
    renderWithProviders(
      <MemoryRouter>
        <DomainFrontTab
          allSetting={new AllSetting({ rootRedirectEnable: false, rootRedirectURL: '' })}
          updateSetting={update}
        />
      </MemoryRouter>,
    );
    await openDomainSection('Settings');
    fireEvent.click(screen.getByRole('tab', { name: 'Redirect' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Find neighboring websites' }));
    expect(
      (await screen.findAllByText(/No suitable neighboring websites were found/)).length,
    ).toBeGreaterThan(0);
    expect(update).not.toHaveBeenCalled();
    expect(recommend).toHaveBeenCalledWith(
      '/panel/api/domains/recommend',
      {},
      expect.objectContaining({ silent: true, timeout: 75_000 }),
    );
  });

  it('saves root redirect settings from the top of the domain panel', async () => {
    fixture();
    const save = vi.fn().mockResolvedValue(true);
    const update = vi.fn();
    renderWithProviders(
      <MemoryRouter>
        <DomainFrontTab
          allSetting={
            new AllSetting({ rootRedirectEnable: true, rootRedirectURL: 'https://example.com/' })
          }
          updateSetting={update}
          settingsDirty
          saveSettings={save}
        />
      </MemoryRouter>,
    );
    await findDomainEmail();
    fireEvent.click(screen.getByRole('tab', { name: 'Redirect' }));
    const destination = await screen.findByDisplayValue('https://example.com/');
    expect(destination.closest('.domain-redirect-settings')).toBeTruthy();
    fireEvent.change(destination, { target: { value: 'https://new.example.com/' } });
    expect(update).toHaveBeenCalledWith({ rootRedirectURL: 'https://new.example.com/' });
    fireEvent.click(screen.getByRole('button', { name: 'Save and apply' }));
    await waitFor(() => expect(save).toHaveBeenCalledOnce());
  });

  it('does not apply domain changes if saving manual settings fails', async () => {
    const f = fixture();
    const save = vi.fn().mockResolvedValue(false);
    renderWithProviders(<DomainFrontTab settingsDirty saveSettings={save} />);
    fireEvent.change(await findDomainEmail(), {
      target: { value: 'changed@example.com' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Save and apply' }));
    await waitFor(() => expect(save).toHaveBeenCalledOnce());
    expect(f.applied).toBeUndefined();
  });

  it('clears panel and VPN bindings when a domain becomes subscription-only', async () => {
    const f = fixture();
    f.config.domains[0] = {
      ...defaultDomain,
      name: 'sub.example.com',
      mode: 'direct',
      panel: true,
      inboundIds: [12],
    };
    renderWithProviders(<DomainFrontTab />);
    fireEvent.click(await screen.findByRole('button', { name: 'Edit' }));
    await screen.findByRole('dialog');
    chooseSelectOption('mode', 'Subscription only');
    await waitFor(() =>
      expect(screen.queryByRole('checkbox', { name: 'Allow admin panel access' })).toBeNull(),
    );
    fireEvent.click(screen.getByRole('button', { name: 'Done' }));
    await waitFor(() =>
      expect(document.querySelector('.domain-config-list')?.textContent).toContain('Subscription'),
    );
    fireEvent.click(screen.getByText('Save and apply').closest('button')!);
    await waitFor(() =>
      expect(f.applied?.domains[0]).toMatchObject({
        mode: 'sub_link_only',
        panel: false,
        inboundIds: [],
        origin: '',
        tls: 'auto',
      }),
    );
  });

  it('does not offer panel access through public gateway domains', async () => {
    const f = fixture();
    f.config.domains[0] = {
      ...defaultDomain,
      name: 'sub.example.com',
      mode: 'direct',
      panel: true, // legacy API payload
    };
    renderWithProviders(<DomainFrontTab />);
    fireEvent.click(await screen.findByRole('button', { name: 'Edit' }));
    await screen.findByRole('dialog');
    expect(screen.queryByRole('checkbox', { name: 'Allow admin panel access' })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Done' }));
    fireEvent.change(await findDomainEmail(), {
      target: { value: 'private@example.com' },
    });
    fireEvent.click(screen.getByText('Save and apply').closest('button')!);
    await waitFor(() => expect(f.applied?.email).toBe('private@example.com'));
    expect(f.applied?.domains[0].panel).not.toBe(true);
  });

  it('shows external CDN TLS separately from the local origin certificate', async () => {
    fixture();
    renderWithProviders(<DomainFrontTab />);
    fireEvent.click(await screen.findByRole('button', { name: 'More actions' }));
    fireEvent.click(await screen.findByText('Check DNS/TLS'));
    expect(await screen.findByText(/Public TLS certificate: CDN edge issuer/)).toBeTruthy();
    expect(screen.getByText('DNS addresses: 203.0.113.8')).toBeTruthy();
    await openDomainSection('Certificates');
    expect(await screen.findByText('Test issuer')).toBeTruthy();
  });
  it('keeps one apply action and retains the draft when moving between sections and settings', async () => {
    const f = fixture();
    renderWithProviders(<DomainFrontTab />);
    const email = await findDomainEmail();
    fireEvent.change(email, { target: { value: 'retained@example.com' } });
    expect(screen.getAllByRole('button', { name: 'Save and apply' })).toHaveLength(1);
    await openDomainSection('Certificates');
    expect(screen.getAllByRole('button', { name: 'Save and apply' })).toHaveLength(1);
    await openDomainSection('Settings');
    expect(await screen.findByDisplayValue('retained@example.com')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Save and apply' }));
    await waitFor(() => expect(f.applied?.email).toBe('retained@example.com'));
    expect(screen.queryByRole('button', { name: 'Save and apply' })).toBeNull();
  });

  it('clears an incompatible filter when following the subscription map tile', async () => {
    fixture();
    renderWithProviders(<DomainFrontTab />);
    await openDomainSection('Domains');
    const filter = screen.getByRole('combobox', { name: 'Filter by domain mode or health' });
    fireEvent.mouseDown(filter);
    fireEvent.click(
      await screen.findByText('Direct', { selector: '.ant-select-item-option-content' }),
    );
    expect(document.querySelector('.domain-config-list')?.textContent).not.toContain(
      'sub.example.com',
    );
    fireEvent.click(screen.getByRole('button', { name: /Subscription.*sub\.example\.com/ }));
    expect(document.querySelector('.domain-config-list')?.textContent).toContain('sub.example.com');
  });

  it('opens the tab containing invalid fields instead of leaving errors hidden', async () => {
    fixture();
    renderWithProviders(<DomainFrontTab />);
    await openDomainSection('Domains');
    fireEvent.click(screen.getByRole('button', { name: 'Add domain' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Direct / proxy' }));
    fireEvent.change(screen.getByPlaceholderText('sub.example.com'), {
      target: { value: 'new.example.com' },
    });
    fireEvent.click(screen.getByRole('tab', { name: 'TLS and state' }));
    chooseSelectOption('tls', 'Own certificate — manual');
    await screen.findByPlaceholderText('/etc/ssl/fullchain.pem');
    fireEvent.click(screen.getByRole('tab', { name: 'Domain and destination' }));
    fireEvent.click(screen.getByRole('button', { name: 'Done' }));
    await waitFor(() =>
      expect(screen.getByRole('tab', { name: 'TLS and state' }).getAttribute('aria-selected')).toBe(
        'true',
      ),
    );
    expect(screen.getByPlaceholderText('/etc/ssl/fullchain.pem')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Save and apply' })).toBeNull();
  });
  it('keeps configured SNI domains visible while their certificate is pending', async () => {
    const f = fixture();
    f.config.domains[0].mode = 'shared_sni';
    renderWithProviders(<DomainFrontTab />);
    await openDomainSection('SNI and nodes');
    const panel = screen.getByTestId('domain-panel-sni');
    expect(panel.textContent).toContain('sub.example.com');
    expect(panel.textContent).toContain('Awaiting certificate');
    fireEvent.click(
      Array.from(panel.querySelectorAll('button')).find((button) => button.textContent === 'Edit')!,
    );
    expect(await screen.findByRole('dialog')).toBeTruthy();
  });
  it.each(['shared_sni', 'cert_only'] as const)(
    'restores automatic TLS when changing %s to a local domain',
    async (mode) => {
      const f = fixture();
      f.config.domains[0].mode = mode;
      f.config.domains[0].tls = mode === 'cert_only' ? 'certmagic' : 'auto';
      renderWithProviders(<DomainFrontTab />);
      fireEvent.click(await screen.findByRole('button', { name: 'Edit' }));
      fireEvent.click(await screen.findByRole('tab', { name: 'Domain and destination' }));
      chooseSelectOption('mode', 'Direct');
      fireEvent.click(screen.getByRole('tab', { name: 'TLS and state' }));
      await waitFor(() =>
        expect(document.querySelector('#tls')?.closest('.ant-select')?.textContent).toContain(
          'Automatic',
        ),
      );
      fireEvent.click(screen.getByRole('button', { name: 'Done' }));
      fireEvent.click(await screen.findByRole('button', { name: 'Save and apply' }));
      await waitFor(() =>
        expect(f.applied?.domains[0]).toMatchObject({ mode: 'direct', tls: 'auto' }),
      );
    },
  );

  it('audits public hosts without probing DNS-only certificate domains', async () => {
    const f = fixture();
    f.config.domains.push({
      ...defaultDomain,
      name: 'cert.example.com',
      mode: 'cert_only',
      tls: 'certmagic',
    });
    renderWithProviders(<DomainFrontTab />);
    await openDomainSection('Domains');
    await tool('Audit all DNS/TLS');
    await screen.findByText('DNS/TLS audit finished successfully');
    expect(f.checked).toEqual(['sub.example.com']);
  });

  it('shows the public mapped HTTPS port in domain routes', async () => {
    const f = fixture();
    f.config.httpsPort = 8443;
    f.config.publicPort = 443;
    renderWithProviders(<DomainFrontTab />);
    await openDomainSection('Domains');
    expect(document.querySelector('.domain-host-server')?.textContent).toContain(
      'Gateway · HTTPS · 443',
    );
    expect(document.querySelector('.domain-host-server')?.textContent).not.toContain('8443');
  });

  it('does not present a main-node certificate as a remote certificate', async () => {
    const f = fixture();
    f.config.domains[0].mode = 'shared_sni';
    renderWithProviders(<DomainFrontTab />);
    await openDomainSection('Domains');
    expect(document.querySelector('.domain-host-certificate')?.textContent).not.toContain('45 d');
  });

  it('starts at the first results page after searching a larger domain list', async () => {
    const f = fixture();
    f.config.domains = Array.from({ length: 20 }, (_, i) => ({
      ...defaultDomain,
      name: (i < 12 ? 'match' : 'other') + String(i).padStart(2, '0') + '.example.com',
    }));
    renderWithProviders(<DomainFrontTab />);
    await openDomainSection('Domains');
    fireEvent.click(screen.getByRole('button', { name: 'Page 3' }));
    expect(document.querySelector('.domain-config-list')?.textContent).toContain(
      'other16.example.com',
    );
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search domains' }), {
      target: { value: 'match' },
    });
    expect(document.querySelector('.domain-config-list')?.textContent).toContain(
      'match00.example.com',
    );
  });

  it('does not create a subscription draft before server settings finish loading', async () => {
    const f = fixture();
    server.use(
      http.get('*/panel/api/domains/status', async () => {
        await delay(150);
        return HttpResponse.json({
          success: true,
          obj: {
            config: f.config,
            running: true,
            error: '',
            certificates: [],
            existingCertificates: [],
          },
        });
      }),
    );
    renderWithProviders(<DomainFrontTab />);
    const tile = screen.getByRole('button', { name: /Subscription.*Not assigned/ });
    expect(tile).toHaveProperty('disabled', true);
    fireEvent.click(tile);
    expect(screen.queryByRole('dialog')).toBeNull();
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Add domain' })).toHaveProperty('disabled', false),
    );
    expect(screen.getByRole('button', { name: /Subscription.*sub\.example\.com/ })).toHaveProperty(
      'disabled',
      false,
    );
    expect(f.applied).toBeUndefined();
  });
  it.each(['sub.example.com', 'SUB.EXAMPLE.COM.'])(
    'shows panel and primary subscription roles together for %s',
    async (webDomain) => {
      const f = fixture();
      renderWithProviders(
        <DomainFrontTab
          allSetting={
            new AllSetting({
              webDomain,
              webPort: 2053,
              webCertFile: '/panel.crt',
              webKeyFile: '/panel.key',
            })
          }
        />,
      );
      await openDomainSection('Domains');
      const row = document.querySelector('.domain-host-row')!;
      expect(row.querySelector('.domain-host-identity')?.textContent).toContain('Admin panel');
      expect(row.querySelector('.domain-host-identity')?.textContent).toContain(
        'Primary subscription domain',
      );
      expect(row.querySelector('.domain-host-target')?.textContent).not.toContain(
        'Subscription only',
      );
      const panelEndpoint = row.querySelector('.domain-panel-endpoint')!;
      const gatewayEndpoint = row.querySelector('.domain-gateway-endpoint')!;
      expect(panelEndpoint.textContent).toBe('Admin panel · HTTPS · 2053');
      expect(gatewayEndpoint.textContent).toBe('Gateway · HTTPS · 443');
      expect(
        Array.from(row.querySelector('.domain-host-server')!.children).indexOf(panelEndpoint),
      ).toBeLessThan(
        Array.from(row.querySelector('.domain-host-server')!.children).indexOf(gatewayEndpoint),
      );
      expect(row.querySelector('.domain-host-server')?.textContent).toContain(
        'Admin panel · HTTPS · 2053',
      );
      fireEvent.click(screen.getByRole('button', { name: 'Edit' }));
      await screen.findByRole('dialog');
      expect(screen.getByRole('combobox', { name: 'Gateway role' })).toBeTruthy();
      fireEvent.click(screen.getByRole('button', { name: 'Done' }));
      expect(f.config.domains[0].mode).toBe('sub_link_only');
      expect(f.applied).toBeUndefined();
    },
  );

  it.each(['panel.example.com', ''])(
    'does not infer panel access just because a domain is the only subscription host (%s)',
    async (webDomain) => {
      fixture();
      renderWithProviders(
        <DomainFrontTab allSetting={new AllSetting({ webDomain, webPort: 2053 })} />,
      );
      await openDomainSection('Domains');
      const row = document.querySelector('.domain-host-row')!;
      expect(row.querySelector('.domain-host-identity')?.textContent).not.toContain('Admin panel');
      expect(row.querySelector('.domain-host-identity')?.textContent).toContain(
        'Primary subscription domain',
      );
      expect(row.querySelector('.domain-host-server')?.textContent).not.toContain('2053');
    },
  );
});
