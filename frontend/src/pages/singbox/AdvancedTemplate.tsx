import { Alert, Button, Radio, Space } from 'antd';
import { useTranslation } from 'react-i18next';
import JsonEditor from '@/components/form/JsonEditor';
import { parseScope, scopeText, type JsonDraft, type Scope } from './template-editor';
import type { ConfigObject } from './simple-settings';

export default function AdvancedTemplate({
  config,
  onChange,
  draft,
  onDraft,
}: {
  config: ConfigObject;
  onChange: (config: ConfigObject) => void;
  draft: JsonDraft | null;
  onDraft: (value: JsonDraft | null) => void;
}) {
  const { t } = useTranslation();
  const scope = draft?.scope ?? 'all';
  const selectScope = (next: Scope) => onDraft({ scope: next, text: scopeText(config, next) });
  return (
    <div className="core-template">
      <div className="singbox-section-title">Дополнительные настройки</div>
      <p className="singbox-description" title={t('pages.singBox.managedTitle')}>
        {t('pages.singBox.managedDesc')}
      </p>
      <Space wrap className="core-template-actions">
        <Radio.Group
          value={scope}
          buttonStyle="solid"
          optionType="button"
          disabled={!!draft?.error}
          options={[
            { value: 'all', label: 'Весь шаблон' },
            { value: 'outbounds', label: t('pages.xray.Outbounds') },
            { value: 'endpoints', label: 'Туннели' },
            { value: 'rules', label: t('pages.xray.Routings') },
            { value: 'rule_set', label: 'Наборы правил' },
            { value: 'dns', label: 'DNS' },
          ]}
          onChange={(e) => selectScope(e.target.value)}
        />
        <Button disabled={!!draft?.error} onClick={() => selectScope(scope)}>
          Форматировать
        </Button>
      </Space>
      {draft?.error && (
        <Alert
          type="error"
          showIcon
          title="Исправьте JSON перед сохранением"
          description={draft.error}
          action={<Button onClick={() => selectScope(scope)}>Вернуть корректный текст</Button>}
        />
      )}
      <JsonEditor
        key={scope}
        value={draft?.text ?? scopeText(config, scope)}
        minHeight="420px"
        maxHeight="720px"
        onChange={(text) => {
          try {
            onChange(parseScope(config, scope, text));
            onDraft({ scope, text });
          } catch (error) {
            onDraft({ scope, text, error: error instanceof Error ? error.message : String(error) });
          }
        }}
      />
    </div>
  );
}
