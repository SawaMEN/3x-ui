import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Alert, Button, Input, Select, Space, Typography, Upload } from 'antd';

const defaults = {
  name: 'Моё радио',
  description: 'Музыка и любимые хиты',
  stream: '',
  format: 'auto',
  theme: 'dark',
  background: '#101827',
  foreground: '#f1f5f9',
  accent: '#38bdf8',
  card: '#182437',
  metaTitle: '',
  metaDesc: '',
  keywords: '',
};
type RadioSite = typeof defaults;
export const defaultRadioSite = JSON.stringify(defaults);
const themes = {
  dark: ['#101827', '#f1f5f9', '#38bdf8', '#182437'],
  light: ['#f1f5f9', '#172033', '#0369a1', '#ffffff'],
  forest: ['#142b23', '#e7f5eb', '#78dba1', '#1e382e'],
  ocean: ['#103047', '#e0f2fe', '#67e8f9', '#163d55'],
  sunset: ['#402339', '#fff1e6', '#fbbf77', '#503047'],
} as const;

function read(raw: string): RadioSite | null {
  try {
    const data: unknown = JSON.parse(raw);
    if (!data || typeof data !== 'object' || Array.isArray(data)) return null;
    const record = data as Record<string, unknown>;
    if (Object.keys(record).some((key) => !Object.hasOwn(defaults, key))) return null;
    if (Object.keys(record).some((key) => typeof record[key] !== 'string')) return null;
    return {
      ...defaults,
      ...record,
      name: typeof record.name === 'string' ? record.name : '',
      format: typeof record.format === 'string' ? record.format : '',
      theme: typeof record.theme === 'string' ? record.theme : '',
      card:
        typeof record.card === 'string'
          ? record.card
          : typeof record.background === 'string'
            ? record.background
            : defaults.card,
    } as RadioSite;
  } catch {
    return null;
  }
}
export function radioSiteError(raw: string, ru = true): string | null {
  const site = read(raw);
  if (!site) return ru ? 'Некорректные настройки радио' : 'Invalid radio settings';
  const limits = {
    name: 80,
    description: 300,
    metaTitle: 100,
    metaDesc: 300,
    keywords: 200,
  } as const;
  if (
    !site.name.trim() ||
    Object.entries(limits).some(([key, limit]) => {
      const value = site[key as keyof typeof limits];
      return Array.from(value).length > limit || value.includes('\0');
    })
  )
    return ru ? 'Проверьте название и длину текстов' : 'Check the name and text lengths';
  try {
    const url = new URL(site.stream.trim());
    if (
      url.protocol !== 'https:' ||
      !url.hostname ||
      url.username ||
      url.password ||
      url.hash ||
      site.stream.trim().length > 2048 ||
      /[\s\\]/.test(site.stream.trim()) ||
      !site.stream.trim().startsWith('https://') ||
      site.stream.trim().includes('#')
    )
      throw new Error();
  } catch {
    return ru
      ? 'Укажите прямой HTTPS-адрес аудиопотока без пароля и фрагмента'
      : 'Enter a direct HTTPS audio URL without credentials or fragment';
  }
  if (!['auto', 'mp3', 'aac', 'ogg', 'hls'].includes(site.format))
    return ru ? 'Неизвестный формат' : 'Unknown format';
  if (
    !Object.hasOwn(themes, site.theme) &&
    (site.theme !== 'custom' ||
      ![site.background, site.foreground, site.accent, site.card].every((v) =>
        /^#[0-9a-f]{6}$/i.test(v),
      ))
  ) {
    return ru ? 'Проверьте тему и цвета' : 'Check theme and colors';
  }
  return null;
}

