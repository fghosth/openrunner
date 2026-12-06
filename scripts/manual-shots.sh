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

echo "→ 生成演示库（${YEARS} 年，今天固定 ${TODAY}）"
rm -rf "$DEMO_DIR"
(cd server && go run ./cmd/openrunner-demo --data "$DEMO_DIR" --years "$YEARS" --today "$TODAY" \
  --copy-races "$repo/data/openrunner.db" 2>/dev/null) > /tmp/manual-shots-token.txt
TOKEN=$(sed -n 's/^TOKEN=//p' /tmp/manual-shots-token.txt | tail -1)
[ -n "$TOKEN" ] || { echo "没拿到 token"; cat /tmp/manual-shots-token.txt; exit 1; }
sed -n '1,2p' /tmp/manual-shots-token.txt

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
  ACTIVITY=$(sqlite3 "$DEMO_DIR/openrunner.db" "select a.id from activities a
    where a.sport='run' and a.duration_secs>=3900 and a.elevation_gain_m>90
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
