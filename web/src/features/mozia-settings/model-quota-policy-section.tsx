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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Copy,
  FlaskConical,
  Info,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  ShieldCheck,
  Trash2,
} from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { EmptyState } from '@/components/empty-state'
import { SectionPageLayout } from '@/components/layout/components/section-page-layout'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { Switch } from '@/components/ui/switch'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import {
  SettingsPageActionsPortal,
  SettingsPageProvider,
  SettingsPageTitleStatusPortal,
} from '@/features/system-settings/components/settings-page-context'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  createMoziaQuotaPolicy,
  deleteMoziaQuotaPolicy,
  getMoziaPublicModelCatalog,
  getMoziaQuotaPolicies,
  updateMoziaQuotaPolicy,
} from './api'
import { MoziaModelPicker } from './components/mozia-model-picker'
import {
  QuotaPolicyDialog,
  type QuotaPolicyFormState,
} from './components/quota-policy-dialog'
import {
  evaluateQuotaPolicyForModel,
  isPaidOnlyPolicy,
  normalizeQuotaConsumeOrder,
  normalizeQuotaMatchType,
  parseQuotaSources,
  sortQuotaPoliciesByPrecedence,
} from './lib/quota-policy-matcher'
import type {
  MoziaCatalogModelOption,
  MoziaQuotaConsumeOrder,
  MoziaQuotaMatchType,
  MoziaQuotaPolicy,
  MoziaQuotaPolicyPayload,
  MoziaQuotaSource,
} from './types'

type PolicySourceFilter = 'all' | 'paid_only' | 'gift_allowed'
type PolicyMatchFilter = 'all' | MoziaQuotaMatchType
type PolicyStatusFilter = 'all' | 'enabled' | 'disabled'

const quotaPoliciesQueryKey = ['mozia', 'quota-policies'] as const
const publicCatalogQueryKey = ['mozia', 'public-model-catalog'] as const

const emptyPolicyForm: QuotaPolicyFormState = {
  model_pattern: '',
  match_type: 'exact',
  allowed_sources: ['paid'],
  consume_order: 'paid_first',
  enabled: true,
  priority: 100,
}

function policyToForm(policy: MoziaQuotaPolicy): QuotaPolicyFormState {
  return {
    id: policy.id,
    model_pattern: policy.model_pattern,
    match_type: normalizeQuotaMatchType(policy.match_type),
    allowed_sources: parseQuotaSources(policy.allowed_sources),
    consume_order: normalizeQuotaConsumeOrder(policy.consume_order),
    enabled: policy.enabled,
    priority: policy.priority,
  }
}

function formToPayload(form: QuotaPolicyFormState): MoziaQuotaPolicyPayload {
  return {
    model_pattern: form.model_pattern.trim(),
    match_type: form.match_type,
    allowed_sources: form.allowed_sources.join(','),
    consume_order: form.consume_order,
    enabled: form.enabled,
    priority: Number(form.priority) || 0,
  }
}

