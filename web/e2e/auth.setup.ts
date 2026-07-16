import { expect, test as setup } from '@playwright/test'
import os from 'node:os'
import path from 'node:path'

const authStatePath = path.join(os.tmpdir(), 'relayctl-e2e-auth-state.json')
const owner = {
  username: 'e2e-owner',
  displayName: 'E2E Owner',
  password: 'RelayCtl-e2e-password-42!',
}

setup('initialize and authenticate the E2E owner', async ({ request }) => {
  const statusResponse = await request.get('/api/v1/auth/status')
  expect(statusResponse.ok()).toBe(true)
  const status = (await statusResponse.json()) as { data: { setupRequired: boolean } }

  const authResponse = status.data.setupRequired
    ? await request.post('/api/v1/auth/setup', { data: owner })
    : await request.post('/api/v1/auth/login', {
        data: { username: owner.username, password: owner.password },
      })
  expect(authResponse.ok()).toBe(true)

  const authenticatedResponse = await request.get('/api/v1/auth/status')
  expect(authenticatedResponse.ok()).toBe(true)
  const authenticated = (await authenticatedResponse.json()) as {
    data: { authenticated: boolean; principal?: { roleId?: string } }
  }
  expect(authenticated.data.authenticated).toBe(true)
  expect(authenticated.data.principal?.roleId).toBe('owner')

  await request.storageState({ path: authStatePath })
})
