import { HttpUtil } from '@/utils';
export type ProbeResult = { delay?: number; error?: string; url?: string };
export async function checkOutbound(
  tag: string,
  signal?: AbortSignal,
  url?: string,
): Promise<ProbeResult> {
  try {
    const reply = await HttpUtil.post<{ delay?: number; url?: string }>(
      '/panel/api/server/singbox/outbound/check',
      { tag, timeout: 10000, ...(url ? { url } : {}) },
      { silent: true, signal },
    );
    if (!reply.success) throw new Error(reply.msg || 'Подключение недоступно');
    const delay = reply.obj?.delay;
    if (typeof delay !== 'number' || !Number.isFinite(delay) || delay < 0)
      throw new Error('Ядро не вернуло результат проверки');
    return { delay, url: reply.obj?.url };
  } catch (error) {
    return { error: error instanceof Error ? error.message : String(error) };
  }
}
