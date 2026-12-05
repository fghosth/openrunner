package core

import "time"

// 设备分段（票 04）。FIT 的 Lap、TCX 的 <Lap>、GPX 的 <trkseg> 都归一到这个形状，
// 存进 activity_laps，展示时再转成和自动每公里分段同一张表（Split），
// 这样 UI 只有一套分段渲染，靠 source 区分来源而不是两套表格。

// Lap 是设备自己划的一段。
type Lap struct {
	Index      int       `json:"index"` // 1-based，落库前重编号
	StartTime  time.Time `json:"startTime,omitempty"`
	DistanceM  float64   `json:"distanceM"`
	Secs       float64   `json:"secs"`
	AvgHr      float64   `json:"avgHr,omitempty"`
	ElevationM float64   `json:"elevationM,omitempty"`
}

// CleanLaps 归一化设备分段：丢掉残缺段、按顺序重编号。
//
// **少于 2 段一律当没有分段**：只有一段就是「整场」，把它当分段展示会让人以为
// 设备真的做过一次分段。返回 nil 时上层会退化成自动每公里分段。
func CleanLaps(laps []Lap) []Lap {
	out := make([]Lap, 0, len(laps))
	for _, l := range laps {
		if l.DistanceM <= 0 || l.Secs <= 0 {
			continue
		}
		out = append(out, l)
	}
	if len(out) < 2 {
		return nil
	}
	for i := range out {
		out[i].Index = i + 1
	}
	return out
}

// LapsToSplits 把设备分段转成展示用的分段表。
//
// 配速一律按**该段自己的距离**算（不是硬编码每公里），设备按 400m 操场圈或
// 自定义时长分段时这才是对的数；每公里自动分段那边距离恒为 1000，两条路径
// 在 Split 上共用同一份字段。
func LapsToSplits(laps []Lap) []Split {
	out := make([]Split, 0, len(laps))
	cumDist, cumSecs := 0.0, 0.0
	for _, l := range laps {
		s := Split{
			Index:      l.Index,
			FromM:      cumDist,
			ToM:        cumDist + l.DistanceM,
			Secs:       l.Secs,
			CumSecs:    cumSecs + l.Secs,
			AvgHr:      l.AvgHr,
			ElevationM: l.ElevationM,
		}
		s.PaceSecsPerKm = l.Secs / l.DistanceM * 1000
		out = append(out, s)
		cumDist += l.DistanceM
		cumSecs += l.Secs
	}
	return out
}
