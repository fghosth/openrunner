#!/usr/bin/env bash
# 重新生成手册截图（docs/manual/img/）。
#
# 流程：生成演示库 → 起一个隔离实例（:18090）→ 跑 recompute-all →
#       用 Playwright 抓全部镜头 → 关实例。
#
# 截图对着**演示库**（结构真实、数值全假），所以不会把任何人的训练史写进仓库。
# 演示库默认跨 8 年：多年数据才能触发年份筛选、跨年 PB、按年汇总这些界面分支
# —— 单年库里 all≈year，好几个 bug 就是这么藏住的。
set -euo pipefail

repo=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
cd "$repo"

PORT=${PORT:-18090}
DEMO_DIR=${DEMO_DIR:-/tmp/openrunner-demo}
YEARS=${YEARS:-8}
# 「今天」必须钉死：不传的话生成器取真实当天，演示库会随日期漂移，
# 同一 --seed 也复现不出同一批截图。刷手册时把这一天往前推即可。
TODAY=${TODAY:-2026-12-05}
ACTIVITY=${ACTIVITY:-}
BASE_URL="http://127.0.0.1:${PORT}"

command -v sqlite3 >/dev/null || { echo "需要 sqlite3（挑详情页样本用）"; exit 1; }
[ -x dist/openrunner ] || { echo "先 make build"; exit 1; }

RACES_SRC="$repo/data/openrunner.db"
GEN_LOG=/tmp/manual-shots-gen.log

# 赛历源库必须在：手册第 06 章整章依赖它。缺了不能静默降级成「赛历空着继续拍图」。
[ -f "$RACES_SRC" ] || { echo "赛历源库不存在: $RACES_SRC（manual-shots 需要真实库的公开赛历三表）"; exit 1; }

echo "→ 生成演示库（${YEARS} 年，今天固定 ${TODAY}）"
rm -rf "$DEMO_DIR"
# stderr 绝不能丢：生成器的告警/致命错误全走 stderr（gorm 查询日志也在里），
# 之前 2>/dev/null 把它们吞了，赛历复制失败只剩「没拿到 token」一条线索。
(cd server && go run ./cmd/openrunner-demo --data "$DEMO_DIR" --years "$YEARS" --today "$TODAY" \
  --copy-races "$RACES_SRC") > /tmp/manual-shots-token.txt 2> "$GEN_LOG"
TOKEN=$(sed -n 's/^TOKEN=//p' /tmp/manual-shots-token.txt | tail -1)
if [ -z "$TOKEN" ]; then
  echo "没拿到 token，生成器输出如下："
  cat /tmp/manual-shots-token.txt
  echo "--- 生成器 stderr ---"
  cat "$GEN_LOG"
  exit 1
fi
sed -n '1,2p' /tmp/manual-shots-token.txt

# 最小完整性断言：活动/赛历任一为 0 都说明生成静默失败了，别带着空库继续拍图。
ACT_COUNT=$(sqlite3 "$DEMO_DIR/openrunner.db" "select count(*) from activities;")
RACE_COUNT=$(sqlite3 "$DEMO_DIR/openrunner.db" "select count(*) from race_events;")
if [ "$ACT_COUNT" -eq 0 ] || [ "$RACE_COUNT" -eq 0 ]; then
  echo "演示库不完整：活动 $ACT_COUNT 条、赛历 $RACE_COUNT 条（两者都必须 >0）"
  echo "--- 生成器 stderr ---"
  cat "$GEN_LOG"
  exit 1
fi
echo "→ 演示库就绪：活动 $ACT_COUNT 条、赛历 $RACE_COUNT 条"

echo "→ 起隔离实例 :$PORT"
pkill -f "addr :$PORT" 2>/dev/null || true
sleep 1
TZ=Asia/Shanghai OPENRUNNER_RACES_ENABLED=false \
  ./dist/openrunner --addr ":$PORT" --data "$DEMO_DIR" > /tmp/manual-shots-server.log 2>&1 &
SRV=$!
trap 'kill $SRV 2>/dev/null || true' EXIT

for _ in $(seq 1 40); do
  curl -sf "$BASE_URL/health" >/dev/null && break
  sleep 0.5
done

echo "→ 重算历史指标（走线上同一条 recompute-all）"
curl -s -X POST -H "Authorization: Bearer $TOKEN" \
  "$BASE_URL/api/athletes/1/recompute-all" | head -c 120
echo

# 详情页样本：间歇课（有设备圈）+ 起伏路线（有爬升，喂 GAP）+ ≥60 分钟（喂单课分析）
if [ -z "$ACTIVITY" ]; then
# 阈值 3600s=60min 与注释一致。原先写 3900s=65min 比注释严：海拔改成地形驱动后
  # 全马爬升从 ~655m 降到 ~66m，能喂 GAP 的只剩丘陵间歇课，而它们落在 62–64min，
  # 会被 65min 这条卡光、样本查询直接空。60min 才是单课分析的真实下限。
  ACTIVITY=$(sqlite3 "$DEMO_DIR/openrunner.db" "select a.id from activities a
    where a.sport='run' and a.duration_secs>=3600 and a.elevation_gain_m>90
      and (select count(*) from activity_laps l where l.activity_id=a.id)>=5
    order by a.start_time desc limit 1;")
fi
[ -n "$ACTIVITY" ] || { echo "没找到合适的详情页样本活动"; exit 1; }
echo "→ 详情页样本 activity=$ACTIVITY"

echo "→ 抓图"
cd web
MANUAL_SHOTS=1 DEMO_URL="$BASE_URL" DEMO_TOKEN="$TOKEN" DEMO_ACTIVITY="$ACTIVITY" \
  npx playwright test manual-shots --reporter=line 2>&1 | grep -E "^OK|^MISS|passed|failed" | head -60

echo "→ 完成：$(ls ../docs/manual/img/*.png | wc -l | tr -d ' ') 张图"
