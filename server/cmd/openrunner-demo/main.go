// Command openrunner-demo 生成一份**结构真实、数值全假**的演示库。
//
// 为什么需要它：使用手册（docs/manual/）要逐页截图，而真实库里是本人的训练史
// —— 日期、距离、心率、同步游标、足迹省份，仓库一旦公开就全泄露了。
// 但手册又必须用**能渲染出完整图表**的数据：PMC 要连续多年的日负荷、
// 轨迹墙要路线聚类、预测要多距离成绩、足迹图要跨省。空库截出来的手册没有价值。
//
// 所以这里生成的不是"随机数"，而是一份**有训练结构**的假档案：
// 逐年演进的阈值配速/最大心率/周跑量（新手→进阶）、周期化周计划（间歇/节奏/
// 长距离/恢复）、减量周、跨省出差周、设备圈、心率漂移、起伏路线（喂 GAP）、
// 后几年每年一场全马比赛日（42.195km + 5km 自动圈，赛前 5 周长距离拉到 30km+）。
// 同一 --seed 产出完全相同的库，截图可复现。
//
// 默认跨 8 个自然年，这同时是**多年数据的界面回归**：年份筛选、全部年份热力图、
// 汇总按年分组、跨年的 PB 日期、跨年成绩拟合 α，都只有多年数据才测得出来。
//
// 落库全部走生产函数（store.CreateActivityWithStream 等），不自己拼 SQL：
// 否则演示库会和真实库结构漂移，截图也就失去了意义。
// 训练指标（TRIMP/rTSS）不在这里算 —— 由调用方打一次
// POST /api/athletes/{id}/recompute-all，走线上同一条重算路径。
package main

import (
	"flag"
	"fmt"
	"log"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/fghosth/openrunner/core"
	"github.com/fghosth/openrunner/server/store"
)

const (
	// 采样间隔。真实 FIT 多为 1s；8 年 × ~2000 场按 1s 会把库撑到几百 MB，
	// 演示库取 10s —— 图表形态、区间分布、GAP、分段都仍然成立。
	recSecs = 10
	mPerDeg = 1.0 / 111320.0 // m → 纬度度数
)

// yearProfile 某一年的能力参数。逐年演进是多年数据有意义的前提：
// 如果 8 年都同一个水平，趋势图、PB 时间线、成绩拟合都看不出问题也看不出价值。
type yearProfile struct {
	year      int
	threshold float64 // 阈值配速 s/km（越小越强）
	maxHR     float64
	restHR    float64
	ltHR      float64
	cp        float64 // 临界功率 W
	vol       float64 // 周跑量系数
	runs      int     // 每周几次课
	// marathon：这一年是否跑了全马。练够几年才第一次上全马才像真人，
	// 而且有了全马成绩，预测才是"有依据"而不是外推 —— 两种形态演示库都要能拍到。
	marathon bool
}

// seg 一堂课里的一段：占整课的时间比例 + 相对阈值的配速偏移（负=更快）。
type seg struct {
	frac float64
	pace float64
}

// route 一条可复现的闭合路线。闭合（终点≈起点）是轨迹墙聚类的前提：
// 聚类口径是「起终点 ≤550m 且总距离 ≤2km」，所以同一路线族在不同距离下
// 会自然分成几个 ×N 簇（8-9km 一簇、20km+ 一簇），和真实数据形态一致。
type route struct {
	name   string
	lat    float64
	lon    float64
	shape  string // circle | outback
	hilly  bool   // 起伏路线：喂 GAP 与爬升
	wiggle float64
}

var homeRoutes = []route{
	{name: "滨江环线", lat: 31.2304, lon: 121.4737, shape: "circle", wiggle: 0.10},
	{name: "公园圈", lat: 31.2412, lon: 121.4615, shape: "circle", wiggle: 0.22},
	{name: "河滨折返", lat: 31.2455, lon: 121.4520, shape: "outback", wiggle: 0.06},
	{name: "丘陵线", lat: 31.0980, lon: 121.1800, shape: "circle", hilly: true, wiggle: 0.14},
}

// travelRoutes 出差周用，喂足迹地图的多省分布。
var travelRoutes = []route{
	{name: "西湖环线", lat: 30.2450, lon: 120.1400, shape: "circle", hilly: true, wiggle: 0.12},
	{name: "玄武湖折返", lat: 32.0700, lon: 118.7970, shape: "outback", wiggle: 0.08},
	{name: "东湖绿道", lat: 30.5400, lon: 114.3900, shape: "circle", wiggle: 0.10},
	{name: "巢湖岸线", lat: 31.6000, lon: 117.4800, shape: "outback", wiggle: 0.09},
	{name: "海河沿线", lat: 39.1200, lon: 117.2000, shape: "circle", wiggle: 0.07},
	{name: "奥森环线", lat: 40.0150, lon: 116.3900, shape: "circle", wiggle: 0.11},
	{name: "珠江沿岸", lat: 23.1100, lon: 113.3200, shape: "outback", wiggle: 0.08},
	{name: "锦江绿道", lat: 30.6600, lon: 104.0600, shape: "circle", wiggle: 0.10},
}

