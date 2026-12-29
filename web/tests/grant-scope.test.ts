import { expect, test } from 'vitest'
import { fetchGrantInventory } from '../src/lib/grants'
import type { Node } from '../src/api/types'
import { grantScope, selectionSize } from '../src/lib/grant-scope'

test('loads users past page ten in bounded batches without duplicates', async () => {
  let active = 0, peak = 0
  const users = await fetchGrantInventory(async page => {
    peak = Math.max(peak, ++active)
    await Promise.resolve()
    active--
    return { page_size: 50, total: 501, items: [{ id: String(page) }, { id: 'same' }] }
  })
  expect(peak).toBe(4)
  expect(users).toHaveLength(12)
  expect(users.at(-1)?.id).toBe('11')
})

const nodes = ['jp', 'hk', 'jp'].map((region, i) => ({
  id: String(i), region, enabled: i !== 2,
  managed_endpoints: ['tuic', 'anytls', 'vless'].map((protocol, j) => ({ protocol, inbound_id: protocol, tag: protocol, port: 443 + j, retiring: j === 2 })),
})) as Node[]

test('region and protocol limit grants to explicit available inbounds', () => {
  expect(grantScope(nodes, 'jp', 'tuic', '').targets).toEqual([{ node_id: '0', inbound_id: 'tuic' }])
  expect(grantScope(nodes, '', '', 'HK').targets.map(e => e.node_id)).toEqual(['1', '1'])
  expect(grantScope(nodes, '', '', '444').targets.map(e => e.inbound_id)).toEqual(['anytls', 'anytls'])
  expect(grantScope(nodes, 'jp', '', 'vless').targets).toEqual([])
  expect(grantScope(nodes, '', '', '').targets).toHaveLength(4)
})
test('overlapping groups, wildcard and direct grants count each entry once', () => {
  expect(selectionSize(nodes, new Map([['0', ['g']], ['2', ['g']]]), new Map([['0', new Set(['tuic'])], ['1', new Set(['*'])]]))).toEqual({nodes: 2, entries: 4})
})
