package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"
)

// Stream 是 Activity 内按固定采样间隔记录的连续数据通道（见 CONTEXT.md）。
// 约定（沿用 01 文档 §1.2）：所有通道等长、按秒对齐、缺测填 0；距离为累计值（米）；
// 速度 km/h；功率 W；海拔 m；经纬度十进制度。
type Stream struct {
	RecIntervalSecs int       `json:"recIntervalSecs"`
	HeartRate       []float64 `json:"hr,omitempty"`       // bpm
	SpeedKph        []float64 `json:"speed,omitempty"`    // km/h
	DistanceM       []float64 `json:"distance,omitempty"` // 累计, m
	AltitudeM       []float64 `json:"alt,omitempty"`      // m
	Power           []float64 `json:"power,omitempty"`    // W
	Cadence         []float64 `json:"cad,omitempty"`      // rpm
	Latitude        []float64 `json:"lat,omitempty"`      // degrees
	Longitude       []float64 `json:"lon,omitempty"`      // degrees
}

// Seconds 返回流长度（采样点数 × 间隔 = 覆盖秒数）。
func (s Stream) Seconds() int {
	for _, ch := range [][]float64{
		s.HeartRate, s.SpeedKph, s.DistanceM, s.AltitudeM,
		s.Power, s.Cadence, s.Latitude, s.Longitude,
	} {
		if len(ch) > 0 {
			return len(ch)
		}
	}
	return 0
}

// Sample 是归一化前的单点样本；T 为绝对时间，字段缺省即缺测。
type Sample struct {
	T         time.Time
	HeartRate float64
	SpeedKph  float64
	DistanceM float64
	AltitudeM float64
	Power     float64
	Cadence   float64
	Latitude  float64
	Longitude float64
}

// 每次归一化最多展开的步数。
//
// 为什么需要这个上限：steps 直接决定 8 个通道各 make([]float64, steps)，
// 而 steps 由「首末采样点的时间跨度」决定，**与采样点个数无关**。
// 一个 1KB 的文件只要塞两个相隔几十年的 Trackpoint，就能让 steps 变成
// 十亿量级（实测 74 年跨度 → 23.3 亿步 → 8×8B ≈ 149GB），
// 后面还要把它序列化成 150GB 的 JSON 写进库里。
// 这不是假想：GPS 时间回绕、设备时钟错乱都会产生这种文件。
//
// 7 天是按「真实的单场活动」定的上限（1 秒采样 = 604800 点 × 8 通道 ≈ 39MB），
// 连多日超马都装得下；再长就不是一次活动，而是文件本身坏了。
const maxStreamSteps = 7 * 24 * 3600

// ErrStreamSpanTooLong 表示采样点覆盖的跨度大到展开会吃掉巨量内存。
// 上层（导入端点）会把它当成「这个文件不可用」报给用户，而不是硬算。
var ErrStreamSpanTooLong = errors.New("采样点时间跨度异常（首末相差过大，疑似时间戳损坏）")

// NormalizeStream 把乱序、含空洞的样本归一化为等间隔 Stream：
// 按时间排序后，以 interval 秒为步长从首点到末点展开，缺失秒填 0。
//
// 返回错误有两种：interval 非法，或时间跨度过大（见 maxStreamSteps）。
// 宁可让这次导入失败，也不展开一个会把进程打爆的数组。
func NormalizeStream(intervalSecs int, samples []Sample) (Stream, error) {
	if intervalSecs <= 0 {
		return Stream{}, fmt.Errorf("采样间隔非法: %d", intervalSecs)
	}
	if len(samples) == 0 {
		return Stream{RecIntervalSecs: intervalSecs}, nil
	}
	// 稳定排序而不是插入排序：插入排序对近序数据是 O(n)，但一个时间戳
	// 完全逆序的文件（设备时钟回拨、导出工具拼错）会退化成 O(n²)——
	// 10 万条记录就是 1e10 次比较，等于一次挂死。sort.SliceStable 是 O(n log n)，
	// 且同样保留「同一时刻取先出现者」的语义。
	sorted := make([]Sample, len(samples))
	copy(sorted, samples)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].T.Before(sorted[j].T) })

	first, last := sorted[0].T, sorted[len(sorted)-1].T
	steps := int(last.Sub(first).Seconds()/float64(intervalSecs)) + 1
	if steps > maxStreamSteps {
		return Stream{}, fmt.Errorf("%w：%d 个采样点覆盖了 %d 秒，展开后为 %d 步（上限 %d）",
			ErrStreamSpanTooLong, len(sorted), int(last.Sub(first).Seconds()), steps, maxStreamSteps)
	}
	byIndex := make(map[int]Sample, len(sorted))
	for _, s := range sorted {
		idx := int(s.T.Sub(first).Seconds() / float64(intervalSecs))
		if _, exists := byIndex[idx]; !exists { // 同秒重复取先到者
			byIndex[idx] = s
		}
	}

	out := Stream{
		RecIntervalSecs: intervalSecs,
		HeartRate:       make([]float64, steps),
		SpeedKph:        make([]float64, steps),
		DistanceM:       make([]float64, steps),
		AltitudeM:       make([]float64, steps),
		Power:           make([]float64, steps),
		Cadence:         make([]float64, steps),
		Latitude:        make([]float64, steps),
		Longitude:       make([]float64, steps),
	}
	for i := 0; i < steps; i++ {
		s, ok := byIndex[i]
		if !ok {
			continue // 空洞保持 0
		}
		out.HeartRate[i] = s.HeartRate
		out.SpeedKph[i] = s.SpeedKph
		out.DistanceM[i] = s.DistanceM
		out.AltitudeM[i] = s.AltitudeM
		out.Power[i] = s.Power
		out.Cadence[i] = s.Cadence
		out.Latitude[i] = s.Latitude
		out.Longitude[i] = s.Longitude
	}
	return out, nil
}

