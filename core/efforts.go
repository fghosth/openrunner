package core

import "math"

// 最好成绩、时长曲线与自动分段（票 02/03/04）。
//
// 三件事共用一个前提：设备记录的**累计距离流**是权威值，速度通道的积分有几十米
// 误差（见 FastestOverDistance 的注释）。所以距离类都走累计距离，时长类走速度积分
// —— 后者没有别的选择，且误差在「12 分钟跑了多远」这个粒度上无关紧要。

// 时长类最好成绩的点（秒）。
var BestEffortDurations = []int{60, 180, 300, 600, 1800, 3600}

// 距离类最好成绩的点（米）。半马用 21097.5，与比赛标定一致。
var BestEffortDistances = []float64{1000, 3000, 5000, 10000, 15000, 20000, 21097.5, 42195}

// BestEffort 是一条最好成绩。距离类填 Secs，时长类填 DistanceM。
type BestEffort struct {
	Kind          string  `json:"kind"` // distance | duration
	Label         string  `json:"label"`
	TargetM       float64 `json:"targetM,omitempty"`
	TargetSecs    float64 `json:"targetSecs,omitempty"`
	Secs          float64 `json:"secs,omitempty"`
	DistanceM     float64 `json:"distanceM,omitempty"`
	PaceSecsPerKm float64 `json:"paceSecsPerKm,omitempty"`
}

// RunBestEfforts 算一场活动**内部**任意起终点的最好成绩。
//
// 是「内部」而不是「整场」：一次 10km 跑里的前 5km 可能就是他最好的 5K，
// 只看整场距离会把这种成绩整个漏掉。
func RunBestEfforts(st Stream) []BestEffort {
	out := make([]BestEffort, 0, len(BestEffortDistances)+len(BestEffortDurations))
	for _, d := range BestEffortDistances {
		secs, ok := FastestOverDistance(st.DistanceM, st.RecIntervalSecs, d)
		if !ok || secs <= 0 {
			continue
		}
		out = append(out, BestEffort{
			Kind: "distance", Label: DistanceLabel(d), TargetM: d, Secs: secs,
			PaceSecsPerKm: secs / d * 1000,
		})
	}
	for _, secs := range BestEffortDurations {
		best := math.Inf(-1)
		for _, p := range BestEfforts(st.SpeedKph, st.RecIntervalSecs, []int{secs}) {
			if p.DistanceM > best {
				best = p.DistanceM
			}
		}
		if math.IsInf(best, -1) || best <= 0 {
			continue
		}
		out = append(out, BestEffort{
			Kind: "duration", Label: DurationLabel(secs), TargetSecs: float64(secs), DistanceM: best,
			PaceSecsPerKm: float64(secs) / best * 1000,
		})
	}
	return out
}

// DistanceLabel 是距离的展示名（1K / 5K / 10K / 半马 / 全马）。
func DistanceLabel(m float64) string {
	switch {
	case math.Abs(m-21097.5) < 1:
		return "HM"
	case math.Abs(m-42195) < 1:
		return "FM"
	case math.Mod(m, 1000) == 0:
		return itoa(int(m/1000)) + "K"
	default:
		return itoa(int(m)) + "m"
	}
}

