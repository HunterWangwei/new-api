import { useMutation } from '@tanstack/react-query'
import { useEffect } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { MultiSelect } from '@/components/multi-select'
import { PasswordInput } from '@/components/password-input'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Textarea } from '@/components/ui/textarea'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import { getTavilyUsage } from '../api'
import { SettingsForm } from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useResetForm } from '../hooks/use-reset-form'
import { useUpdateOption } from '../hooks/use-update-option'

const providers = [
  { value: 'tavily', label: 'Tavily', key: 'WebSearchTavilyKey' },
  { value: 'bocha', label: 'Bocha', key: 'WebSearchBochaKey' },
  { value: 'brave', label: 'Brave Search', key: 'WebSearchBraveKey' },
] as const

export function SearchSettingsSection(props: {
  order: string
  configured: string
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const usage = useMutation({ mutationFn: getTavilyUsage, gcTime: 0 })
  const loadKeys = usage.mutate
  const hasTavily = props.configured.split(',').includes('tavily')
  useEffect(() => {
    if (hasTavily) {
      loadKeys()
    }
  }, [hasTavily, loadKeys])
  const update = useUpdateOption()
  const defaults = {
    order: props.order.split(',').filter(Boolean),
    WebSearchTavilyKey: '',
    WebSearchBochaKey: '',
    WebSearchBraveKey: '',
  }
  const form = useForm({ defaultValues: defaults })
  useResetForm(form, defaults)
  const save = form.handleSubmit(async (values) => {
    for (const provider of providers) {
      const value = values[provider.key].trim()
      if (value) {
        await update.mutateAsync({ key: provider.key, value })
        if (provider.value === 'tavily') {
          if (hasTavily) {
            loadKeys()
          }
        }
        form.resetField(provider.key)
      }
    }
    const order = values.order.join(',')
    if (order !== props.order) {
      await update.mutateAsync({ key: 'WebSearchProviders', value: order })
    }
  })
  return (
    <SettingsSection title={t('Web search')}>
      <Form {...form}>
        <SettingsForm onSubmit={save} autoComplete='off'>
          <SettingsPageFormActions
            onSave={save}
            isSaving={form.formState.isSubmitting}
          />
          <FormField
            control={form.control}
            name='order'
            render={({ field }) => (
              <FormItem>
                <FormLabel htmlFor='web-search-order'>
                  {t('Web search')}
                </FormLabel>
                <MultiSelect
                  id='web-search-order'
                  options={[...providers]}
                  selected={field.value}
                  onChange={field.onChange}
                  placeholder={t('Disabled')}
                />
                <FormDescription>
                  {t(
                    'Search tools send up to 400 characters of the last user text to providers in selection order. Clear all to disable.'
                  )}
                </FormDescription>
              </FormItem>
            )}
          />
          {providers.map((provider) => (
            <FormField
              key={provider.key}
              control={form.control}
              name={provider.key}
              rules={{
                validate: (value, values) =>
                  !values.order.includes(provider.value) ||
                  props.configured.split(',').includes(provider.value) ||
                  !!value.trim() ||
                  t('API key is required'),
              }}
              render={({ field }) => (
                <FormItem>
                  <FormLabel>
                    {provider.label} API Key{' '}
                    {props.configured.split(',').includes(provider.value) &&
                      t('Configured')}
                  </FormLabel>
                  <FormControl>
                    {provider.value === 'tavily' ? (
                      <Textarea
                        {...field}
                        autoComplete='off'
                        spellCheck={false}
                        placeholder={t('Leave blank to keep the existing key')}
                      />
                    ) : (
                      <PasswordInput
                        {...field}
                        autoComplete='new-password'
                        placeholder={t('Leave blank to keep the existing key')}
                      />
                    )}
                  </FormControl>
                  <FormMessage />
                  {provider.value === 'tavily' && (
                    <>
                      <FormDescription>
                        {t(
                          'Separate keys with commas or paste one per line. Saving replaces all keys. Searches rotate through them in order.'
                        )}
                      </FormDescription>
                      {props.configured.split(',').includes('tavily') && (
                        <div className='flex min-w-0 flex-col items-start gap-2'>
                          <Button
                            type='button'
                            variant='outline'
                            size='sm'
                            disabled={usage.isPending || !!field.value.trim()}
                            onClick={() => usage.mutate()}
                          >
                            {t('Check Tavily credits')}
                          </Button>
                          <div
                            aria-live='polite'
                            className='w-full min-w-0 space-y-2'
                          >
                            {usage.isPending && t('Loading...')}
                            {usage.isError && t('Failed')}
                            {usage.data && (
                              <StaticDataTable
                                data={usage.data}
                                getRowKey={(row) => row.index}
                                emptyContent={t('No data')}
                                columns={[
                                  {
                                    id: 'index',
                                    header: '#',
                                    cell: (row) =>
                                      formatNumber(row.index, locale),
                                  },
                                  {
                                    id: 'key',
                                    header: t('API Key'),
                                    cell: (row) => (
                                      <code className='break-all whitespace-normal select-all'>
                                        {row.key}
                                      </code>
                                    ),
                                  },
                                  {
                                    id: 'local_calls',
                                    header: t('Local successful searches'),
                                    cell: (row) =>
                                      formatNumber(row.local_calls, locale),
                                  },
                                  {
                                    id: 'used',
                                    header: t('Key credits used'),
                                    cell: (row) =>
                                      row.used === null
                                        ? t('Failed')
                                        : formatNumber(row.used, locale),
                                  },
                                  {
                                    id: 'remaining',
                                    header: t('Key credits remaining'),
                                    cell: (row) =>
                                      row.used !== null &&
                                      row.remaining === null
                                        ? t('Not set')
                                        : formatNumber(row.remaining, locale),
                                  },
                                  {
                                    id: 'plan',
                                    header: t('Plan credits used / total'),
                                    cell: (row) =>
                                      `${formatNumber(
                                        row.plan_used,
                                        locale
                                      )} / ${formatNumber(
                                        row.plan_limit,
                                        locale
                                      )}`,
                                  },
                                  {
                                    id: 'balance',
                                    header: t('Remaining plan credits'),
                                    cell: (row) =>
                                      formatNumber(row.plan_remaining, locale),
                                  },
                                ]}
                              />
                            )}
                            <FormDescription>
                              {t(
                                'Only successful searches on this server count locally. Credits come from the Tavily API and may be shared across keys. Check the billing dashboard for discrepancies.'
                              )}
                            </FormDescription>
                          </div>
                        </div>
                      )}
                    </>
                  )}
                </FormItem>
              )}
            />
          ))}
        </SettingsForm>
      </Form>
    </SettingsSection>
  )
}
