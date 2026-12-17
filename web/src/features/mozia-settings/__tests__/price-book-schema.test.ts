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
import { describe, expect, it } from 'vitest'

import { ROLE } from '@/lib/roles'
import type { AuthUser } from '@/stores/auth-store'

import {
  createPriceBookItemSchema,
  createPriceBookSchema,
  createUserPriceOverrideSchema,
  formatOfficialDiscountPercentage,
} from '../lib/price-book-schema'
import {
  MOZIA_SETTINGS_SECTION_IDS,
  canAccessMoziaSettingsSection,
} from '../section-registry'

const passthroughT = (key: string): string => key

describe('price-book-schema and section registry', () => {
  it('replaces legacy user-model-ratios section with price-books and grants access to pricing or user_ratio readers', () => {
    expect(MOZIA_SETTINGS_SECTION_IDS).toContain('price-books')
    expect(MOZIA_SETTINGS_SECTION_IDS).not.toContain('user-model-ratios')

    const pricingAdmin = {
      id: 10,
      username: 'pricing_ops',
      role: ROLE.ADMIN,
      permissions: { admin_permissions: { model_pricing: { read: true } } },
    } as unknown as AuthUser
    const userRatioAdmin = {
      id: 11,
      username: 'cs_ops',
      role: ROLE.ADMIN,
      permissions: { admin_permissions: { user_ratio: { read: true } } },
    } as unknown as AuthUser
    const unprivilegedAdmin = {
      id: 12,
      username: 'other_ops',
      role: ROLE.ADMIN,
      permissions: { admin_permissions: { channel: { read: true } } },
    } as unknown as AuthUser

    expect(canAccessMoziaSettingsSection('price-books', pricingAdmin)).toBe(
      true
    )
    expect(canAccessMoziaSettingsSection('price-books', userRatioAdmin)).toBe(
      true
    )
    expect(
      canAccessMoziaSettingsSection('price-books', unprivilegedAdmin)
    ).toBe(false)
  })

  it('validates price book code format and official discount bounds', () => {
    const schema = createPriceBookSchema(passthroughT)

    expect(
      schema.safeParse({
        code: 'ka_enterprise-01',
        name: 'KA Enterprise',
        default_official_discount: 0.75,
        description: '',
        enabled: true,
      }).success
    ).toBe(true)

    expect(
      schema.safeParse({
        code: 'Invalid Code!',
        name: 'Bad',
        default_official_discount: 0.75,
        description: '',
        enabled: true,
      }).success
    ).toBe(false)

    expect(
      schema.safeParse({
        code: 'valid_code',
        name: 'Zero Discount',
        default_official_discount: 0,
        description: '',
        enabled: true,
      }).success
    ).toBe(false)
  })

  it('requires custom_expr only when item mode is custom_expr', () => {
    const itemSchema = createPriceBookItemSchema(passthroughT)

    expect(
      itemSchema.safeParse({
        group_name: '',
        model_name: 'deepseek-v3',
        mode: 'official_discount',
        official_discount: 0.85,
        currency: 'CNY',
        custom_expr: '',
        note: '',
      }).success
    ).toBe(true)

    expect(
      itemSchema.safeParse({
        group_name: '',
        model_name: 'deepseek-v3',
        mode: 'custom_expr',
        official_discount: 1,
        currency: 'CNY',
        custom_expr: '',
        note: '',
      }).success
    ).toBe(false)

    expect(
      itemSchema.safeParse({
        group_name: '',
        model_name: 'deepseek-v3',
        mode: 'custom_expr',
        official_discount: 1,
        currency: 'CNY',
        custom_expr: 'tier("ka", p * 1.5 + c * 6)',
        note: 'KA contract',
      }).success
    ).toBe(true)
  })

  it('validates group_name and wildcard "*" constraints on price book items and overrides', () => {
    const itemSchema = createPriceBookItemSchema(passthroughT)
    const overrideSchema = createUserPriceOverrideSchema(passthroughT)

    // Group wildcard discount is allowed when group_name is specified.
    expect(
      itemSchema.safeParse({
        group_name: 'Claude优质',
        model_name: '*',
        mode: 'official_discount',
        official_discount: 0.35,
        currency: 'CNY',
        custom_expr: '',
        note: '',
      }).success
    ).toBe(true)

    // Reject ("", "*"), group_name="*", and custom_expr on "*".
    expect(
      itemSchema.safeParse({
        group_name: '',
        model_name: '*',
        mode: 'official_discount',
        official_discount: 0.5,
        currency: 'CNY',
        custom_expr: '',
        note: '',
      }).success
    ).toBe(false)

    expect(
      itemSchema.safeParse({
        group_name: '*',
        model_name: 'claude-opus-4-7',
        mode: 'official_discount',
        official_discount: 0.5,
        currency: 'CNY',
        custom_expr: '',
        note: '',
      }).success
    ).toBe(false)

    expect(
      itemSchema.safeParse({
        group_name: 'Claude优质',
        model_name: '*',
        mode: 'custom_expr',
        official_discount: 1,
        currency: 'USD',
        custom_expr: 'tier("x", p * 1 + c * 2)',
        note: '',
      }).success
    ).toBe(false)

    // Override supports optional group_name and wildcard "*", but rejects group_name="*".
    expect(
      overrideSchema.safeParse({
        user_id: 396,
        group_name: 'AWS Bedrock',
        model_name: '*',
        official_discount: 0.55,
        source: 'promo_campaign',
        expires_at_input: '',
        note: '',
      }).success
    ).toBe(true)

    expect(
      overrideSchema.safeParse({
        user_id: 396,
        group_name: '*',
        model_name: '*',
        official_discount: 0.55,
        source: 'promo_campaign',
        expires_at_input: '',
        note: '',
      }).success
    ).toBe(false)
  })

  it('rejects whitespace or # in user price override source and formats percentages cleanly', () => {
    const overrideSchema = createUserPriceOverrideSchema(passthroughT)

    expect(
      overrideSchema.safeParse({
        user_id: 396,
        group_name: '',
        model_name: 'matrix-tts-v1-hd',
        official_discount: 0.00001,
        source: 'scenario_pack:tts',
        expires_at_input: '',
        note: '',
      }).success
    ).toBe(true)

    expect(
      overrideSchema.safeParse({
        user_id: 396,
        group_name: '',
        model_name: 'matrix-tts-v1-hd',
        official_discount: 0.5,
        source: 'bad#source',
        expires_at_input: '',
        note: '',
      }).success
    ).toBe(false)

    expect(formatOfficialDiscountPercentage(0.85)).toBe('85%')
    expect(formatOfficialDiscountPercentage(0.625)).toBe('62.5%')
  })
})