type sessionKind string

const (
	sEasy  sessionKind = "easy"
	sLong  sessionKind = "long"
	sTempo sessionKind = "tempo"
	sInt   sessionKind = "intervals"
	sRec   sessionKind = "recovery"
	sRace  sessionKind = "race"
)

// sessionPlan 各课型的配速结构，相对该年阈值配速的秒数偏移。
// 长距离慢 40-58s、阈值段快 12s、间歇快 50-55s —— 业余进阶跑者的典型强度。
var sessionPlan = map[sessionKind][]seg{
	sEasy:  {{1, 55}},
	sRec:   {{1, 80}},
	sLong:  {{0.15, 50}, {0.70, 58}, {0.15, 40}},
	sTempo: {{0.25, 55}, {0.50, -12}, {0.25, 50}},
	sInt:   {{0.25, 60}, {0.12, -55}, {0.11, 45}, {0.12, -55}, {0.11, 45}, {0.12, -50}, {0.17, 55}},
	// 全马比赛日：比阈值慢 28-34s/km，最后 10% 掉速到 +62s —— "撞墙"的形状。
	sRace: {{0.06, 40}, {0.54, 28}, {0.30, 34}, {0.10, 62}},
}

func main() {
	var (
		dataDir  = flag.String("data", "demo-data", "演示库目录（不存在则创建）")
		user     = flag.String("user", "demo", "管理员用户名")
		pass     = flag.String("pass", "demo-pass-123", "管理员密码（仅演示，别用于生产）")
		seed     = flag.Int64("seed", 20260501, "随机种子：同一 seed 产出完全相同的库，截图可复现")
		span     = flag.Int("years", 8, "回看年数（含今年）")
		todayStr = flag.String("today", "", "把「今天」固定成 YYYY-MM-DD（默认取当天）；固定后手册截图不随日期漂移")
		copyFrom = flag.String("copy-races", "", "从既有库复制**公开赛历**三表（赛事名/日期/级别属公开信息，不含个人数据）")
		force    = flag.Bool("force", false, "目标库已存在时先删除重建")
	)
	flag.Parse()

	if err := os.MkdirAll(*dataDir, 0o755); err != nil {
		log.Fatalf("创建数据目录失败: %v", err)
	}
	path := filepath.Join(*dataDir, "openrunner.db")
	if *force {
		_ = os.Remove(path)
	}
	if _, err := os.Stat(path); err == nil {
		log.Fatalf("演示库已存在：%s（要重建请加 --force）", path)
	}

	today := time.Now()
	if *todayStr != "" {
		t, err := time.ParseInLocation("2006-01-02", *todayStr, time.Local)
		if err != nil {
			log.Fatalf("--today 解析失败: %v", err)
		}
		today = t
	}

	db, err := store.Open(path)
	if err != nil {
		log.Fatalf("打开演示库失败: %v", err)
	}
	g := db.Gorm()

	if err := store.CreateUser(g, *user, *pass); err != nil {
		log.Fatalf("创建管理员失败: %v", err)
	}

	r := rand.New(rand.NewSource(*seed))
	years := buildYearProfiles(today.Year(), *span)
	athleteID := seedProfile(g, years)
	n := seedActivities(g, r, athleteID, today, years)
	if *copyFrom != "" {
		copyPublicRaces(g, *copyFrom)
	}

	tok, err := store.IssueToken(g, *user)
	if err != nil {
		log.Fatalf("签发 token 失败: %v", err)
	}
	fmt.Printf("演示库: %s\n运动员 id=%d 活动 %d 条 年份 %d..%d\n",
		path, athleteID, n, years[0].year, years[len(years)-1].year)
	fmt.Printf("登录 %s / %s\nTOKEN=%s\n", *user, *pass, tok)
}

// ---------------------------------------------------------------- 年度能力曲线

