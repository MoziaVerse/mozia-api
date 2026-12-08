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
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { SettingsCard } from '@/features/system-settings/components/settings-card'
import { SettingsSection } from '@/features/system-settings/components/settings-section'
import { toIntlLocale } from '@/i18n/languages'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  createMoziaPriceBook,
  deleteMoziaPriceBook,
  deleteMoziaPriceBookItem,
  deleteMoziaUserPriceBookBinding,
  deleteMoziaUserPriceOverride,
  getMoziaPriceBooks,
  getMoziaUserPriceBookBindings,
  getMoziaUserPriceOverrides,
  saveMoziaPriceBookItem,
  saveMoziaUserPriceBookBinding,
  saveMoziaUserPriceOverride,
  updateMoziaPriceBook,
} from './api'
import {
  PriceBookDialog,
  PriceBookItemDialog,
  UserPriceBookBindingDialog,
  UserPriceOverrideDialog,
} from './components/price-book-dialogs'
import {
  formatOfficialDiscountPercentage,
  type PriceBookFormValues,
  type PriceBookItemFormValues,
  type UserPriceBookBindingFormValues,
  type UserPriceOverrideFormValues,
} from './lib/price-book-schema'
import type {
  MoziaPriceBook,
  MoziaPriceBookItem,
  MoziaUserPriceBookBinding,
  MoziaUserPriceOverride,
} from './types'

const priceBooksQueryKey = ['mozia', 'price-books'] as const
const priceBindingsQueryKey = ['mozia', 'price-book-bindings'] as const
const priceOverridesQueryKey = ['mozia', 'user-price-overrides'] as const

function toLocalDateTimeInput(unixSeconds: number): string {
  if (!unixSeconds || unixSeconds <= 0) return ''
  const date = new Date(unixSeconds * 1000)
  const offsetMs = date.getTimezoneOffset() * 60 * 1000
  return new Date(date.getTime() - offsetMs).toISOString().slice(0, 16)
}

function fromLocalDateTimeInput(raw: string): number {
  if (!raw.trim()) return 0
  const parsed = Date.parse(raw)
  return Number.isFinite(parsed) && parsed > 0 ? Math.floor(parsed / 1000) : 0
}

