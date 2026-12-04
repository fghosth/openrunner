"""参照实现的自测 —— 钉住 goldenlib 自己。

    python3 scripts/test_golden_refs.py      # 或 make ref-test

## 为什么需要这个文件

金标准对照的推理链是：「Go 算 X，参照算 X，两者相等 → Go 对」。
这条链有个隐含前提：**参照本身是对的**。而参照没有任何东西在检查它——
它既不是 Go 的实现，也不在 Go 的测试里，出错了没人会知道（W'bal 那次就是：
参照照抄了一个错误的近似公式，Go 照抄参照，单元测试的「独立真值」又照抄同一个公式，
于是三处同错、对照台全绿）。

所以参照必须用**解析真值**或**数学恒等式**自证，而不是用「Go 也是这么算的」。
本文件的每一条断言都只依赖论文/定义里的数学性质，不 import Go 的任何东西。

断言分两类：
  * 解析解：能写出闭式答案的（指数衰减、线性耗竭、阈值 1 小时 = 100 分、真值回收）；
  * 恒等式：幂平均不等式、钳位边界、单调性、零值守卫、约定不变性。
"""

from __future__ import annotations

import datetime
import math
import os
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import goldenlib as ref  # noqa: E402


class TestHeartRate(unittest.TestCase):
    def test_hr_reserve_ratio_definition(self):
        # %HRR = (HR − HRrest)/(HRmax − HRrest)：端点是 0 和 1
        self.assertEqual(ref.hr_reserve_ratio(60, 60, 190), 0.0)
        self.assertEqual(ref.hr_reserve_ratio(190, 60, 190), 1.0)
        self.assertAlmostEqual(ref.hr_reserve_ratio(125, 60, 190), 0.5)

    def test_hr_reserve_ratio_guards(self):
        # 分母非正 → 0（无定义不产生负荷）
        self.assertEqual(ref.hr_reserve_ratio(150, 100, 100), 0.0)
        self.assertEqual(ref.hr_reserve_ratio(150, 120, 100), 0.0)

    def test_trimp_closed_form(self):
        # 直接代入论文式：分钟 × %HRR × 0.64 × e^(k·%HRR)
        r = 0.75
        got = ref.trimp(3600, 60 + r * (190 - 60), 60, 190, ref.K_MALE)
        want = 60 * r * 0.64 * math.exp(ref.K_MALE * r)
        self.assertAlmostEqual(got, want, places=12)

    def test_trimp_monotone_in_hr(self):
        # 同长度，心率越高负荷越大（指数模型的基本性质）
        vals = [ref.trimp(3600, hr, 60, 190, ref.K_MALE) for hr in (120, 140, 160, 180)]
        self.assertEqual(vals, sorted(vals))
        self.assertTrue(len(set(vals)) == 4)

    def test_trimp_superlinear(self):
        # 指数项的后果：心率翻倍（%HRR 加倍）负荷 > 2 倍
        a = ref.trimp(3600, 60 + 0.3 * 130, 60, 190, ref.K_MALE)
        b = ref.trimp(3600, 60 + 0.6 * 130, 60, 190, ref.K_MALE)
        self.assertGreater(b / a, 2.0)

    def test_trimp_guards(self):
        self.assertEqual(ref.trimp(0, 150, 60, 190, ref.K_MALE), 0.0)
        self.assertEqual(ref.trimp(3600, 50, 60, 190, ref.K_MALE), 0.0)  # 低于静息

    def test_trimp100_one_hour_at_threshold_is_100(self):
        # 定义：阈值心率 1 小时 = 100 分。这条是整个归一化的锚点。
        t = ref.trimp(3600, 170, 60, 190, ref.K_MALE)
        self.assertAlmostEqual(ref.trimp100(t, 60, 190, 170, ref.K_MALE), 100.0, places=9)

    def test_trimp100_scales_linearly(self):
        t1 = ref.trimp(1800, 170, 60, 190, ref.K_MALE)
        self.assertAlmostEqual(ref.trimp100(t1, 60, 190, 170, ref.K_MALE), 50.0, places=9)
        t2 = ref.trimp(7200, 170, 60, 190, ref.K_MALE)
        self.assertAlmostEqual(ref.trimp100(t2, 60, 190, 170, ref.K_MALE), 200.0, places=9)

    def test_trimp100_guards(self):
        self.assertEqual(ref.trimp100(0, 60, 190, 170, ref.K_MALE), 0.0)
        self.assertEqual(ref.trimp100(10, 190, 190, 170, ref.K_MALE), 0.0)  # 分母无定义