// Import the panel's own format or migrate the original radio-stub-site JSON.
export function importRadioSite(raw: string): string | null {
  if (new TextEncoder().encode(raw).length > 16384) return null;
  try {
    const data: unknown = JSON.parse(raw);
    if (!data || typeof data !== 'object' || Array.isArray(data)) return null;
    const record = data as Record<string, unknown>;
    if (Object.hasOwn(record, 'stationName') && Object.hasOwn(record, 'streamUrl')) {
      const colors =
        record.colors && typeof record.colors === 'object'
          ? (record.colors as Record<string, unknown>)
          : {};
      const migrated = JSON.stringify({
        ...defaults,
        name: record.stationName,
        description: record.stationDesc ?? '',
        stream: record.streamUrl,
        format: record.streamType ?? 'auto',
        theme: record.theme ?? 'light',
        background: colors.bg ?? defaults.background,
        foreground: colors.text ?? defaults.foreground,
        accent: colors.primary ?? defaults.accent,
        card: colors.card ?? defaults.card,
        metaTitle: record.metaTitle ?? '',
        metaDesc: record.metaDesc ?? '',
        keywords: record.metaKeywords ?? '',
      });
      return radioSiteError(migrated) ? null : migrated;
    }
    const normalized = read(raw);
    if (!normalized || radioSiteError(raw)) return null;
    return JSON.stringify(normalized);
  } catch {
    return null;
  }
}