// buildYearProfiles 造一条"新手→进阶"的成长曲线：阈值配速逐年变快、
// 最大心率缓慢下降、周跑量逐年抬高。早期年份跑量小、课少，才像真实档案。
func buildYearProfiles(nowYear, span int) []yearProfile {
	if span < 1 {
		span = 1
	}
	first := nowYear - span + 1
	out := make([]yearProfile, 0, span)
	for i, y := 0, first; y <= nowYear; i, y = i+1, y+1 {
		t := float64(i) / float64(max(span-1, 1)) // 0 = 最早一年，1 = 今年
		// 能力曲线用先升后缓降，而不是单调变强：单调的话所有 PB 都落在最后一年，
		// 「PB 日期跨年」在演示库里根本体现不出来 —— 也不像真人（状态有起伏）。
		// 峰值落在约 80% 处；最后一年再刻意回落 12s/km（"受伤后刚恢复"）。
		prog := math.Sin(t * math.Pi * 0.62)
		th := 345 - 52*prog
		if y == nowYear {
			th += 12
		}
		out = append(out, yearProfile{
			year:      y,
			threshold: th,         // 5:45/km → 峰值约 4:53/km，末年回落
			maxHR:     192 - 6*t,  // 最大心率随年龄缓慢下降
			restHR:    56 - 4*t,   // 训练年限越久静息越低
			ltHR:      0,          // 下面统一算
			cp:        255 + 55*t, // 临界功率 255 → 310 W
			vol:       0.62 + 0.45*t,
			runs:      3 + int(2.4*t), // 每周 3 次 → 5 次（第 4 次起就排间歇）
			marathon:  t >= 0.5,       // 练满一半年限后才开始跑全马
		})
		p := &out[len(out)-1]
		p.ltHR = p.maxHR - 16
	}
	return out
}

// ---------------------------------------------------------------- 档案与参数

// seedProfile 建档案、目标，以及**逐年**的心率/阈值/临界区间、赛季、比赛成绩。
//
// 区间按日期区间生效，所以每年一条 —— 这同时验证了设置页多条区间并存的展示，
// 以及"改动后历史不自动重算"那条口径（不同年份用不同阈值算历史负荷）。
func seedProfile(g *gorm.DB, years []yearProfile) uint {
	a := store.AthleteModel{
		Name: "演示跑者", Sex: "M", Bio: "示例数据 · 非真实训练记录",
		YearlyGoalKm: 2200, MonthlyGoalKm: 184, WeeklyGoalKm: 43,
	}
	if err := g.Create(&a).Error; err != nil {
		log.Fatalf("建档案失败: %v", err)
	}
	id := a.ID

	for _, y := range years {
		from := fmt.Sprintf("%d-01-01", y.year)
		to := fmt.Sprintf("%d-12-31", y.year)
		must(store.UpsertHrZone(g, &store.HrZoneModel{
			AthleteID: id, ValidFrom: from, ValidTo: to,
			MaxHr: int(y.maxHR), RestHr: int(y.restHR), LtHr: int(y.ltHR),
		}))
		must(store.UpsertPaceZone(g, &store.PaceZoneModel{
			AthleteID: id, ValidFrom: from, ValidTo: to,
			ThresholdPaceSecsPerKm: int(math.Round(y.threshold)),
		}))
		// 速度域与功率域各自一条（同表不同域）。D' 取成人正常区间内。
		must(store.UpsertCsZone(g, &store.CsZoneModel{
			AthleteID: id, Domain: "speed", ValidFrom: from, ValidTo: to,
			// D' 随能力小幅上升（成人正常 150–300 m）
			Cs: 1000 / y.threshold, Dprime: 200 + 25*(340-y.threshold)/45, Source: "manual",
		}))
		must(store.UpsertCsZone(g, &store.CsZoneModel{
			AthleteID: id, Domain: "power", ValidFrom: from, ValidTo: to,
			Cs: y.cp, Dprime: 16000 + 500*(y.cp-255)/11, Source: "manual",
		}))
		// 秋季备赛赛季（播种值随能力上升）
		must(store.UpsertSeason(g, &store.SeasonModel{
			AthleteID: id, Name: fmt.Sprintf("%d 秋季备赛", y.year),
			StartDate: fmt.Sprintf("%d-09-01", y.year), EndDate: fmt.Sprintf("%d-11-30", y.year),
			// 播种值取 35–55 的合理区间（LTS 正常量级），并保留一位小数 ——
			// 直接算会得到 109.29179203568921 这种既离谱又难看的值。
			Seed: math.Round((35+(345-y.threshold)/52*20)*10) / 10,
		}))
	}

	// 比赛成绩见 seedRaceResults：跑全马的年份给全马成绩，其余年份不给 ——
	// 两种预测形态演示库都能拍到（有依据 vs 如实标「外推距离远超已知成绩」）。
	seedRaceResults(g, id, years)
	return id
}

// raceItem 一条比赛成绩。
type raceItem struct {
	month, day int
	distM      int
	secs       int
	name       string
}

