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
  MoziaQuotaConsumeOrder,
  MoziaQuotaMatchType,
  MoziaQuotaPolicy,
  MoziaQuotaSource,
} from '../types'

const MATCH_TYPE_RANK: Record<MoziaQuotaMatchType, number> = {
  exact: 3,
  prefix: 2,
  wildcard: 1,
}

export function normalizeQuotaMatchType(
  matchType: string
): MoziaQuotaMatchType {
  const normalized = matchType.trim().toLowerCase()
  if (normalized === 'prefix') return 'prefix'
  if (normalized === 'wildcard') return 'wildcard'
  return 'exact'
}

export function normalizeQuotaConsumeOrder(
  order: string
): MoziaQuotaConsumeOrder {
  return order.trim().toLowerCase() === 'paid_first'
    ? 'paid_first'
    : 'gift_first'
}

export function parseQuotaSources(raw: string): MoziaQuotaSource[] {
  const seen = new Set<MoziaQuotaSource>()
  const result: MoziaQuotaSource[] = []
  for (const part of raw.split(',')) {
    const source = part.trim().toLowerCase()
    if ((source === 'gift' || source === 'paid') && !seen.has(source)) {
      seen.add(source)
      result.push(source)
    }
  }
  return result.length > 0 ? result : ['gift', 'paid']
}

export function isPaidOnlyPolicy(
  policy: Pick<MoziaQuotaPolicy, 'allowed_sources'>
): boolean {
  const sources = parseQuotaSources(policy.allowed_sources)
  return sources.length === 1 && sources[0] === 'paid'
}

/**
 * Exact replica of `simpleMoziaWildcardMatch` in `model/mozia_wallet.go`.
 */
export function simpleMoziaWildcardMatch(
  pattern: string,
  value: string
): boolean {
  if (pattern === '*') return true
  const parts = pattern.split('*')
  if (parts.length === 1) return pattern === value
  const firstPart = parts[0] ?? ''
  if (firstPart !== '' && !value.startsWith(firstPart)) {
    return false
  }
  const lastPart = parts.at(-1) ?? ''
  if (lastPart !== '' && !value.endsWith(lastPart)) {
    return false
  }
  let pos = 0
  for (const part of parts) {
    if (part === '') continue
    const idx = value.slice(pos).indexOf(part)
    if (idx < 0) return false
    pos += idx + part.length
  }
  return true
}

/**
 * Exact replica of `modelMatchesMoziaPolicy` in `model/mozia_wallet.go`.
 */
export function modelMatchesQuotaPolicy(
  policy: Pick<MoziaQuotaPolicy, 'model_pattern' | 'match_type'>,
  modelName: string
): boolean {
  const pattern = policy.model_pattern.trim()
  if (!pattern || !modelName) return false
  const matchType = normalizeQuotaMatchType(policy.match_type)
  if (matchType === 'prefix') {
    return modelName.startsWith(pattern)
  }
  if (matchType === 'wildcard') {
    return simpleMoziaWildcardMatch(pattern, modelName)
  }
  return modelName === pattern
}

/**
 * Sorts quota policies using the exact backend precedence rules:
 * priority DESC -> exact (3) > prefix (2) > wildcard (1) -> pattern length DESC -> id DESC.
 */
export function sortQuotaPoliciesByPrecedence(
  policies: readonly MoziaQuotaPolicy[]
): MoziaQuotaPolicy[] {
  return [...policies].sort((a, b) => {
    if (a.priority !== b.priority) {
      return b.priority - a.priority
    }
    const rankA = MATCH_TYPE_RANK[normalizeQuotaMatchType(a.match_type)]
    const rankB = MATCH_TYPE_RANK[normalizeQuotaMatchType(b.match_type)]
    if (rankA !== rankB) {
      return rankB - rankA
    }
    if (a.model_pattern.length !== b.model_pattern.length) {
      return b.model_pattern.length - a.model_pattern.length
    }
    return b.id - a.id
  })
}

export type QuotaPolicyEvaluationResult = {
  matchedPolicy: MoziaQuotaPolicy | null
  matchedCandidates: MoziaQuotaPolicy[]
  disabledMatches: MoziaQuotaPolicy[]
  allowedSources: MoziaQuotaSource[]
  consumeOrder: MoziaQuotaConsumeOrder
  isDefaultFallback: boolean
}

