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
import { describe, expect, test } from 'vitest'

import {
  buildModelSnapshots,
  getPriceDetail,
  getPriceSummary,
} from './model-pricing-snapshots'

describe('task billing pricing summaries', () => {
  test('shows the per-second price and item surcharge in the model list', () => {
    const row = {
      name: 'minimax/minimax-h3-2k',
      price: '0.9',
      billingMode: 'per_second',
      taskBilling: JSON.stringify({
        mode: 'per_second',
        surcharge: {
          free_count: 5,
          unit_price: 0.2,
        },
      }),
      hasConflict: false,
    }
    const translate = (key: string) => key

    expect(getPriceSummary(row, translate)).toBe('$0.9 / second')
    expect(getPriceDetail(row, translate)).toBe(
      '5 free items · $0.2 / additional item'
    )
  })

  test('maps stored task rules to separate pricing modes', () => {
    const rows = buildModelSnapshots({
      modelPrice: '{"per-second-model":0.9,"parameter-model":1.2}',
      modelRatio: '{}',
      cacheRatio: '{}',
      createCacheRatio: '{}',
      completionRatio: '{}',
      imageRatio: '{}',
      audioRatio: '{}',
      audioCompletionRatio: '{}',
      videoInputRatio: '{}',
      referenceVideoPrice: '{"per-second-model":0.7}',
      billingMode: '{}',
      billingExpr: '{}',
      taskBilling:
        '{"per-second-model":{"mode":"per_second"},"parameter-model":{"mode":"parametric"},"token-model":{"mode":"token_parametric","token_prices":{"values":{"720p":{"standard":34.5}}}}}',
    })

    expect(
      rows.find((row) => row.name === 'per-second-model')?.billingMode
    ).toBe('per_second')
    expect(
      rows.find((row) => row.name === 'parameter-model')?.billingMode
    ).toBe('parametric')
    const tokenRow = rows.find((row) => row.name === 'token-model')
    expect(tokenRow?.billingMode).toBe('token_parametric')
    expect(getPriceSummary(tokenRow!, (key) => key)).toBe(
      'Multi-parameter Token · 1'
    )
    const perSecondRow = rows.find((row) => row.name === 'per-second-model')
    expect(perSecondRow).toBeDefined()
    expect(getPriceSummary(perSecondRow!, (key) => key)).toBe(
      '$0.9 / second · Reference video $0.7'
    )
  })
})

describe('reference video token pricing', () => {
  test('shows the configured conditional token price', () => {
    const [row] = buildModelSnapshots({
      modelPrice: '{}',
      modelRatio: '{"doubao/seedance-2.0-pro-480p":23}',
      cacheRatio: '{}',
      createCacheRatio: '{}',
      completionRatio: '{}',
      imageRatio: '{}',
      audioRatio: '{}',
      audioCompletionRatio: '{}',
      videoInputRatio: '{"doubao/seedance-2.0-pro-480p":0.6086956521739131}',
      referenceVideoPrice: '{}',
      billingMode: '{}',
      billingExpr: '{}',
      taskBilling: '{}',
    })
    const translate = (key: string) => key

    expect(row.videoInputRatio).toBe('0.6086956521739131')
    expect(getPriceDetail(row, translate)).toBe('Reference video $28')
  })
})
