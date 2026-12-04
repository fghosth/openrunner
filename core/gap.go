package core

// GAP 坡度修正配速（票 01）。
//
// 出处（可核实，两个独立来源逐系数一致）：
//
//	Minetti, Moia, Roi, Susta & Ferretti (2002). "Energy cost of walking and running
//	at extreme uphill and downhill slopes." J Appl Physiol 93(3):1039-1046.
//	doi:10.1152/japplphysiol.01177.2001
//
// 10 名跑者、跑台、坡度 −45%~+45%、间接测热法实测，五次多项式拟合：
//
//	Cr(g) = 155.4g⁵ − 30.4g⁴ − 43.3g³ + 46.3g² + 19.5g + 3.6   [J·kg⁻¹·m⁻¹]
//
// g 是坡度（高差 / 沿路距离，小数）。平路成本取多项式自己的 3.6
// （实测均值 3.40±0.24，是拟合在整个坡度区间上的折中），成本因子一律以它为分母。
//
// 折算口径：成本因子 f(g) = Cr(g)/Cr(0) **乘在距离上**，不是乘在配速上：
//
//	修正距离 = Σ f(gᵢ)·Δxᵢ      GAP = 总用时 / 修正距离
//
// 上坡 f>1 → 修正距离变大 → GAP 比实际配速快（同样的功在平路能跑得更快），
// 下坡反之。这也是 Strava 旧版 GAP 被逆向出来的口径。
//
// **下坡不需要另外造「下坡收益上限」**：实测曲线本身是 U 形 —— Cr 在约 −20% 处
// 最低（1.73），到 −45% 回升到 3.92，比平路还贵（离心制动）。多项式只在拟合区间
// −0.45~+0.45 内有效，超出**钳位**而不是外推。
//
// 与 Strava 的差别必须说清：Strava 2017 年起换成基于心率的自有模型（系数未公开），
// 所以这里的 GAP 与 Strava 显示值**不会逐值相同**。我们做的是可追溯的学术模型，
// 不是复刻它的数值。

const (
	minettiC5 = 155.4
	minettiC4 = -30.4
	minettiC3 = -43.3
	minettiC2 = 46.3
	minettiC1 = 19.5
	minettiC0 = 3.6

	// minettiMaxGrade 是多项式的拟合区间（±45%）。超出钳位：五次多项式在区间外
	// 会疯掉，而 GPS 噪声偶尔会算出离谱的坡度。
	minettiMaxGrade = 0.45

	// defaultGapWindowM 是分段的沿路长度。逐秒算坡度会被 GPS 海拔噪声淹没
	// （1 秒走 3 米、海拔抖 1 米就是 ±33%），所以按固定里程切段再取端点高差。
	// 50 米是实践里常用的量级：够平滑，又还看得出坡在哪。
	defaultGapWindowM = 50.0
)

// MinettiCostPerMeter 是坡度 grade（小数，0.1 = 10%）上的跑步净代谢成本 J·kg⁻¹·m⁻¹。
// 超出拟合区间按端点钳位，不外推。
func MinettiCostPerMeter(grade float64) float64 {
	if grade > minettiMaxGrade {
		grade = minettiMaxGrade
	}
	if grade < -minettiMaxGrade {
		grade = -minettiMaxGrade
	}
	// Horner：((((c5·g+c4)·g+c3)·g+c2)·g+c1)·g+c0
	return ((((minettiC5*grade+minettiC4)*grade+minettiC3)*grade+minettiC2)*grade+minettiC1)*grade + minettiC0
}

// GradeCostFactor 是「这个坡度比平路贵多少倍」。平路恒等于 1。
func GradeCostFactor(grade float64) float64 {
	flat := MinettiCostPerMeter(0)
	if flat <= 0 {
		return 1
	}
	return MinettiCostPerMeter(grade) / flat
}

// GapSegment 是一段坡度的修正明细（给剖面图用）。
type GapSegment struct {
	FromM         float64 `json:"fromM"`
	ToM           float64 `json:"toM"`
	Grade         float64 `json:"grade"` // 小数
	Factor        float64 `json:"factor"`
	PaceSecsPerKm float64 `json:"paceSecsPerKm"`
	GapSecsPerKm  float64 `json:"gapSecsPerKm"`
}