func seedRaceResults(g *gorm.DB, id uint, years []yearProfile) {
	for _, y := range years {
		t := y.threshold
		// 10K 比阈值快 18s/km，半马慢 12s/km，5K 快 30s/km
		items := []raceItem{
			{3, 15, 10000, int(10 * (t - 18)), "示例城市 10K"},
			{6, 21, 5000, int(5 * (t - 30)), "示例 5K 路跑"},
			{11, 8, 21097, int(21.097 * (t + 12)), "示例半程马拉松"},
		}
		if y.marathon {
			// 全马成绩与比赛日活动的配速口径必须一致（阈值 +32s/km）：
			// 两边对不上的话，预测页和 PB 页会互相打脸。
			items = append(items, raceItem{11, 9, 42195, int(42.195 * (t + 32)), "示例马拉松"})
		}
		for _, it := range items {
			must(store.CreateRaceResult(g, &store.RaceResultModel{
				AthleteID: id,
				Date:      fmt.Sprintf("%d-%02d-%02d", y.year, it.month, it.day),
				DistanceM: float64(it.distM), TimeSecs: it.secs, Name: it.name,
			}))
		}
	}
}

// ---------------------------------------------------------------- 活动生成

// weekPlan 一周课表模板（周一..周日，空串=休）。
// 跑量小只排 3 课（轻松/节奏/长距离），能力上来后才加间歇与恢复跑。
func weekPlan(y yearProfile, week int, r *rand.Rand) ([]sessionKind, []float64) {
	scale := y.vol
	if week%4 == 0 {
		scale *= 0.6 // 每 4 周减量
	}
	jit := func(base float64) float64 { return base * scale * (0.9 + 0.2*r.Float64()) }
	switch {
	case y.runs <= 3:
		return []sessionKind{"", "", sEasy, sTempo, "", sLong, ""},
			[]float64{0, 0, jit(9000), jit(10000), 0, jit(16000), 0}
	case y.runs == 4:
		// 第 4 课给间歇而不是轻松跑：否则只有最后一年有间歇课，
		// 所有短距离 PB 都堆在最后一年，「PB 跨年」这件事根本没被测到。
		return []sessionKind{"", sInt, sEasy, sTempo, "", sLong, ""},
			[]float64{0, jit(11500), jit(9500), jit(10500), 0, jit(18000), 0}
	default:
		// 间歇课给到 11.5km 档（热身 + 6×1K + 组间放松 + 放松）：
		// 9.5km 只有 ~50 分钟，够不到单课分析「≥60 分钟」的适用门槛，
		// 带设备圈的课就永远拍不到 Pa:Hr / EF / 心率漂移。
		return []sessionKind{"", sInt, sEasy, sTempo, "", sLong, sRec},
			[]float64{0, jit(11500), jit(10500), jit(11500), 0, jit(21500), jit(7500)}
	}
}

