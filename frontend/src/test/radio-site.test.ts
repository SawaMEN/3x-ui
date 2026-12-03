import { describe, expect, it } from 'vitest';
import { defaultRadioSite, importRadioSite, radioSiteError } from '@/components/RadioSiteFields';

describe('radio cover site settings', () => {
  const valid = { ...JSON.parse(defaultRadioSite), stream: 'https://radio.example.org/live.mp3' };
  it('requires an HTTPS stream and accepts supported formats', () => {
    expect(radioSiteError(defaultRadioSite)).not.toBeNull();
    for (const format of ['auto', 'mp3', 'aac', 'ogg', 'hls']) {
      expect(radioSiteError(JSON.stringify({ ...valid, format }))).toBeNull();
    }
  });
  it('imports settings from the original radio project without copying credentials', () => {
    const migrated = importRadioSite(
      JSON.stringify({
        stationName: 'Radio',
        streamUrl: valid.stream,
        streamType: 'mp3',
        theme: 'custom',
        colors: { bg: '#121212', text: '#ffffff', primary: '#aabbcc', card: '#222222' },
        adminPasswordHash: 'secret',
      }),
    );
    expect(migrated).not.toBeNull();
    expect(JSON.parse(migrated!).card).toBe('#222222');
    expect(migrated).not.toContain('secret');
    expect(
      importRadioSite(
        JSON.stringify({ stationName: 'Radio', streamUrl: 'http://example.org/live' }),
      ),
    ).toBeNull();
    expect(importRadioSite(JSON.stringify(valid))).not.toBeNull();
  });
  it('rejects invalid URLs and colors', () => {
    for (const stream of [
      'http://example.org/live',
      'javascript:alert(1)',
      'https://u:p@example.org/live',
      'https://example.org/live#x',
    ]) {
      expect(radioSiteError(JSON.stringify({ ...valid, stream }))).not.toBeNull();
    }
    expect(
      radioSiteError(JSON.stringify({ ...valid, theme: 'custom', accent: 'red;}' })),
    ).not.toBeNull();
    expect(radioSiteError('{')).not.toBeNull();
  });
});