// GapResult 是一场跑步的坡度修正结果。
type GapResult struct {
	// ActualDistanceM 是累计距离末值；AdjustedDistanceM 是成本加权后的等效平路距离。
	ActualDistanceM   float64      `json:"actualDistanceM"`
	AdjustedDistanceM float64      `json:"adjustedDistanceM"`
	Segments          []GapSegment `json:"segments"`
	ElevationGainM    float64      `json:"elevationGainM"`
	// Flat 为真表示没有可用的海拔通道 —— 此时 GAP 恒等于实际配速。
	// UI 不该把「GAP == 配速」当成发现，而该说明没海拔数据。
	Flat bool `json:"flat"`
}

// HasAltitude 判断海拔通道是否可用。
//
// 只看「有没有非零值」而不是「通道长度 > 0」：缺测填 0 是流的约定，
// 一整条 0 的海拔等于没数据，不能当成「一路平在海拔 0 米」。
func HasAltitude(altM []float64) bool {
	for _, v := range altM {
		if v != 0 {
			return true
		}
	}
	return false
}

// GradeAdjustedRun 按 Minetti 成本把一场跑步折算成平路等效。
//
// distanceM 是累计距离（米；流的约定：单调不减、缺测填 0），altitudeM 是海拔（米），
// durationSecs 是总用时，windowM 是分段长度（<=0 用默认）。
//
// 时间按**每段占的采样数**分摊而不是按距离比例：停下来系鞋带那段时间
// 不该被摊到别的坡上去。
func GradeAdjustedRun(distanceM, altitudeM []float64, durationSecs, windowM float64) GapResult {
	if windowM <= 0 {
		windowM = defaultGapWindowM
	}
	n := len(distanceM)
	if n == 0 || len(altitudeM) < n || !HasAltitude(altitudeM) {
		d := 0.0
		if n > 0 {
			d = distanceM[n-1]
		}
		return GapResult{ActualDistanceM: d, AdjustedDistanceM: d, Flat: true}
	}
	secsPerSample := 0.0
	if durationSecs > 0 {
		secsPerSample = durationSecs / float64(n)
	}

	res := GapResult{}
	segAlt0, segDist0, segEnd := altitudeM[0], distanceM[0], distanceM[0]
	segSamples := 0
	elevGain := 0.0
	prevAlt := altitudeM[0]

	flush := func(end int) {
		dx := distanceM[end] - segDist0
		secs := float64(segSamples) * secsPerSample
		if dx > 0 {
			grade := (altitudeM[end] - segAlt0) / dx
			factor := GradeCostFactor(grade)
			res.AdjustedDistanceM += factor * dx
			seg := GapSegment{FromM: segEnd, ToM: distanceM[end], Grade: grade, Factor: factor}
			if secs > 0 {
				seg.PaceSecsPerKm = secs / dx * 1000
				seg.GapSecsPerKm = secs / (factor * dx) * 1000
			}
			res.Segments = append(res.Segments, seg)
		}
		// 没前进的段（停下、GPS 抖动）不产生修正距离，但时间不追回
		segAlt0, segDist0, segEnd, segSamples = altitudeM[end], distanceM[end], distanceM[end], 0
	}

	for i := 1; i < n; i++ {
		if d := altitudeM[i] - prevAlt; d > 0 {
			elevGain += d
		}
		prevAlt = altitudeM[i]
		segSamples++
		if distanceM[i]-segDist0 >= windowM {
			flush(i)
		}
	}
	if distanceM[n-1] > segDist0 {
		flush(n - 1)
	}
	res.ActualDistanceM = distanceM[n-1]
	res.ElevationGainM = elevGain
	// 数值兜底：海拔是常数时因子恒为 1，修正距离应等于实际距离；
	// 浮点累加可能差出 1e-9，别让它看起来像「坡道修正了 0.0000001%」
	if res.AdjustedDistanceM <= 0 {
		res.AdjustedDistanceM = res.ActualDistanceM
	}
	return res
}

// GapSecsPerKm 返回坡度修正配速；没有可用距离时返回 0。
func (g GapResult) GapSecsPerKm(durationSecs float64) float64 {
	if g.AdjustedDistanceM <= 0 || durationSecs <= 0 {
		return 0
	}
	return durationSecs / g.AdjustedDistanceM * 1000
}

// ActualSecsPerKm 返回实际平均配速，和 GAP 同一个分母口径好对比。
func (g GapResult) ActualSecsPerKm(durationSecs float64) float64 {
	if g.ActualDistanceM <= 0 || durationSecs <= 0 {
		return 0
	}
	return durationSecs / g.ActualDistanceM * 1000
}