class TestPMC(unittest.TestCase):
    def test_ema_closed_form_constant_load(self):
        # 常数负荷 s：y[n] = s·(1 − a^(n+1))，a = e^(−1/τ)
        s, tau, n = 100.0, 42.0, 200
        out = ref.ema([s] * n, tau, {})
        a = math.exp(-1.0 / tau)
        self.assertAlmostEqual(out[-1], s * (1 - a ** n), places=9)

    def test_ema_converges_to_load(self):
        # 跑得够久 → 收敛到负荷本身（时间常数决定收敛速度，不是值）
        out = ref.ema([80.0] * 5000, ref.TAU_SHORT, {})
        self.assertAlmostEqual(out[-1], 80.0, places=6)

    def test_ema_zero_load_decays(self):
        # 负荷归零后按 e^(−1/τ) 衰减：第 k 天 = y0·a^k
        out = ref.ema([100.0] * 1 + [0.0] * 99, ref.TAU_LONG, {})
        a = math.exp(-1.0 / ref.TAU_LONG)
        # 第 0 天 = 100，第 k 天 = 100·a^k
        self.assertAlmostEqual(out[50], out[0] * a ** 50, places=9)

    def test_ema_seed_resets(self):
        # 播种日直接给初值，且之后从该值继续递推
        out = ref.ema([0.0] * 10, ref.TAU_SHORT, {3: 200.0})
        self.assertEqual(out[3], 200.0)
        self.assertAlmostEqual(out[2], 0.0)
        self.assertGreater(out[4], 0.0)
        self.assertLess(out[4], 200.0)

    def test_ema_step_response_bounds_ctrl(self):
        # 一阶低通的阶跃响应恒 ≤ 输入（不会过冲）
        out = ref.ema([50.0] * 50, ref.TAU_LONG, {})
        self.assertTrue(all(v <= 50.0 + 1e-12 for v in out))


class TestPowerMeans(unittest.TestCase):
    def test_fourth_mean_constant(self):
        self.assertAlmostEqual(ref.fourth_mean([12.0] * 100), 12.0, places=12)

    def test_fourth_mean_power_mean_inequality(self):
        # 4 次幂平均 ≥ 算术平均（等号仅当全相等）——幂平均不等式的必然结果
        xs = [10.0, 12.0, 14.0, 8.0]
        self.assertGreater(ref.fourth_mean(xs), sum(xs) / len(xs))

    def test_fourth_mean_ignores_non_positive(self):
        self.assertEqual(ref.fourth_mean([0, 0, -5]), 0.0)
        self.assertAlmostEqual(ref.fourth_mean([10, 0, -3, 10]), 10.0, places=12)

    def test_conventions_agree_when_series_long(self):
        # 前导窗口的稀释量只贡献 29 个窗口：序列越长越无关（真实活动都是几千个样本）。
        xs = [200.0] * 3000
        skip = ref.coggan_np(xs, 1, "skip")
        pad = ref.coggan_np(xs, 1, "zeropad")
        self.assertAlmostEqual(skip, 200.0, places=9)
        self.assertLess(abs(skip - pad) / skip, 0.005)

    def test_short_series_conventions_diverge(self):
        # 序列只比窗口长一点时，零补齐会把均值显著压低——所以这个约定必须写进文档，
        # 不能靠「反正差不多」蒙过去（100 个样本上两者差 6.5%）。
        xs = [200.0] * 100
        skip = ref.coggan_np(xs, 1, "skip")
        pad = ref.coggan_np(xs, 1, "zeropad")
        self.assertAlmostEqual(skip, 200.0, places=9)
        self.assertGreater((skip - pad) / skip, 0.05)

    def test_leading_window_difference_bounded_on_long_series(self):
        # 长序列上 skip 恒 ≥ zeropad（零补齐只会把均值压低），且差异 <0.5%
        # —— 这就是 golden-check 里「前导窗口约定差」那条量级断言的依据。
        xs = [600.0] * 3000
        skip = ref.coggan_np(xs, 1, "skip")
        pad = ref.coggan_np(xs, 1, "zeropad")
        self.assertGreater(skip, pad)
        self.assertLess((skip - pad) / skip, 0.005)

    def test_window_dilutes_single_spike(self):
        # 30 秒窗口把单样本尖峰稀释到 1/30 的权重：4 次方放大被压住
        xs = [300.0] * 600
        xs[320] = 1904.0
        np_ = ref.coggan_np(xs, 1, "skip")
        self.assertLess(np_, 330.0)
        # 裸 4 次方均值会被同一尖峰抬得远高于此
        self.assertGreater(ref.fourth_mean(xs), np_ * 1.1)

    def test_window_scales_with_interval(self):
        # 30 秒是「按秒」定义的：2 s 采样时窗口是 15 个样本，结果应基本不变
        base = 300.0
        one = ref.coggan_np([base] * 600 + [base * 1.5] * 600, 1, "skip")
        two = ref.coggan_np(([base] * 300 + [base * 1.5] * 300) * 2, 2, "skip")
        self.assertLess(abs(one - two) / one, 0.02)

    def test_short_series_falls_back_to_bare(self):
        # 一个窗口都凑不满 → 退化为裸 4 次方均值（定义上无可平均）
        xs = [100.0, 200.0, 300.0, 400.0]
        self.assertAlmostEqual(ref.coggan_np(xs, 1, "skip"), ref.fourth_mean(xs), places=12)

    def test_bad_convention_rejected(self):
        with self.assertRaises(ValueError):
            ref.coggan_np([100.0] * 40, 1, "nonsense")


