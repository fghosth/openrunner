import { useEffect, useMemo, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import * as echarts from 'echarts'
import { usePalette } from '../palette'
import {
  activityEfforts,
  activityGap,
  activityMatches,
  activitySplits,
  bestEfforts,
  type EffortsPayloadT,
  type GapSeriesT,
  type MatchesPayloadT,
  type PBPayloadT,
  type SplitsPayloadT,
} from '../api'
import { formatDistance, formatDuration, formatPace, formatPaceDelta, paceUnit, useUnit } from '../units'
import { readActiveAthlete } from '../athlete'
import { useLocale } from '../i18n'
import { joinRefs, useNarrowWidth } from '../useNarrow'

/** 分析区共用的卡片外壳。刻意不复刻 Strava 的版式，只借它「分析概念」。 */
function AnalysisCard({ title, note, children }: { title: string; note?: string; children: React.ReactNode }) {
  return (
    <section className="mt-6 rounded-lg border border-border bg-card p-4">
      <h2 className="text-sm font-medium text-muted-foreground">{title}</h2>
      {note && <p className="mt-1 text-xs leading-relaxed text-muted-foreground">{note}</p>}
      <div className="mt-3">{children}</div>
    </section>
  )
}

function Stat({ label, value }: { label: string; value: string }) {
  return (
    <div className="mr-4 mb-2 inline-block">
      <div className="text-xs text-muted-foreground">{label}</div>
      <div className="font-mono text-sm">{value}</div>
    </div>
  )
}

/** GAP：坡度修正配速（票 01）。没海拔时如实说明，不假装是个发现。 */
export function GapBlock({ activityId }: { activityId: number }) {
  const { t } = useLocale()
  const { unit } = useUnit()
  const p = usePalette()
  const [data, setData] = useState<GapSeriesT | null>(null)
  const chartRef = useRef<HTMLDivElement | null>(null)
  const chart = useRef<echarts.ECharts | null>(null)
  const [narrow, attach] = useNarrowWidth(640, () => chart.current?.resize())
  const setRef = useMemo(() => joinRefs<HTMLDivElement>(chartRef, attach), [attach])

  // 卸载时销毁实例：ECharts 会在 window 上挂 resize 监听，
  // 不 dispose 的话每次进出详情页都留一份（Trends/ActivityDetail 已经这么做了）。
  useEffect(() => () => {
    chart.current?.dispose()
    chart.current = null
  }, [])

  useEffect(() => {
    const athleteId = readActiveAthlete()
    if (!athleteId) return
    activityGap(athleteId, activityId)
      .then(setData)
      .catch(() => setData(null))
  }, [activityId])

  useEffect(() => {
    if (!chartRef.current || !data || data.flat || data.segments.length === 0) return
    if (!chart.current) chart.current = echarts.init(chartRef.current)
    const segs = data.segments
    chart.current.setOption(
      {
        backgroundColor: 'transparent',
        tooltip: {
          trigger: 'axis',
          backgroundColor: p.card,
          borderColor: p.hair2,
          textStyle: { color: p.text },
        },
        grid: { left: narrow ? 38 : 50, right: narrow ? 8 : 20, top: 20, bottom: 28 },
        xAxis: {
          type: 'category',
          data: segs.map((s) => (s.fromM / 1000).toFixed(1)),
          axisLabel: { color: p.muted, fontSize: 10 },
        },
        yAxis: [
          { type: 'value', name: '%', axisLabel: { color: p.muted, fontSize: 10 }, splitLine: { lineStyle: { color: p.hair } } },
        ],
        series: [
          {
            type: 'bar',
            name: t('gapTitle'),
            data: segs.map((s) => ({
              value: +(s.grade * 100).toFixed(1),
              itemStyle: { color: s.grade >= 0 ? p.accent : p.text3 },
            })),
          },
        ],
      },
      true,
    )
  }, [data, narrow, p, t])

  if (!data) return null
  const diff = data.actualSecsPerKm - data.gapSecsPerKm
  return (
    <AnalysisCard title={t('gapTitle')} note={t('gapNote')}>
      <div className="flex flex-wrap">
        <Stat label={t('detailAvgPace')} value={formatPace(data.actualSecsPerKm, unit)} />
        <Stat label="GAP" value={data.flat ? '—' : formatPace(data.gapSecsPerKm, unit)} />
        {!data.flat && Math.abs(diff) >= 1 && (
          <Stat
            label={t('gapVsActual', { dir: diff > 0 ? t('gapFaster') : t('gapSlower') })}
            value={formatPace(Math.abs(diff), unit) + ' ' + paceUnit(unit)}
          />
        )}
        {!data.flat && <Stat label={t('gapAdjusted')} value={(data.adjustedDistanceM / 1000).toFixed(2) + ' km'} />}
      </div>
      {data.flat ? (
        <p className="text-xs text-muted-foreground">{t('gapFlat')}</p>
      ) : (
        <div ref={setRef} className="h-40 w-full" aria-label={t('gapTitle')} />
      )}
    </AnalysisCard>
  )
}

/** 最好成绩 + 时长曲线（票 02/03）。 */
export function EffortsBlock({ activityId }: { activityId: number }) {
  const { t } = useLocale()
  const p = usePalette()
  const { unit } = useUnit()
  const [data, setData] = useState<EffortsPayloadT | null>(null)
  const [tab, setTab] = useState<'power' | 'speed'>('speed')
  const chartRef = useRef<HTMLDivElement | null>(null)
  const chart = useRef<echarts.ECharts | null>(null)
  const [narrow, attach] = useNarrowWidth(640, () => chart.current?.resize())
  const setRef = useMemo(() => joinRefs<HTMLDivElement>(chartRef, attach), [attach])

  useEffect(() => () => {
    chart.current?.dispose()
    chart.current = null
  }, [])

  useEffect(() => {
    const athleteId = readActiveAthlete()
    if (!athleteId) return
    activityEfforts(athleteId, activityId)
      .then(setData)
      .catch(() => setData(null))
  }, [activityId])

  const curve = useMemo(() => (data ? (tab === 'power' ? data.power : data.speed) : []), [data, tab])
  useEffect(() => {
    if (!chartRef.current || curve.length === 0) return
    if (!chart.current) chart.current = echarts.init(chartRef.current)
    chart.current.setOption(
      {
        backgroundColor: 'transparent',
        tooltip: {
          trigger: 'axis',
          backgroundColor: p.card,
          borderColor: p.hair2,
          textStyle: { color: p.text },
        },
        grid: { left: narrow ? 42 : 54, right: narrow ? 8 : 20, top: 20, bottom: 30 },
        xAxis: {
          type: 'log',
          name: 's',
          data: curve.map((c) => c.secs),
          axisLabel: { color: p.muted, fontSize: 10, formatter: (v: number) => (v >= 60 ? `${v / 60}m` : `${v}s`) },
        },
        yAxis: {
          type: 'value',
          axisLabel: { color: p.muted, fontSize: 10 },
          splitLine: { lineStyle: { color: p.hair } },
        },
        series: [
          {
            type: 'line',
            smooth: true,
            symbol: 'circle',
            data: curve.map((c) => +c.value.toFixed(tab === 'power' ? 0 : 2)),
            lineStyle: { color: p.accent },
            itemStyle: { color: p.accent },
          },
        ],
      },
      true,
    )
  }, [curve, narrow, p, tab])

  if (!data || data.efforts.length === 0) return null
  return (
    <AnalysisCard title={t('effortsTitle')} note={t('effortsNote')}>
      <div className="flex flex-wrap gap-x-4 gap-y-2">
        {data.efforts.map((e) => (
          <div key={e.kind + e.label} className="w-20">
            <div className="text-xs text-muted-foreground">{e.label}</div>
            <div className="font-mono text-sm">
              {e.kind === 'distance' ? formatPace(e.paceSecsPerKm, unit) : (e.distanceM! / (unit === 'imperial' ? 1609.34 : 1000)).toFixed(2)}
            </div>
          </div>
        ))}
      </div>
      <div className="mt-4 flex items-center gap-2">
        <span className="text-sm text-muted-foreground">{t('curveTitle')}</span>
        {(['speed', 'power'] as const).map((k) =>
          (data[k]?.length ?? 0) > 0 ? (
            <button
              key={k}
              onClick={() => setTab(k)}
              className={`rounded border px-2 py-0.5 text-xs ${tab === k ? 'border-accent text-accent' : 'border-border text-muted-foreground'}`}
            >
              {t(k === 'power' ? 'curvePower' : 'curveSpeed')}
            </button>
          ) : null,
        )}
      </div>
      {curve.length > 0 ? <div ref={setRef} className="h-44 w-full" /> : <p className="text-xs text-muted-foreground">{t('curveEmpty')}</p>}
    </AnalysisCard>
  )
}

/** 分段（票 04）。设备分段尚未落库，如实标「自动每公里」。 */
export function SplitsBlock({ activityId }: { activityId: number }) {
  const { t } = useLocale()
  const { unit } = useUnit()
  const [data, setData] = useState<SplitsPayloadT | null>(null)
  useEffect(() => {
    const athleteId = readActiveAthlete()
    if (!athleteId) return
    activitySplits(athleteId, activityId)
      .then(setData)
      .catch(() => setData(null))
  }, [activityId])
  if (!data || data.splits.length === 0) return null
  const fastest = Math.min(...data.splits.map((s) => s.paceSecsPerKm))
  return (
    <AnalysisCard
      title={t('splitsTitle')}
      note={data.source === 'device' ? t('splitsDevice') : t('splitsAuto')}
    >
      <table className="w-full text-sm">
        <thead>
          <tr className="text-left text-xs text-muted-foreground">
            <th className="font-normal">{t('splitsColSplit')}</th>
            <th className="font-normal">{t('splitsColPace')}</th>
            <th className="font-normal">{t('splitsColTime')}</th>
            <th className="font-normal">{t('splitsColElev')}</th>
          </tr>
        </thead>
        <tbody>
          {data.splits.map((s) => (
            <tr key={s.index} className="border-t border-border">
              <td className="py-1 font-mono">{s.index}</td>
              <td className={`py-1 font-mono ${Math.abs(s.paceSecsPerKm - fastest) < 0.5 ? 'text-accent' : ''}`}>
                {formatPace(s.paceSecsPerKm, unit)}
              </td>
              <td className="py-1 font-mono text-muted-foreground">{formatDuration(s.secs)}</td>
              <td className="py-1 font-mono text-muted-foreground">{s.elevationM ? `${s.elevationM.toFixed(0)} m` : ''}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </AnalysisCard>
  )
}

/** 同路线历史对比（票 05，Matched Activities）。 */
export function MatchesBlock({ activityId }: { activityId: number }) {
  const { t } = useLocale()
  const { unit } = useUnit()
  const [data, setData] = useState<MatchesPayloadT | null>(null)
  useEffect(() => {
    const athleteId = readActiveAthlete()
    if (!athleteId) return
    activityMatches(athleteId, activityId)
      .then(setData)
      .catch(() => setData(null))
  }, [activityId])
  if (!data) return null
  if (!data.matched) {
    // 没匹配上是正常结果，不是错误：如实说明原因，不给空表
    return (
      <AnalysisCard title={t('matchesTitle')}>
        <p className="text-xs text-muted-foreground">
          {t(data.reason === 'no-gps' ? 'matchesNoGps' : data.reason === 'planned' ? 'matchesPlanned' : 'matchesNoMatch')}
        </p>
      </AnalysisCard>
    )
  }
  return (
    <AnalysisCard
      title={t('matchesTitle')}
      // 把「最快是谁、多快」写进小标题：否则「与最快差」这一列没有参照物，
      // 读者只能猜"差的是时间还是配速"。顺带让 matchesBest 这个 key 不再是死代码。
      note={`${t('matchesCount', { n: data.count, rank: data.rank })} · ${t('matchesBest', {
        pace: formatPace(data.best.paceSecsPerKm, unit) + paceUnit(unit),
        date: data.best.date,
      })}`}
    >
      <table className="w-full text-sm">
        <thead>
          <tr className="text-left text-xs text-muted-foreground">
            <th className="font-normal">{t('matchesColRank')}</th>
            <th className="font-normal">{t('pbColDate')}</th>
            <th className="font-normal">{t('pbColDistance')}</th>
            <th className="font-normal">{t('splitsColPace')}</th>
            <th className="font-normal">{t('matchesColDelta')}</th>
          </tr>
        </thead>
        <tbody>
          {data.matches.map((m, i) => (
            <tr key={m.activityId} className={`border-t border-border ${m.isThisOne ? 'text-accent' : ''}`}>
              <td className="py-1 font-mono">{i + 1}</td>
              <td className="py-1">
                <Link className="hover:underline" to={`/activities/${m.activityId}`}>
                  {m.date}
                </Link>
              </td>
              {/* 距离必须显示：同路线允许总距离差 2km，不显示距离的话
                  "配速更慢但名次更前"看起来像 bug（其实是不同长度）。 */}
              <td className="py-1 font-mono text-muted-foreground">
                {formatDistance(m.distanceM, unit)}
              </td>
              <td className="py-1 font-mono">{formatPace(m.paceSecsPerKm, unit)}</td>
              <td className="py-1 font-mono text-muted-foreground">
                {/* 单位跟着 unit 走：旁边配速列在英制下是 min/mi，差值写死 s/km 会让相邻两列打架 */}
                {formatPaceDelta(m.deltaVsBestPaceSecs, unit)}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </AnalysisCard>
  )
}

/** 个人最佳页（票 02）。 */
export default function BestEffortsPage() {
  const { t } = useLocale()
  const { unit } = useUnit()
  const [data, setData] = useState<PBPayloadT | null>(null)
  const [error, setError] = useState('')
  useEffect(() => {
    const athleteId = readActiveAthlete()
    if (!athleteId) return
    bestEfforts(athleteId)
      .then(setData)
      .catch((e: Error) => setError(e.message))
  }, [])
  const distance = (data?.records ?? [])
    .filter((r) => r.kind === 'distance')
    .sort((a, b) => (a.distanceM ?? 0) - (b.distanceM ?? 0))
  const duration = (data?.records ?? []).filter((r) => r.kind === 'duration').sort((a, b) => (a.targetSecs ?? 0) - (b.targetSecs ?? 0))
  return (
    // 版心跟着窗口走（--page-max），和其它数据页一致。
    // 之前写死 max-w-3xl，宽屏上整页缩在中间一小块 —— 这个坑用户已经反馈过两次。
    <main className="mx-auto max-w-[var(--page-max)] px-4 py-6 sm:px-6">
      <h1 className="mb-1 text-lg font-medium">{t('pbTitle')}</h1>
      {data && <p className="mb-4 text-xs text-muted-foreground">{t('pbScanned', { n: data.scanned })}</p>}
      {error && <p className="text-sm text-danger">{error}</p>}
      {data && distance.length === 0 && duration.length === 0 && (
        <p className="text-sm text-muted-foreground">{t('pbEmpty')}</p>
      )}
      {/* 两张表宽屏并排：四列的表单独铺满 2560 会让每列之间空出一整屏，
          并排才是「伸缩到合适的宽度」而不是单纯变宽。 */}
      <div className="grid gap-x-8 gap-y-2 lg:grid-cols-2">
        {[distance, duration].map((rows, i) =>
          rows.length === 0 ? null : (
            <table key={i} className="mb-4 w-full text-sm">
              <thead>
                <tr className="text-left text-xs text-muted-foreground">
                  <th className="font-normal">{i === 0 ? t('pbColDistance') : t('pbColDuration')}</th>
                  <th className="font-normal">{t('splitsColPace')}</th>
                  <th className="font-normal">{i === 0 ? t('splitsColTime') : t('pbColDistance')}</th>
                  <th className="font-normal">{t('pbColDate')}</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((r) => (
                  <tr key={r.kind + r.label} className="border-t border-border">
                    <td className="py-1">{r.labelKey ? t(r.labelKey as never) : r.label}</td>
                    <td className="py-1 font-mono">{formatPace(r.paceSecsPerKm, unit)}</td>
                    <td className="py-1 font-mono text-muted-foreground">
                      {r.kind === 'distance' ? formatDuration(r.seconds) : `${((r.bestDistanceM ?? 0) / 1000).toFixed(2)} km`}
                    </td>
                    <td className="py-1">
                      <Link className="text-accent hover:underline" to={`/activities/${r.activityId}`}>
                        {r.date}
                      </Link>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          ),
        )}
      </div>
    </main>
  )
}
