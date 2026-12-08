/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { Sparkles } from 'lucide-react'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import {
  Field,
  FieldContent,
  FieldDescription,
  FieldGroup,
  FieldLabel,
  FieldLegend,
  FieldSet,
} from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { Switch } from '@/components/ui/switch'

import {
  QUOTA_POLICY_PRESETS,
  derivePatternSuggestions,
  modelMatchesQuotaPolicy,
} from '../lib/quota-policy-matcher'
import type {
  MoziaCatalogModelOption,
  MoziaQuotaConsumeOrder,
  MoziaQuotaMatchType,
  MoziaQuotaSource,
} from '../types'
import { MoziaModelPicker } from './mozia-model-picker'

export type QuotaPolicyFormState = {
  id?: number
  model_pattern: string
  match_type: MoziaQuotaMatchType
  allowed_sources: MoziaQuotaSource[]
  consume_order: MoziaQuotaConsumeOrder
  enabled: boolean
  priority: number
}

type QuotaPolicyDialogProps = {
  open: boolean
  form: QuotaPolicyFormState
  saving: boolean
  models: readonly MoziaCatalogModelOption[]
  onOpenChange: (open: boolean) => void
  onFormChange: (form: QuotaPolicyFormState) => void
  onSubmit: () => void
}

const SOURCE_OPTIONS: ReadonlyArray<{
  value: MoziaQuotaSource
  labelKey: string
  descriptionKey: string
}> = [
  {
    value: 'paid',
    labelKey: 'Paid quota',
    descriptionKey: 'Paid top-ups, redemption codes, and SSO top-ups.',
  },
  {
    value: 'gift',
    labelKey: 'Gift quota',
    descriptionKey: 'Registration, invite, and promotional trial credits.',
  },
]

const MATCH_TYPE_CARDS: ReadonlyArray<{
  value: MoziaQuotaMatchType
  labelKey: string
  hintKey: string
}> = [
  {
    value: 'exact',
    labelKey: 'Exact match',
    hintKey: 'Matches one exact model ID',
  },
  {
    value: 'prefix',
    labelKey: 'Prefix match',
    hintKey: 'Matches models starting with text',
  },
  {
    value: 'wildcard',
    labelKey: 'Wildcard match',
    hintKey: 'Use * anywhere (e.g. *claude*)',
  },
]

const PRIORITY_PRESETS = [100, 50, 10, 0] as const

