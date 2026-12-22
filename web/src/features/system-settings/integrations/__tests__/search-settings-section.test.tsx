import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { SearchSettingsSection } from '../search-settings-section'

afterEach(() => vi.restoreAllMocks())

it('saves a new fallback key before enabling it without replacing existing keys', async () => {
  const get = vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: [
        {
          index: 1,
          local_calls: 17,
          key: 'example-key',
          used: 0,
          remaining: null,
          plan_used: 5,
          plan_limit: 1000,
          plan_remaining: 995,
        },
      ],
    },
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  const actions = document.createElement('div')
  document.body.append(actions)
  try {
    const client = new QueryClient()
    const { rerender } = render(
      <QueryClientProvider client={client}>
        <SettingsPageProvider actionsContainer={actions}>
          <SearchSettingsSection order='tavily' configured='tavily' />
        </SettingsPageProvider>
      </QueryClientProvider>
    )
    expect(screen.getByLabelText(/Tavily API Key/)).toHaveValue('')
    const field = screen.getByLabelText(/Bocha API Key/)
    await user.type(field, 'test-secret')
    await user.click(screen.getByRole('combobox'))
    await user.click(await screen.findByRole('option', { name: 'Bocha' }))
    await user.keyboard('{Escape}')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
    expect(put).toHaveBeenNthCalledWith(1, '/api/option/', {
      key: 'WebSearchBochaKey',
      value: 'test-secret',
    })
    expect(put).toHaveBeenNthCalledWith(2, '/api/option/', {
      key: 'WebSearchProviders',
      value: 'tavily,bocha',
    })
    expect(field).toHaveValue('')
    rerender(
      <QueryClientProvider client={client}>
        <SettingsPageProvider actionsContainer={actions}>
          <SearchSettingsSection
            order='tavily,bocha'
            configured='tavily,bocha'
          />
        </SettingsPageProvider>
      </QueryClientProvider>
    )
    await user.click(
      screen.getByRole('button', { name: 'Check Tavily credits' })
    )
    expect(
      await screen.findByRole('cell', { name: 'example-key' })
    ).toBeVisible()
    expect(screen.getByRole('cell', { name: '5 / 1,000' })).toBeVisible()
    expect(screen.getByRole('cell', { name: '17' })).toBeVisible()
    expect(screen.getByRole('cell', { name: '995' })).toBeVisible()
    expect(get).toHaveBeenCalledWith('/api/option/tavily/keys')
    await user.click(screen.getByLabelText(/Tavily API Key/))
    await user.paste('first-key\nsecond-key')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith('/api/option/', {
        key: 'WebSearchTavilyKey',
        value: 'first-key\nsecond-key',
      })
    )
  } finally {
    actions.remove()
  }
})