export function MoziaQuotaPolicySection() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const user = useAuthStore((s) => s.auth.user)

  const canWrite =
    user?.role === ROLE.SUPER_ADMIN ||
    hasPermission(
      user,
      ADMIN_PERMISSION_RESOURCES.QUOTA_POLICY,
      ADMIN_PERMISSION_ACTIONS.WRITE
    )

  const [dialogOpen, setDialogOpen] = useState(false)
  const [form, setForm] = useState<QuotaPolicyFormState>(emptyPolicyForm)
  const [deleteTarget, setDeleteTarget] = useState<MoziaQuotaPolicy | null>(
    null
  )
  const [togglingPolicyId, setTogglingPolicyId] = useState<number | null>(null)

  const [searchQuery, setSearchQuery] = useState('')
  const [sourceFilter, setSourceFilter] = useState<PolicySourceFilter>('all')
  const [matchFilter, setMatchFilter] = useState<PolicyMatchFilter>('all')
  const [statusFilter, setStatusFilter] = useState<PolicyStatusFilter>('all')
  const [simulatorModel, setSimulatorModel] = useState('')

  const policiesQuery = useQuery({
    queryKey: quotaPoliciesQueryKey,
    queryFn: getMoziaQuotaPolicies,
  })
  const catalogQuery = useQuery({
    queryKey: publicCatalogQueryKey,
    queryFn: getMoziaPublicModelCatalog,
    staleTime: 60_000,
  })

  const catalogModels = useMemo<MoziaCatalogModelOption[]>(() => {
    const seen = new Set<string>()
    const list: MoziaCatalogModelOption[] = []
    for (const item of catalogQuery.data ?? []) {
      if (seen.has(item.model_name)) continue
      seen.add(item.model_name)
      list.push({
        model_name: item.model_name,
        vendor_name: item.vendor_name,
      })
    }
    return list.sort((a, b) => a.model_name.localeCompare(b.model_name))
  }, [catalogQuery.data])

  const orderedPolicies = useMemo(
    () => sortQuotaPoliciesByPrecedence(policiesQuery.data ?? []),
    [policiesQuery.data]
  )

  const activeEvaluationRankById = useMemo(() => {
    const rankMap = new Map<number, number>()
    let rank = 1
    for (const policy of orderedPolicies) {
      if (policy.enabled) {
        rankMap.set(policy.id, rank)
        rank += 1
      }
    }
    return rankMap
  }, [orderedPolicies])

  const stats = useMemo(() => {
    let enabledCount = 0
    let paidOnlyCount = 0
    let giftAllowedCount = 0
    for (const policy of orderedPolicies) {
      if (!policy.enabled) continue
      enabledCount += 1
      if (isPaidOnlyPolicy(policy)) {
        paidOnlyCount += 1
      } else {
        giftAllowedCount += 1
      }
    }
    return {
      total: orderedPolicies.length,
      enabledCount,
      paidOnlyCount,
      giftAllowedCount,
    }
  }, [orderedPolicies])

  const simulation = useMemo(
    () => evaluateQuotaPolicyForModel(orderedPolicies, simulatorModel),
    [orderedPolicies, simulatorModel]
  )

  const filteredPolicies = useMemo(() => {
    const term = searchQuery.trim().toLowerCase()
    return orderedPolicies.filter((policy) => {
      if (statusFilter === 'enabled' && !policy.enabled) return false
      if (statusFilter === 'disabled' && policy.enabled) return false
      if (
        matchFilter !== 'all' &&
        normalizeQuotaMatchType(policy.match_type) !== matchFilter
      ) {
        return false
      }
      if (sourceFilter === 'paid_only' && !isPaidOnlyPolicy(policy)) {
        return false
      }
      if (sourceFilter === 'gift_allowed' && isPaidOnlyPolicy(policy)) {
        return false
      }
      if (!term) return true
      return policy.model_pattern.toLowerCase().includes(term)
    })
  }, [matchFilter, orderedPolicies, searchQuery, sourceFilter, statusFilter])

  const savePolicyMutation = useMutation({
    mutationFn: async (nextForm: QuotaPolicyFormState) => {
      const payload = formToPayload(nextForm)
      if (nextForm.id) {
        return updateMoziaQuotaPolicy(nextForm.id, payload)
      }
      return createMoziaQuotaPolicy(payload)
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: quotaPoliciesQueryKey })
      setDialogOpen(false)
      toast.success(t('Saved successfully'))
    },
    onError: (err) => handleServerError(err),
  })

  const togglePolicyMutation = useMutation({
    mutationFn: async (params: {
      policy: MoziaQuotaPolicy
      enabled: boolean
    }) => {
      setTogglingPolicyId(params.policy.id)
      return updateMoziaQuotaPolicy(params.policy.id, {
        model_pattern: params.policy.model_pattern,
        match_type: normalizeQuotaMatchType(params.policy.match_type),
        allowed_sources: params.policy.allowed_sources,
        consume_order: normalizeQuotaConsumeOrder(params.policy.consume_order),
        enabled: params.enabled,
        priority: params.policy.priority,
      })
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: quotaPoliciesQueryKey })
    },
    onError: (err) => handleServerError(err),
    onSettled: () => setTogglingPolicyId(null),
  })

  const deletePolicyMutation = useMutation({
    mutationFn: (id: number) => deleteMoziaQuotaPolicy(id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: quotaPoliciesQueryKey })
      setDeleteTarget(null)
      toast.success(t('Deleted successfully'))
    },
    onError: (err) => handleServerError(err),
  })

  const openCreateDialog = () => {
    setForm(emptyPolicyForm)
    setDialogOpen(true)
  }

  const openEditDialog = (policy: MoziaQuotaPolicy) => {
    setForm(policyToForm(policy))
    setDialogOpen(true)
  }

  const openDuplicateDialog = (policy: MoziaQuotaPolicy) => {
    const cloned = policyToForm(policy)
    delete cloned.id
    setForm(cloned)
    setDialogOpen(true)
  }

  const submitPolicy = () => {
    if (!form.model_pattern.trim()) {
      toast.error(t('Model pattern is required'))
      return
    }
    if (form.allowed_sources.length === 0) {
      toast.error(t('Select at least one quota source'))
      return
    }
    savePolicyMutation.mutate(form)
  }

  const formatMatchTypeLabel = (matchType: string) => {
    const normalized = normalizeQuotaMatchType(matchType)
    if (normalized === 'prefix') return t('Prefix match')
    if (normalized === 'wildcard') return t('Wildcard match')
    return t('Exact match')
  }

  const formatConsumeBehaviorLabel = (
    sources: readonly MoziaQuotaSource[],
    order: MoziaQuotaConsumeOrder
  ) => {
    if (sources.length === 1) {
      return sources[0] === 'paid' ? t('Paid quota only') : t('Gift quota only')
    }
    return order === 'paid_first' ? t('Paid → Gift') : t('Gift → Paid')
  }

  const renderSourceBadges = (sources: readonly MoziaQuotaSource[]) => {
    return (
      <div className='flex flex-wrap items-center gap-1.5'>
        {sources.map((source) => (
          <Badge
            key={source}
            variant={source === 'paid' ? 'default' : 'secondary'}
          >
            {source === 'paid' ? t('Paid quota') : t('Gift quota')}
          </Badge>
        ))}
      </div>
    )
  }

  const samplePatternForSimulator = (policy: MoziaQuotaPolicy): string => {
    const raw = policy.model_pattern.trim()
    const matchType = normalizeQuotaMatchType(policy.match_type)
    if (matchType === 'exact') return raw
    const catalogHit = catalogModels.find((m) =>
      matchType === 'prefix'
        ? m.model_name.startsWith(raw)
        : raw.replaceAll('*', '') !== '' &&
          m.model_name.includes(raw.replaceAll('*', ''))
    )
    if (catalogHit) return catalogHit.model_name
    if (matchType === 'prefix') return `${raw}example`
    return raw.replaceAll('*', 'demo')
  }

  const renderSimulatorResult = () => {
    if (!simulatorModel.trim()) {
      return (
        <p className='text-muted-foreground text-xs'>
          {t(
            'Pick or type a model name to test which enabled policy wins under priority and tie-break rules.'
          )}
        </p>
      )
    }

    if (simulation.matchedPolicy) {
      const winner = simulation.matchedPolicy
      const rank = activeEvaluationRankById.get(winner.id)
      const shadowedCount = simulation.matchedCandidates.length - 1
      return (
        <div className='bg-primary/5 border-primary/30 flex flex-wrap items-center justify-between gap-2 rounded-lg border px-3 py-2 text-xs'>
          <div className='flex flex-wrap items-center gap-2'>
            <Badge variant='default'>
              {rank
                ? t('Matched Rule #{{rank}}', { rank })
                : t('Matched Policy')}
            </Badge>
            <code className='bg-background rounded border px-1.5 py-0.5 font-mono'>
              {winner.model_pattern}
            </code>
            <span className='text-muted-foreground'>
              ({formatMatchTypeLabel(winner.match_type)} · {t('Priority')}{' '}
              {winner.priority})
            </span>
            <span>→</span>
            {renderSourceBadges(simulation.allowedSources)}
            <Badge variant='outline'>
              {formatConsumeBehaviorLabel(
                simulation.allowedSources,
                simulation.consumeOrder
              )}
            </Badge>
            {shadowedCount > 0 ? (
              <span className='text-muted-foreground'>
                {t('({{count}} lower-priority matches shadowed)', {
                  count: shadowedCount,
                })}
              </span>
            ) : null}
          </div>
          {canWrite ? (
            <Button
              type='button'
              size='xs'
              variant='outline'
              onClick={() => openEditDialog(winner)}
            >
              <Pencil className='mr-1 size-3' />
              {t('Edit rule')}
            </Button>
          ) : null}
        </div>
      )
    }

    return (
      <div className='bg-muted/40 flex flex-wrap items-center justify-between gap-2 rounded-lg border px-3 py-2 text-xs'>
        <div className='flex flex-wrap items-center gap-2'>
          <Badge variant='secondary'>{t('Default Fallback')}</Badge>
          <span>
            {t(
              'No active policy matched — both Gift and Paid quota are allowed (Gift consumed first).'
            )}
          </span>
          {simulation.disabledMatches.length > 0 ? (
            <span className='text-amber-600 dark:text-amber-400'>
              {t('({{count}} matching policy is currently disabled)', {
                count: simulation.disabledMatches.length,
              })}
            </span>
          ) : null}
        </div>
        {canWrite ? (
          <Button
            type='button'
            size='xs'
            variant='outline'
            onClick={() => {
              setForm({
                ...emptyPolicyForm,
                model_pattern: simulatorModel.trim(),
                match_type: simulatorModel.includes('*') ? 'wildcard' : 'exact',
              })
              setDialogOpen(true)
            }}
          >
            <Plus className='mr-1 size-3' />
            {t('Restrict this model')}
          </Button>
        ) : null}
      </div>
    )
  }

  const renderPolicyTableBody = () => {
    if (policiesQuery.isLoading) {
      return (
        <div className='text-muted-foreground flex min-h-40 items-center justify-center gap-2 text-sm'>
          <Spinner className='size-5' />
          <span>{t('Loading policies...')}</span>
        </div>
      )
    }

    if (filteredPolicies.length === 0) {
      const hasFilters =
        Boolean(searchQuery) ||
        sourceFilter !== 'all' ||
        matchFilter !== 'all' ||
        statusFilter !== 'all'
      return (
        <EmptyState
          icon={ShieldCheck}
          className='min-h-[220px]'
          bordered
          title={
            hasFilters
              ? t('No matching quota policies')
              : t('No quota policies')
          }
          description={
            hasFilters
              ? t('Try clearing the search query or active filters.')
              : t(
                  'Create a policy when high-cost models should require paid quota or custom wallet deduction order.'
                )
          }
          action={
            canWrite ? (
              <Button type='button' size='sm' onClick={openCreateDialog}>
                <Plus className='mr-1.5 size-3.5' />
                {t('Create policy')}
              </Button>
            ) : undefined
          }
        />
      )
    }

    return (
      <div
        role='region'
        aria-label={t('Quota policies')}
        className='overflow-x-auto rounded-lg border'
      >
        <Table>
          <TableHeader>
            <TableRow className='bg-muted/40 hover:bg-muted/40'>
              <TableHead className='w-16'>{t('Order')}</TableHead>
              <TableHead>{t('Model pattern')}</TableHead>
              <TableHead>{t('Match type')}</TableHead>
              <TableHead>{t('Allowed quota sources')}</TableHead>
              <TableHead>{t('Consume order')}</TableHead>
              <TableHead>{t('Priority')}</TableHead>
              <TableHead>{t('Status')}</TableHead>
              <TableHead className='text-right'>{t('Actions')}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {filteredPolicies.map((policy) => {
              const sources = parseQuotaSources(policy.allowed_sources)
              const order = normalizeQuotaConsumeOrder(policy.consume_order)
              const evalRank = activeEvaluationRankById.get(policy.id)
              const isSimulatedWinner =
                simulation.matchedPolicy?.id === policy.id

              return (
                <TableRow
                  key={policy.id}
                  className={isSimulatedWinner ? 'bg-primary/5' : undefined}
                >
                  <TableCell className='font-mono text-xs'>
                    {evalRank ? (
                      <Badge variant='outline' className='font-mono text-xs'>
                        #{evalRank}
                      </Badge>
                    ) : (
                      <span className='text-muted-foreground'>—</span>
                    )}
                  </TableCell>
                  <TableCell>
                    <div className='flex items-center gap-2'>
                      <code className='font-mono text-xs font-medium'>
                        {policy.model_pattern}
                      </code>
                      {isSimulatedWinner ? (
                        <Badge variant='default' className='text-[10px]'>
                          {t('Matched')}
                        </Badge>
                      ) : null}
                    </div>
                  </TableCell>
                  <TableCell>
                    <Badge variant='outline' className='font-normal'>
                      {formatMatchTypeLabel(policy.match_type)}
                    </Badge>
                  </TableCell>
                  <TableCell>{renderSourceBadges(sources)}</TableCell>
                  <TableCell className='text-xs'>
                    {formatConsumeBehaviorLabel(sources, order)}
                  </TableCell>
                  <TableCell className='font-mono text-xs tabular-nums'>
                    {policy.priority}
                  </TableCell>
                  <TableCell>
                    {canWrite ? (
                      <div className='flex items-center gap-2'>
                        <Switch
                          checked={policy.enabled}
                          disabled={togglingPolicyId === policy.id}
                          aria-label={t('Toggle policy {{pattern}}', {
                            pattern: policy.model_pattern,
                            interpolation: { escapeValue: false },
                          })}
                          onCheckedChange={(checked) =>
                            togglePolicyMutation.mutate({
                              policy,
                              enabled: Boolean(checked),
                            })
                          }
                        />
                        <span className='text-muted-foreground text-xs'>
                          {policy.enabled ? t('Enabled') : t('Disabled')}
                        </span>
                      </div>
                    ) : (
                      <Badge variant={policy.enabled ? 'default' : 'secondary'}>
                        {policy.enabled ? t('Enabled') : t('Disabled')}
                      </Badge>
                    )}
                  </TableCell>
                  <TableCell className='text-right'>
                    <div className='flex justify-end gap-1'>
                      <Button
                        type='button'
                        variant='ghost'
                        size='xs'
                        title={t('Test in simulator')}
                        onClick={() =>
                          setSimulatorModel(samplePatternForSimulator(policy))
                        }
                      >
                        <FlaskConical className='size-3.5' />
                      </Button>
                      {canWrite ? (
                        <>
                          <Button
                            type='button'
                            variant='ghost'
                            size='xs'
                            title={t('Duplicate')}
                            onClick={() => openDuplicateDialog(policy)}
                          >
                            <Copy className='size-3.5' />
                          </Button>
                          <Button
                            type='button'
                            variant='ghost'
                            size='xs'
                            title={t('Edit')}
                            onClick={() => openEditDialog(policy)}
                          >
                            <Pencil className='size-3.5' />
                          </Button>
                          <Button
                            type='button'
                            variant='ghost'
                            size='xs'
                            className='text-destructive hover:text-destructive'
                            title={t('Delete')}
                            onClick={() => setDeleteTarget(policy)}
                          >
                            <Trash2 className='size-3.5' />
                          </Button>
                        </>
                      ) : null}
                    </div>
                  </TableCell>
                </TableRow>
              )
            })}
          </TableBody>
        </Table>
      </div>
    )
  }

  return (
    <div className='flex flex-col gap-4'>
      <SettingsPageTitleStatusPortal>
        <Badge variant='outline' className='font-normal'>
          {t('{{active}} / {{total}} active', {
            active: stats.enabledCount,
            total: stats.total,
          })}
        </Badge>
      </SettingsPageTitleStatusPortal>

      <SettingsPageActionsPortal>
        <Button
          type='button'
          variant='outline'
          size='sm'
          disabled={policiesQuery.isFetching}
          onClick={() => {
            void policiesQuery.refetch()
          }}
        >
          {policiesQuery.isFetching ? (
            <Spinner className='mr-1.5 size-3.5' />
          ) : (
            <RefreshCw className='mr-1.5 size-3.5' />
          )}
          {t('Refresh')}
        </Button>
        {canWrite ? (
          <Button type='button' size='sm' onClick={openCreateDialog}>
            <Plus className='mr-1.5 size-4' />
            {t('Create policy')}
          </Button>
        ) : null}
      </SettingsPageActionsPortal>

      <div className='grid gap-3 sm:grid-cols-2 xl:grid-cols-4'>
        <Card className='py-3'>
          <CardContent className='px-4 py-0'>
            <div className='text-muted-foreground text-xs'>
              {t('Active Policies')}
            </div>
            <div className='mt-1 flex items-baseline gap-1.5'>
              <span className='font-mono text-xl font-semibold'>
                {stats.enabledCount}
              </span>
              <span className='text-muted-foreground text-xs'>
                / {stats.total} {t('configured')}
              </span>
            </div>
          </CardContent>
        </Card>

        <Card className='py-3'>
          <CardContent className='px-4 py-0'>
            <div className='text-muted-foreground text-xs'>
              {t('Paid-Only Protected Rules')}
            </div>
            <div className='mt-1 flex items-baseline gap-1.5'>
              <span className='font-mono text-xl font-semibold'>
                {stats.paidOnlyCount}
              </span>
              <span className='text-muted-foreground text-xs'>
                {t('blocks gift abuse')}
              </span>
            </div>
          </CardContent>
        </Card>

        <Card className='py-3'>
          <CardContent className='px-4 py-0'>
            <div className='text-muted-foreground text-xs'>
              {t('Gift-Enabled Rules')}
            </div>
            <div className='mt-1 flex items-baseline gap-1.5'>
              <span className='font-mono text-xl font-semibold'>
                {stats.giftAllowedCount}
              </span>
              <span className='text-muted-foreground text-xs'>
                {t('allows trial credits')}
              </span>
            </div>
          </CardContent>
        </Card>

        <Card className='py-3'>
          <CardContent className='px-4 py-0'>
            <div className='text-muted-foreground text-xs'>
              {t('Unmatched Model Fallback')}
            </div>
            <div className='mt-1.5 flex items-center gap-1.5'>
              <Badge variant='secondary' className='text-xs'>
                {t('Gift + Paid')}
              </Badge>
              <span className='text-muted-foreground text-xs'>
                ({t('Gift first')})
              </span>
            </div>
          </CardContent>
        </Card>
      </div>

      <Card>
        <CardHeader className='gap-3 border-b pb-3'>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <div className='flex items-center gap-2'>
              <FlaskConical className='text-primary size-4' />
              <CardTitle className='text-sm font-semibold'>
                {t('Effective Policy Simulator')}
              </CardTitle>
            </div>
            <details className='text-xs'>
              <summary className='text-muted-foreground hover:text-foreground inline-flex cursor-pointer items-center gap-1 select-none'>
                <Info className='size-3.5' />
                <span>{t('Precedence & tie-break rules')}</span>
              </summary>
              <div className='bg-muted/40 text-muted-foreground mt-2 max-w-xl space-y-1 rounded-md border p-2.5 text-xs'>
                <p>
                  {t(
                    '1. Only enabled policies participate. Higher priority number always wins first.'
                  )}
                </p>
                <p>
                  {t(
                    '2. Equal priority prefers Exact match > Prefix match > Wildcard match, then longer pattern length.'
                  )}
                </p>
                <p>
                  {t(
                    '3. Unmatched models default to allowing Gift + Paid quota, consuming Gift first.'
                  )}
                </p>
              </div>
            </details>
          </div>

          <div className='grid gap-3 lg:grid-cols-[minmax(260px,360px)_minmax(0,1fr)] lg:items-start'>
            <MoziaModelPicker
              id='mozia-quota-policy-simulator-input'
              value={simulatorModel}
              models={catalogModels}
              placeholder={t('Pick or enter a model ID to test resolution...')}
              onChange={setSimulatorModel}
            />
            {renderSimulatorResult()}
          </div>
        </CardHeader>

        <CardContent className='space-y-4 pt-4'>
          <div
            role='search'
            className='flex flex-col gap-3 xl:flex-row xl:items-center xl:justify-between'
          >
            <div className='flex flex-wrap items-center gap-2'>
              <div className='bg-muted inline-flex rounded-lg p-0.5'>
                {(
                  [
                    { value: 'all', label: t('All Sources') },
                    { value: 'paid_only', label: t('Paid Only') },
                    { value: 'gift_allowed', label: t('Gift Allowed') },
                  ] as const
                ).map((item) => (
                  <button
                    key={item.value}
                    type='button'
                    onClick={() => setSourceFilter(item.value)}
                    className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors ${
                      sourceFilter === item.value
                        ? 'bg-background text-foreground shadow-xs'
                        : 'text-muted-foreground hover:text-foreground'
                    }`}
                  >
                    {item.label}
                  </button>
                ))}
              </div>

              <div className='flex flex-wrap items-center gap-1'>
                {(
                  [
                    { value: 'all', label: t('All Types') },
                    { value: 'exact', label: t('Exact') },
                    { value: 'prefix', label: t('Prefix') },
                    { value: 'wildcard', label: t('Wildcard') },
                  ] as const
                ).map((item) => (
                  <Button
                    key={item.value}
                    type='button'
                    size='xs'
                    variant={matchFilter === item.value ? 'secondary' : 'ghost'}
                    onClick={() => setMatchFilter(item.value)}
                  >
                    {item.label}
                  </Button>
                ))}
              </div>

              <div className='flex flex-wrap items-center gap-1'>
                {(
                  [
                    { value: 'all', label: t('All Status') },
                    { value: 'enabled', label: t('Enabled') },
                    { value: 'disabled', label: t('Disabled') },
                  ] as const
                ).map((item) => (
                  <Button
                    key={item.value}
                    type='button'
                    size='xs'
                    variant={
                      statusFilter === item.value ? 'secondary' : 'ghost'
                    }
                    onClick={() => setStatusFilter(item.value)}
                  >
                    {item.label}
                  </Button>
                ))}
              </div>
            </div>

            <div className='relative w-full xl:w-72'>
              <Search className='text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2' />
              <Input
                type='search'
                value={searchQuery}
                autoCorrect='off'
                autoCapitalize='none'
                spellCheck={false}
                className='h-8 pl-8 text-xs'
                placeholder={t('Filter by model pattern...')}
                aria-label={t('Filter by model pattern...')}
                onChange={(e) => setSearchQuery(e.target.value)}
              />
            </div>
          </div>

          {renderPolicyTableBody()}
        </CardContent>
      </Card>

      <QuotaPolicyDialog
        open={dialogOpen}
        form={form}
        saving={savePolicyMutation.isPending}
        models={catalogModels}
        onOpenChange={setDialogOpen}
        onFormChange={setForm}
        onSubmit={submitPolicy}
      />

      <ConfirmDialog
        open={deleteTarget !== null}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null)
        }}
        destructive
        isLoading={deletePolicyMutation.isPending}
        title={t('Delete quota policy?')}
        desc={t('This policy will stop affecting model quota source checks.')}
        confirmText={t('Delete')}
        handleConfirm={() => {
          if (deleteTarget) deletePolicyMutation.mutate(deleteTarget.id)
        }}
      />
    </div>
  )
}

export function MoziaQuotaPoliciesPage() {
  const { t } = useTranslation()
  const [actionsContainer, setActionsContainer] =
    useState<HTMLDivElement | null>(null)
  const [titleStatusContainer, setTitleStatusContainer] =
    useState<HTMLSpanElement | null>(null)

  return (
    <SettingsPageProvider
      actionsContainer={actionsContainer}
      titleStatusContainer={titleStatusContainer}
    >
      <SectionPageLayout>
        <SectionPageLayout.Title>
          <span className='inline-flex max-w-full min-w-0 items-center gap-2 align-middle'>
            <span className='truncate'>{t('Mozia Model Quota Policies')}</span>
            <span
              ref={setTitleStatusContainer}
              className='inline-flex min-w-0 shrink-0 items-center'
            />
          </span>
        </SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          <div
            ref={setActionsContainer}
            className='flex flex-wrap items-center justify-end gap-2'
          />
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <MoziaQuotaPolicySection />
        </SectionPageLayout.Content>
      </SectionPageLayout>
    </SettingsPageProvider>
  )
}