func seedActivities(g *gorm.DB, r *rand.Rand, athleteID uint, today time.Time, years []yearProfile) int {
	count := 0
	for _, y := range years {
		firstMonday := time.Date(y.year, 1, 5, 0, 0, 0, 0, time.Local)
		end := time.Date(y.year, 12, 31, 0, 0, 0, 0, time.Local)
		if end.After(today) {
			end = today
		}
		// 比赛日固定在 11 月 9 日（周日附近）；赛前 5 周是备赛期，长距离拉长。
		raceDay := time.Date(y.year, 11, 9, 0, 0, 0, 0, time.Local)
		week := 0
		for day := firstMonday; !day.After(end); day = day.AddDate(0, 0, 7) {
			week++
			kinds, dists := weekPlan(y, week, r)
			inRaceWeek := y.marathon && !day.After(raceDay) && raceDay.Before(day.AddDate(0, 0, 7))
			buildUp := y.marathon && !inRaceWeek && day.Before(raceDay) &&
				raceDay.Before(day.AddDate(0, 0, 36))
			// 每年 1~2 次出差周，换到外省路线；年份越晚跑过的省越多
			travel := week%9 == 5 || (week%13 == 3 && y.vol > 0.8)
			for i, kind := range kinds {
				if kind == "" || dists[i] <= 0 {
					continue
				}
				d := dists[i]
				// 周六那课：比赛周换成全马比赛日，赛前 5 周拉长到 30km+
				// （没有 30km+ 的长距离，"全马 PB"就只能是编出来的）。
				if i == 5 && y.marathon {
					switch {
					case inRaceWeek:
						kind, d = sRace, 42195
					case buildUp:
						d *= 1.55
					}
				}
				rt := homeRoutes[int(d/1000)%len(homeRoutes)]
				if kind == sRace {
					rt = homeRoutes[0] // 比赛路线：城市平路环线
				}
				if travel && (i == len(kinds)-2 || i == len(kinds)-1) {
					rt = travelRoutes[(y.year+i)%len(travelRoutes)]
				}
				hour, minute := 6, 30+r.Intn(40)-20 // 早课 6:30±20min
				if i >= 5 {
					hour, minute = 7, 30+r.Intn(60) // 周末晚一点
				}
				// day 是**周起点**，i 是周内第几天 —— 少了这个偏移，一周的课会全
				// 挤在同一天（首版就踩过：热力图变成"每周一个粗点"，日均 3~5 场）。
				st := time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, time.Local).AddDate(0, 0, i)
				if st.After(today) {
					continue
				}
				act, stream := buildRun(r, y, rt, kind, d, st)
				if _, err := store.CreateActivityWithStream(g, athleteID, act, stream, "import_fit", ""); err != nil {
					log.Fatalf("写入活动失败 (%s %s): %v", st.Format("2006-01-02"), kind, err)
				}
				count++
			}
			// 每 4 周一次骑行通勤：让热力图出现蓝色格、运动类型筛选有意义
			if week%4 == 2 {
				st := day.AddDate(0, 0, 4).Add(18 * time.Hour)
				if !st.After(today) && !st.Before(firstMonday) {
					act, stream := buildRide(r, st)
					if _, err := store.CreateActivityWithStream(g, athleteID, act, stream, "import_fit", ""); err != nil {
						log.Fatalf("写入骑行失败: %v", err)
					}
					count++
				}
			}
		}
	}

	// 两条无流的手工录入：演示「来源」列，以及「无流不参与 PB」的口径
	for i, d := range []float64{5000, 8000} {
		st := today.AddDate(0, 0, -(20 + i*11)).Add(time.Duration(19+i) * time.Hour)
		secs := int(d/1000) * 6 * 60
		must2(store.CreateActivityWithStream(g, athleteID, core.Activity{
			Sport: core.SportRun, StartTime: st, Duration: time.Duration(secs) * time.Second,
			TimerSecs: secs, Distance: d, AvgHr: 148,
		}, core.Stream{}, "manual", ""))
		count++
	}

	// 下周计划课：喂「下周计划校验」面板
	for i, k := range [][2]int{{60, 1800}, {100, 3600}, {160, 5400}} {
		st := today.AddDate(0, 0, i*2+2).Add(7 * time.Hour)
		must2(store.CreateActivityWithStream(g, athleteID, core.Activity{
			Sport: core.SportRun, StartTime: st, Duration: time.Duration(k[1]) * time.Second,
			// k[0] 单位是百米（60 → 6km）。之前写成 ×10，16km 的长课变成 1.6km，
			// 活动列表里出现"1.6 km / 1h30m"这种一眼假的计划课。
			TimerSecs: k[1], Distance: float64(k[0]) * 100, IsPlanned: true,
		}, core.Stream{}, "manual", ""))
		count++
	}
	return count
}