// DurationLabel 是时长的展示名（1min / 5min / 30min / 1h）。
func DurationLabel(secs int) string {
	if secs >= 3600 && secs%3600 == 0 {
		return itoa(secs/3600) + "h"
	}
	return itoa(secs/60) + "min"
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var b [12]byte
	i := len(b)
	for v > 0 {
		i--
		b[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// CurvePoint 是时长曲线上的一个点。
type CurvePoint struct {
	Secs  float64 `json:"secs"`
	Value float64 `json:"value"`
}

// MeanMaxCurve 是「每个时长内平均值的最大者」—— 功率曲线 / 配速曲线的骨架。
//
// 用前缀和做滑动窗口，O(n) 一个时长。恒定输出时曲线必须是水平线（有测试钉住），
// 单点尖峰不许污染长窗口。
func MeanMaxCurve(values []float64, intervalSecs int, durationsSecs []int) []CurvePoint {
	if intervalSecs <= 0 || len(values) == 0 {
		return nil
	}
	n := len(values)
	prefix := make([]float64, n+1)
	for i, v := range values {
		prefix[i+1] = prefix[i] + v
	}
	out := make([]CurvePoint, 0, len(durationsSecs))
	for _, d := range durationsSecs {
		w := d / intervalSecs
		if w < 1 || w > n {
			continue // 比整场还长的窗口没有意义
		}
		best := 0.0
		for i := w; i <= n; i++ {
			if m := (prefix[i] - prefix[i-w]) / float64(w); m > best {
				best = m
			}
		}
		if best > 0 {
			out = append(out, CurvePoint{Secs: float64(d), Value: best})
		}
	}
	return out
}

// DefaultCurveDurations 是时长曲线的取样点（对数间隔，10 秒~60 分钟）。
var DefaultCurveDurations = []int{10, 30, 60, 120, 300, 600, 1200, 1800, 3600}

// Split 是一段（默认每公里）。
type Split struct {
	Index         int     `json:"index"`
	FromM         float64 `json:"fromM"`
	ToM           float64 `json:"toM"`
	Secs          float64 `json:"secs"`
	CumSecs       float64 `json:"cumSecs"`
	PaceSecsPerKm float64 `json:"paceSecsPerKm"`
	AvgHr         float64 `json:"avgHr,omitempty"`
	AvgGrade      float64 `json:"avgGrade,omitempty"`
	ElevationM    float64 `json:"elevationM,omitempty"`
}

// KilometerSplits 从累计距离流切每公里分段。
//
// 设备没给分段（或压根没有分段通道）时的兜底：Strava 也是这么做的，
// 但 UI 必须标明这是「自动每公里」而不是设备分段，两者边界会差几百米。
// 时间在采样点之间线性插值，最后不足一公里的尾巴也给出（Index 继续递增）。
func KilometerSplits(distanceM, altitudeM, hr []float64, intervalSecs int) []Split {
	n := len(distanceM)
	if n < 2 || intervalSecs <= 0 {
		return nil
	}
	alt := func(i int) float64 {
		if i >= 0 && i < len(altitudeM) {
			return altitudeM[i]
		}
		return 0
	}
	secsAt := func(i int) float64 { return float64(i * intervalSecs) }
	avgHr := func(lo, hi int) float64 {
		if hr == nil || hi <= lo {
			return 0
		}
		var sum float64
		var cnt int
		for k := lo; k <= hi && k < len(hr); k++ {
			if hr[k] > 0 {
				sum += hr[k]
				cnt++
			}
		}
		if cnt == 0 {
			return 0
		}
		return sum / float64(cnt)
	}

	out := []Split{}
	idx, segStart, segStartSecs := 1, 0, 0.0
	for i := 1; i < n; i++ {
		for distanceM[i]-distanceM[segStart] >= 1000 {
			// 在这一格与上一格之间线性插值找 crossing 点的时间
			span := distanceM[i] - distanceM[i-1]
			frac := 0.0
			if span > 0 {
				frac = (distanceM[segStart] + 1000 - distanceM[i-1]) / span
			}
			if frac < 0 {
				frac = 0
			}
			if frac > 1 {
				frac = 1
			}
			crossSecs := secsAt(i-1) + frac*float64(intervalSecs)
			secs := crossSecs - segStartSecs
			split := Split{Index: idx, FromM: distanceM[segStart], ToM: distanceM[segStart] + 1000,
				Secs: secs, CumSecs: crossSecs, PaceSecsPerKm: secs}
			split.AvgHr = avgHr(segStart, i)
			if d := alt(i) - alt(segStart); d > 0 {
				split.ElevationM = d
			}
			if dx := split.ToM - split.FromM; dx > 0 {
				split.AvgGrade = (alt(i) - alt(segStart)) / dx
			}
			out = append(out, split)
			idx++
			segStart, segStartSecs = i, crossSecs
		}
	}
	// 尾巴：不足一公里的最后一段也给出，否则总距离对不上
	if tail := distanceM[n-1] - distanceM[segStart]; tail > 100 {
		secs := secsAt(n-1) - segStartSecs
		last := Split{Index: idx, FromM: distanceM[segStart], ToM: distanceM[n-1],
			Secs: secs, CumSecs: secsAt(n - 1), PaceSecsPerKm: secs / tail * 1000}
		last.AvgHr = avgHr(segStart, n-1)
		if d := alt(n-1) - alt(segStart); d > 0 {
			last.ElevationM = d
		}
		last.AvgGrade = (alt(n-1) - alt(segStart)) / tail
		out = append(out, last)
	}
	return out
}
