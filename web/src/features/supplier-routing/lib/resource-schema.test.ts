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
import { expect, test } from 'vitest'

import type { SupplierRoutingData } from '../api'
import { newSupplierModel, newSupplierRule } from './config-schema'
import {
  editableSupplierResource,
  parseSupplierResourceJSON,
  supplierFormResource,
  supplierResourceFormValues,
  supplierModelChannels,
} from './resource-schema'

test('record JSON permits incomplete business values when switching, and validates on save', () => {
  const raw = '{"name":"","enabled":false,"contact":""}'
  expect(parseSupplierResourceJSON('supplier', raw, true).name).toBe('')
  expect(() => parseSupplierResourceJSON('supplier', raw)).toThrow()
  expect(() =>
    parseSupplierResourceJSON('supplier', '{"name":{},"enabled":false}', true)
  ).toThrow()
  expect(() =>
    parseSupplierResourceJSON(
      'supplier',
      '{"name":"A","enabled":false,"version":99}'
    )
  ).toThrow()
})

test('an editor saves only its selected record and preserves explicit false, zero and empty text', () => {
  const data: SupplierRoutingData = {
    config: {
      revision: 3,
      enabled: true,
      shadow: true,
      canary_percent: 10,
      suppliers: [
        { id: 1, name: 'A', enabled: true },
        { id: 2, name: 'B', enabled: true },
      ],
      pools: [],
      bindings: [],
      rules: [],
    },
    channels: [],
    revisions: [],
    settings: {
      version: 1,
      runtime_revision: 3,
      enabled: true,
      shadow: true,
      canary_percent: 10,
    },
  }
  const values = supplierResourceFormValues(data, 'supplier', {
    id: 1,
    version: 7,
    runtime_revision: 3,
    name: 'A',
    enabled: false,
    contact: '',
  })
  expect(supplierFormResource('supplier', values)).toEqual({
    name: 'A',
    enabled: false,
    contact: '',
  })
  expect(data.config.suppliers?.[1].name).toBe('B')
  const rule = {
    ...newSupplierRule('saved-rule', 1, 'test'),
    version: 1,
    runtime_revision: 3,
  }
  delete rule.health.performance_pass_percent
  delete rule.health.slow_traffic_percent
  const original = JSON.stringify(rule)
  const draft = supplierResourceFormValues(data, 'rule', rule)
  expect(draft.rules[0].health.performance_pass_percent).toBe(90)
  expect(draft.rules[0].health.slow_traffic_percent).toBe(10)
  draft.rules[0].health.slow_traffic_percent = 7
  expect(
    JSON.stringify(rule),
    'opening and editing a rule cannot mutate the query cache'
  ).toBe(original)
  const saved = parseSupplierResourceJSON(
    'rule',
    JSON.stringify(supplierFormResource('rule', draft))
  )
  expect(
    (saved.health as { slow_traffic_percent: number }).slow_traffic_percent
  ).toBe(7)
  draft.rules[0].health.slow_traffic_percent = 50
  expect(() =>
    parseSupplierResourceJSON(
      'rule',
      JSON.stringify(supplierFormResource('rule', draft))
    )
  ).toThrow()
  expect(
    editableSupplierResource('settings', {
      version: 7,
      enabled: false,
      shadow: false,
      canary_percent: 0,
    })
  ).toEqual({ enabled: false, shadow: false, canary_percent: 0 })
})

