import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import fs from 'fs';
import path from 'path';
import { InstallationWorker } from '../../src/workers/installationWorker.js';
import { npmClient } from '../../src/analytics/npmClient.js';
import { getDatabase } from '../../src/database/db.js';
import { testsRepository } from '../../src/database/repositories/testsRepository.js';

describe('InstallationWorker Sandbox Lifecycle', () => {
  const worker = new InstallationWorker();

  beforeAll(async () => {
    await getDatabase();
  });

  afterAll(async () => {
    const db = await getDatabase();
    await db.close();
  });

  beforeEach(() => {
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('rejects invalid package specifications', async () => {
    await expect(
      worker.runLifecycle({
        packageName: 'invalid;package&&injection',
        targetVersion: '1.0.0',
      })
    ).rejects.toThrow(/Invalid package name/);
  });

  it('executes isolated sandbox install lifecycle and cleans up workspace directory', async () => {
    vi.spyOn(npmClient, 'fetchPackageDetails').mockResolvedValue({
      name: 'gatekeeper-shell',
      latestVersion: '2.2.0',
      distTags: { latest: '2.2.0' },
    });

    let observedTempDir = '';
    const originalRunCommand = (worker as any).runCommand.bind(worker);
    vi.spyOn(worker as any, 'runCommand').mockImplementation(
      async (command: string, args: string[], cwd: string, timeoutMs: number) => {
        observedTempDir = cwd;
        if (command === 'npm') {
          const pkgDir = path.join(cwd, 'node_modules', 'gatekeeper-shell');
          fs.mkdirSync(pkgDir, { recursive: true });
          fs.writeFileSync(
            path.join(pkgDir, 'package.json'),
            JSON.stringify({ name: 'gatekeeper-shell', version: '2.2.0', bin: { 'gatekeeper-shell': 'npm/run.js' } })
          );
          return { code: 0, stdout: 'added 1 package in 10ms', stderr: '' };
        }
        return originalRunCommand(command, args, cwd, timeoutMs);
      }
    );

    const result = await worker.runLifecycle({
      packageName: 'gatekeeper-shell',
      targetVersion: 'latest',
      triggerType: 'MANUAL',
      timeoutMs: 15000,
    });

    expect(result.success).toBe(true);
    expect(result.installedVersion).toBe('2.2.0');
    expect(result.runId).toBeDefined();
    expect(result.durationMs).toBeGreaterThanOrEqual(0);
    expect(observedTempDir).not.toBe('');
    expect(fs.existsSync(observedTempDir)).toBe(false);

    const saved = await testsRepository.getTestById(result.runId);
    expect(saved).not.toBeNull();
    expect(saved?.package_name).toBe('gatekeeper-shell');
    expect(saved?.status).toBe('SUCCESS');
  });
});
