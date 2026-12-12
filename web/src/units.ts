import { createContext, createElement, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'

/** 单位制（对齐 running_page 的 metric/imperial 切换）。
 *
 * 存 localStorage 并挂在 Context 上，这样切换后所有使用方立即重渲染
 * （模块级变量做不到这点）。
 */

export type Unit = 'metric' | 'imperial'

const STORAGE_KEY = 'openrunner.unit'
const KM_PER_MILE = 1.609344
const FT_PER_M = 3.280839895

type Ctx = { unit: Unit; setUnit: (u: Unit) => void }

const UnitContext = createContext<Ctx>({ unit: 'metric', setUnit: () => undefined })

function readUnit(): Unit {
  const v = localStorage.getItem(STORAGE_KEY)
  return v === 'imperial' ? 'imperial' : 'metric'
}

export function UnitProvider({ children }: { children: ReactNode }) {
  const [unit, setUnitState] = useState<Unit>(readUnit)

  const setUnit = useCallback((u: Unit) => {
    setUnitState(u)
    localStorage.setItem(STORAGE_KEY, u)
  }, [])

  const value = useMemo(() => ({ unit, setUnit }), [unit, setUnit])
  // .ts 文件不带 JSX；provider 用 createElement（react-refresh 只允许组件文件导出组件）
  return createElement(UnitContext.Provider, { value }, children)
}

export function useUnit(): Ctx {
  return useContext(UnitContext)
}

// ---------- 格式化 ----------

/** 距离（米）→ 带单位数值。返回 [数值, 单位]。 */
export function distanceValue(meters: number, unit: Unit): [number, string] {
  if (unit === 'imperial') return [meters / 1000 / KM_PER_MILE, 'mi']
  return [meters / 1000, 'km']
}

export function formatDistance(meters: number, unit: Unit, digits?: number): string {
  const [v, u] = distanceValue(meters, unit)
  const d = digits ?? (v >= 100 ? 0 : 1)
  return `${v.toFixed(d)} ${u}`
}

/** 配速：输入 secs/km，输出目标单位下的 mm:ss。 */
export function formatPace(secsPerKm: number, unit: Unit): string {
  if (!secsPerKm || !Number.isFinite(secsPerKm)) return '—'
  const v = unit === 'imperial' ? secsPerKm * KM_PER_MILE : secsPerKm
  // 先四舍五入到整秒再拆位。分开取整会出 "5:60"：359.6 s/km 时
  // floor(359.6/60)=5、round(59.6)=60 → "5:60"，而且不向分钟进位。
  // 演示库的同路线对比表里实拍到过这个值。
  const total = Math.round(v)
  return `${Math.floor(total / 60)}:${String(total % 60).padStart(2, '0')}`
}

/** 时长（秒）→ mm:ss / h:mm:ss。**
 *
 * 与 formatPace 不是一回事：配速要按单位换算（/km ↔ /mi），**时长不换算**。
 * 拿 formatPace 显示「本段用时」在英制下会凭空多出 60.9%（300s 显示成 8:03），
 * 这是真实发生过的错法，所以单独一个函数，名字也不带 pace。
 */
export function formatDuration(secs: number): string {
  if (!secs || !Number.isFinite(secs) || secs <= 0) return '—'
  const total = Math.round(secs)
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = total % 60
  const ss = String(s).padStart(2, '0')
  if (h > 0) return `${h}:${String(m).padStart(2, '0')}:${ss}`
  return `${m}:${ss}`
}

export function paceUnit(unit: Unit): string {
  return unit === 'imperial' ? '/mi' : '/km'
}

/** 配速**差**（输入 secs/km 的差值）→ 带单位的增量文本，如 `+12s/km`。
 *
 * 为什么不复用 formatPace：formatPace 输出的是**配速本身**的 mm:ss，
 * 而这里是两场配速之差（几秒到几十秒），套 mm:ss 会读成「1 分钟」。
 * 单位换算必须与 formatPace 同步：同路线对比表的配速列在英制下是 min/mi，
 * 差值若写死 s/km，相邻两列就是两个单位 —— 这是实拍到过的错法。
 */
export function formatPaceDelta(secsPerKm: number, unit: Unit): string {
  if (!Number.isFinite(secsPerKm)) return '—'
  const v = unit === 'imperial' ? secsPerKm * KM_PER_MILE : secsPerKm
  const n = Math.round(v)
  // 判 0 必须判**取整后**的值。判原值的话 0.3 s/km 会绕过它印成 `0s/km` ——
  // 而那一行的配速和最快那行显示出来一模一样（实拍 09f-match.png 里两行都是
  // 4:58，差值列却写 0s/km），读者只会当成 bug。取整后为 0 = 显示精度下没差别，如实给 —。
  if (n === 0) return '—'
  // 服务端保证差值 ≥ 0（按配速升序排，最快那场恒为 0）；负数只可能是上游改了口径。
  return `${n > 0 ? '+' : ''}${n}s${paceUnit(unit)}`
}
/** 爬升（米）→ 带单位。 */
export function formatElevation(meters: number, unit: Unit): string {
  if (unit === 'imperial') return `${(meters * FT_PER_M).toFixed(0)} ft`
  return `${meters.toFixed(0)} m`
}

/** 速度（m/s）→ 带单位（骑行常用）。 */
export function formatSpeed(mps: number, unit: Unit): string {
  if (mps <= 0) return '—'
  const kph = mps * 3.6
  return unit === 'imperial' ? `${(kph / KM_PER_MILE).toFixed(1)} mph` : `${kph.toFixed(1)} km/h`
}

/** 只在首次挂载时把单位写回（避免 SSR/首屏闪烁时缺失）。 */
export function useUnitEffectSync() {
  const { unit } = useUnit()
  useEffect(() => {
    document.documentElement.dataset.unit = unit
  }, [unit])
}
