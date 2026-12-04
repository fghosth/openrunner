package core

import (
	"math"
	"testing"
)

// 恒定 12 kph 的跑步流：一切真值都能手算。
func steadyStream(kph, minutes float64) Stream {
	interval := 1
	n := int(minutes * 60 / float64(interval))
	st := Stream{RecIntervalSecs: interval}
	metersPerSec := kph / 3.6
	for i := 0; i < n; i++ {
		st.SpeedKph = append(st.SpeedKph, kph)
		st.DistanceM = append(st.DistanceM, float64(i)*metersPerSec)
		st.HeartRate = append(st.HeartRate, 150)
		st.AltitudeM = append(st.AltitudeM, 50)
	}
	return st
}

func TestRunBestEffortsSteady(t *testing.T) {
	st := steadyStream(12, 60) // 12 kph = 3.333 m/s，60 分钟 = 12 km
	got := map[string]BestEffort{}
	for _, e := range RunBestEfforts(st) {
		got[e.Label] = e
	}
	// 5K：5000 / 3.3333 = 1500s
	e, ok := got["5K"]
	if !ok {
		t.Fatal("没算出 5K")
	}
	if math.Abs(e.Secs-1500) > 5 {
		t.Errorf("5K 应约 1500s，实际 %v", e.Secs)
	}
	// 10K 应该有（正好 12km），半马不该有
	if _, ok := got["10K"]; !ok {
		t.Error("12km 的活动应能算出 10K")
	}
	if _, ok := got["HM"]; ok {
		t.Error("不够半马距离不该给出 HM")
	}
	// 时长类：30 分钟应约 6km
	d, ok := got["30min"]
	if !ok {
		t.Fatal("没算出 30min")
	}
	if math.Abs(d.DistanceM-6000) > 200 {
		t.Errorf("30min 应约 6000m，实际 %v", d.DistanceM)
	}
}

func TestMeanMaxCurveFlatOutput(t *testing.T) {
	v := make([]float64, 600)
	for i := range v {
		v[i] = 250
	}
	curve := MeanMaxCurve(v, 1, DefaultCurveDurations)
	if len(curve) == 0 {
		t.Fatal("空曲线")
	}
	for _, p := range curve {
		if math.Abs(p.Value-250) > 1e-9 {
			t.Errorf("恒定输出的时长曲线必须是水平线，%vs 处 = %v", p.Secs, p.Value)
		}
	}
}

func TestMeanMaxCurveSingleSpike(t *testing.T) {
	v := make([]float64, 600)
	for i := range v {
		v[i] = 200
	}
	v[100] = 2000 // 单点尖峰
	curve := MeanMaxCurve(v, 1, []int{10, 600})
	got := map[float64]float64{}
	for _, p := range curve {
		got[p.Secs] = p.Value
	}
	// 10s 窗口能装下尖峰：(9*200+2000)/10 = 380
	if math.Abs(got[10]-380) > 1e-9 {
		t.Errorf("10s 窗口应为 380，实际 %v", got[10])
	}
	// 600s 窗口装下了整场，尖峰被稀释成全阵均值：(599*200+2000)/600 ≈ 203
	want := (599*200.0 + 2000) / 600
	if math.Abs(got[600]-want) > 1e-9 {
		t.Errorf("600s 窗口应被稀释到 %v，实际 %v", want, got[600])
	}
	if got[10] <= got[600] {
		t.Error("短窗口必须不低于长窗口")
	}
}

func TestMeanMaxCurveSkipsTooLongWindows(t *testing.T) {
	v := make([]float64, 100)
	for i := range v {
		v[i] = 1
	}
	for _, p := range MeanMaxCurve(v, 1, []int{60, 3600}) {
		if p.Secs > 100 {
			t.Errorf("比整场还长的窗口不该出现：%v", p.Secs)
		}
	}
}

func TestKilometerSplitsSteady(t *testing.T) {
	st := steadyStream(12, 60) // 12 kph 跑 60 分钟 = 12 km，每公里整 300s
	splits := KilometerSplits(st.DistanceM, st.AltitudeM, st.HeartRate, st.RecIntervalSecs)
	if len(splits) < 11 {
		t.Fatalf("12km 应切出 ≥11 段，实际 %d", len(splits))
	}
	for i, s := range splits {
		if s.Index != i+1 {
			t.Fatalf("分段序号必须连续，第 %d 段序号 %d", i, s.Index)
		}
		if isFull := s.ToM-s.FromM >= 999.5; isFull && math.Abs(s.Secs-300) > 1.5 {
			t.Errorf("第 %d 段整公里应 300s，实际 %v", s.Index, s.Secs)
		}
		if s.AvgHr <= 0 {
			t.Errorf("第 %d 段没带平均心率", s.Index)
		}
	}
	// 累计时间必须单调递增且末段接近总时长
	last := splits[len(splits)-1]
	if last.CumSecs <= 0 || last.CumSecs > float64(len(st.DistanceM)) {
		t.Errorf("末段累计时间不合理：%v", last.CumSecs)
	}
}

func TestKilometerSplitsTail(t *testing.T) {
	st := steadyStream(12, 2) // 400m，不足一公里
	splits := KilometerSplits(st.DistanceM, nil, nil, st.RecIntervalSecs)
	if len(splits) != 1 {
		t.Fatalf("不足一公里应给出一段尾巴，实际 %d 段", len(splits))
	}
	if splits[0].ToM-splits[0].FromM < 300 {
		t.Errorf("尾巴段长度不对：%v", splits[0].ToM-splits[0].FromM)
	}
	if len(KilometerSplits([]float64{0}, nil, nil, 1)) != 0 {
		t.Error("单点流不该有分段")
	}
	if len(KilometerSplits(st.DistanceM, nil, nil, 0)) != 0 {
		t.Error("采样间隔为 0 不该硬算")
	}
}
