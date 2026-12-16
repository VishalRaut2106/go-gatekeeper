import { describe, it, expect, afterEach } from 'vitest';
import { loadConfig } from '../../src/config.js';

describe('Config Loader', () => {
  afterEach(() => {
    delete process.env.NPM_PACKAGE_NAME;
    delete process.env.PORT;
    delete process.env.NODE_ENV;
    delete process.env.ADMIN_API_KEY;
    delete process.env.CORS_ORIGIN;
  });

  it('should load default configuration settings', () => {
    const config = loadConfig();
    expect(config.port).toBeDefined();
    expect(config.packageName).toBe('gatekeeper-shell');
    expect(config.packageVersion).toBeDefined();
    expect(config.dbType).toMatch(/^(sqlite|postgres)$/);
    expect(config.workerConcurrencyLimit).toBeGreaterThanOrEqual(1);
    expect(config.testTimeoutMs).toBeGreaterThan(0);
    expect(config.adminApiKey).not.toBe('gatekeeper-secret-key-change-me-in-production');
  });

  it('should respect custom environment overrides', () => {
    process.env.NPM_PACKAGE_NAME = 'custom-gatekeeper';
    process.env.PORT = '5555';
    process.env.CORS_ORIGIN = 'https://app.example.com, http://localhost:3000';
    const customConfig = loadConfig();
    expect(customConfig.packageName).toBe('custom-gatekeeper');
    expect(customConfig.port).toBe(5555);
    expect(customConfig.corsOrigins).toEqual(['https://app.example.com', 'http://localhost:3000']);
  });

  it('should reject missing or placeholder ADMIN_API_KEY in production', () => {
    process.env.NODE_ENV = 'production';
    delete process.env.ADMIN_API_KEY;
    expect(() => loadConfig()).toThrow(/ADMIN_API_KEY/);

    process.env.ADMIN_API_KEY = 'gatekeeper-secret-key-change-me-in-production';
    expect(() => loadConfig()).toThrow(/ADMIN_API_KEY/);

    process.env.ADMIN_API_KEY = 'strong-random-prod-secret';
    expect(loadConfig().adminApiKey).toBe('strong-random-prod-secret');
  });
});