class TestRtss(unittest.TestCase):
    def test_one_hour_at_threshold_is_100(self):
        # TSS 家族的定义锚点：阈值强度 1 小时 = 100 分
        self.assertAlmostEqual(ref.rtss(3600, 12.0, 12.0), 100.0, places=12)

    def test_quadratic_in_intensity(self):
        # IF 加倍 → 4 倍（IF² 的直接后果）
        self.assertAlmostEqual(ref.rtss(3600, 24.0, 12.0), 400.0, places=9)

    def test_linear_in_duration(self):
        self.assertAlmostEqual(ref.rtss(1800, 12.0, 12.0), 50.0, places=12)

    def test_guards(self):
        self.assertEqual(ref.rtss(0, 12.0, 12.0), 0.0)
        self.assertEqual(ref.rtss(3600, 0.0, 12.0), 0.0)
        self.assertEqual(ref.rtss(3600, 12.0, 0.0), 0.0)


class TestWBal(unittest.TestCase):
    """W'bal 的断言全部来自 Skiba 2012 分段模型的解析解。"""

    CP, WP, TAU = 250.0, 20000.0, 316.0

    def test_sustained_surge_depletes_linearly(self):
        # 恒定 ΔP 时储备线性下降，(W'/ΔP) 秒耗尽——这是分段模型的定义性行为。
        # 「前向积分 + 并发衰减」在这里只会降到 W'−τ·ΔP，永远到不了 0。
        dp = 20.0
        power = [self.CP + dp] * 1300
        bal = ref.wbal(power, self.CP, self.WP, self.TAU, 1)
        # 第 i 个样本处理完之后，累计扣掉 (i+1)·ΔP
        deplete_at = int(self.WP / dp)  # 第 1000 个样本处理完刚好归零
        self.assertAlmostEqual(bal[499], self.WP - dp * 500, places=6)
        self.assertEqual(bal[deplete_at - 2], dp)
        self.assertEqual(bal[deplete_at - 1], 0.0)
        self.assertEqual(bal[-1], 0.0)

    def test_recovery_is_exponential(self):
        # 恢复段解析解：W'bal = W' − (W' − W'bal0)·e^(−Δt/τ)
        power = [self.CP + 100.0] * 100 + [self.CP - 50.0] * 100
        bal = ref.wbal(power, self.CP, self.WP, self.TAU, 1)
        deficit = 100.0 * 100  # 100 s × 100 W
        self.assertAlmostEqual(bal[99], self.WP - deficit, places=6)
        want = self.WP - deficit * math.exp(-100 / self.TAU)
        self.assertAlmostEqual(bal[199], want, places=6)

    def test_clamped_bounds(self):
        power = [self.CP + 500.0] * 2000 + [self.CP - 100.0] * 5000
        bal = ref.wbal(power, self.CP, self.WP, self.TAU, 1)
        self.assertTrue(all(0.0 <= v <= self.WP + 1e-9 for v in bal))

    def test_below_cp_only_never_drops(self):
        bal = ref.wbal([self.CP - 1.0] * 1000, self.CP, self.WP, self.TAU, 1)
        self.assertTrue(all(v == self.WP for v in bal))

    def test_missing_samples_do_not_recover(self):
        # p ≤ 0 是「没记录」，不是「在滑行」——不能白送 W'
        power = [self.CP + 100.0] * 100 + [0.0] * 500
        bal = ref.wbal(power, self.CP, self.WP, self.TAU, 1)
        self.assertEqual(bal[-1], bal[99])

    def test_interval_scales_consumption(self):
        # 采样间隔 2 s 时每秒扣的功翻倍 → 同样时长消耗相同总功
        p1 = [self.CP + 50.0] * 600
        p2 = [self.CP + 50.0] * 300
        b1 = ref.wbal(p1, self.CP, self.WP, self.TAU, 1)
        b2 = ref.wbal(p2, self.CP, self.WP, self.TAU, 2)
        self.assertAlmostEqual(b1[-1], b2[-1], places=6)

    def test_tau_formula_endpoints(self):
        # τ = 546·e^(−0.01·(CP−P̄below)) + 316：P̄below=CP 时 = 862，差 100 W 时 ≈ 516.9
        self.assertAlmostEqual(ref.tau_from_data(250, 250), 862.0, places=9)
        self.assertAlmostEqual(ref.tau_from_data(250, 150), 546 * math.exp(-1.0) + 316, places=9)


