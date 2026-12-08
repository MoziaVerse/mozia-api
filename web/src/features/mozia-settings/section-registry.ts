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
import { createElement } from 'react'

import { createSectionRegistry } from '@/features/system-settings/utils/section-registry'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { ROLE } from '@/lib/roles'
import type { AuthUser } from '@/stores/auth-store'

import { MoziaQuotaPolicySection } from './model-quota-policy-section'
import { MoziaOperationsPermissionsSection } from './operations-permissions-section'
import { MoziaPriceBooksSection } from './price-books-section'
import { MoziaTaskPluginChannelMigrationSection } from './task-plugin-channel-migration-section'
import { MoziaWalletBalancesSection } from './wallet-balances-section'

type MoziaSettingsState = Record<string, never>

const MOZIA_SETTINGS_SECTIONS = [
  {
    id: 'operations-permissions',
    titleKey: 'Operations Permissions',
    build: () => createElement(MoziaOperationsPermissionsSection),
  },
  {
    id: 'model-quota-policies',
    titleKey: 'Mozia Model Quota Policies',
    build: () => createElement(MoziaQuotaPolicySection),
  },
  {
    id: 'user-wallet-balances',
    titleKey: 'User Wallet Balances',
    build: () => createElement(MoziaWalletBalancesSection),
  },
  {
    id: 'price-books',
    titleKey: 'Price Books & Discounts',
    build: () => createElement(MoziaPriceBooksSection),
  },
  {
    id: 'task-plugin-channels',
    titleKey: 'Task Plugin Channel Migration',
    build: () => createElement(MoziaTaskPluginChannelMigrationSection),
  },
] as const

export type MoziaSettingsSectionId =
  (typeof MOZIA_SETTINGS_SECTIONS)[number]['id']

const moziaSettingsRegistry = createSectionRegistry<
  MoziaSettingsSectionId,
  MoziaSettingsState
>({
  sections: MOZIA_SETTINGS_SECTIONS,
  defaultSection: 'model-quota-policies',
  basePath: '/mozia-settings',
  urlStyle: 'path',
})

export const MOZIA_SETTINGS_SECTION_IDS = moziaSettingsRegistry.sectionIds
export const MOZIA_SETTINGS_DEFAULT_SECTION =
  moziaSettingsRegistry.defaultSection
export const getMoziaSettingsSectionNavItems =
  moziaSettingsRegistry.getSectionNavItems
export const getMoziaSettingsSectionContent =
  moziaSettingsRegistry.getSectionContent
export const getMoziaSettingsSectionMeta = moziaSettingsRegistry.getSectionMeta

export function canAccessMoziaSettingsSection(
  section: string,
  user: AuthUser | null | undefined
): section is MoziaSettingsSectionId {
  if (!MOZIA_SETTINGS_SECTION_IDS.includes(section as MoziaSettingsSectionId)) {
    return false
  }
  if (user?.role === ROLE.SUPER_ADMIN) return true

  if (section === 'price-books') {
    return (
      hasPermission(
        user,
        ADMIN_PERMISSION_RESOURCES.MODEL_PRICING,
        ADMIN_PERMISSION_ACTIONS.READ
      ) ||
      hasPermission(
        user,
        ADMIN_PERMISSION_RESOURCES.USER_RATIO,
        ADMIN_PERMISSION_ACTIONS.READ
      )
    )
  }

  const permissionBySection: Partial<
    Record<MoziaSettingsSectionId, readonly [string, string]>
  > = {
    'model-quota-policies': [
      ADMIN_PERMISSION_RESOURCES.QUOTA_POLICY,
      ADMIN_PERMISSION_ACTIONS.READ,
    ],
    'user-wallet-balances': [
      ADMIN_PERMISSION_RESOURCES.USER_QUOTA,
      ADMIN_PERMISSION_ACTIONS.READ,
    ],
    'task-plugin-channels': [
      ADMIN_PERMISSION_RESOURCES.CHANNEL,
      ADMIN_PERMISSION_ACTIONS.READ,
    ],
  }
  const permission = permissionBySection[section as MoziaSettingsSectionId]
  return Boolean(
    permission && hasPermission(user, permission[0], permission[1])
  )
}

export function getDefaultMoziaSettingsSection(
  user: AuthUser | null | undefined
): MoziaSettingsSectionId | null {
  return (
    MOZIA_SETTINGS_SECTION_IDS.find((section) =>
      canAccessMoziaSettingsSection(section, user)
    ) ?? null
  )
}
