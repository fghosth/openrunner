package core

import (
	"math"
	"testing"
)

// GAP 的 Go 侧断言与 scripts/test_golden_refs.py 的 TestGap 是**同一批解析真值**，
// 两边各自独立照论文写，谁也不是抄谁（golden-checks 的闸门 2）。

func TestMinettiCostAnchors(t *testing.T) {
	// 平路成本 = 多项式常数项（论文明写 3.6，实测均值 3.40±0.24）
	if got := MinettiCostPerMeter(0); math.Abs(got-3.6) > 1e-12 {
		t.Errorf("平路成本应为 3.6，实际 %v", got)
	}
	// 10% 上坡的可复算点：第三方计算器同值 5.968
	if got := MinettiCostPerMeter(0.10); math.Abs(got-5.968214) > 1e-9 {
		t.Errorf("Cr(0.10) 应为 5.968214，实际 %v", got)
	}
	if got := GradeCostFactor(0.10); math.Abs(got-5.968214/3.6) > 1e-12 {
		t.Errorf("成本因子应为 Cr(0.1)/Cr(0)，实际 %v", got)
	}
	if got := GradeCostFactor(0); got != 1 {
		t.Errorf("平路因子必须恒等于 1，实际 %v", got)
	}
}

// U 形：缓下坡省、陡下坡比平路还贵（论文实测谷底 1.73@−20%、−45% 处 3.92）。
func TestMinettiCurveIsUShaped(t *testing.T) {
	flat := MinettiCostPerMeter(0)
	nearMin := MinettiCostPerMeter(-0.20)
	steep := MinettiCostPerMeter(-0.45)
	if !(nearMin < flat && steep > flat) {
		t.Errorf("曲线形状不对：谷底 %v / 平路 %v / 陡下坡 %v", nearMin, flat, steep)
	}
	for _, g := range []float64{-0.45, -0.40, -0.35, -0.30, -0.10, 0} {
		if !(nearMin < MinettiCostPerMeter(g)) {
			t.Errorf("−20%% 应是谷底，但比坡度 %v 处还贵", g)
		}
	}
}

func TestMinettiMonotoneAndClamped(t *testing.T) {
	prev := MinettiCostPerMeter(0)
	for g := 0.01; g <= 0.451; g += 0.01 {
		cur := MinettiCostPerMeter(g)
		if !(cur > prev) {
			t.Fatalf("上坡成本必须单调递增，坡度 %v 处破了", g)
		}
		prev = cur
	}
	// 拟合区间外钳位，不外推
	if MinettiCostPerMeter(0.9) != MinettiCostPerMeter(minettiMaxGrade) {
		t.Error("超出 +45% 应钳位")
	}
	if MinettiCostPerMeter(-0.9) != MinettiCostPerMeter(-minettiMaxGrade) {
		t.Error("超出 −45% 应钳位")
	}
}

func flatCourse(n int) ([]float64, []float64) {
	d := make([]float64, n)
	a := make([]float64, n)
	for i := range d {
		d[i] = float64(i) * 50
		a[i] = 100
	}
	return d, a
}

func TestGradeAdjustedFlatCourse(t *testing.T) {
	d, a := flatCourse(21)
	res := GradeAdjustedRun(d, a, 400, 0)
	if res.Flat {
		t.Error("有海拔通道（常数 100m）不该判成没数据")
	}
	if math.Abs(res.AdjustedDistanceM-res.ActualDistanceM) > 1e-9 {
		t.Errorf("平路修正距离必须等于实际距离：%v vs %v", res.AdjustedDistanceM, res.ActualDistanceM)
	}
	// GAP == 实际配速：这是「平路没被改动」的硬判据
	pace, gap := res.ActualSecsPerKm(400), res.GapSecsPerKm(400)
	if math.Abs(pace-gap) > 1e-9 {
		t.Errorf("平路 GAP 必须等于实际配速，%v vs %v", pace, gap)
	}
}

func TestGradeAdjustedConstantGrade(t *testing.T) {
	const grade = 0.10
	n := 21
	d := make([]float64, n)
	a := make([]float64, n)
	for i := range d {
		d[i] = float64(i) * 50
		a[i] = grade * d[i]
	}
	res := GradeAdjustedRun(d, a, 600, 0)
	want := GradeCostFactor(grade) * res.ActualDistanceM
	if math.Abs(res.AdjustedDistanceM-want) > 1e-9 {
		t.Errorf("恒定坡度下修正距离应为因子×实际：got %v want %v", res.AdjustedDistanceM, want)
	}
	// 上坡 GAP 必须比实际配速**快**（数字更小）
	if res.GapSecsPerKm(600) >= res.ActualSecsPerKm(600) {
		t.Error("上坡 GAP 应快于实际配速")
	}
}

func TestGradeAdjustedSymmetricHillsCostMore(t *testing.T) {
	// 上 200m 再下 200m，回到原海拔：净成本必须大于平路
	d, a := []float64{}, []float64{}
	dist := 0.0
	for i := 0; i < 40; i++ {
		d = append(d, dist)
		a = append(a, 0.10*dist)
		dist += 5
	}
	top := a[len(a)-1]
	for i := 0; i < 40; i++ {
		d = append(d, dist)
		a = append(a, top-0.10*float64(i)*5)
		dist += 5
	}
	res := GradeAdjustedRun(d, a, 800, 0)
	if res.AdjustedDistanceM <= res.ActualDistanceM {
		t.Errorf("上下对称的坡净成本应大于平路：%v vs %v", res.AdjustedDistanceM, res.ActualDistanceM)
	}
}

func TestGradeAdjustedMissingAltitude(t *testing.T) {
	d, _ := flatCourse(11)
	res := GradeAdjustedRun(d, make([]float64, 11), 300, 0)
	if !res.Flat {
		t.Error("海拔全 0 是没数据，不是海平面")
	}
	if res.AdjustedDistanceM != res.ActualDistanceM {
		t.Error("没海拔数据时修正距离必须等于实际距离")
	}
	if got := (GapResult{}).GapSecsPerKm(300); got != 0 {
		t.Errorf("没距离时 GAP 应为 0，实际 %v", got)
	}
}

func TestGradeAdjustedSegments(t *testing.T) {
	d, a := flatCourse(41) // 0..2000m，每 50m 一个点
	for i := range a {
		if d[i] > 1000 {
			a[i] = 100 + (d[i]-1000)*0.1 // 后半段 10% 上坡
		}
	}
	res := GradeAdjustedRun(d, a, 900, 0)
	if len(res.Segments) == 0 {
		t.Fatal("没切出分段")
	}
	if res.ElevationGainM < 99 || res.ElevationGainM > 101 {
		t.Errorf("爬升应约 100m，实际 %v", res.ElevationGainM)
	}
	last := res.Segments[len(res.Segments)-1]
	if last.Grade <= 0 || last.Factor <= 1 {
		t.Errorf("末段应是上坡且因子 > 1，实际 %+v", last)
	}
}