// buildRun 生成一堂课的摘要 + 逐点流。
//
// 心率刻意做成「后半程漂移」，长距离漂得更明显 —— 单课分析的 Pa:Hr / 心率漂移
// 才有东西可看；间歇课带设备圈，演示「设备分段优先」，其余课**故意不给圈**，
// 这样手册能同时拍到设备分段与自动切两种来源。
func buildRun(r *rand.Rand, y yearProfile, rt route, kind sessionKind, distM float64, st time.Time) (core.Activity, core.Stream) {
	segs := sessionPlan[kind]
	// 心率映射用的强度基准。全马撞墙段是"配速掉了、心率顶住"（Pa:Hr 解耦的形状），
	// 若让 HR 跟着掉速一起降就成了生理学反例，所以把最后一段的强度钉回前一段。
	hrSegs := segs
	if kind == sRace && len(segs) > 1 {
		hrSegs = append([]seg{}, segs...)
		hrSegs[len(hrSegs)-1].pace = segs[len(segs)-2].pace
	}
	paceAvg := weightedPace(segs, y.threshold)
	n := int(distM/1000.0*paceAvg) / recSecs
	if n < 40 {
		n = 40
	}
	sr := core.Stream{RecIntervalSecs: recSecs}
	sr.DistanceM = make([]float64, n)
	sr.SpeedKph = make([]float64, n)
	sr.HeartRate = make([]float64, n)
	sr.Power = make([]float64, n)
	sr.Cadence = make([]float64, n)
	sr.AltitudeM = make([]float64, n)
	sr.Latitude = make([]float64, n)
	sr.Longitude = make([]float64, n)

	// 闭合圆每米转过的角度 = 2π/周长，周长即目标距离。
	turnPerMeter := 2 * math.Pi / distM
	heading := r.Float64() * 2 * math.Pi
	lat, lon := rt.lat, rt.lon

	altBase := 8.0
	if rt.hilly {
		altBase = 45.0
	}
	// 地形参数（票 22）：爬升必须由地形决定，而不是逐点独立噪声累加出的随机游走。
	// 平路波长长、振幅小；丘陵波波短、振幅大。地形按「已跑距离」展开（见下方 alt）。
	wavelength, wavelength2, amp := 3500.0, 1400.0, 3.0
	if rt.hilly {
		wavelength, wavelength2, amp = 2200.0, 880.0, 26.0
	}
	drift := 0.04
	if kind == sLong {
		drift = 0.11 // 长距离漂移更大 → 单课分析会如实标「偏大」
	} else if kind == sInt {
		drift = 0.06
	}

	segIdx, segEnd := 0, segs[0].frac
	cum := 0.0
	for i := 0; i < n; i++ {
		frac := float64(i) / float64(n-1)
		for frac > segEnd && segIdx < len(segs)-1 {
			segIdx++
			segEnd += segs[segIdx].frac
		}
		paceJitter := gauss(r, 6)
		pace := y.threshold + segs[segIdx].pace + paceJitter
		if pace < 150 {
			pace = 150
		}
		// 心率基准与配速同源同噪声：非比赛课两者完全相等（数据不变），
		// 只有全马撞墙段会把强度钉回前一段，做出"配速掉、心率不掉"。
		hrPace := y.threshold + hrSegs[segIdx].pace + paceJitter
		speed := 3600.0 / pace

		// 距离由速度积分。不能按均匀步长推进 —— 那会把课表的快慢结构在
		// 距离轴上抹平，间歇课的正课段和热身段"同距离同时间"，PB 只剩全程均配。
		step := speed / 3.6 * float64(recSecs)
		cum += step
		sr.DistanceM[i] = cum
		sr.SpeedKph[i] = speed

		// 心率按「相对阈值的速度比」映射，而不是线性凑系数：
		// 轻松跑约 75% MaxHR、阈值约 89%、间歇约 97%。
		// 之前那版阈值配速只算出 135 bpm，区间分布全挤在 Z1/Z2，
		// 单课分析和区间图都失真。
		pr := y.threshold / hrPace
		ratio := clamp(0.66+(pr-0.85)*1.2, 0.55, 0.97)
		hr := y.restHR + (y.maxHR-y.restHR)*ratio + (y.maxHR-y.restHR)*drift*frac + gauss(r, 2.5)
		sr.HeartRate[i] = clamp(hr, y.restHR, y.maxHR)

		// 跑步功率与速度近似线性（约 22.5 W/(km/h) + 基座）
		sr.Power[i] = 60 + 22.5*speed + gauss(r, 6)
		// cadence 通道是**单脚 rpm（步/分）**：core.SummarizeStream 会 ×2 换算成
		// Garmin 那种 steps/min。这里若按 steps/min 灌，界面就会出现 342 spm、
		// 步幅 0.56 m（步数翻倍 → 步幅减半）这种一眼假的数据。
		sr.Cadence[i] = clamp(84+(speed-10)*1.1+gauss(r, 1.2), 75, 100)

		// 地形按**已跑距离** cum 展开：同一路线跑得更远就翻过更多起伏，爬升随距离
		// 增长、gain/distance 对给定路线类型近似常数。两条不可通约波长的正弦叠加
		// 避免过于周期化。旧模型在此逐点叠加独立 gauss，爬升累加的是随机游走 ——
		// 越长的平路跑爬升越高、与地形无关（票 22），故移除逐点噪声。
		alt := altBase + amp*(0.72*math.Sin(2*math.Pi*cum/wavelength)+
			0.28*math.Sin(2*math.Pi*cum/wavelength2+1.3))
		sr.AltitudeM[i] = alt

		// 位置推进：circle 匀速转向闭合；outback 前半程去、后半程原路返
		h := heading
		if rt.shape == "circle" {
			heading += step * turnPerMeter
		} else if frac < 0.5 {
			h = 0.9 + math.Sin(frac*12)*rt.wiggle
		} else {
			h = 0.9 + math.Pi + math.Sin((1-frac)*12)*rt.wiggle
		}
		lat += step * math.Cos(h) * mPerDeg
		lon += step * math.Sin(h) * mPerDeg / math.Cos(rt.lat*math.Pi/180)
		sr.Latitude[i] = lat
		sr.Longitude[i] = lon
	}

	// 整场爬升 = 相邻采样点正向增量之和。与 deviceLaps 的分圈爬升用同一前缀和口径，
	// 保证 Σ分圈爬升恒等于整场爬升（票 18）。
	gain := positiveGainPrefix(sr.AltitudeM)[n-1]
	// 量级断言（票 22）：爬升必须由地形决定。平路/丘陵爬升率是干净双峰
	// （>5km 的课里平路 <3、丘陵 >=15 m/km，中间无过渡带）；若回退成噪声主导，
	// 平路会冲到 15+ m/km，这里立刻炸。只对 >5km 断言 —— 更短的课受地形相位
	// 影响爬升率波动大，不是噪声回退的信号。
	if distM > 5000 {
		perKm := gain / (distM / 1000)
		if !rt.hilly && perKm > 8 {
			log.Fatalf("平路爬升率 %.1f m/km 超上限（票 22：噪声回退？）", perKm)
		}
		if rt.hilly && perKm < 8 {
			log.Fatalf("丘陵爬升率 %.1f m/km 过低（票 22：地形没生效？）", perKm)
		}
	}

	act := core.Activity{
		Sport: core.SportRun, StartTime: st,
		Duration:  time.Duration(n*recSecs) * time.Second,
		TimerSecs: n * recSecs, Distance: cum, ElevationGain: gain, HasStream: true,
	}
	switch kind {
	case sInt:
		act.Laps = deviceLaps(sr, []float64{0.25, 0.37, 0.48, 0.60, 0.71, 0.83, 1.0})
	case sRace:
		// 比赛表按 5km 自动圈 —— 跑者看马拉松分段基本都看 5K，
		// 也顺便演示"设备圈来自自动 lap 而不是手动按"的形态。
		act.Laps = deviceLaps(sr, every5Km(distM))
	}
	// 自洽断言：分圈爬升之和必须等于整场爬升（同一前缀和口径，票 18）。失配说明
	// 切圈或海拔有一处被改后不再自洽 —— 宁可这里炸掉，也不要产出互相打架的截图。
	if len(act.Laps) >= 2 {
		sum := 0.0
		for _, l := range act.Laps {
			sum += l.ElevationM
		}
		if math.Abs(sum-act.ElevationGain) > 0.01*act.ElevationGain+0.01 {
			log.Fatalf("分圈爬升之和 %.3f 与整场 %.3f 失配（%s %s）", sum, act.ElevationGain, kind, st.Format("2006-01-02"))
		}
	}
	return act, sr
}

