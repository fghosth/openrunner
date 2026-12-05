#!/bin/sh
# 前端源码比构建产物新吗？—— 拦住「改了 web/src 但只跑 make build」。
#
# make build 不依赖 ui-dist，所以整条 embed 链（web/dist → server/web/dist → 二进制）
# 可以**一致地旧**：check-bundle.sh 原有几道查的都是链内部是否一致，全绿也证明不了
# 产物是新的。真实踩过：加了个界面元素、make build、启动、东西不在，页面还看着
# 完全正常 —— 排查方向被彻底带偏。
#
# 单独成脚本（而不是塞进 check-bundle.sh）是为了让 make build 能在**编译之前**
# 就失败：embed 发生在编译期，先编译再报错会留下一个「构建失败但二进制是旧前端」
# 的现场，下一步顺手 ./dist/openrunner 就跑起旧前端了。
#
# Docker 的 server-build 阶段没有 web/src，自动跳过。
set -eu

repo=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
[ -d "$repo/web/src" ] || exit 0

# --stamp：构建完之后记下源码指纹（ui-dist 调用），不做检查。
if [ "${1:-}" = "--stamp" ]; then
  stamp="$repo/server/web/dist/.src-fingerprint"
  [ -d "$(dirname "$stamp")" ] || exit 0
  fp=$( ( cd "$repo" && for s in web/src web/index.html web/vite.config.ts web/package-lock.json web/public; do
          [ -e "$s" ] && find "$s" -type f -print0
        done | LC_ALL=C sort -z | xargs -0 shasum 2>/dev/null | shasum | cut -c1-16 ) || true )
  [ -n "$fp" ] && printf '%s\n' "$fp" >"$stamp"
  exit 0
fi

ui_built="$repo/web/dist/index.html"
[ -f "$ui_built" ] || {
  echo "✗ web/src 存在但 web/dist 从未构建 → 先执行 make ui-dist（或 make dev）" >&2
  exit 1
}

# 影响产物的输入：源码目录、入口 html、vite 配置、依赖清单、静态目录
src_paths() {
  for s in web/src web/index.html web/vite.config.ts web/package-lock.json web/public; do
    [ -e "$repo/$s" ] && printf '%s\n' "$s"
  done
}

# 内容指纹 —— 首选判据。
#
# 为什么不用 mtime：git checkout / merge 会重写文件时间戳，切一次分支 mtime
# 就全部变"新"，守卫会在内容毫无变化的情况下报错。那种误报一天来几次，
# 人们就会开始无脑 make ui-dist 或者干脆绕过守卫，比没有守卫更糟。
# 指纹对内容敏感、对 git 操作免疫。
fingerprint() {
  # 排序保证与遍历顺序无关；文件缺失时 shasum 会报错 → 上层按"算不出"处理
  ( cd "$repo" && src_paths | while read -r s; do find "$s" -type f -print0; done \
      | LC_ALL=C sort -z | xargs -0 shasum 2>/dev/null | shasum | cut -c1-16 )
}

stamp_file="$repo/server/web/dist/.src-fingerprint"
want=$(fingerprint || true)
if [ -n "$want" ] && [ -f "$stamp_file" ]; then
  have=$(tr -d '[:space:]' <"$stamp_file")
  if [ "$have" = "$want" ]; then
    exit 0
  fi
  echo "✗ 前端源码与 web/dist 不是同一次构建（指纹不一致）—— 只跑 make build 会把旧前端 embed 进二进制" >&2
  echo "  先执行： make ui-dist   （或一步到位 make dev）" >&2
  exit 1
fi

# 退回 mtime 判据：老构建没留指纹文件，或指纹算不出（shasum 缺失）。
# 宁可误报也不漏报，误报的代价只是一次多余的 make ui-dist。
for s in $(src_paths); do
  if [ -n "$(find "$repo/$s" -newer "$ui_built" -print -quit 2>/dev/null)" ]; then
    echo "✗ 前端源码（${s}）比 web/dist 新 —— 只跑 make build 会把旧前端 embed 进二进制" >&2
    echo "  先执行： make ui-dist   （或一步到位 make dev）" >&2
    exit 1
  fi
done
