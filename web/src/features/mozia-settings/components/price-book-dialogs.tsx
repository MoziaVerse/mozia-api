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
import { zodResolver } from '@hookform/resolvers/zod'
import { useEffect, useMemo } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { FieldGroup } from '@/components/ui/field'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Spinner } from '@/components/ui/spinner'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'

import {
  createPriceBookItemSchema,
  createPriceBookSchema,
  createUserPriceBookBindingSchema,
  createUserPriceOverrideSchema,
  type PriceBookFormValues,
  type PriceBookItemFormValues,
  type UserPriceBookBindingFormValues,
  type UserPriceOverrideFormValues,
} from '../lib/price-book-schema'
import type { MoziaPriceBook, MoziaPriceBookItemMode } from '../types'

type PriceBookDialogProps = {
  open: boolean
  editing: boolean
  isDefaultBook: boolean
  pending: boolean
  defaultValues: PriceBookFormValues
  onOpenChange: (open: boolean) => void
  onSubmit: (values: PriceBookFormValues) => Promise<void>
}

export function PriceBookDialog(props: PriceBookDialogProps) {
  const { t } = useTranslation()
  const schema = useMemo(() => createPriceBookSchema(t), [t])
  const form = useForm<PriceBookFormValues>({
    resolver: zodResolver(schema),
    defaultValues: props.defaultValues,
  })

  useEffect(() => {
    if (props.open) {
      form.reset(props.defaultValues)
    }
  }, [form, props.defaultValues, props.open])

  return (
    <Dialog open={props.open} onOpenChange={props.onOpenChange}>
      <DialogContent className='sm:max-w-lg'>
        <DialogHeader>
          <DialogTitle>
            {props.editing ? t('Edit price book') : t('Create price book')}
          </DialogTitle>
          <DialogDescription>
            {t(
              'Configure an official-price discount schedule with a mandatory fallback factor for newly onboarded models.'
            )}
          </DialogDescription>
        </DialogHeader>
        <Form {...form}>
          <form onSubmit={form.handleSubmit(props.onSubmit)}>
            <FieldGroup>
              <div className='grid gap-4 sm:grid-cols-2'>
                <FormField
                  control={form.control}
                  name='code'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Price Book Code')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          disabled={props.isDefaultBook || props.pending}
                          placeholder='ka_enterprise'
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
                <FormField
                  control={form.control}
                  name='name'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Price Book Name')}</FormLabel>
                      <FormControl>
                        <Input {...field} disabled={props.pending} />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              </div>
              <FormField
                control={form.control}
                name='default_official_discount'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Default Official Discount')}</FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        type='number'
                        min={0.000001}
                        max={10}
                        step='any'
                        value={Number.isNaN(field.value) ? '' : field.value}
                        disabled={props.pending}
                        onChange={(event) =>
                          field.onChange(event.target.valueAsNumber)
                        }
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        '1 = 100% of vendor official price, 0.85 = 85% (8.5 fold).'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='description'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Description')}</FormLabel>
                    <FormControl>
                      <Textarea {...field} rows={2} disabled={props.pending} />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              {!props.isDefaultBook ? (
                <FormField
                  control={form.control}
                  name='enabled'
                  render={({ field }) => (
                    <FormItem className='flex items-center justify-between rounded-md border p-3'>
                      <FormLabel>{t('Enabled')}</FormLabel>
                      <FormControl>
                        <Switch
                          checked={field.value}
                          disabled={props.pending}
                          onCheckedChange={field.onChange}
                        />
                      </FormControl>
                    </FormItem>
                  )}
                />
              ) : null}
            </FieldGroup>
            <DialogFooter className='mt-6'>
              <Button
                type='button'
                variant='outline'
                disabled={props.pending}
                onClick={() => props.onOpenChange(false)}
              >
                {t('Cancel')}
              </Button>
              <Button type='submit' disabled={props.pending}>
                {props.pending ? <Spinner className='mr-2 size-4' /> : null}
                {t('Save')}
              </Button>
            </DialogFooter>
          </form>
        </Form>
      </DialogContent>
    </Dialog>
  )
}

type PriceBookItemDialogProps = {
  open: boolean
  editing: boolean
  pending: boolean
  defaultValues: PriceBookItemFormValues
  onOpenChange: (open: boolean) => void
  onSubmit: (values: PriceBookItemFormValues) => Promise<void>
}

