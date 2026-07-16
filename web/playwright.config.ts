import { defineConfig, devices } from '@playwright/test'
import os from 'node:os'
import path from 'node:path'

const authStatePath = path.join(os.tmpdir(), 'relayctl-e2e-auth-state.json')

export default defineConfig({
  testDir: './e2e',
  fullyParallel: false,
  workers: 1,
  reporter: 'line',
  use: {
    baseURL: 'http://127.0.0.1:15173',
    channel: 'chrome',
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
  },
  projects: [
    {
      name: 'auth-setup',
      testMatch: /auth\.setup\.ts/,
    },
    {
      name: 'desktop-chrome',
      testIgnore: /auth\.setup\.ts/,
      dependencies: ['auth-setup'],
      use: { viewport: { width: 1440, height: 1000 }, storageState: authStatePath },
    },
    {
      name: 'mobile-chrome',
      testIgnore: /auth\.setup\.ts/,
      dependencies: ['auth-setup'],
      use: { ...devices['Pixel 7'], channel: 'chrome', storageState: authStatePath },
    },
  ],
  webServer: [
    {
      command: 'go run ../cmd/server',
      url: 'http://127.0.0.1:18080/api/v1/system/healthz',
      reuseExistingServer: false,
      timeout: 120_000,
      env: {
        APIM_ADDRESS: '127.0.0.1:18080',
        APIM_STORE: 'memory',
        APIM_DEMO_DATA: 'true',
        APIM_SCHEDULER_ENABLED: 'false',
        APIM_ALLOWED_ORIGINS: 'http://127.0.0.1:15173',
      },
    },
    {
      command: 'npm run dev -- --port 15173 --strictPort',
      url: 'http://127.0.0.1:15173',
      reuseExistingServer: false,
      timeout: 120_000,
      env: { APIM_DEV_PROXY_TARGET: 'http://127.0.0.1:18080' },
    },
  ],
})
