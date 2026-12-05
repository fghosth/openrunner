#!/bin/sh
# 前端源码比构建产物新吗？—— 拦住「改了 web/src 但只跑 make build」。
#
# make build 不依赖 ui-dist，所以整条 embed 链（web/dist → server/web/dist → 二进制）
# 可以**一致地旧**：check-bundle.sh 那几道查的都是链内部是否一致，全绿也证明不了
# 产物是新的。真实踩过：加了个界面元素、make build、启动、东西不在，
# 页面还看着完全正常 —— 排查方向被彻底带偏。
#
# 单独成脚本（而不是塞进 check-bundle.sh）是为了让 make build 能在**编译之前**
# 就失败：embed 发生在编译期，先编译再报错会留下一个「构建失败但二进制是旧的」
# 的现场，下一步顺手 ./dist/openrunner 就跑起旧前端了。
#
# Docker 的 server-build 阶段没有 web/src，自动跳过。
set -eu

repo=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
[ -d "$repo/web/src" ] || exit 0

ui_built="$repo/web/dist/index.html"
[ -f "$ui_built" ] || {
  echo "✗ web/src 存在但 web/dist 从未构建 → 先执行 make ui-dist（或 make dev）" >&2
  exit 1
}

# 只看会影响产物的输入：源码目录、入口 html、vite 配置、依赖清单、静态目录
for src in web/src web/index.html web/vite.config.ts web/package-lock.json web/public; do
  [ -e "$repo/$src" ] || continue
  if [ -n "$(find "$repo/$src" -newer "$ui_built" -print -quit 2>/dev/null)" ]; then
    echo "✗ 前端源码（${src}）比 web/dist 新 —— 只跑 make build 会把旧前端 embed 进二进制" >&2
    echo "  先执行： make ui-dist   （或一步到位 make dev）" >&2
    exit 1
  fi
done
