import { useState } from 'react';
import { Alert, Button, Checkbox, Input, Modal, Select, Switch, Tag, Typography } from 'antd';
import { CloudOutlined, SettingOutlined } from '@ant-design/icons';

import { GeoTokenInput } from '@/components/geodata';
import type { ConfigObject } from './simple-settings';
import {
  geminiDomains,
  pauseWarpSites,
  putWarpSites,
  readWarpSites,
  type WarpSitesForm,
} from './warp-sites';

type Props = {
  config: ConfigObject;
  onChange: (config: ConfigObject) => void;
  reserved: string[];
};

export default function WarpSites({ config, onChange, reserved }: Props) {
  const { form, tags, active, configured, missing, hasSniff } = readWarpSites(config);
  const [draft, setDraft] = useState<WarpSitesForm | null>(null);
  const [error, setError] = useState('');
  function edit() {
    setError('');
    setDraft(form);
  }
  function apply(value: WarpSitesForm) {
    try {
      onChange(putWarpSites(config, value, reserved));
      setDraft(null);
      setError('');
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Не удалось создать маршрут.');
      setDraft(value);
    }
  }
  const sources = [
    form.gemini && 'Gemini и AI Studio',
    form.domains && `Домены · ${form.domains.split('\n').length}`,
    form.geo && 'GeoSite',
  ].filter(Boolean);
  return (
    <section className="warp-sites" aria-label="Cloudflare WARP">
      <div className="warp-sites-icon">
        <CloudOutlined aria-hidden />
      </div>
      <div className="warp-sites-body">
        <div className="warp-sites-title">
          Cloudflare WARP
          {active && !missing && <Tag color="green">Маршрут включён</Tag>}
        </div>
        <div className="warp-sites-route">
          <span>{sources.join(' + ')}</span>
          <span aria-hidden>→</span>
          <span>{form.tag || 'WARP · MASQUE'}</span>
        </div>
        <div className="singbox-section-description">
          {missing
            ? 'Подключение удалено. Выберите другое или создайте новое.'
            : !configured
              ? 'Включите маршрут для Gemini или выберите свои сайты и категории GeoSite.'
              : active
                ? 'После сохранения выбранные сайты пойдут через WARP. Остальные правила сохранятся.'
                : 'Маршрут на паузе. Параметры сайтов и подключение сохранены.'}
        </div>
      </div>
      <div className="warp-sites-actions">
        <Button onClick={edit} icon={<SettingOutlined aria-hidden />}>
          Настроить
        </Button>
        <Switch
          aria-label="Направлять выбранные сайты через WARP"
          checked={active && !missing}
          onChange={(on) => {
            if (!on) onChange(pauseWarpSites(config));
            else if (missing || (!configured && tags.length > 1)) edit();
            else apply(form);
          }}
        />
      </div>
      {draft && (
        <Modal
          open
          title="Сайты через Cloudflare WARP"
          onCancel={() => setDraft(null)}
          onOk={() => apply(draft)}
          okText="Применить маршрут"
          cancelText="Отмена"
        >
          <div className="warp-sites-editor">
            <Checkbox
              checked={draft.gemini}
              onChange={(e) => setDraft({ ...draft, gemini: e.target.checked })}
            >
              Gemini и Google AI Studio
            </Checkbox>
            {draft.gemini && (
              <details>
                <summary>Домены готового правила</summary>
                {geminiDomains.map((domain) => (
                  <div key={domain}>{domain}</div>
                ))}
              </details>
            )}
            <div>
              <label htmlFor="warp-sites-domains">Свои домены и поддомены</label>
              <Input.TextArea
                id="warp-sites-domains"
                autoSize={{ minRows: 2, maxRows: 5 }}
                value={draft.domains}
                placeholder="example.org, api.example.net"
                onChange={(e) => setDraft({ ...draft, domains: e.target.value })}
              />
            </div>
            <div>
              <label htmlFor="warp-sites-geo">GeoSite / geofile</label>
              <GeoTokenInput
                kind="domain"
                id="warp-sites-geo"
                value={draft.geo}
                placeholder="geosite:youtube, ext:sites.dat:work"
                onChange={(geo) => setDraft({ ...draft, geo })}
              />
              <Typography.Text type="secondary">
                Выберите категории из базы справа. Любое совпадение направит запрос через WARP.
              </Typography.Text>
              {/(?:^|,\s*)geosite:google(?:,|$)/i.test(draft.geo) && (
                <Alert
                  showIcon
                  type="warning"
                  title="Категория Google охватывает и другие сервисы Google."
                />
              )}
            </div>
            {tags.length ? (
              <div>
                <label htmlFor="warp-sites-target">Подключение WARP</label>
                <Select
                  id="warp-sites-target"
                  style={{ width: '100%' }}
                  value={draft.tag}
                  options={tags.map((tag) => ({ label: tag, value: tag }))}
                  onChange={(tag) => setDraft({ ...draft, tag })}
                />
              </div>
            ) : (
              <Typography.Text type="secondary">
                Панель создаст подключение MASQUE. При запуске ядро автоматически зарегистрирует
                WARP.
              </Typography.Text>
            )}
            {(!hasSniff || form.sniff) && (
              <Checkbox
                checked={draft.sniff}
                onChange={(e) => setDraft({ ...draft, sniff: e.target.checked })}
              >
                Определять домен для соединений на портах 80 и 443
              </Checkbox>
            )}
            {error && <Alert showIcon type="error" title={error} />}
          </div>
        </Modal>
      )}
    </section>
  );
}