export function evaluateQuotaPolicyForModel(
  policies: readonly MoziaQuotaPolicy[],
  rawModelName: string
): QuotaPolicyEvaluationResult {
  const modelName = rawModelName.trim()
  if (!modelName) {
    return {
      matchedPolicy: null,
      matchedCandidates: [],
      disabledMatches: [],
      allowedSources: ['gift', 'paid'],
      consumeOrder: 'gift_first',
      isDefaultFallback: true,
    }
  }

  const ordered = sortQuotaPoliciesByPrecedence(policies)
  const matchedCandidates: MoziaQuotaPolicy[] = []
  const disabledMatches: MoziaQuotaPolicy[] = []

  for (const policy of ordered) {
    if (!modelMatchesQuotaPolicy(policy, modelName)) continue
    if (policy.enabled) {
      matchedCandidates.push(policy)
    } else {
      disabledMatches.push(policy)
    }
  }

  const winner = matchedCandidates[0] ?? null
  if (!winner) {
    return {
      matchedPolicy: null,
      matchedCandidates: [],
      disabledMatches,
      allowedSources: ['gift', 'paid'],
      consumeOrder: 'gift_first',
      isDefaultFallback: true,
    }
  }

  return {
    matchedPolicy: winner,
    matchedCandidates,
    disabledMatches,
    allowedSources: parseQuotaSources(winner.allowed_sources),
    consumeOrder: normalizeQuotaConsumeOrder(winner.consume_order),
    isDefaultFallback: false,
  }
}

export type PatternSuggestion = {
  labelKey: string
  pattern: string
  matchType: MoziaQuotaMatchType
}

export function derivePatternSuggestions(
  rawInput: string
): PatternSuggestion[] {
  const trimmed = rawInput.trim()
  if (!trimmed || trimmed.includes('*')) return []

  const suggestions: PatternSuggestion[] = [
    {
      labelKey: 'Exact model',
      pattern: trimmed,
      matchType: 'exact',
    },
  ]

  const slashIndex = trimmed.indexOf('/')
  if (slashIndex > 0) {
    const vendorPrefix = trimmed.slice(0, slashIndex + 1)
    const modelBase = trimmed.slice(slashIndex + 1)
    suggestions.push({
      labelKey: 'Vendor prefix',
      pattern: vendorPrefix,
      matchType: 'prefix',
    })
    const firstSegment = modelBase.split('-')[0]
    if (firstSegment && firstSegment.length >= 2) {
      suggestions.push({
        labelKey: 'Family wildcard',
        pattern: `*${firstSegment}*`,
        matchType: 'wildcard',
      })
    }
  } else {
    const firstDash = trimmed.indexOf('-')
    if (firstDash > 1) {
      const prefix = trimmed.slice(0, firstDash + 1)
      suggestions.push({
        labelKey: 'Family prefix',
        pattern: prefix,
        matchType: 'prefix',
      })
      suggestions.push({
        labelKey: 'Family wildcard',
        pattern: `${prefix}*`,
        matchType: 'wildcard',
      })
    }
  }

  return suggestions
}

export type QuotaPolicyPresetId =
  | 'paid_only'
  | 'trial_gift_first'
  | 'paid_first_fallback'

export type QuotaPolicyPreset = {
  id: QuotaPolicyPresetId
  titleKey: string
  descriptionKey: string
  allowedSources: MoziaQuotaSource[]
  consumeOrder: MoziaQuotaConsumeOrder
  priority: number
}

export const QUOTA_POLICY_PRESETS: readonly QuotaPolicyPreset[] = [
  {
    id: 'paid_only',
    titleKey: 'Paid-only protection',
    descriptionKey:
      'Allow only paid top-up balance; block gift/trial abuse on high-cost models.',
    allowedSources: ['paid'],
    consumeOrder: 'paid_first',
    priority: 100,
  },
  {
    id: 'trial_gift_first',
    titleKey: 'Trial-friendly (Gift first)',
    descriptionKey:
      'Allow both gift and paid quota, spending registration/trial credits first.',
    allowedSources: ['gift', 'paid'],
    consumeOrder: 'gift_first',
    priority: 10,
  },
  {
    id: 'paid_first_fallback',
    titleKey: 'Paid first, gift fallback',
    descriptionKey:
      'Prefer paid balance first and fall back to gift quota when paid runs out.',
    allowedSources: ['paid', 'gift'],
    consumeOrder: 'paid_first',
    priority: 50,
  },
] as const
