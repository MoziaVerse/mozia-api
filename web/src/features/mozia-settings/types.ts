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
export type MoziaPriceBookItemMode = 'official_discount' | 'custom_expr'

export type MoziaPriceBookItem = {
  id: number
  price_book_id: number
  model_name: string
  mode: MoziaPriceBookItemMode
  official_discount: number
  currency: string
  custom_expr: string
  note: string
  created_at: number
  updated_at: number
}

export type MoziaPriceBook = {
  id: number
  code: string
  name: string
  kind: string
  reseller_id: number
  is_default: boolean
  default_official_discount: number
  description: string
  enabled: boolean
  created_at: number
  updated_at: number
  items: MoziaPriceBookItem[]
  bound_users: number
}

export type MoziaPriceBookPayload = {
  code: string
  name: string
  default_official_discount: number
  description: string
  enabled: boolean
}

export type MoziaPriceBookItemPayload = {
  model_name: string
  mode: MoziaPriceBookItemMode
  official_discount: number
  currency: 'CNY' | 'USD' | ''
  custom_expr: string
  note: string
}

export type MoziaUserPriceBookBinding = {
  id: number
  user_id: number
  price_book_id: number
  note: string
  created_at: number
  updated_at: number
  username: string
  price_book_code: string
  price_book_name: string
}

export type MoziaUserPriceBookBindingPayload = {
  user_id: number
  price_book_id: number
  note: string
}

export type MoziaUserPriceOverride = {
  id: number
  user_id: number
  model_name: string
  source: string
  official_discount: number
  expires_at: number
  note: string
  created_at: number
  updated_at: number
  username: string
}

export type MoziaUserPriceOverridePayload = {
  user_id: number
  model_name: string
  source: string
  official_discount: number
  expires_at: number
  note: string
}

export type ApiEnvelope<T> = {
  success: boolean
  message?: string
  data: T
}

export type ManagedAdmin = {
  id: number
  username: string
  display_name: string
  status: number
  permissions: import('@/lib/admin-permissions').AdminPermissionMatrix
}

export type ManagedAdminPage = {
  items: ManagedAdmin[]
  total: number
  page: number
  page_size: number
}

export type MoziaTaskPluginChannelMigrationItem = {
  channel_id: number
  name: string
  status: number
  from_type: number
  to_type: number
  task_plugin_key?: string
  base_url?: string
  base_url_backfilled?: boolean
  models?: string[]
  migrated: boolean
  skipped_reason?: string
}

export type MoziaTaskPluginChannelMigrationResult = {
  dry_run: boolean
  candidate_count: number
  migrated_count: number
  skipped_count: number
  items: MoziaTaskPluginChannelMigrationItem[]
}