export function QuotaPolicyDialog(props: QuotaPolicyDialogProps) {
  const { t } = useTranslation()
  const isEditing = Boolean(props.form.id)

  const patternSuggestions = useMemo(
    () => derivePatternSuggestions(props.form.model_pattern),
    [props.form.model_pattern]
  )

  const matchedCatalogModels = useMemo(() => {
    const trimmed = props.form.model_pattern.trim()
    if (!trimmed) return []
    return props.models
      .filter((item) =>
        modelMatchesQuotaPolicy(
          {
            model_pattern: trimmed,
            match_type: props.form.match_type,
          },
          item.model_name
        )
      )
      .map((item) => item.model_name)
  }, [props.form.match_type, props.form.model_pattern, props.models])

  const setSource = (source: MoziaQuotaSource, checked: boolean) => {
    const nextSources = checked
      ? [...new Set([...props.form.allowed_sources, source])]
      : props.form.allowed_sources.filter((item) => item !== source)

    let nextOrder = props.form.consume_order
    if (nextSources.length === 1) {
      nextOrder = nextSources[0] === 'paid' ? 'paid_first' : 'gift_first'
    }

    props.onFormChange({
      ...props.form,
      allowed_sources: nextSources,
      consume_order: nextOrder,
    })
  }

  const singleSourceOnly = props.form.allowed_sources.length === 1
  const singleSourceLabel =
    props.form.allowed_sources[0] === 'paid' ? t('Paid quota') : t('Gift quota')

  return (
    <Dialog open={props.open} onOpenChange={props.onOpenChange}>
      <DialogContent className='max-h-[90vh] overflow-y-auto sm:max-w-2xl'>
        <DialogHeader>
          <DialogTitle>
            {isEditing ? t('Edit quota policy') : t('Create quota policy')}
          </DialogTitle>
          <DialogDescription>
            {t(
              'Policies control which wallet quota sources can be spent when a request hits matching models.'
            )}
          </DialogDescription>
        </DialogHeader>

        <form
          onSubmit={(event) => {
            event.preventDefault()
            props.onSubmit()
          }}
        >
          <FieldGroup className='gap-4'>
            <div className='space-y-1.5'>
              <div className='text-muted-foreground flex items-center gap-1.5 text-xs font-medium'>
                <Sparkles className='size-3.5' />
                <span>{t('Quick scenario presets')}</span>
              </div>
              <div className='grid gap-2 sm:grid-cols-3'>
                {QUOTA_POLICY_PRESETS.map((preset) => {
                  const isMatch =
                    props.form.allowed_sources.length ===
                      preset.allowedSources.length &&
                    preset.allowedSources.every((s) =>
                      props.form.allowed_sources.includes(s)
                    ) &&
                    props.form.consume_order === preset.consumeOrder
                  return (
                    <button
                      key={preset.id}
                      type='button'
                      disabled={props.saving}
                      onClick={() =>
                        props.onFormChange({
                          ...props.form,
                          allowed_sources: [...preset.allowedSources],
                          consume_order: preset.consumeOrder,
                          priority: isEditing
                            ? props.form.priority
                            : preset.priority,
                        })
                      }
                      className={`rounded-lg border p-2.5 text-left transition-colors ${
                        isMatch
                          ? 'border-primary bg-primary/5 ring-primary/20 ring-1'
                          : 'hover:bg-muted/50'
                      }`}
                    >
                      <div className='text-xs font-semibold'>
                        {t(preset.titleKey)}
                      </div>
                      <p className='text-muted-foreground mt-0.5 line-clamp-2 text-[11px]'>
                        {t(preset.descriptionKey)}
                      </p>
                    </button>
                  )
                })}
              </div>
            </div>

            <Field>
              <FieldLabel htmlFor='mozia-policy-pattern'>
                {t('Model pattern')}
              </FieldLabel>
              <MoziaModelPicker
                id='mozia-policy-pattern'
                value={props.form.model_pattern}
                disabled={props.saving}
                models={props.models}
                placeholder={t(
                  'Pick a model or enter prefix / wildcard (e.g. anthropic/* or claude-*)'
                )}
                onChange={(nextPattern) => {
                  const autoWildcard = nextPattern.includes('*')
                  props.onFormChange({
                    ...props.form,
                    model_pattern: nextPattern,
                    match_type: autoWildcard
                      ? 'wildcard'
                      : props.form.match_type,
                  })
                }}
              />
              {patternSuggestions.length > 1 ? (
                <div className='flex flex-wrap items-center gap-1.5 pt-1'>
                  <span className='text-muted-foreground text-xs'>
                    {t('Derive pattern')}:
                  </span>
                  {patternSuggestions.map((suggestion) => (
                    <Button
                      key={`${suggestion.matchType}:${suggestion.pattern}`}
                      type='button'
                      size='xs'
                      variant='outline'
                      disabled={props.saving}
                      className='font-mono text-[11px]'
                      onClick={() =>
                        props.onFormChange({
                          ...props.form,
                          model_pattern: suggestion.pattern,
                          match_type: suggestion.matchType,
                        })
                      }
                    >
                      {t(suggestion.labelKey)}: {suggestion.pattern}
                    </Button>
                  ))}
                </div>
              ) : null}
            </Field>

            <Field>
              <FieldLabel>{t('Match type')}</FieldLabel>
              <div className='grid gap-2 sm:grid-cols-3'>
                {MATCH_TYPE_CARDS.map((card) => (
                  <button
                    key={card.value}
                    type='button'
                    disabled={props.saving}
                    onClick={() =>
                      props.onFormChange({
                        ...props.form,
                        match_type: card.value,
                      })
                    }
                    className={`rounded-lg border p-2.5 text-left transition-colors ${
                      props.form.match_type === card.value
                        ? 'border-primary bg-primary/5 ring-primary/20 ring-1'
                        : 'hover:bg-muted/50'
                    }`}
                  >
                    <div className='text-xs font-semibold'>
                      {t(card.labelKey)}
                    </div>
                    <p className='text-muted-foreground mt-0.5 text-[11px]'>
                      {t(card.hintKey)}
                    </p>
                  </button>
                ))}
              </div>
              {props.form.model_pattern.trim() && props.models.length > 0 ? (
                <div className='bg-muted/30 mt-1.5 flex flex-wrap items-center gap-1.5 rounded-md border px-2.5 py-1.5 text-xs'>
                  <Badge variant='secondary' className='font-mono text-[11px]'>
                    {t('{{count}} catalog matches', {
                      count: matchedCatalogModels.length,
                    })}
                  </Badge>
                  {matchedCatalogModels.length > 0 ? (
                    <span className='text-muted-foreground min-w-0 flex-1 truncate font-mono text-[11px]'>
                      {matchedCatalogModels.slice(0, 5).join(', ')}
                      {matchedCatalogModels.length > 5 ? ' …' : ''}
                    </span>
                  ) : (
                    <span className='text-muted-foreground text-[11px]'>
                      {t(
                        'No currently listed catalog model matches; pattern will still apply at runtime.'
                      )}
                    </span>
                  )}
                </div>
              ) : null}
            </Field>

            <FieldSet>
              <FieldLegend variant='label'>
                {t('Allowed quota sources')}
              </FieldLegend>
              <FieldDescription>
                {t(
                  'A request is permitted only when at least one allowed source has available balance.'
                )}
              </FieldDescription>
              <div className='grid gap-2 sm:grid-cols-2'>
                {SOURCE_OPTIONS.map((source) => {
                  const checked = props.form.allowed_sources.includes(
                    source.value
                  )
                  const checkboxId = `mozia-policy-source-${source.value}`
                  return (
                    <label
                      key={source.value}
                      htmlFor={checkboxId}
                      className={`flex cursor-pointer items-start gap-2.5 rounded-lg border p-3 transition-colors ${
                        checked ? 'border-primary/60 bg-primary/5' : ''
                      }`}
                    >
                      <Checkbox
                        id={checkboxId}
                        checked={checked}
                        disabled={props.saving}
                        onCheckedChange={(next) =>
                          setSource(source.value, Boolean(next))
                        }
                      />
                      <div className='space-y-0.5'>
                        <div className='text-xs font-semibold'>
                          {t(source.labelKey)}
                        </div>
                        <p className='text-muted-foreground text-[11px]'>
                          {t(source.descriptionKey)}
                        </p>
                      </div>
                    </label>
                  )
                })}
              </div>
            </FieldSet>

            <div className='grid gap-4 sm:grid-cols-2'>
              <Field>
                <FieldLabel>{t('Consume order')}</FieldLabel>
                {singleSourceOnly ? (
                  <div className='bg-muted/40 text-muted-foreground flex min-h-9 items-center rounded-md border px-3 py-1.5 text-xs'>
                    {t('Only {{source}} is allowed — deducted exclusively', {
                      source: singleSourceLabel,
                    })}
                  </div>
                ) : (
                  <div className='grid grid-cols-2 gap-2'>
                    <Button
                      type='button'
                      size='sm'
                      variant={
                        props.form.consume_order === 'gift_first'
                          ? 'default'
                          : 'outline'
                      }
                      disabled={props.saving}
                      onClick={() =>
                        props.onFormChange({
                          ...props.form,
                          consume_order: 'gift_first',
                        })
                      }
                    >
                      {t('Gift first')}
                    </Button>
                    <Button
                      type='button'
                      size='sm'
                      variant={
                        props.form.consume_order === 'paid_first'
                          ? 'default'
                          : 'outline'
                      }
                      disabled={props.saving}
                      onClick={() =>
                        props.onFormChange({
                          ...props.form,
                          consume_order: 'paid_first',
                        })
                      }
                    >
                      {t('Paid first')}
                    </Button>
                  </div>
                )}
              </Field>

              <Field>
                <FieldLabel htmlFor='mozia-policy-priority'>
                  {t('Priority')}
                </FieldLabel>
                <Input
                  id='mozia-policy-priority'
                  type='number'
                  disabled={props.saving}
                  value={props.form.priority}
                  onChange={(event) =>
                    props.onFormChange({
                      ...props.form,
                      priority: Number(event.target.value) || 0,
                    })
                  }
                />
                <div className='flex flex-wrap items-center gap-1 pt-1'>
                  {PRIORITY_PRESETS.map((preset) => (
                    <Button
                      key={preset}
                      type='button'
                      size='xs'
                      variant={
                        props.form.priority === preset ? 'default' : 'outline'
                      }
                      disabled={props.saving}
                      className='font-mono text-[11px]'
                      onClick={() =>
                        props.onFormChange({
                          ...props.form,
                          priority: preset,
                        })
                      }
                    >
                      {preset}
                    </Button>
                  ))}
                </div>
              </Field>
            </div>

            <Field
              orientation='horizontal'
              className='items-center justify-between rounded-lg border p-3'
            >
              <FieldContent>
                <FieldLabel htmlFor='mozia-policy-enabled-switch'>
                  {t('Enabled')}
                </FieldLabel>
                <FieldDescription>
                  {t(
                    'Disabled policies remain saved but are skipped during live quota resolution.'
                  )}
                </FieldDescription>
              </FieldContent>
              <Switch
                id='mozia-policy-enabled-switch'
                checked={props.form.enabled}
                disabled={props.saving}
                onCheckedChange={(checked) =>
                  props.onFormChange({
                    ...props.form,
                    enabled: Boolean(checked),
                  })
                }
              />
            </Field>
          </FieldGroup>

          <DialogFooter className='mt-6'>
            <Button
              variant='outline'
              type='button'
              disabled={props.saving}
              onClick={() => props.onOpenChange(false)}
            >
              {t('Cancel')}
            </Button>
            <Button type='submit' disabled={props.saving}>
              {props.saving ? <Spinner className='mr-2 size-4' /> : null}
              {isEditing ? t('Save changes') : t('Create policy')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
