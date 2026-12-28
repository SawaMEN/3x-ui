import { Button, Result, Spin } from 'antd';
import { useTranslation } from 'react-i18next';
import { useAllSettings } from '@/api/queries/useAllSettings';
import SingBoxRoutePage from './singbox/SingBoxRoutePage';
import XrayPage from './xray/XrayPage';

export default function CoreConfigRoutePage() {
  const { t } = useTranslation();
  const { allSetting, fetched, fetchError } = useAllSettings();
  // Wait for selection before fetching a template. The model's initial
  // default can differ from the core actually selected by the operator.
  if (fetched === false) {
    return fetchError ? (
      <Result
        status="error"
        title={t('somethingWentWrong')}
        subTitle={fetchError}
        extra={
          <Button onClick={() => window.location.reload()}>{t('pages.singBox.refresh')}</Button>
        }
      />
    ) : (
      <Spin fullscreen description={t('loading')} />
    );
  }
  return allSetting.coreType === 'xray' ? (
    <XrayPage />
  ) : (
    <SingBoxRoutePage upstream={allSetting.coreType === 'sing-box-upstream'} />
  );
}
