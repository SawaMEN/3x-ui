import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useQuery } from '@tanstack/react-query';
import { Button, Space, message } from 'antd';
import { VideoCameraOutlined } from '@ant-design/icons';

import { HttpUtil } from '@/utils';

const endpoint = '/panel/api/server/vk-turn-proxy/vk-auth';

async function loadRedirectUri() {
  const result = await HttpUtil.get<{ redirectUri: string }>(`${endpoint}/config`, undefined, {
    silent: true,
  });
  return result.success ? result.obj?.redirectUri : undefined;
}

export function useVkCallsEnabled() {
  const { data: redirectUri } = useQuery({
    queryKey: ['vk-calls-redirect-uri'],
    queryFn: async () => (await loadRedirectUri()) ?? '',
  });
  return (
    !!redirectUri &&
    redirectUri.startsWith(`${window.location.origin}/`) &&
    typeof BroadcastChannel !== 'undefined'
  );
}

export default function VkCallAuthorization({ onInvite }: { onInvite: (invite: string) => void }) {
  const { t } = useTranslation();
  const [messageApi, holder] = message.useMessage();
  const [busy, setBusy] = useState(false);
  const cancel = useRef<(() => void) | null>(null);
  useEffect(() => () => cancel.current?.(), []);

  async function start() {
    if (cancel.current) return;
    const popup = window.open('about:blank', '_blank');
    if (!popup) {
      messageApi.warning(t('pages.inbounds.protocols.vkTurnProxy.authPopupBlocked'));
      return;
    }
    popup.opener = null;
    let active = true;
    let channel: BroadcastChannel | undefined;
    let timer: number | undefined;
    const dispose = () => {
      active = false;
      channel?.close();
      window.clearTimeout(timer);
      popup.close();
      cancel.current = null;
    };
    const finish = () => {
      dispose();
      setBusy(false);
    };
    cancel.current = dispose;
    setBusy(true);
    const result = await HttpUtil.post<{ url: string; state: string }>(`${endpoint}/start`);
    if (!active) return;
    if (!result.success || !result.obj) {
      finish();
      return;
    }
    channel = new BroadcastChannel(`xui-vk-calls-${result.obj.state}`);
    channel.onmessage = ({ data }: MessageEvent<{ invite?: string; error?: string }>) => {
      finish();
      if (typeof data?.invite === 'string') {
        onInvite(data.invite);
        messageApi.success(t('pages.inbounds.protocols.vkTurnProxy.authInviteAdded'));
      } else {
        const code = /^api:(\d+)$/.exec(data?.error ?? '')?.[1];
        messageApi.warning(
          code
            ? t('pages.inbounds.protocols.vkTurnProxy.authApiError', { code })
            : t('pages.inbounds.protocols.vkTurnProxy.authFailed'),
        );
      }
    };
    timer = window.setTimeout(() => {
      finish();
      messageApi.info(t('pages.inbounds.protocols.vkTurnProxy.authExpired'));
    }, 300_000);
    try {
      popup.location.replace(result.obj.url);
    } catch {
      finish();
      messageApi.warning(t('pages.inbounds.protocols.vkTurnProxy.authFailed'));
    }
  }

  return (
    <Space wrap>
      {holder}
      <Button
        type="primary"
        icon={<VideoCameraOutlined aria-hidden />}
        loading={busy}
        onClick={() => void start()}
      >
        {t('pages.inbounds.protocols.vkTurnProxy.authCreate')}
      </Button>
      {busy && (
        <Button
          onClick={() => {
            cancel.current?.();
            setBusy(false);
          }}
        >
          {t('cancel')}
        </Button>
      )}
    </Space>
  );
}