export function MoziaPriceBooksSection() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const queryClient = useQueryClient()
  const user = useAuthStore((s) => s.auth.user)

  const canReadBooks =
    user?.role === ROLE.SUPER_ADMIN ||
    hasPermission(
      user,
      ADMIN_PERMISSION_RESOURCES.MODEL_PRICING,
      ADMIN_PERMISSION_ACTIONS.READ
    )
  const canWriteBooks =
    user?.role === ROLE.SUPER_ADMIN ||
    hasPermission(
      user,
      ADMIN_PERMISSION_RESOURCES.MODEL_PRICING,
      ADMIN_PERMISSION_ACTIONS.WRITE
    )
  const canReadUserPricing =
    user?.role === ROLE.SUPER_ADMIN ||
    hasPermission(
      user,
      ADMIN_PERMISSION_RESOURCES.USER_RATIO,
      ADMIN_PERMISSION_ACTIONS.READ
    )
  const canWriteUserPricing =
    user?.role === ROLE.SUPER_ADMIN ||
    hasPermission(
      user,
      ADMIN_PERMISSION_RESOURCES.USER_RATIO,
      ADMIN_PERMISSION_ACTIONS.WRITE
    )

  const [selectedBookId, setSelectedBookId] = useState<number | null>(null)
  const [bookDialogOpen, setBookDialogOpen] = useState(false)
  const [editingBook, setEditingBook] = useState<MoziaPriceBook | null>(null)
  const [deletingBook, setDeletingBook] = useState<MoziaPriceBook | null>(null)

  const [itemDialogOpen, setItemDialogOpen] = useState(false)
  const [editingItem, setEditingItem] = useState<MoziaPriceBookItem | null>(
    null
  )
  const [deletingItem, setDeletingItem] = useState<MoziaPriceBookItem | null>(
    null
  )

  const [bindingDialogOpen, setBindingDialogOpen] = useState(false)
  const [deletingBinding, setDeletingBinding] =
    useState<MoziaUserPriceBookBinding | null>(null)

  const [overrideDialogOpen, setOverrideDialogOpen] = useState(false)
  const [editingOverride, setEditingOverride] =
    useState<MoziaUserPriceOverride | null>(null)
  const [deletingOverride, setDeletingOverride] =
    useState<MoziaUserPriceOverride | null>(null)

  const booksQuery = useQuery({
    queryKey: priceBooksQueryKey,
    queryFn: getMoziaPriceBooks,
    enabled: canReadBooks,
  })
  const bindingsQuery = useQuery({
    queryKey: priceBindingsQueryKey,
    queryFn: getMoziaUserPriceBookBindings,
    enabled: canReadUserPricing,
  })
  const overridesQuery = useQuery({
    queryKey: priceOverridesQueryKey,
    queryFn: getMoziaUserPriceOverrides,
    enabled: canReadUserPricing,
  })

  const books = useMemo(() => booksQuery.data ?? [], [booksQuery.data])
  const selectedBook = useMemo(() => {
    if (books.length === 0) return null
    if (selectedBookId !== null) {
      const found = books.find((b) => b.id === selectedBookId)
      if (found) return found
    }
    return books[0] ?? null
  }, [books, selectedBookId])

  const saveBookMutation = useMutation({
    mutationFn: async (values: PriceBookFormValues) => {
      if (editingBook) {
        return updateMoziaPriceBook(editingBook.id, values)
      }
      return createMoziaPriceBook(values)
    },
    onSuccess: (saved) => {
      void queryClient.invalidateQueries({ queryKey: priceBooksQueryKey })
      setSelectedBookId(saved.id)
      setBookDialogOpen(false)
      setEditingBook(null)
      toast.success(t('Price book saved'))
    },
    onError: (err) => handleServerError(err),
  })

  const deleteBookMutation = useMutation({
    mutationFn: (id: number) => deleteMoziaPriceBook(id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: priceBooksQueryKey })
      void queryClient.invalidateQueries({ queryKey: priceBindingsQueryKey })
      setDeletingBook(null)
      toast.success(t('Price book deleted'))
    },
    onError: (err) => handleServerError(err),
  })

  const saveItemMutation = useMutation({
    mutationFn: async (values: PriceBookItemFormValues) => {
      if (!selectedBook) throw new Error('No price book selected')
      return saveMoziaPriceBookItem(selectedBook.id, {
        model_name: values.model_name,
        mode: values.mode,
        official_discount: values.official_discount,
        currency: values.mode === 'custom_expr' ? values.currency : '',
        custom_expr: values.mode === 'custom_expr' ? values.custom_expr : '',
        note: values.note,
      })
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: priceBooksQueryKey })
      setItemDialogOpen(false)
      setEditingItem(null)
      toast.success(t('Model price rule saved'))
    },
    onError: (err) => handleServerError(err),
  })

  const deleteItemMutation = useMutation({
    mutationFn: async (item: MoziaPriceBookItem) =>
      deleteMoziaPriceBookItem(item.price_book_id, item.model_name),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: priceBooksQueryKey })
      setDeletingItem(null)
      toast.success(t('Model price rule deleted'))
    },
    onError: (err) => handleServerError(err),
  })

  const saveBindingMutation = useMutation({
    mutationFn: (values: UserPriceBookBindingFormValues) =>
      saveMoziaUserPriceBookBinding(values),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: priceBindingsQueryKey })
      void queryClient.invalidateQueries({ queryKey: priceBooksQueryKey })
      setBindingDialogOpen(false)
      toast.success(t('User price book binding saved'))
    },
    onError: (err) => handleServerError(err),
  })

  const deleteBindingMutation = useMutation({
    mutationFn: (userId: number) => deleteMoziaUserPriceBookBinding(userId),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: priceBindingsQueryKey })
      void queryClient.invalidateQueries({ queryKey: priceBooksQueryKey })
      setDeletingBinding(null)
      toast.success(t('User price book binding removed'))
    },
    onError: (err) => handleServerError(err),
  })

  const saveOverrideMutation = useMutation({
    mutationFn: (values: UserPriceOverrideFormValues) =>
      saveMoziaUserPriceOverride({
        user_id: values.user_id,
        model_name: values.model_name,
        official_discount: values.official_discount,
        source: values.source,
        expires_at: fromLocalDateTimeInput(values.expires_at_input),
        note: values.note,
      }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: priceOverridesQueryKey })
      setOverrideDialogOpen(false)
      setEditingOverride(null)
      toast.success(t('User price override saved'))
    },
    onError: (err) => handleServerError(err),
  })

  const deleteOverrideMutation = useMutation({
    mutationFn: (item: MoziaUserPriceOverride) =>
      deleteMoziaUserPriceOverride(item),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: priceOverridesQueryKey })
      setDeletingOverride(null)
      toast.success(t('User price override deleted'))
    },
    onError: (err) => handleServerError(err),
  })

  const bookDefaults: PriceBookFormValues = editingBook
    ? {
        code: editingBook.code,
        name: editingBook.name,
        default_official_discount: editingBook.default_official_discount,
        description: editingBook.description,
        enabled: editingBook.enabled,
      }
    : {
        code: '',
        name: '',
        default_official_discount: 0.9,
        description: '',
        enabled: true,
      }

  const itemDefaults: PriceBookItemFormValues = editingItem
    ? {
        model_name: editingItem.model_name,
        mode: editingItem.mode,
        official_discount:
          editingItem.mode === 'official_discount'
            ? editingItem.official_discount
            : 1,
        currency: editingItem.currency === 'USD' ? 'USD' : 'CNY',
        custom_expr: editingItem.custom_expr,
        note: editingItem.note,
      }
    : {
        model_name: '',
        mode: 'official_discount',
        official_discount: selectedBook?.default_official_discount ?? 0.85,
        currency: 'CNY',
        custom_expr: '',
        note: '',
      }

  const bindingDefaults: UserPriceBookBindingFormValues = {
    user_id: 0,
    price_book_id:
      books.find((b) => !b.is_default)?.id ?? selectedBook?.id ?? 0,
    note: '',
  }

  const overrideDefaults: UserPriceOverrideFormValues = editingOverride
    ? {
        user_id: editingOverride.user_id,
        model_name: editingOverride.model_name,
        official_discount: editingOverride.official_discount,
        source: editingOverride.source,
        expires_at_input: toLocalDateTimeInput(editingOverride.expires_at),
        note: editingOverride.note,
      }
    : {
        user_id: 0,
        model_name: '',
        official_discount: 0.8,
        source: 'manual',
        expires_at_input: '',
        note: '',
      }

  const formatExpiry = (unixSeconds: number) => {
    if (!unixSeconds || unixSeconds <= 0) return t('Never expires')
    return new Intl.DateTimeFormat(locale, {
      dateStyle: 'medium',
      timeStyle: 'short',
    }).format(new Date(unixSeconds * 1000))
  }

  const overrides = overridesQuery.data ?? []
  const renderOverridesContent = () => {
    if (overridesQuery.isLoading) {
      return (
        <div className='flex justify-center py-6'>
          <Spinner className='size-6' />
        </div>
      )
    }
    if (overrides.length === 0) {
      return (
        <p className='text-muted-foreground text-sm'>
          {t('No active user price overrides.')}
        </p>
      )
    }
    return (
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>{t('User ID')}</TableHead>
            <TableHead>{t('Username')}</TableHead>
            <TableHead>{t('Model')}</TableHead>
            <TableHead>{t('Official Discount')}</TableHead>
            <TableHead>{t('Source')}</TableHead>
            <TableHead>{t('Expires At')}</TableHead>
            <TableHead className='text-right'>{t('Actions')}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {overrides.map((ov) => (
            <TableRow key={ov.id}>
              <TableCell>{ov.user_id}</TableCell>
              <TableCell>{ov.username || '—'}</TableCell>
              <TableCell className='font-mono text-xs'>
                {ov.model_name}
              </TableCell>
              <TableCell>
                {ov.official_discount} (
                {formatOfficialDiscountPercentage(ov.official_discount)})
              </TableCell>
              <TableCell className='font-mono text-xs'>
                {ov.source || 'manual'}
              </TableCell>
              <TableCell className='text-xs'>
                {formatExpiry(ov.expires_at)}
              </TableCell>
              <TableCell className='text-right'>
                {canWriteUserPricing ? (
                  <div className='flex justify-end gap-2'>
                    <Button
                      variant='outline'
                      size='sm'
                      onClick={() => {
                        setEditingOverride(ov)
                        setOverrideDialogOpen(true)
                      }}
                    >
                      {t('Edit')}
                    </Button>
                    <Button
                      variant='destructive'
                      size='sm'
                      onClick={() => setDeletingOverride(ov)}
                    >
                      {t('Delete')}
                    </Button>
                  </div>
                ) : null}
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    )
  }

  return (
    <SettingsSection title={t('Price Books & Discounts')}>
      {canReadBooks ? (
        <SettingsCard
          title={t('Price Books')}
          description={t(
            'All discounts are anchored to 100% vendor official pricing (1.0x). Unbound direct customers automatically use the platform default price book.'
          )}
        >
          <div className='flex flex-col gap-4'>
            <div className='flex items-center justify-between'>
              <span className='text-muted-foreground text-sm'>
                {t(
                  'Select a price book below to inspect or override per-model rules.'
                )}
              </span>
              {canWriteBooks ? (
                <Button
                  size='sm'
                  onClick={() => {
                    setEditingBook(null)
                    setBookDialogOpen(true)
                  }}
                >
                  {t('Create price book')}
                </Button>
              ) : null}
            </div>

            {booksQuery.isLoading ? (
              <div className='flex justify-center py-6'>
                <Spinner className='size-6' />
              </div>
            ) : (
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{t('Price Book Name')}</TableHead>
                    <TableHead>{t('Price Book Code')}</TableHead>
                    <TableHead>{t('Default Official Discount')}</TableHead>
                    <TableHead>{t('Model Rules')}</TableHead>
                    <TableHead>{t('Bound Users')}</TableHead>
                    <TableHead>{t('Status')}</TableHead>
                    <TableHead className='text-right'>{t('Actions')}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {books.map((book) => (
                    <TableRow
                      key={book.id}
                      data-state={
                        selectedBook?.id === book.id ? 'selected' : undefined
                      }
                      className='cursor-pointer'
                      onClick={() => setSelectedBookId(book.id)}
                    >
                      <TableCell className='font-medium'>
                        <div className='flex items-center gap-2'>
                          <span>{book.name}</span>
                          {book.is_default ? (
                            <Badge variant='secondary'>{t('Default')}</Badge>
                          ) : null}
                        </div>
                      </TableCell>
                      <TableCell className='font-mono text-xs'>
                        {book.code}
                      </TableCell>
                      <TableCell>
                        {book.default_official_discount} (
                        {formatOfficialDiscountPercentage(
                          book.default_official_discount
                        )}
                        )
                      </TableCell>
                      <TableCell>{book.items.length}</TableCell>
                      <TableCell>
                        {book.is_default
                          ? t('All unbound direct users')
                          : book.bound_users}
                      </TableCell>
                      <TableCell>
                        <Badge variant={book.enabled ? 'default' : 'outline'}>
                          {book.enabled ? t('Enabled') : t('Disabled')}
                        </Badge>
                      </TableCell>
                      <TableCell className='text-right'>
                        {canWriteBooks ? (
                          <div
                            className='flex justify-end gap-2'
                            onClick={(e) => e.stopPropagation()}
                          >
                            <Button
                              variant='outline'
                              size='sm'
                              onClick={() => {
                                setEditingBook(book)
                                setBookDialogOpen(true)
                              }}
                            >
                              {t('Edit')}
                            </Button>
                            {!book.is_default ? (
                              <Button
                                variant='destructive'
                                size='sm'
                                onClick={() => setDeletingBook(book)}
                              >
                                {t('Delete')}
                              </Button>
                            ) : null}
                          </div>
                        ) : null}
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            )}

            {selectedBook ? (
              <div className='mt-2 rounded-lg border p-4'>
                <div className='mb-3 flex items-center justify-between'>
                  <div>
                    <h4 className='text-sm font-semibold'>
                      {selectedBook.name} — {t('Model Rules')}
                    </h4>
                    <p className='text-muted-foreground text-xs'>
                      {t(
                        'Models without a specific rule automatically use this price book default official discount.'
                      )}
                    </p>
                  </div>
                  {canWriteBooks ? (
                    <Button
                      size='sm'
                      variant='outline'
                      onClick={() => {
                        setEditingItem(null)
                        setItemDialogOpen(true)
                      }}
                    >
                      {t('Add model price rule')}
                    </Button>
                  ) : null}
                </div>
                {selectedBook.items.length === 0 ? (
                  <p className='text-muted-foreground py-3 text-sm'>
                    {t('No per-model overrides configured in this price book.')}
                  </p>
                ) : (
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>{t('Model')}</TableHead>
                        <TableHead>{t('Pricing Mode')}</TableHead>
                        <TableHead>{t('Rule Value')}</TableHead>
                        <TableHead>{t('Note')}</TableHead>
                        <TableHead className='text-right'>
                          {t('Actions')}
                        </TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {selectedBook.items.map((item) => (
                        <TableRow key={item.id}>
                          <TableCell className='font-mono text-xs'>
                            {item.model_name}
                          </TableCell>
                          <TableCell>
                            <Badge variant='outline'>
                              {item.mode === 'custom_expr'
                                ? t('Custom Billing Expression')
                                : t('Official Discount Factor')}
                            </Badge>
                          </TableCell>
                          <TableCell className='font-mono text-xs'>
                            {item.mode === 'custom_expr'
                              ? `${item.currency}: ${item.custom_expr}`
                              : `${item.official_discount} (${formatOfficialDiscountPercentage(item.official_discount)})`}
                          </TableCell>
                          <TableCell className='text-muted-foreground text-xs'>
                            {item.note || '—'}
                          </TableCell>
                          <TableCell className='text-right'>
                            {canWriteBooks ? (
                              <div className='flex justify-end gap-2'>
                                <Button
                                  variant='outline'
                                  size='sm'
                                  onClick={() => {
                                    setEditingItem(item)
                                    setItemDialogOpen(true)
                                  }}
                                >
                                  {t('Edit')}
                                </Button>
                                <Button
                                  variant='destructive'
                                  size='sm'
                                  onClick={() => setDeletingItem(item)}
                                >
                                  {t('Delete')}
                                </Button>
                              </div>
                            ) : null}
                          </TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                )}
              </div>
            ) : null}
          </div>
        </SettingsCard>
      ) : null}

      {canReadUserPricing ? (
        <>
          <SettingsCard
            title={t('KA Customer Price Book Bindings')}
            description={t(
              'Bind direct enterprise users to dedicated price books. Removing a binding returns the user to the platform default price book.'
            )}
          >
            <div className='flex flex-col gap-4'>
              {canWriteUserPricing && books.length > 0 ? (
                <div className='flex justify-end'>
                  <Button
                    size='sm'
                    variant='outline'
                    onClick={() => setBindingDialogOpen(true)}
                  >
                    {t('Bind User to Price Book')}
                  </Button>
                </div>
              ) : null}
              {(bindingsQuery.data ?? []).length === 0 ? (
                <p className='text-muted-foreground text-sm'>
                  {t('No custom user price book bindings configured.')}
                </p>
              ) : (
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>{t('User ID')}</TableHead>
                      <TableHead>{t('Username')}</TableHead>
                      <TableHead>{t('Price Book')}</TableHead>
                      <TableHead>{t('Note')}</TableHead>
                      <TableHead className='text-right'>
                        {t('Actions')}
                      </TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {(bindingsQuery.data ?? []).map((b) => (
                      <TableRow key={b.id}>
                        <TableCell>{b.user_id}</TableCell>
                        <TableCell>{b.username || '—'}</TableCell>
                        <TableCell>
                          {b.price_book_name} ({b.price_book_code})
                        </TableCell>
                        <TableCell className='text-muted-foreground text-xs'>
                          {b.note || '—'}
                        </TableCell>
                        <TableCell className='text-right'>
                          {canWriteUserPricing ? (
                            <Button
                              variant='destructive'
                              size='sm'
                              onClick={() => setDeletingBinding(b)}
                            >
                              {t('Delete')}
                            </Button>
                          ) : null}
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              )}
            </div>
          </SettingsCard>

          <SettingsCard
            title={t('User Promotional & Scenario Pack Overrides')}
            description={t(
              'Per-user, per-model official discount entitlements with optional expiration. Billing takes MIN(price book, active override) and never compounds.'
            )}
          >
            <div className='flex flex-col gap-4'>
              {canWriteUserPricing ? (
                <div className='flex justify-end'>
                  <Button
                    size='sm'
                    onClick={() => {
                      setEditingOverride(null)
                      setOverrideDialogOpen(true)
                    }}
                  >
                    {t('Add user price override')}
                  </Button>
                </div>
              ) : null}
              {renderOverridesContent()}
            </div>
          </SettingsCard>
        </>
      ) : null}

      <PriceBookDialog
        open={bookDialogOpen}
        editing={editingBook !== null}
        isDefaultBook={Boolean(editingBook?.is_default)}
        pending={saveBookMutation.isPending}
        defaultValues={bookDefaults}
        onOpenChange={setBookDialogOpen}
        onSubmit={async (values) => {
          await saveBookMutation.mutateAsync(values)
        }}
      />

      <PriceBookItemDialog
        open={itemDialogOpen}
        editing={editingItem !== null}
        pending={saveItemMutation.isPending}
        defaultValues={itemDefaults}
        onOpenChange={setItemDialogOpen}
        onSubmit={async (values) => {
          await saveItemMutation.mutateAsync(values)
        }}
      />

      <UserPriceBookBindingDialog
        open={bindingDialogOpen}
        pending={saveBindingMutation.isPending}
        books={books}
        defaultValues={bindingDefaults}
        onOpenChange={setBindingDialogOpen}
        onSubmit={async (values) => {
          await saveBindingMutation.mutateAsync(values)
        }}
      />

      <UserPriceOverrideDialog
        open={overrideDialogOpen}
        editing={editingOverride !== null}
        pending={saveOverrideMutation.isPending}
        defaultValues={overrideDefaults}
        onOpenChange={setOverrideDialogOpen}
        onSubmit={async (values) => {
          await saveOverrideMutation.mutateAsync(values)
        }}
      />

      <ConfirmDialog
        open={deletingBook !== null}
        onOpenChange={(open) => {
          if (!open) setDeletingBook(null)
        }}
        destructive
        isLoading={deleteBookMutation.isPending}
        title={t('Delete price book')}
        desc={t(
          'Deleting this price book removes all its model rules and returns bound users to the platform default price book.'
        )}
        confirmText={t('Delete')}
        handleConfirm={() => {
          if (deletingBook) deleteBookMutation.mutate(deletingBook.id)
        }}
      />

      <ConfirmDialog
        open={deletingItem !== null}
        onOpenChange={(open) => {
          if (!open) setDeletingItem(null)
        }}
        destructive
        isLoading={deleteItemMutation.isPending}
        title={t('Delete model price rule')}
        desc={t(
          'This model will fall back to the price book default official discount.'
        )}
        confirmText={t('Delete')}
        handleConfirm={() => {
          if (deletingItem) deleteItemMutation.mutate(deletingItem)
        }}
      />

      <ConfirmDialog
        open={deletingBinding !== null}
        onOpenChange={(open) => {
          if (!open) setDeletingBinding(null)
        }}
        destructive
        isLoading={deleteBindingMutation.isPending}
        title={t('Remove user price book binding')}
        desc={t(
          'This user will immediately revert to the platform default price book.'
        )}
        confirmText={t('Delete')}
        handleConfirm={() => {
          if (deletingBinding) {
            deleteBindingMutation.mutate(deletingBinding.user_id)
          }
        }}
      />

      <ConfirmDialog
        open={deletingOverride !== null}
        onOpenChange={(open) => {
          if (!open) setDeletingOverride(null)
        }}
        destructive
        isLoading={deleteOverrideMutation.isPending}
        title={t('Delete user price override')}
        desc={t('Remove this user model price override immediately?')}
        confirmText={t('Delete')}
        handleConfirm={() => {
          if (deletingOverride) deleteOverrideMutation.mutate(deletingOverride)
        }}
      />
    </SettingsSection>
  )
}