test('pool JSON round trip saves specifications and multiple channel associations in one record', () => {
  const data: SupplierRoutingData = {
    config: {
      revision: 1,
      enabled: false,
      shadow: false,
      canary_percent: 0,
      suppliers: [],
      pools: [],
      bindings: [],
      rules: [],
    },
    settings: {
      version: 1,
      runtime_revision: 1,
      enabled: false,
      shadow: false,
      canary_percent: 0,
    },
    channels: [],
    revisions: [],
  }
  const values = supplierResourceFormValues(data, 'pool', undefined, 2)
  const pool = values.pools[0]
  expect(pool.supplier_id).toBe(2)
  expect(supplierResourceFormValues(data, 'pool').pools[0].supplier_id).toBe(0)
  pool.name = 'Shared capacity'
  pool.failure_domain = 'dc-a'
  pool.models[0].name = 'test'
  pool.models[0].version = 'v1'
  pool.bindings = [
    { channel_id: 1, model: 'test' },
    { channel_id: 300, model: 'test' },
  ]
  const payload = supplierFormResource('pool', values)
  expect(parseSupplierResourceJSON('pool', JSON.stringify(payload))).toEqual(
    payload
  )
  expect(payload.bindings).toEqual(pool.bindings)
  expect('supplier_id' in payload).toBe(false)
  expect('id' in payload).toBe(false)
  const restored = supplierResourceFormValues(data, 'pool', {
    ...payload,
    id: 9,
    supplier_id: 2,
    version: 2,
    runtime_revision: 2,
  })
  expect(restored.pools[0].bindings).toEqual(pool.bindings)
  pool.models[0].version = ''
  const incomplete = JSON.stringify(supplierFormResource('pool', values))
  expect(() => parseSupplierResourceJSON('pool', incomplete, true)).not.toThrow()
  expect(() => parseSupplierResourceJSON('pool', incomplete)).toThrow()
})

test('model choices show all matching channel types with occupancy reasons, without truncation', () => {
  const data: SupplierRoutingData = {
    config: {
      revision: 1,
      enabled: false,
      shadow: false,
      canary_percent: 0,
      suppliers: [],
      pools: [],
      bindings: [],
      rules: [],
    },
    settings: {
      version: 1,
      runtime_revision: 1,
      enabled: false,
      shadow: false,
      canary_percent: 0,
    },
    channels: [
      { id: 1, name: 'Current', type: 1, status: 1, models: 'test,other' },
      { id: 2, name: 'Unsupported', type: 14, status: 1, models: 'test' },
      {
        id: 3,
        name: 'Other supplier',
        type: 1,
        status: 1,
        models: 'test,other',
      },
      { id: 4, name: 'Other pool', type: 1, status: 1, models: 'test' },
      { id: 5, name: 'Different model', type: 1, status: 1, models: 'other' },
      { id: 999, name: 'Disabled', type: 1, status: 2, models: ' test ' },
    ],
    revisions: [],
  }
  const pool = supplierResourceFormValues(data, 'pool', undefined, 1).pools[0]
  pool.id = 10
  data.config.pools = [
    pool,
    { ...pool, id: 20, supplier_id: 2 },
    { ...pool, id: 30 },
  ]
  data.config.bindings = [
    { channel_id: 1, pool_id: 10, model: 'test' },
    { channel_id: 3, pool_id: 20, model: 'other' },
    { channel_id: 4, pool_id: 30, model: 'test' },
  ]
  expect(
    supplierModelChannels(data, pool, 'test').map((c) => [c.id, c.reason])
  ).toEqual([
    [1, undefined],
    [2, 'unsupported'],
    [3, 'supplier'],
    [4, 'pool'],
    [999, undefined],
  ])
})

test('optional capacity and adaptive settings survive record JSON save', () => {
  const pool = {
    name: 'Pool',
    failure_domain: 'DC',
    enabled: true,
    limits: { concurrency: 0, rpm: 0, tpm: 0 },
    max_execution_seconds: 120,
    input_safety_percent: 110,
    acceptance: 'Verified',
    models: [
      {
        ...newSupplierModel('test'),
        version: 'v1',
        limits: { concurrency: 0, rpm: 10, tpm: 0 },
      },
    ],
    bindings: [{ channel_id: 1, model: 'test' }],
  }
  expect(parseSupplierResourceJSON('pool', JSON.stringify(pool))).toEqual(pool)
  expect(() =>
    parseSupplierResourceJSON(
      'pool',
      JSON.stringify({ ...pool, limits: { ...pool.limits, rpm: -1 } })
    )
  ).toThrow()
  const rule = editableSupplierResource(
    'rule',
    newSupplierRule('new', 1, 'test')
  )
  const saved = parseSupplierResourceJSON('rule', JSON.stringify(rule))
  expect(saved.mode).toBe('adaptive')
  expect(saved.targets).toEqual([{ supplier_id: 1, weight: 100 }])
  expect(saved.max_supplier_percent).toBe(0)
  expect(saved.health).toEqual(rule.health)
})
