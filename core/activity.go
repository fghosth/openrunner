package core

import "time"

// Sport 是 Activity 的运动类型。运动类型是 Activity 的属性而非独立概念（见 CONTEXT.md）。
type Sport string

const (
	SportRun   Sport = "run"
	SportRide  Sport = "ride"
	SportSwim  Sport = "swim"
	SportOther Sport = "other"
)

// Activity 是一次运动训练的记录，是所有度量计算的原子单元（见 CONTEXT.md）。
type Activity struct {
	ID            int64
	AthleteID     int64
	Sport         Sport
	StartTime     time.Time     // 活动开始的绝对时刻；跨午夜归开始日的本地日期，展示层按时区渲染
	Duration      time.Duration // 含停表段（elapsed）
	TimerSecs     int           // 不含停表段（timer）；负荷指标优先用它
	Distance      float64       // 米，恒公制存储
	ElevationGain float64
	IsPlanned     bool
	HasStream     bool
	AvgHr         float64 // 仅 summary-only 活动手工提供的均值心率（估算用）；有 Stream 时为 0
	Laps          []Lap   // 设备分段（FIT Lap / TCX Lap / GPX trkseg）；没有或不足 2 段为 nil
}

// Validate 检查 Activity 的领域不变量。
func (a Activity) Validate() error {
	if err := validateSport(a.Sport); err != nil {
		return err
	}
	if a.StartTime.IsZero() {
		return &ValidationError{Field: "StartTime", Reason: "不能为空"}
	}
	if a.Distance < 0 {
		return &ValidationError{Field: "Distance", Reason: "不能为负"}
	}
	if a.Duration < 0 {
		return &ValidationError{Field: "Duration", Reason: "不能为负"}
	}
	if a.ElevationGain < 0 {
		return &ValidationError{Field: "ElevationGain", Reason: "不能为负"}
	}
	return nil
}

// IsCollectedSport 判断该运动类型是否纳入收录范围。
//
// 产品定位是跑步/骑行训练分析仪表盘：游泳、力量训练、球类等既没有可比的
// 速度/功率语义，也会污染 PMC、个人最佳、配速统计等指标，因此导入时统一过滤。
func IsCollectedSport(s Sport) bool {
	return s == SportRun || s == SportRide
}

func validateSport(s Sport) error {
	switch s {
	case SportRun, SportRide, SportSwim, SportOther:
		return nil
	default:
		return &ValidationError{Field: "Sport", Reason: "未知运动类型 " + string(s)}
	}
}
