import { describe, it, expect, vi, afterEach } from 'vitest';
import { NpmClient } from '../../src/analytics/npmClient.js';

describe('NpmClient', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('fetches metadata for gatekeeper-shell package from npm registry', async () => {
    const client = new NpmClient();
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        ok: true,
        json: async () => ({
          name: 'gatekeeper-shell',
          'dist-tags': { latest: '2.2.0' },
          versions: { '2.2.0': { description: 'Secure terminal sharing' } },
          time: { '2.2.0': '2026-12-16T04:45:49.000Z' },
        }),
      })
    );

    const details = await client.fetchPackageDetails('gatekeeper-shell');
    expect(details.name).toBe('gatekeeper-shell');
    expect(details.latestVersion).toBe('2.2.0');
    expect(details.distTags).toHaveProperty('latest', '2.2.0');
  });

  it('fetches download count points from npm downloads API', async () => {
    const client = new NpmClient();
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        ok: true,
        json: async () => ({
          downloads: 120,
          start: '2026-11-16',
          end: '2026-12-15',
          package: 'gatekeeper-shell',
        }),
      })
    );

    const point = await client.fetchPointDownloads('last-month', 'gatekeeper-shell');
    expect(point.package).toBe('gatekeeper-shell');
    expect(point.downloads).toBe(120);
    expect(point.start).toBe('2026-11-16');
    expect(point.end).toBe('2026-12-15');
  });
});
