import { test, expect } from 'vitest'
import { trafficFlow } from '../src/lib/traffic-flow'

test('projection preserves every byte including the grouped tail and large counters', () => {
  const links = Array.from({ length: 14 }, (_, i) => ({ user_id: 'u' + i, node_id: 'n' + (i % 9), upload_bytes: '9007199254740993', download_bytes: '7' }))
  const flow = trafficFlow(links)
  expect(flow.ribbons.length).toBeLessThanOrEqual(36)
  const total = 14n * 9007199254741000n
  expect(flow.ribbons.reduce((s, l) => s + l.bytes, 0n)).toBe(total)
  for (const points of [flow.nodes, flow.users]) {
    expect(points.at(-1)?.id).toBe('')
    expect(points.reduce((s, p) => s + p.total, 0n)).toBe(total)
  }
  expect(trafficFlow([]).ribbons).toEqual([])
})