export function PriceBookItemDialog(props: PriceBookItemDialogProps) {
  const { t } = useTranslation()
  const schema = useMemo(() => createPriceBookItemSchema(t), [t])
  const form = useForm<PriceBookItemFormValues>({
    resolver: zodResolver(schema),
    defaultValues: props.defaultValues,
  })
  const mode = useWatch({
    control: form.control,
    name: 'mode',
  })

  useEffect(() => {
    if (props.open) {
      form.reset(props.defaultValues)
    }
  }, [form, props.defaultValues, props.open])

  return (
    <Dialog open={props.open} onOpenChange={props.onOpenChange}>
      <DialogContent className='sm:max-w-lg'>
        <DialogHeader>
          <DialogTitle>
            {props.editing
              ? t('Edit model price rule')
              : t('Add model price rule')}
          </DialogTitle>
          <DialogDescription>
            {t(
              'Override one model inside this price book using an official discount factor or a custom billing expression.'
            )}
          </DialogDescription>
        </DialogHeader>
        <Form {...form}>
          <form onSubmit={form.handleSubmit(props.onSubmit)}>
            <FieldGroup>
              <FormField
                control={form.control}
                name='model_name'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Model')}</FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        disabled={props.editing || props.pending}
                        placeholder='deepseek-v3'
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='mode'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Pricing Mode')}</FormLabel>
                    <FormControl>
                      <Select<MoziaPriceBookItemMode>
                        value={field.value}
                        disabled={props.pending}
                        onValueChange={(val) => {
                          if (val) field.onChange(val)
                        }}
                      >
                        <SelectTrigger className='w-full'>
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectGroup>
                            <SelectItem value='official_discount'>
                              {t('Official Discount Factor')}
                            </SelectItem>
                            <SelectItem value='custom_expr'>
                              {t('Custom Billing Expression')}
                            </SelectItem>
                          </SelectGroup>
                        </SelectContent>
                      </Select>
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              {mode === 'official_discount' ? (
                <FormField
                  control={form.control}
                  name='official_discount'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Official Discount')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          type='number'
                          min={0.000001}
                          max={10}
                          step='any'
                          value={Number.isNaN(field.value) ? '' : field.value}
                          disabled={props.pending}
                          onChange={(event) =>
                            field.onChange(event.target.valueAsNumber)
                          }
                        />
                      </FormControl>
                      <FormDescription>
                        {t(
                          '1 = 100% of vendor official price, 0.85 = 85% (8.5 fold).'
                        )}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              ) : (
                <>
                  <FormField
                    control={form.control}
                    name='currency'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Currency')}</FormLabel>
                        <FormControl>
                          <Select<'CNY' | 'USD'>
                            value={field.value}
                            disabled={props.pending}
                            onValueChange={(val) => {
                              if (val) field.onChange(val)
                            }}
                          >
                            <SelectTrigger className='w-full'>
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              <SelectGroup>
                                <SelectItem value='CNY'>CNY</SelectItem>
                                <SelectItem value='USD'>USD</SelectItem>
                              </SelectGroup>
                            </SelectContent>
                          </Select>
                        </FormControl>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                  <FormField
                    control={form.control}
                    name='custom_expr'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Custom Billing Expression')}</FormLabel>
                        <FormControl>
                          <Textarea
                            {...field}
                            rows={3}
                            disabled={props.pending}
                            placeholder='tier("ka", p * 2 + c * 8)'
                          />
                        </FormControl>
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                </>
              )}
              <FormField
                control={form.control}
                name='note'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Note')}</FormLabel>
                    <FormControl>
                      <Input {...field} disabled={props.pending} />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </FieldGroup>
            <DialogFooter className='mt-6'>
              <Button
                type='button'
                variant='outline'
                disabled={props.pending}
                onClick={() => props.onOpenChange(false)}
              >
                {t('Cancel')}
              </Button>
              <Button type='submit' disabled={props.pending}>
                {props.pending ? <Spinner className='mr-2 size-4' /> : null}
                {t('Save')}
              </Button>
            </DialogFooter>
          </form>
        </Form>
      </DialogContent>
    </Dialog>
  )
}

type UserBindingDialogProps = {
  open: boolean
  pending: boolean
  books: MoziaPriceBook[]
  defaultValues: UserPriceBookBindingFormValues
  onOpenChange: (open: boolean) => void
  onSubmit: (values: UserPriceBookBindingFormValues) => Promise<void>
}