// positiveGainPrefix 返回「累计爬升」前缀和：prefix[k] = Σ_{j=1..k} max(0, alt[j]-alt[j-1])。
// 整场爬升 = prefix[n-1]；某一圈（采样点 prevI..idx）的爬升 = prefix[idx]-prefix[prevI]。
// 整场与分圈共用这一口径，Σ分圈恒等于整场（票 18）。不含 alt[0] 相对基准的那一段
// （没有前一个采样点）—— 整场与分圈同样不含，故仍自洽。
func positiveGainPrefix(alt []float64) []float64 {
	pref := make([]float64, len(alt))
	for i := 1; i < len(alt); i++ {
		d := alt[i] - alt[i-1]
		if d > 0 {
			pref[i] = pref[i-1] + d
		} else {
			pref[i] = pref[i-1]
		}
	}
	return pref
}

// every5Km 按 5km 一段给出比例边界（全马比赛表用）。
func every5Km(distM float64) []float64 {
	var out []float64
	for k := 5000.0; k < distM; k += 5000 {
		out = append(out, k/distM)
	}
	return append(out, 1.0)
}

// deviceLaps 按给定比例边界切设备圈。
//
// 分圈爬升从**同一条海拔流**按圈累加（前缀和差），与整场爬升同口径，Σ分圈恒等于
// 整场（票 18）。最后走 core.CleanLaps 归一化，与生产摄取路径（ingest/fit.go、
// ingest/xml.go 都以 CleanLaps 收尾）保持同构 —— 演示库不该绕过生产规则。
func deviceLaps(sr core.Stream, bounds []float64) []core.Lap {
	n := len(sr.DistanceM)
	pref := positiveGainPrefix(sr.AltitudeM)
	laps := make([]core.Lap, 0, len(bounds))
	prevD, prevI := 0.0, 0
	for _, b := range bounds {
		idx := int(float64(n-1) * b)
		if idx <= prevI {
			idx = prevI + 1
		}
		if idx > n-1 {
			idx = n - 1
		}
		laps = append(laps, core.Lap{
			Index:      len(laps) + 1,
			DistanceM:  sr.DistanceM[idx] - prevD,
			Secs:       float64((idx - prevI) * recSecs),
			AvgHr:      mean(sr.HeartRate[prevI : idx+1]),
			ElevationM: pref[idx] - pref[prevI],
		})
		prevD, prevI = sr.DistanceM[idx], idx
	}
	return core.CleanLaps(laps)
}

