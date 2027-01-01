import { describe, it, expect } from 'vitest'
import { hostNamesById } from './hostNames'
import type { FlowRecord } from '../flows'

function row(host_id: string, host?: string): FlowRecord {
  return {
    sip: '10.0.0.1',
    dip: '10.0.0.2',
    dport: 443,
    proto: 6,
    bytes_in: 1,
    bytes_out: 1,
    bytes_total: 2,
    packets_in: 1,
    packets_out: 1,
    packets_total: 2,
    host,
    host_id,
    bidirectional: true,
    _raw: {} as any,
  }
}

describe('hostNamesById', () => {
  it('names a sensor by the hostname its rows report first', () => {
    const names = hostNamesById([row('id-a', 'edge-a-reported')], {
      'id-a': { code: 'ok', host: 'edge-a-registered' },
    })
    expect(names.get('id-a')).toBe('edge-a-reported')
  })

  it('falls back to the registered host of the status entry when there are no rows', () => {
    const names = hostNamesById([], {
      'id-a': { code: 'error', message: 'unreachable', host: 'edge-a' },
      'id-b': { code: 'empty', host: 'edge-b' },
    })
    expect(names.get('id-a')).toBe('edge-a')
    expect(names.get('id-b')).toBe('edge-b')
  })

  it('falls back to the registered host when rows carry no hostname', () => {
    const names = hostNamesById([row('id-a')], { 'id-a': { code: 'ok', host: 'edge-a' } })
    expect(names.get('id-a')).toBe('edge-a')
  })

  it('has no name for an ID without rows or registered host, so the ID is shown', () => {
    const names = hostNamesById([row('id-b', 'edge-b')], { 'id-a': { code: 'error' } })
    expect(names.has('id-a')).toBe(false)
    expect(names.get('id-a') || 'id-a').toBe('id-a')
    expect(names.get('id-b')).toBe('edge-b')
  })

  it('tolerates missing statuses', () => {
    expect(hostNamesById([], undefined).size).toBe(0)
  })
})