class TestFits(unittest.TestCase):
    def test_cs_ref_recovers_truth(self):
        # 从 D(t) = D' + CS·t 的合成点精确回收参数
        cs, dp = 3.4, 150.0
        pts = [(float(t), dp + cs * t) for t in (120, 180, 240, 300, 420, 600)]
        got_cs, got_dp = ref.cs_ref(pts)
        self.assertAlmostEqual(got_cs, cs, places=9)
        self.assertAlmostEqual(got_dp, dp, places=6)

    def test_cs_ref_degenerate(self):
        # 时长全相同 → 分母 0，返回 0 而不是抛异常/NaN
        self.assertEqual(ref.cs_ref([(100.0, 500.0), (100.0, 600.0)]), (0.0, 0.0))

    def test_solve3_known_system(self):
        a = [[2.0, 1.0, -1.0], [-3.0, -1.0, 2.0], [-2.0, 1.0, 2.0]]
        b = [8.0, -11.0, -3.0]
        x = ref.solve3(a, b)
        want = [2.0, 3.0, -1.0]
        for got, w in zip(x, want):
            self.assertAlmostEqual(got, w, places=9)

    def test_solve3_singular(self):
        a = [[1.0, 2.0, 3.0], [2.0, 4.0, 6.0], [1.0, 1.0, 1.0]]
        self.assertIsNone(ref.solve3(a, [1.0, 2.0, 3.0]))

    def test_banister_recovers_known_coefficients(self):
        # 用已知 (p0,k1,k2) 生成无噪表现值，最小二乘必须原样回收
        p0, k1, k2 = 5.0, 0.08, 0.05
        loads = {f"2026-03-{d:02d}": 40.0 + d for d in range(1, 29)}
        races = []
        for day in ("2026-03-10", "2026-03-17", "2026-03-24", "2026-03-28"):
            a = sum(w * math.exp(-((int(day[-2:]) - int(d[-2:]))) / 45.0)
                    for d, w in loads.items() if int(d[-2:]) < int(day[-2:]))
            b = sum(w * math.exp(-((int(day[-2:]) - int(d[-2:]))) / 15.0)
                    for d, w in loads.items() if int(d[-2:]) < int(day[-2:]))
            races.append({"date": day, "perf": p0 + k1 * a - k2 * b})
        got = ref.banister_lstsq(loads, races, 45.0, 15.0)
        self.assertIsNotNone(got)
        self.assertAlmostEqual(got[0], p0, places=6)
        self.assertAlmostEqual(got[1], k1, places=9)
        self.assertAlmostEqual(got[2], k2, places=9)

    def test_banister_needs_three_races(self):
        # 3 个未知数 → 少于 3 个观测必然不可辨识
        loads = {"2026-03-01": 50.0}
        self.assertIsNone(ref.banister_lstsq(loads, [{"date": "2026-03-02", "perf": 5.0},
                                                    {"date": "2026-03-03", "perf": 5.1}], 45.0, 15.0))

    def test_banister_weighted_recovers_known_coefficients(self):
        # 无噪数据下，任何权重尺度都必须原样回收 (p0,k1,k2)：加权最小二乘只是给
        # 零残差的解重新加权，不该改变精确解。把 sqrt(w) 只乘到 X 的一侧、
        # 或把 w 当成 w² 来用，这条会立刻红。
        p0, k1, k2 = 5.0, 0.08, 0.05
        loads = {f"2026-03-{d:02d}": 40.0 + d for d in range(1, 29)}
        races = []
        for day in ("2026-03-10", "2026-03-17", "2026-03-24", "2026-03-28"):
            a = sum(w * math.exp(-((int(day[-2:]) - int(d[-2:]))) / 45.0)
                    for d, w in loads.items() if int(d[-2:]) < int(day[-2:]))
            b = sum(w * math.exp(-((int(day[-2:]) - int(d[-2:]))) / 15.0)
                    for d, w in loads.items() if int(d[-2:]) < int(day[-2:]))
            races.append({"date": day, "perf": p0 + k1 * a - k2 * b})
        for lam in (None, 30.0, 90.0, 1e6):
            got = ref.banister_lstsq(loads, races, 45.0, 15.0, lam)
            self.assertIsNotNone(got, f"lam={lam}")
            self.assertAlmostEqual(got[0], p0, places=6, msg=f"lam={lam}")
            self.assertAlmostEqual(got[1], k1, places=8, msg=f"lam={lam}")
            self.assertAlmostEqual(got[2], k2, places=8, msg=f"lam={lam}")

    def test_banister_weight_is_anchor_invariant(self):
        # 整个场景（负荷 + 成绩）一起平移，解必须不变。
        # 这条钉住「age 锚在成绩集合最新一天」而不是绝对日期（比如 date.today()）——
        # 后者会让同一个库在不同日子拟合出不同的系数，且无法复现。
        loads = {f"2026-03-{d:02d}": 30.0 + d for d in range(1, 29)}
        races = [{"date": f"2026-03-{d:02d}", "perf": 5.0 + 0.01 * d} for d in (8, 15, 22, 28)]
        base = ref.banister_lstsq(loads, races, 45.0, 15.0, 90.0)
        shift = datetime.timedelta(days=45)
        loads2 = {(datetime.date.fromisoformat(d) + shift).isoformat(): w for d, w in loads.items()}
        races2 = [{"date": (datetime.date.fromisoformat(r["date"]) + shift).isoformat(),
                   "perf": r["perf"]} for r in races]
        moved = ref.banister_lstsq(loads2, races2, 45.0, 15.0, 90.0)
        self.assertIsNotNone(base)
        self.assertIsNotNone(moved)
        for i, (b, m) in enumerate(zip(base, moved)):
            self.assertAlmostEqual(b, m, places=9, msg=f"θ[{i}] 随场景平移变了")

    def test_banister_recency_weight_prefers_recent_results(self):
        # 两条老成绩慢、两条新成绩快。λ 越小，拟合越该贴住新成绩。
        # λ=∞（无权重）把十个月前的成绩同等看待 —— 那正是「近期变强了但预测
        # 跟不上」的根因，所以方向性必须有断言守着，不能只靠肉眼看图。
        loads = {f"2026-{m:02d}-15": 400.0 for m in range(1, 13)}
        races = [{"date": "2026-01-15", "perf": 3.00}, {"date": "2026-03-15", "perf": 3.02},
                 {"date": "2026-11-15", "perf": 3.80}, {"date": "2026-12-15", "perf": 3.82}]
        def acc(day: str, tau: float) -> float:
            # 与 goldenlib.acc 同一定义：只累加该日**之前**的负荷，各自按自己的年龄衰减
            d0 = datetime.date.fromisoformat(day)
            return sum(w * math.exp(-(d0 - datetime.date.fromisoformat(d)).days / tau)
                       for d, w in loads.items() if datetime.date.fromisoformat(d) < d0)
        a, b = acc("2026-12-15", 45.0), acc("2026-12-15", 15.0)
        latest_actual = 3.82
        fitted = {}
        for lam in (1e9, 90.0, 30.0):
            p0, k1, k2 = ref.banister_lstsq(loads, races, 45.0, 15.0, lam)
            fitted[lam] = p0 + k1 * a - k2 * b
        # λ 变小 → 最新日的残差单调收缩（近期成绩主导），且不越过最新实际值。
        # 无权重时残差 +0.04（约 30s @10K），λ=30 时收到 ~0。
        self.assertGreater(fitted[1e9], 3.0, '无权重也该大致贴住整体水平')
        self.assertLessEqual(fitted[90.0], latest_actual + 1e-9, 'λ=90 过冲了最新实际')
        self.assertLessEqual(fitted[30.0], latest_actual + 1e-9, 'λ=30 过冲了最新实际')
        self.assertGreater(fitted[90.0], fitted[1e9], 'λ=90 应比无权重更贴新成绩')
        self.assertGreater(fitted[30.0], fitted[90.0], 'λ=30 应比 λ=90 更贴新成绩')

    def _banister_synth(self, p0, k1, k2, tau1, tau2):
        """用已知 5 参数生成无噪成绩点。返回 (loads, races, acc)。"""
        d0 = datetime.date(2026, 1, 1)
        loads = {(d0 + datetime.timedelta(days=i)).isoformat(): 30.0 + (i % 23)
                 for i in range(300)}

        def acc(day, tau):
            d = datetime.date.fromisoformat(day)
            return sum(w * math.exp(-(d - datetime.date.fromisoformat(x)).days / tau)
                       for x, w in loads.items() if datetime.date.fromisoformat(x) < d)

        races = []
        for i in range(2, 11):
            day = (d0 + datetime.timedelta(days=i * 30)).isoformat()
            races.append({"date": day, "perf": p0 + k1 * acc(day, tau1) - k2 * acc(day, tau2)})
        return loads, races, acc

    def test_banister_fit_tau_recovers_known_tau(self):
        # 无噪数据由已知 (p0,k1,k2,τ1,τ2) 生成 → 网格搜索必须把 τ 找回来。
        # 这条是 τ 拟合的唯一真值锚：找不回 τ，界面上展示的「你的体能时间常数」
        # 就只是网格恰好落在哪的巧合。
        p0, k1, k2, T1, T2 = 5.0, 0.08, 0.05, 60.0, 18.0
        loads, races, acc = self._banister_synth(p0, k1, k2, T1, T2)
        got = ref.banister_fit_tau(loads, races, None, (20.0, 180.0), (5.0, 60.0))
        self.assertIsNotNone(got)
        _, _, _, t1, t2, _sse, atb = got
        self.assertLess(abs(t1 - T1) / T1, 0.10, f"τ1 回收偏差过大: {t1}")
        self.assertLess(abs(t2 - T2) / T2, 0.10, f"τ2 回收偏差过大: {t2}")
        self.assertFalse(atb, "真值在边界内，不该判成撞边界")
        # 拟合曲线必须重现实测点：τ 没找对时这条先红
        for r in races:
            pred = got[0] + got[1] * acc(r["date"], t1) - got[2] * acc(r["date"], t2)
            self.assertLess(abs(pred - r["perf"]) / r["perf"], 0.01,
                            f"{r['date']} 复现失败: {pred} vs {r['perf']}")

    def test_banister_fit_tau_flags_unidentifiable_at_boundary(self):
        # 真 τ1=400 远在边界外：SSE 在边界内单调下降，最优必然撞上界。
        # 此时返回的 τ 只是「边界内最优」，at_boundary 必须为 True ——
        # 否则界面会把一个不可辨识的常数当成生理指标展示给用户。
        loads, races, _ = self._banister_synth(5.0, 0.08, 0.05, 400.0, 18.0)
        got = ref.banister_fit_tau(loads, races, None, (20.0, 180.0), (5.0, 60.0))
        self.assertIsNotNone(got)
        self.assertTrue(got[6], "τ1 真值在边界外，必须报撞边界")
        self.assertAlmostEqual(got[3], 180.0, places=6, msg="撞上界时 τ1 应等于上界")


