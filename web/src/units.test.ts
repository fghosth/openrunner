import { describe, expect, it } from 'vitest'

import { formatDuration, formatPace } from './units'

// 这两个函数是「先四舍五入再拆位」的关键路径。历史 bug：分开取整会产出
// "5:60"（floor(359.6/60)=5、round(359.6-300)=60）且不向分钟进位——演示库的
// 同路线对比表里实拍到过 359.6 s/km。下面的回归用例钉住正确行为。
describe('formatPace', () => {
  it('metric：整分秒直接拆位', () => {
    expect(formatPace(300, 'metric')).toBe('5:00')
    expect(formatPace(275, 'metric')).toBe('4:35')
    expect(formatPace(60, 'metric')).toBe('1:00')
  })

  it('回归：先四舍五入再拆位，杜绝 5:60', () => {
    // 359.6 s/km —— 演示库同路线对比表实拍过的值。
    // 旧实现：floor(359.6/60)=5、round(59.6)=60 → "5:60"，且不进位。
    // 正确：round(359.6)=360 → 6:00。
    expect(formatPace(359.6, 'metric')).toBe('6:00')
    // 59.6 → round=60 → 1:00（不是 0:60）。
    expect(formatPace(59.6, 'metric')).toBe('1:00')
    // 3599.7 → round=3600 → 60:00（整分边界，不产生 59:60）。
    expect(formatPace(3599.7, 'metric')).toBe('60:00')
  })

  it('imperial：先换算 s/km→s/mi 再拆位', () => {
    // 359.6 s/km × 1.609344 ≈ 578.72 → round 579 → 9:39。
    expect(formatPace(359.6, 'imperial')).toBe('9:39')
    expect(formatPace(300, 'imperial')).toBe('8:03')
  })

  it('空值 / 非有限数回退为 —', () => {
    expect(formatPace(0, 'metric')).toBe('—')
    expect(formatPace(NaN, 'metric')).toBe('—')
    expect(formatPace(Infinity, 'metric')).toBe('—')
  })
})

describe('formatDuration', () => {
  it('秒 < 1 小时输出 m:ss', () => {
    expect(formatDuration(65)).toBe('1:05')
    expect(formatDuration(599)).toBe('9:59')
  })

  it('回归：先四舍五入再拆位，59.6s → 1:00 而非 0:60', () => {
    expect(formatDuration(59.6)).toBe('1:00')
  })

  it('≥ 1 小时输出 h:mm:ss', () => {
    expect(formatDuration(3661)).toBe('1:01:01')
    expect(formatDuration(3600)).toBe('1:00:00')
    // 3599.7 → round 3600 → 1:00:00（不是 60:00 / 59:60）。
    expect(formatDuration(3599.7)).toBe('1:00:00')
  })

  it('时长不随单位换算（与 formatPace 的本质区别）', () => {
    // 300s 在任何单位下都是 5:00；formatPace 英制会换算成 8:03。
    expect(formatDuration(300)).toBe('5:00')
  })

  it('空值 / 非正 / 非有限数回退为 —', () => {
    expect(formatDuration(0)).toBe('—')
    expect(formatDuration(-5)).toBe('—')
    expect(formatDuration(NaN)).toBe('—')
    expect(formatDuration(Infinity)).toBe('—')
  })
})