func buildRide(r *rand.Rand, st time.Time) (core.Activity, core.Stream) {
	dur := 2400 + r.Intn(900)
	n := dur / recSecs
	sr := core.Stream{RecIntervalSecs: recSecs}
	sr.DistanceM = make([]float64, n)
	sr.SpeedKph = make([]float64, n)
	sr.HeartRate = make([]float64, n)
	sr.Latitude = make([]float64, n)
	sr.Longitude = make([]float64, n)
	lat, lon, h := 31.22, 121.44, 0.6
	for i := 0; i < n; i++ {
		sp := 20 + 8*math.Sin(float64(i)/float64(n)*math.Pi) + gauss(r, 2)
		sr.SpeedKph[i] = sp
		sr.DistanceM[i] = float64(i) * sp / 3.6 * float64(recSecs)
		sr.HeartRate[i] = clamp(120+gauss(r, 8), 90, 175)
		h += gauss(r, 0.05)
		lat += 25 * math.Cos(h) * mPerDeg
		lon += 25 * math.Sin(h) * mPerDeg / math.Cos(lat*math.Pi/180)
		sr.Latitude[i], sr.Longitude[i] = lat, lon
	}
	return core.Activity{
		Sport: core.SportRide, StartTime: st, Duration: time.Duration(dur) * time.Second,
		TimerSecs: dur, Distance: sr.DistanceM[n-1], HasStream: true,
	}, sr
}

// copyPublicRaces 复制公开赛历三表。赛事名/日期/级别是公开信息，不含个人数据；
// 演示库需要它才能拍到赛事日历页的完整形态（含「田协尚未公布 + 补录」那条提示）。
func copyPublicRaces(g *gorm.DB, src string) {
	if _, err := os.Stat(src); err != nil {
		// --copy-races 是显式指定的：源库不在就是调用方给错了路径。
		// 不能静默降级成「赛历空着继续」——手册第 06 章整章依赖赛历，
		// 空着拍出来的截图是错的，而且没有任何失败信号（票 16）。
		log.Fatalf("--copy-races 指定的赛历源库不存在: %s (%v)", src, err)
	}
	if err := g.Exec(`ATTACH DATABASE ? AS src`, src).Error; err != nil {
		log.Printf("ATTACH 赛历库失败: %v", err)
		return
	}
	// 注意不能写 CREATE TABLE IF NOT EXISTS —— store.Open 的 AutoMigrate 已经把
	// 这三张表建好了，IF NOT EXISTS 会让整条语句静默跳过，赛历永远是空的。
	for _, t := range []string{"race_events", "race_calendar_meta", "race_grade_map"} {
		if err := g.Exec(fmt.Sprintf(`DELETE FROM %s`, t)).Error; err != nil {
			log.Printf("清空 %s 失败: %v", t, err)
			continue
		}
		// 必须显式列名，不能 SELECT *：目标库的表是 AutoMigrate 新建的，源库的表
		// 可能是老版本 + ALTER TABLE 追加列，**列顺序不同**。实测踩到：真实库
		// race_events 的 source 排在 fetched_at 之后，SELECT * 按位置对齐，
		// 把 "runchina" 写进了 fetched_at，赛历接口整片 500。
		cols, err := tableColumns(g, t)
		if err != nil {
			log.Printf("读取 %s 列失败: %v", t, err)
			continue
		}
		if err := g.Exec(fmt.Sprintf(`INSERT INTO %s (%s) SELECT %s FROM src.%s`, t, cols, cols, t)).Error; err != nil {
			log.Printf("复制 %s 失败: %v", t, err)
		}
	}
	if err := g.Exec(`DETACH DATABASE src`).Error; err != nil {
		log.Printf("DETACH 赛历库失败: %v", err)
	}
}

// ---------------------------------------------------------------- 小工具

func weightedPace(segs []seg, threshold float64) float64 {
	var w, s float64
	for _, g := range segs {
		w += g.frac
		s += g.frac * (threshold + g.pace)
	}
	if w == 0 {
		return 330
	}
	return s / w
}

func gauss(r *rand.Rand, sd float64) float64 { return r.NormFloat64() * sd }

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func mean(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := 0.0
	for _, v := range xs {
		s += v
	}
	return s / float64(len(xs))
}

// tableColumns 返回表的列名（逗号分隔，原样顺序）。跨库复制必须按列名对齐。
func tableColumns(g *gorm.DB, table string) (string, error) {
	var rows []struct {
		Name string `gorm:"column:name"`
	}
	if err := g.Raw(`SELECT name FROM pragma_table_info(?)`, table).Scan(&rows).Error; err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "", fmt.Errorf("%s 无列", table)
	}
	names := make([]string, 0, len(rows))
	for _, r := range rows {
		names = append(names, r.Name)
	}
	return strings.Join(names, ", "), nil
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

// must2 给返回 (id, error) 的生产函数用。
func must2(_ uint, err error) {
	if err != nil {
		log.Fatal(err)
	}
}
