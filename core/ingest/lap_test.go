package ingest

import (
	"bytes"
	"os"
	"testing"
	"time"

	"github.com/muktihari/fit/profile/basetype"
	"github.com/muktihari/fit/profile/mesgdef"

	"github.com/fghosth/openrunner/core"
)

func readFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TCX 的 <Lap> 自带时长与距离，平均心率/爬升从该段自己的轨迹点算。
func TestParseTCXLaps(t *testing.T) {
	act, _, err := ParseTCX(bytes.NewReader(readFile(t, "testdata/laps.tcx")))
	if err != nil {
		t.Fatal(err)
	}
	if len(act.Laps) != 3 {
		t.Fatalf("应解析出 3 段，实际 %d：%+v", len(act.Laps), act.Laps)
	}
	for i, l := range act.Laps {
		if l.Index != i+1 {
			t.Errorf("第 %d 段序号应为 %d，实际 %d", i, i+1, l.Index)
		}
		if l.DistanceM != 200 || l.Secs != 60 {
			t.Errorf("第 %d 段应为 200m/60s，实际 %v/%v", i, l.DistanceM, l.Secs)
		}
		// 心率点 130..134 / 150..154 / 170..174 → 段内均值
		if want := float64(132 + i*20); l.AvgHr != want {
			t.Errorf("第 %d 段平均心率应为 %v，实际 %v", i, want, l.AvgHr)
		}
		if l.ElevationM != 4 {
			t.Errorf("第 %d 段爬升应为 4m，实际 %v", i, l.ElevationM)
		}
		if l.StartTime.IsZero() {
			t.Errorf("第 %d 段丢了 StartTime", i)
		}
	}
	// 分段总距离必须等于活动总距离，否则分段表和头部读数会互相打脸
	sum := 0.0
	for _, l := range act.Laps {
		sum += l.DistanceM
	}
	if sum != act.Distance {
		t.Errorf("分段总距离 %v ≠ 活动距离 %v", sum, act.Distance)
	}
}

// GPX 没有 Lap，语义上的分段是 <trkseg>；距离/时长都要从点算出来。
func TestParseGPXLaps(t *testing.T) {
	act, _, err := ParseGPX(bytes.NewReader(readFile(t, "testdata/laps.gpx")))
	if err != nil {
		t.Fatal(err)
	}
	if len(act.Laps) != 3 {
		t.Fatalf("3 个 trkseg 应给出 3 段，实际 %d", len(act.Laps))
	}
	for i, l := range act.Laps {
		if l.Secs != 58 {
			t.Errorf("第 %d 段时长应为 58s（首尾时间差），实际 %v", i, l.Secs)
		}
		// 每步约 14~15m、4 步 → 55~65m；只卡量级，不锁死坐标算法
		if l.DistanceM < 40 || l.DistanceM > 80 {
			t.Errorf("第 %d 段距离应在 40~80m，实际 %v", i, l.DistanceM)
		}
		if l.AvgHr <= 0 || l.ElevationM <= 0 {
			t.Errorf("第 %d 段心率/爬升没算出来：%+v", i, l)
		}
	}
}

// 只有一段 = 整场，不能当分段用（否则 UI 会显示一条假装是分段的全程行）。
func TestSingleLapIsNotASplit(t *testing.T) {
	for _, f := range []string{"testdata/simple.tcx", "testdata/simple.gpx", "testdata/real_sup.fit"} {
		b := readFile(t, f)
		var act core.Activity
		var err error
		switch f[len(f)-4:] {
		case ".tcx":
			act, _, err = ParseTCX(bytes.NewReader(b))
		case ".gpx":
			act, _, err = ParseGPX(bytes.NewReader(b))
		default:
			act, _, err = ParseFIT(bytes.NewReader(b))
		}
		if err != nil {
			t.Fatal(err)
		}
		if len(act.Laps) != 0 {
			t.Errorf("%s 只有一段/无有效段，不该给出分段：%+v", f, act.Laps)
		}
	}
}

// FIT 的 invalid 哨兵（距离 0xFFFFFFFF、心率 255、爬升 65535）必须归 0，
// 否则设备没记的字段会变成 4294 万公里这种荒谬值。
func TestLapsFromFITInvalidSentinels(t *testing.T) {
	laps := []*mesgdef.Lap{
		{TotalTimerTime: 60000, TotalDistance: 20000, AvgHeartRate: 140, TotalAscent: 5},
		{TotalTimerTime: 60000, TotalDistance: 20000, AvgHeartRate: 150, TotalAscent: 6},
		// 第三段全是 invalid：应被丢掉，但前两段仍成立
		{TotalTimerTime: basetype.Uint32Invalid, TotalDistance: basetype.Uint32Invalid,
			AvgHeartRate: basetype.Uint8Invalid, TotalAscent: basetype.Uint16Invalid},
	}
	got := lapsFromFIT(laps)
	if len(got) != 2 {
		t.Fatalf("invalid 段应被丢掉，实际 %d 段：%+v", len(got), got)
	}
	if got[0].Secs != 60 || got[0].DistanceM != 200 || got[0].AvgHr != 140 || got[0].ElevationM != 5 {
		t.Errorf("第一段归一化不对：%+v", got[0])
	}
	if got[1].AvgHr != 150 {
		t.Errorf("第二段平均心率应为 150，实际 %v", got[1].AvgHr)
	}
	// 停表缺失时回退 elapsed
	fallback := lapsFromFIT([]*mesgdef.Lap{
		{TotalTimerTime: 0, TotalElapsedTime: 30000, TotalDistance: 10000},
		{TotalTimerTime: 30000, TotalDistance: 10000},
	})
	if len(fallback) != 2 || fallback[0].Secs != 30 {
		t.Errorf("TotalTimerTime 缺失应回退 elapsed：%+v", fallback)
	}
}

// 分段转展示表：累计距离/累计时间必须连续，配速按**该段自己的距离**算。
func TestLapsToSplits(t *testing.T) {
	laps := []core.Lap{
		{Index: 1, DistanceM: 1000, Secs: 300},
		{Index: 2, DistanceM: 400, Secs: 100}, // 操场圈：不能按每公里硬编码
	}
	splits := core.LapsToSplits(laps)
	if len(splits) != 2 {
		t.Fatal("段数不对")
	}
	if splits[0].ToM != 1000 || splits[1].FromM != 1000 || splits[1].ToM != 1400 {
		t.Errorf("累计距离不连续：%+v", splits)
	}
	if splits[1].PaceSecsPerKm != 250 {
		t.Errorf("400m/100s 的配速应为 250 s/km，实际 %v", splits[1].PaceSecsPerKm)
	}
	if splits[1].CumSecs != 400 {
		t.Errorf("累计时间应为 400s，实际 %v", splits[1].CumSecs)
	}
}

func TestCleanLapsGuards(t *testing.T) {
	if got := core.CleanLaps(nil); got != nil {
		t.Error("nil 输入应返回 nil")
	}
	if got := core.CleanLaps([]core.Lap{{DistanceM: 1000, Secs: 300}}); got != nil {
		t.Error("单段不该当成分段")
	}
	// 时间戳零值不影响成立
	got := core.CleanLaps([]core.Lap{{DistanceM: 1, Secs: 1}, {DistanceM: 1, Secs: 1, StartTime: time.Now()}})
	if len(got) != 2 || got[0].Index != 1 || got[1].Index != 2 {
		t.Errorf("重编号不对：%+v", got)
	}
}
