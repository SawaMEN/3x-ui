import { describe, expect, it } from 'vitest';
import { defaultRadioSite, radioSiteError } from '@/components/RadioSiteFields';

describe('radio cover site settings', () => {
  const valid = { ...JSON.parse(defaultRadioSite), stream: 'https://radio.example.org/live.mp3' };
  it('requires an HTTPS stream and accepts supported formats', () => {
    expect(radioSiteError(defaultRadioSite)).not.toBeNull();
    for (const format of ['auto', 'mp3', 'aac', 'ogg', 'hls']) {
      expect(radioSiteError(JSON.stringify({ ...valid, format }))).toBeNull();
    }
  });
  it('rejects invalid URLs and colors', () => {
    for (const stream of ['http://example.org/live', 'javascript:alert(1)', 'https://u:p@example.org/live', 'https://example.org/live#x']) {
      expect(radioSiteError(JSON.stringify({ ...valid, stream }))).not.toBeNull();
    }
    expect(radioSiteError(JSON.stringify({ ...valid, theme: 'custom', accent: 'red;}' }))).not.toBeNull();
    expect(radioSiteError('{')).not.toBeNull();
  });
});
