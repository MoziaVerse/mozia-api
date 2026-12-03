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
import { ArrowRightLeft, RefreshCw } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { SettingsSection } from '@/features/system-settings/components/settings-section'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { handleServerError } from '@/lib/handle-server-error'
import { useAuthStore } from '@/stores/auth-store'

import {
  getMoziaTaskPluginChannelMigrationPreview,
  migrateMoziaTaskPluginChannels,
} from './api'

function formatLegacyChannelType(channelType: number) {
  switch (channelType) {
    case 204:
      return '204 (Seedance)'
    case 206:
      return '206 (Artsapi)'
    case 207:
      return '207 (MoziaH3)'
    case 208:
      return '208 (MoziaH3-VDN)'
    default:
      return String(channelType)
  }
}

export function MoziaTaskPluginChannelMigrationSection() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const user = useAuthStore((state) => state.auth.user)
  const canWrite = hasPermission(
    user,
    ADMIN_PERMISSION_RESOURCES.CHANNEL,
    ADMIN_PERMISSION_ACTIONS.WRITE
  )
  const [confirmTarget, setConfirmTarget] = useState<'all' | number | null>(
    null
  )

  const previewQuery = useQuery({
    queryKey: ['mozia-task-plugin-channel-migration-preview'],
    queryFn: getMoziaTaskPluginChannelMigrationPreview,
  })

  const migrateMutation = useMutation({
    mutationFn: (channelIds?: number[]) =>
      migrateMoziaTaskPluginChannels({
        channel_ids: channelIds,
        dry_run: false,
      }),
    onSuccess: (result) => {
      toast.success(
        t('Migrated {{count}} legacy task channels to Task Plugin (61)', {
          count: result.migrated_count,
        })
      )
      setConfirmTarget(null)
      void queryClient.invalidateQueries({
        queryKey: ['mozia-task-plugin-channel-migration-preview'],
      })
      void queryClient.invalidateQueries({ queryKey: ['channels'] })
      void queryClient.invalidateQueries({ queryKey: ['model-pricing'] })
    },
    onError: (error) => handleServerError(error),
  })

  if (previewQuery.isLoading) {
    return <LoadingState />
  }

  if (previewQuery.isError) {
    return (
      <ErrorState
        description={previewQuery.error.message}
        onRetry={() => void previewQuery.refetch()}
      />
    )
  }

  const items = previewQuery.data?.items ?? []

  return (
    <SettingsSection title={t('Task Plugin Channel Migration')}>
      <div className='text-muted-foreground text-sm'>
        {t(
          'Gradually convert legacy Mozia video task channels (204 Seedance, 206 Artsapi, 207 MoziaH3) into upstream Task Plugin channels (type 61) so their models use unified plugin billing expressions.'
        )}
      </div>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <div className='text-sm font-medium'>
          {t('Remaining legacy task channels: {{count}}', {
            count: previewQuery.data?.candidate_count ?? 0,
          })}
        </div>
        <div className='flex items-center gap-2'>
          <Button
            type='button'
            variant='outline'
            size='sm'
            disabled={previewQuery.isFetching || migrateMutation.isPending}
            onClick={() => void previewQuery.refetch()}
          >
            <RefreshCw data-icon='inline-start' />
            {t('Refresh')}
          </Button>
          {canWrite && items.length > 0 && (
            <Button
              type='button'
              size='sm'
              disabled={migrateMutation.isPending}
              onClick={() => setConfirmTarget('all')}
            >
              <ArrowRightLeft data-icon='inline-start' />
              {t('Migrate all remaining channels')}
            </Button>
          )}
        </div>
      </div>

      <div className='rounded-lg border'>
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{t('Channel')}</TableHead>
              <TableHead>{t('Legacy type')}</TableHead>
              <TableHead>{t('Target plugin')}</TableHead>
              <TableHead>{t('Base URL')}</TableHead>
              <TableHead>{t('Models')}</TableHead>
              <TableHead className='w-32 text-right'>{t('Actions')}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.map((item) => (
              <TableRow key={item.channel_id}>
                <TableCell className='font-medium'>
                  {item.name || `#${item.channel_id}`}{' '}
                  <span className='text-muted-foreground text-xs'>
                    (#{item.channel_id})
                  </span>
                </TableCell>
                <TableCell>{formatLegacyChannelType(item.from_type)}</TableCell>
                <TableCell>
                  <Badge variant='secondary'>
                    61 · {item.task_plugin_key ?? '—'}
                  </Badge>
                </TableCell>
                <TableCell className='max-w-[240px] truncate text-xs'>
                  {item.base_url || '—'}
                  {item.base_url_backfilled && (
                    <Badge variant='outline' className='ml-2'>
                      {t('Auto-backfill')}
                    </Badge>
                  )}
                </TableCell>
                <TableCell className='max-w-[260px] truncate text-xs'>
                  {(item.models ?? []).join(', ') || '—'}
                </TableCell>
                <TableCell className='text-right'>
                  {canWrite && (
                    <Button
                      type='button'
                      variant='outline'
                      size='sm'
                      disabled={migrateMutation.isPending}
                      onClick={() => setConfirmTarget(item.channel_id)}
                    >
                      {t('Migrate')}
                    </Button>
                  )}
                </TableCell>
              </TableRow>
            ))}
            {items.length === 0 && (
              <TableRow>
                <TableCell
                  colSpan={6}
                  className='text-muted-foreground py-10 text-center'
                >
                  {t(
                    'All legacy Mozia task channels have already been migrated to Task Plugin (61).'
                  )}
                </TableCell>
              </TableRow>
            )}
          </TableBody>
        </Table>
      </div>

      <ConfirmDialog
        open={confirmTarget !== null}
        onOpenChange={(open) => {
          if (!open) setConfirmTarget(null)
        }}
        title={
          confirmTarget === 'all'
            ? t('Migrate all remaining legacy task channels?')
            : t('Migrate channel #{{id}} to Task Plugin (61)?', {
                id: confirmTarget ?? 0,
              })
        }
        desc={t(
          'Channel abilities, routing aliases, and model pricing plugin bindings will refresh immediately without interrupting historical task queries.'
        )}
        isLoading={migrateMutation.isPending}
        handleConfirm={() => {
          if (confirmTarget === 'all') {
            migrateMutation.mutate(undefined)
          } else if (typeof confirmTarget === 'number') {
            migrateMutation.mutate([confirmTarget])
          }
        }}
        confirmText={t('Migrate')}
      />
    </SettingsSection>
  )
}