export default function RadioSiteFields({
  value = defaultRadioSite,
  onChange = () => {},
  disabled,
}: {
  value?: string;
  onChange?: (value: string) => void;
  disabled?: boolean;
}) {
  const { i18n } = useTranslation();
  const [importError, setImportError] = useState(false);
  const ru = i18n.language.startsWith('ru');
  const t = (a: string, b: string) => (ru ? a : b);
  const site = read(value) ?? defaults;
  const set = (key: keyof RadioSite, val: string) =>
    onChange(JSON.stringify({ ...site, [key]: val }));
  const error = radioSiteError(value, ru);
  const palette = Object.hasOwn(themes, site.theme)
    ? themes[site.theme as keyof typeof themes]
    : [site.background, site.foreground, site.accent, site.card];
  const textField = (key: keyof RadioSite, label: string, maxLength: number) => (
    <label style={{ display: 'block' }}>
      <Typography.Text>{label}</Typography.Text>
      <Input
        value={site[key]}
        maxLength={maxLength}
        disabled={disabled}
        onChange={(e) => set(key, e.target.value)}
      />
    </label>
  );
  return (
    <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
      <Typography.Text type="secondary">
        {t(
          'Настройте станцию здесь. Плеер подключается к указанному потоку напрямую; отдельный сервер радио не устанавливается.',
          'Configure the station here. The player connects directly to the stream; no separate radio server is installed.',
        )}
      </Typography.Text>
      {textField('name', t('Название станции', 'Station name'), 80)}
      {textField('description', t('Описание', 'Description'), 300)}
      <label style={{ display: 'block' }}>
        <Typography.Text>{t('HTTPS-ссылка на эфир', 'HTTPS stream URL')}</Typography.Text>
        <Input
          value={site.stream}
          onChange={(e) => set('stream', e.target.value)}
          disabled={disabled}
          placeholder="https://radio.example.org/live.mp3"
          maxLength={2048}
        />
      </label>
      <div>
        <Typography.Text>{t('Формат потока', 'Stream format')}</Typography.Text>
        <Select
          style={{ width: '100%' }}
          disabled={disabled}
          value={site.format}
          onChange={(v) => set('format', v)}
          options={[
            { value: 'auto', label: t('Автоматически', 'Automatic') },
            ...['mp3', 'aac', 'ogg', 'hls'].map((v) => ({ value: v, label: v.toUpperCase() })),
          ]}
        />
        {site.format === 'hls' && (
          <Typography.Text type="secondary">
            {t(
              'HLS работает только в браузерах с нативной поддержкой.',
              'HLS requires native browser support.',
            )}
          </Typography.Text>
        )}
      </div>
      <div>
        <Typography.Text>{t('Оформление', 'Appearance')}</Typography.Text>
        <Select
          style={{ width: '100%' }}
          disabled={disabled}
          value={site.theme}
          onChange={(v) => set('theme', v)}
          options={[
            { value: 'dark', label: t('Тёмная', 'Dark') },
            { value: 'light', label: t('Светлая', 'Light') },
            { value: 'forest', label: t('Лес', 'Forest') },
            { value: 'ocean', label: t('Океан', 'Ocean') },
            { value: 'sunset', label: t('Закат', 'Sunset') },
            { value: 'custom', label: t('Свои цвета', 'Custom colors') },
          ]}
        />
      </div>
      {site.theme === 'custom' && (
        <Space wrap>
          {(['background', 'foreground', 'accent', 'card'] as const).map((key, index) => (
            <label key={key}>
              {ru
                ? ['Фон', 'Текст', 'Акцент', 'Карточка'][index]
                : ['Background', 'Text', 'Accent', 'Card'][index]}{' '}
              <input
                type="color"
                disabled={disabled}
                value={site[key]}
                onChange={(e) => set(key, e.target.value)}
              />
            </label>
          ))}
        </Space>
      )}
      <div
        style={{
          background: palette[0],
          color: palette[1],
          padding: 24,
          borderRadius: 16,
          textAlign: 'center',
          overflowWrap: 'anywhere',
        }}
      >
        <div style={{ background: palette[3], borderRadius: 16, padding: 18 }}>
          <div style={{ color: palette[2], fontSize: 24 }}>♫</div>
          <strong style={{ fontSize: 22 }}>{site.name}</strong>
          <div>{site.description}</div>
          <Typography.Text style={{ color: palette[1] }}>
            {t('Предпросмотр оформления', 'Appearance preview')}
          </Typography.Text>
        </div>
      </div>
      <details>
        <summary>{t('Дополнительные настройки SEO', 'Optional SEO settings')}</summary>
        <Space orientation="vertical" style={{ width: '100%', marginTop: 8 }}>
          {textField('metaTitle', t('Заголовок страницы', 'Page title'), 100)}
          {textField('metaDesc', t('Мета-описание', 'Meta description'), 300)}
          {textField('keywords', t('Ключевые слова', 'Keywords'), 200)}
        </Space>
      </details>
      {error && <Alert type="warning" showIcon title={error} />}
      <Typography.Text type="secondary">
        {t(
          'Адрес потока будет публичным. Используйте поток, который разрешено транслировать; не добавляйте секретные ключи.',
          'The stream URL is public. Use an authorized stream and never include private keys.',
        )}
      </Typography.Text>
      <Space wrap>
        <Upload
          accept=".json,application/json"
          showUploadList={false}
          disabled={disabled}
          beforeUpload={async (file) => {
            setImportError(false);
            try {
              const imported = file.size <= 16384 ? importRadioSite(await file.text()) : null;
              if (imported) onChange(imported);
              else setImportError(true);
            } catch {
              setImportError(true);
            }
            return Upload.LIST_IGNORE;
          }}
        >
          <Button disabled={disabled}>{t('Импорт JSON', 'Import JSON')}</Button>
        </Upload>
        <Button
          disabled={disabled || Boolean(error)}
          onClick={() => {
            const url = URL.createObjectURL(
              new Blob([JSON.stringify(site, null, 2)], { type: 'application/json' }),
            );
            const link = document.createElement('a');
            link.href = url;
            link.download = 'radio-settings.json';
            link.click();
            setTimeout(() => URL.revokeObjectURL(url), 1000);
          }}
        >
          {t('Экспорт JSON', 'Export JSON')}
        </Button>
        <Button
          disabled={disabled}
          onClick={() => {
            setImportError(false);
            onChange(defaultRadioSite);
          }}
        >
          {t('Сбросить настройки', 'Reset settings')}
        </Button>
      </Space>
      {importError && (
        <Alert
          type="warning"
          showIcon
          title={t('Не удалось импортировать настройки радио', 'Unable to import radio settings')}
        />
      )}
    </Space>
  );
}