export function UserPriceBookBindingDialog(props: UserBindingDialogProps) {
  const { t } = useTranslation()
  const schema = useMemo(() => createUserPriceBookBindingSchema(t), [t])
  const form = useForm<UserPriceBookBindingFormValues>({
    resolver: zodResolver(schema),
    defaultValues: props.defaultValues,
  })

  useEffect(() => {
    if (props.open) {
      form.reset(props.defaultValues)
    }
  }, [form, props.defaultValues, props.open])

  return (
    <Dialog open={props.open} onOpenChange={props.onOpenChange}>
      <DialogContent className='sm:max-w-md'>
        <DialogHeader>
          <DialogTitle>{t('Bind User to Price Book')}</DialogTitle>
          <DialogDescription>
            {t(
              'Assign a direct customer to a dedicated KA price book instead of the platform default.'
            )}
          </DialogDescription>
        </DialogHeader>
        <Form {...form}>
          <form onSubmit={form.handleSubmit(props.onSubmit)}>
            <FieldGroup>
              <FormField
                control={form.control}
                name='user_id'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('User ID')}</FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        type='number'
                        min={1}
                        step={1}
                        value={
                          field.value === 0 || Number.isNaN(field.value)
                            ? ''
                            : field.value
                        }
                        disabled={props.pending}
                        onChange={(event) =>
                          field.onChange(event.target.valueAsNumber)
                        }
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='price_book_id'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Price Book')}</FormLabel>
                    <FormControl>
                      <Select<string>
                        value={field.value > 0 ? String(field.value) : ''}
                        disabled={props.pending}
                        onValueChange={(val) => {
                          if (val) field.onChange(Number(val))
                        }}
                      >
                        <SelectTrigger className='w-full'>
                          <SelectValue placeholder={t('Select a price book')} />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectGroup>
                            {props.books.map((book) => (
                              <SelectItem key={book.id} value={String(book.id)}>
                                {book.name} ({book.code})
                              </SelectItem>
                            ))}
                          </SelectGroup>
                        </SelectContent>
                      </Select>
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='note'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Note')}</FormLabel>
                    <FormControl>
                      <Input {...field} disabled={props.pending} />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </FieldGroup>
            <DialogFooter className='mt-6'>
              <Button
                type='button'
                variant='outline'
                disabled={props.pending}
                onClick={() => props.onOpenChange(false)}
              >
                {t('Cancel')}
              </Button>
              <Button type='submit' disabled={props.pending}>
                {props.pending ? <Spinner className='mr-2 size-4' /> : null}
                {t('Save')}
              </Button>
            </DialogFooter>
          </form>
        </Form>
      </DialogContent>
    </Dialog>
  )
}

type UserPriceOverrideDialogProps = {
  open: boolean
  editing: boolean
  pending: boolean
  defaultValues: UserPriceOverrideFormValues
  onOpenChange: (open: boolean) => void
  onSubmit: (values: UserPriceOverrideFormValues) => Promise<void>
}

export function UserPriceOverrideDialog(props: UserPriceOverrideDialogProps) {
  const { t } = useTranslation()
  const schema = useMemo(() => createUserPriceOverrideSchema(t), [t])
  const form = useForm<UserPriceOverrideFormValues>({
    resolver: zodResolver(schema),
    defaultValues: props.defaultValues,
  })

  useEffect(() => {
    if (props.open) {
      form.reset(props.defaultValues)
    }
  }, [form, props.defaultValues, props.open])

  return (
    <Dialog open={props.open} onOpenChange={props.onOpenChange}>
      <DialogContent className='sm:max-w-lg'>
        <DialogHeader>
          <DialogTitle>
            {props.editing
              ? t('Edit user price override')
              : t('Add user price override')}
          </DialogTitle>
          <DialogDescription>
            {t(
              'Grant a temporary or scenario-pack model discount anchored to official pricing. Billing uses MIN(price book, active override) and never compounds.'
            )}
          </DialogDescription>
        </DialogHeader>
        <Form {...form}>
          <form onSubmit={form.handleSubmit(props.onSubmit)}>
            <FieldGroup>
              <div className='grid gap-4 sm:grid-cols-2'>
                <FormField
                  control={form.control}
                  name='user_id'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('User ID')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          type='number'
                          min={1}
                          step={1}
                          value={
                            field.value === 0 || Number.isNaN(field.value)
                              ? ''
                              : field.value
                          }
                          disabled={props.editing || props.pending}
                          onChange={(event) =>
                            field.onChange(event.target.valueAsNumber)
                          }
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
                <FormField
                  control={form.control}
                  name='model_name'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Model')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          disabled={props.editing || props.pending}
                          placeholder='matrix-tts-v1-hd'
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              </div>
              <div className='grid gap-4 sm:grid-cols-2'>
                <FormField
                  control={form.control}
                  name='official_discount'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Official Discount')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          type='number'
                          min={0.000001}
                          max={10}
                          step='any'
                          value={Number.isNaN(field.value) ? '' : field.value}
                          disabled={props.pending}
                          onChange={(event) =>
                            field.onChange(event.target.valueAsNumber)
                          }
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
                <FormField
                  control={form.control}
                  name='source'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Source')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          disabled={props.editing || props.pending}
                          placeholder='scenario_pack'
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              </div>
              <div className='grid gap-4 sm:grid-cols-2'>
                <FormField
                  control={form.control}
                  name='expires_at_input'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Expires At (Optional)')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          type='datetime-local'
                          disabled={props.pending}
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
                <FormField
                  control={form.control}
                  name='note'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Note')}</FormLabel>
                      <FormControl>
                        <Input {...field} disabled={props.pending} />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              </div>
            </FieldGroup>
            <DialogFooter className='mt-6'>
              <Button
                type='button'
                variant='outline'
                disabled={props.pending}
                onClick={() => props.onOpenChange(false)}
              >
                {t('Cancel')}
              </Button>
              <Button type='submit' disabled={props.pending}>
                {props.pending ? <Spinner className='mr-2 size-4' /> : null}
                {t('Save')}
              </Button>
            </DialogFooter>
          </form>
        </Form>
      </DialogContent>
    </Dialog>
  )
}
