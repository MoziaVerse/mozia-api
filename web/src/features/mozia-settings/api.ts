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
import type {
  AdminPermissionMatrix,
  PermissionCatalog,
} from '@/lib/admin-permissions'
import { api } from '@/lib/api'

import type {
  ApiEnvelope,
  ManagedAdminPage,
  MoziaPriceBook,
  MoziaPriceBookItem,
  MoziaPriceBookItemPayload,
  MoziaPriceBookPayload,
  MoziaTaskPluginChannelMigrationResult,
  MoziaUserPriceBookBinding,
  MoziaUserPriceBookBindingPayload,
  MoziaUserPriceOverride,
  MoziaUserPriceOverridePayload,
} from './types'

const PRICE_BOOKS_ENDPOINT = '/api/mozia/price-books'
const USER_PRICE_OVERRIDES_ENDPOINT = '/api/mozia/user-price-overrides'

function unwrapResponse<T>(response: ApiEnvelope<T>): T {
  if (!response.success) {
    throw new Error(response.message)
  }
  return response.data
}

export async function getMoziaPriceBooks(): Promise<MoziaPriceBook[]> {
  const response = await api.get<ApiEnvelope<MoziaPriceBook[]>>(
    `${PRICE_BOOKS_ENDPOINT}/`,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function createMoziaPriceBook(
  payload: MoziaPriceBookPayload
): Promise<MoziaPriceBook> {
  const response = await api.post<ApiEnvelope<MoziaPriceBook>>(
    `${PRICE_BOOKS_ENDPOINT}/`,
    payload,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function updateMoziaPriceBook(
  id: number,
  payload: MoziaPriceBookPayload
): Promise<MoziaPriceBook> {
  const response = await api.put<ApiEnvelope<MoziaPriceBook>>(
    `${PRICE_BOOKS_ENDPOINT}/${id}`,
    payload,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function deleteMoziaPriceBook(id: number): Promise<null> {
  const response = await api.delete<ApiEnvelope<null>>(
    `${PRICE_BOOKS_ENDPOINT}/${id}`,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function saveMoziaPriceBookItem(
  priceBookId: number,
  payload: MoziaPriceBookItemPayload
): Promise<MoziaPriceBookItem> {
  const response = await api.put<ApiEnvelope<MoziaPriceBookItem>>(
    `${PRICE_BOOKS_ENDPOINT}/${priceBookId}/items`,
    payload,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function deleteMoziaPriceBookItem(
  priceBookId: number,
  modelName: string
): Promise<{ deleted: boolean }> {
  const response = await api.delete<ApiEnvelope<{ deleted: boolean }>>(
    `${PRICE_BOOKS_ENDPOINT}/${priceBookId}/items`,
    {
      params: { model_name: modelName },
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function getMoziaUserPriceBookBindings(): Promise<
  MoziaUserPriceBookBinding[]
> {
  const response = await api.get<ApiEnvelope<MoziaUserPriceBookBinding[]>>(
    `${PRICE_BOOKS_ENDPOINT}/bindings`,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function saveMoziaUserPriceBookBinding(
  payload: MoziaUserPriceBookBindingPayload
): Promise<MoziaUserPriceBookBinding> {
  const response = await api.put<ApiEnvelope<MoziaUserPriceBookBinding>>(
    `${PRICE_BOOKS_ENDPOINT}/bindings`,
    payload,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function deleteMoziaUserPriceBookBinding(
  userId: number
): Promise<null> {
  const response = await api.delete<ApiEnvelope<null>>(
    `${PRICE_BOOKS_ENDPOINT}/bindings/${userId}`,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function getMoziaUserPriceOverrides(): Promise<
  MoziaUserPriceOverride[]
> {
  const response = await api.get<ApiEnvelope<MoziaUserPriceOverride[]>>(
    `${USER_PRICE_OVERRIDES_ENDPOINT}/`,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function saveMoziaUserPriceOverride(
  payload: MoziaUserPriceOverridePayload
): Promise<MoziaUserPriceOverride> {
  const response = await api.post<ApiEnvelope<MoziaUserPriceOverride>>(
    `${USER_PRICE_OVERRIDES_ENDPOINT}/`,
    payload,
    {
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function deleteMoziaUserPriceOverride(
  override: Pick<MoziaUserPriceOverride, 'user_id' | 'model_name' | 'source'>
): Promise<null> {
  const response = await api.delete<ApiEnvelope<null>>(
    `${USER_PRICE_OVERRIDES_ENDPOINT}/${override.user_id}`,
    {
      params: {
        model_name: override.model_name,
        source: override.source,
      },
      skipBusinessError: true,
      skipErrorHandler: true,
    }
  )
  return unwrapResponse(response.data)
}

export async function getOperationsPermissionCatalog(): Promise<PermissionCatalog> {
  const response = await api.get<
    ApiEnvelope<{
      resources: PermissionCatalog['resources']
      roles: PermissionCatalog['roles']
    }>
  >('/api/authz/catalog')
  return unwrapResponse(response.data)
}

export async function getManagedAdmins(): Promise<ManagedAdminPage> {
  const response = await api.get<ApiEnvelope<ManagedAdminPage>>(
    '/api/authz/admins?page_size=200'
  )
  return unwrapResponse(response.data)
}

export async function saveManagedAdminPermissions(
  userId: number,
  permissions: AdminPermissionMatrix
) {
  const response = await api.put<ApiEnvelope<null>>(
    `/api/authz/admins/${userId}`,
    { permissions }
  )
  return unwrapResponse(response.data)
}

export async function getMoziaTaskPluginChannelMigrationPreview() {
  const response = await api.get<
    ApiEnvelope<MoziaTaskPluginChannelMigrationResult>
  >('/api/mozia/channels/migrate-task-plugins')
  return unwrapResponse(response.data)
}

export async function migrateMoziaTaskPluginChannels(payload: {
  channel_ids?: number[]
  dry_run?: boolean
}) {
  const response = await api.post<
    ApiEnvelope<MoziaTaskPluginChannelMigrationResult>
  >('/api/mozia/channels/migrate-task-plugins', payload)
  return unwrapResponse(response.data)
}