// Marshal 序列化为 JSON BLOB（存储形态见 ADR/票 12 决策）。
func (s Stream) Marshal() ([]byte, error) {
	return json.Marshal(s)
}

// UnmarshalStream 还原 Stream。
func UnmarshalStream(b []byte) (Stream, error) {
	var s Stream
	if err := json.Unmarshal(b, &s); err != nil {
		return Stream{}, err
	}
	return s, nil
}

// AvgHeartRate 非零心率样本的均值；无心率数据返回 0。
func (s Stream) AvgHeartRate() float64 {
	sum, n := 0.0, 0
	for _, hr := range s.HeartRate {
		if hr > 0 {
			sum += hr
			n++
		}
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

// StreamStats 单条 Stream 的派生统计（详情页展示用，不入库）。
type StreamStats struct {
	// AvgCadenceSpm 平均步频（步/分，双侧）。FIT 的 cadence 对跑步是**单脚**值，
	// 这里已 ×2 换算成 Garmin Connect 那种 steps/min。
	AvgCadenceSpm float64 `json:"avgCadenceSpm"`
	// MaxCadenceSpm 最大步频（同样已 ×2）。
	MaxCadenceSpm float64 `json:"maxCadenceSpm"`
	// TotalSteps 总步数。
	TotalSteps int `json:"totalSteps"`
	// AvgStrideM 平均步幅（米）。= 距离 / 总步数。
	AvgStrideM float64 `json:"avgStrideM"`
}

// SummarizeStream 计算步频/步幅等派生指标。
//
// 步幅不用「速度/步频」逐点算再平均（那样会被停顿点拉偏），而是用
// 总距离 ÷ 总步数 —— 与 Garmin 的算法口径一致。
func SummarizeStream(s Stream) StreamStats {
	var out StreamStats
	if s.RecIntervalSecs <= 0 || len(s.Cadence) == 0 {
		return out
	}
	sum, n := 0.0, 0
	maxCad := 0.0
	totalSteps := 0.0
	for _, c := range s.Cadence {
		if c <= 0 {
			continue
		}
		sum += c
		n++
		if c > maxCad {
			maxCad = c
		}
		totalSteps += c * 2 * float64(s.RecIntervalSecs) / 60
	}
	if n == 0 {
		return out
	}
	out.AvgCadenceSpm = sum / float64(n) * 2
	out.MaxCadenceSpm = maxCad * 2
	out.TotalSteps = int(totalSteps + 0.5)

	// 优先用累计距离流末值；缺失时退回速度积分
	dist := 0.0
	if len(s.DistanceM) > 0 {
		dist = s.DistanceM[len(s.DistanceM)-1]
	}
	if dist <= 0 && len(s.SpeedKph) > 0 {
		for _, v := range s.SpeedKph {
			if v > 0 {
				dist += v / 3.6 * float64(s.RecIntervalSecs)
			}
		}
	}
	if totalSteps > 0 && dist > 0 {
		out.AvgStrideM = dist / totalSteps
	}
	return out
}