class TestZoneLookup(unittest.TestCase):
    def test_zone_for_picks_latest_start(self):
        # 区间重叠时取生效起点最晚者（否则用户改阈值会被旧记录盖掉）
        zones = [
            {"id": 1, "valid_from": "2026-01-01", "valid_to": "2026-12-31", "v": "old"},
            {"id": 2, "valid_from": "2026-06-01", "valid_to": "2026-12-31", "v": "new"},
        ]
        self.assertEqual(ref.zone_for("2026-07-01", zones)["v"], "new")
        self.assertEqual(ref.zone_for("2026-03-01", zones)["v"], "old")
        self.assertIsNone(ref.zone_for("2027-01-01", zones))


class TestGap(unittest.TestCase):
    """GAP：Minetti 2002 成本曲线与坡度折算的解析真值。

    锚点全部来自论文/公开可核实的数值，不参照 Go 的实现：
      * 平路成本 = 多项式常数项 3.6（论文明写）
      * 10% 上坡成本 5.968214 J/kg/m（论文曲线的可复算点，第三方计算器同值）
      * U 形：约 −20% 最省，−45% 比平路还贵（论文实测 1.73 / 3.92）
    """

    def test_flat_cost_is_constant_term(self):
        self.assertAlmostEqual(ref.minetti_cost_per_meter(0.0), 3.6, places=12)
        self.assertAlmostEqual(ref.grade_cost_factor(0.0), 1.0, places=12)

    def test_uphill_cost_worked_value(self):
        # Cr(0.10) = 155.4e-5 − 30.4e-4 − 43.3e-3 + 46.3e-2 + 1.95 + 3.6
        self.assertAlmostEqual(ref.minetti_cost_per_meter(0.10), 5.968214, places=9)
        self.assertAlmostEqual(ref.grade_cost_factor(0.10), 5.968214 / 3.6, places=12)

    def test_curve_is_u_shaped_on_descents(self):
        flat = ref.minetti_cost_per_meter(0.0)
        near_min = ref.minetti_cost_per_meter(-0.20)
        steep = ref.minetti_cost_per_meter(-0.45)
        self.assertLess(near_min, flat)      # 缓下坡比平路省
        self.assertGreater(steep, flat)      # 陡下坡离心制动，比平路还贵
        # −20% 附近是谷底：比两侧都低
        for g in (-0.45, -0.40, -0.35, -0.30, -0.10, 0.0):
            self.assertLess(near_min, ref.minetti_cost_per_meter(g))

    def test_monotone_uphill_and_clamped(self):
        prev = ref.minetti_cost_per_meter(0.0)
        g = 0.01
        while g <= 0.45:
            cur = ref.minetti_cost_per_meter(g)
            self.assertGreater(cur, prev)
            prev = cur
            g += 0.01
        # 拟合区间外钳位，不外推
        self.assertEqual(ref.minetti_cost_per_meter(0.9), ref.minetti_cost_per_meter(0.45))
        self.assertEqual(ref.minetti_cost_per_meter(-0.9), ref.minetti_cost_per_meter(-0.45))

    def test_flat_course_adjusted_equals_actual(self):
        dist = [float(i * 50) for i in range(21)]
        alt = [100.0] * 21
        actual, adjusted = ref.grade_adjusted_distance_m(dist, alt)
        self.assertAlmostEqual(actual, 1000.0, places=9)
        self.assertAlmostEqual(adjusted, actual, places=9)

    def test_constant_grade_is_exact_multiple(self):
        grade = 0.10
        dist = [float(i * 50) for i in range(21)]
        alt = [grade * d for d in dist]
        actual, adjusted = ref.grade_adjusted_distance_m(dist, alt)
        self.assertAlmostEqual(adjusted, ref.grade_cost_factor(grade) * actual, places=9)

    def test_symmetric_hills_cost_more_than_flat(self):
        # 上坡 100m + 下坡 100m，回到原海拔：净成本必须 > 平路
        dist, alt = [], []
        d = 0.0
        for _ in range(2):
            for _ in range(40):
                dist.append(d); alt.append(0.0); d += 5.0
        up = [0.10 * (i * 5.0) for i in range(40)]
        down = [up[-1] - 0.10 * (i * 5.0) for i in range(40)]
        alt = up + down
        actual, adjusted = ref.grade_adjusted_distance_m(dist, alt)
        self.assertGreater(adjusted, actual)

    def test_missing_altitude_is_not_flat_ground(self):
        # 海拔全 0 = 没数据，必须退化成「修正距离 == 实际距离」而不是当成海平面
        dist = [float(i * 50) for i in range(11)]
        actual, adjusted = ref.grade_adjusted_distance_m(dist, [0.0] * 11)
        self.assertAlmostEqual(adjusted, actual, places=12)

if __name__ == "__main__":
    unittest.main(verbosity=2)

