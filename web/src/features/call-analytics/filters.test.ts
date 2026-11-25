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

import type { AnalyticsRequestsPage } from './api'
import {
  analyticsFilterSchema,
  analyticsQueryFilters,
  requestLogTimeRange,
  requestPageNavigation,
} from './filters'

const input = {
  start: '2026-09-22T12:00',
  end: '2026-09-23T12:00',
  user: '',
  channel: '',
  model: '',
  outcome: '' as const,
}

test('analytics filters preserve exact model, username or ID without adding implicit constraints', () => {
  const all = analyticsQueryFilters(analyticsFilterSchema.parse(input))
  expect(all.end_timestamp - all.start_timestamp).toBe(86400)
  expect(all.user).toBeUndefined()
  expect(all.channel).toBeUndefined()
  expect(all.model_name).toBeUndefined()
  expect(all.outcome).toBeUndefined()
  const selected = analyticsQueryFilters(
    analyticsFilterSchema.parse({
      ...input,
      user: '7073',
      channel: '422',
      model: ' moonshotai/kimi-k3 ',
      outcome: 'unknown',
    })
  )
  expect(selected.user).toBe('7073')
  expect(selected.channel).toBe(422)
  expect(selected.model_name).toBe('moonshotai/kimi-k3')
  expect(selected.outcome).toBe('unknown')
  for (const [user, expected] of [
    [' customer_7 ', 'customer_7'],
    ['   ', undefined],
    ['9007199254740993', '9007199254740993'],
    ['customer_7%', 'customer_7%'],
    [` ${'a'.repeat(128)} `, 'a'.repeat(128)],
  ]) {
    expect(
      analyticsQueryFilters(analyticsFilterSchema.parse({ ...input, user }))
        .user
    ).toBe(expected)
  }
})

test('analytics rejects invalid and overlong ranges and malformed IDs before querying', () => {
  for (const invalid of [
    { start: 'invalid' },
    { end: input.start },
    { end: '2026-10-24T12:00' },
    { channel: '-1' },
    { user: 'a'.repeat(129) },
  ]) {
    expect(
      analyticsFilterSchema.safeParse({ ...input, ...invalid }).success
    ).toBe(false)
  }
  expect(
    analyticsFilterSchema.safeParse({ ...input, end: '2026-10-23T12:00' })
      .success
  ).toBe(true)
})

test('usage log links use milliseconds and include retries before the analysis window', () => {
  const start = Date.parse('2026-09-23T00:00:00Z') / 1000
  const end = start + 86400
  expect(requestLogTimeRange(start, end, [])).toEqual({
    startTime: start * 1000,
    endTime: end * 1000,
  })
  expect(
    requestLogTimeRange(start, end, [
      { created_at: start + 1 },
      { created_at: start - 180 },
      { created_at: start - 60 },
    ])
  ).toEqual({
    startTime: Date.parse('2026-09-22T23:57:00Z'),
    endTime: Date.parse('2026-09-24T00:00:00Z'),
  })
})

test('request pages can navigate without summary totals and adopt totals once available', () => {
  const rows: AnalyticsRequestsPage = {
    items: [],
    p: 1,
    page_size: 20,
    has_more: false,
  }
  expect(requestPageNavigation(rows, null)).toEqual({
    totalPages: null,
    hasNext: false,
  })
  expect(requestPageNavigation({ ...rows, has_more: true }, null)).toEqual({
    totalPages: null,
    hasNext: true,
  })
  expect(requestPageNavigation(rows, 21)).toEqual({
    totalPages: 2,
    hasNext: true,
  })
  expect(requestPageNavigation({ ...rows, p: 2 }, 21)).toEqual({
    totalPages: 2,
    hasNext: false,
  })
  expect(requestPageNavigation(rows, 0)).toEqual({
    totalPages: 1,
    hasNext: false,
  })
})
