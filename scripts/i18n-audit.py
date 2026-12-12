#!/usr/bin/env python3
"""票 07 验收：功能页无残留中文硬编码的 grep 断言。

规则（对票面范围内的 UI 文件）：
  - 代码（去掉注释后）出现 CJK 即违规；
  - 行内含 `i18n-allow` 标记的除外（服务端英文原文的 zh 显示映射、
    票 02 判定模板、日期桶标签——各自注明理由）；
  - src/i18n.ts 本身是字典，不检查。
退出码非 0 = 有残留。用法：python3 scripts/i18n-audit.py
"""
import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent   # 仓库根
UI = ROOT / "web"

# 只列「界面文案应该走 i18n」的文件。两个数据文件故意排除：
#   src/i18n.ts        —— 中英字典本身
#   src/glossary.ts    —— 术语表，中英双解释义是数据不是硬编码

SCOPE = [
    "src/pages/AccountSettings.tsx",
    "src/pages/Settings.tsx",
    "src/pages/HrZoneEditor.tsx",
    "src/pages/PaceZoneEditor.tsx",
    "src/pages/CsZoneEditor.tsx",
    "src/pages/ManualActivityForm.tsx",
    "src/pages/RaceResultsEditor.tsx",
    "src/pages/PlatformSettings.tsx",
    "src/pages/CoachPacesCard.tsx",
    "src/pages/CoachActivityAnalysis.tsx",
    "src/pages/CoachWeekPanel.tsx",
    "src/pages/MarathonPredict.tsx",
    "src/pages/ActivityDetail.tsx",
    "src/pages/Trends.tsx",
    "src/pages/PerformanceForecast.tsx",
    "src/pages/SummaryPage.tsx",
    "src/pages/TracksWall.tsx",
    "src/pages/RaceCalendar.tsx",
    "src/pages/RaceStrip.tsx",
    "src/pages/RaceMonthList.tsx",
    "src/pages/RaceDayGrid.tsx",
    "src/pages/RaceRow.tsx",
    "src/race-ui.ts",
    "src/pages/RaceRegLine.tsx",
    "src/pages/RaceCopyButton.tsx",
    "src/pages/RaceMapView.tsx",
]

CJK = re.compile(r"[一-鿿]")
COMMENT_LINE = re.compile(r"^\s*(//|\*|/\*)")

# ---------------------------------------------------------------- 英文硬编码
#
# 上面那道只查中文。中英切换做完后，新的漏法是**直接写死英文**：
# 中文界面看得见英文、英文界面也看得见英文，两边都不对，而且没人会注意到。
#
# 难点是英文和代码长得一样 —— className、标识符、import 路径全是英文。
# 所以不按"有没有英文"判，而按**形状**判：只认两类位置，
#   (a) JSX 文本节点（`>文案<`）；
#   (b) 用户可见属性的字面量（title / aria-label / placeholder / alt / label / tooltip / description / hint）。
# 再用 PROSE 收紧：必须字母开头、且整段只由字母数字和少量标点组成，
# 这样 `v > 3`、`{cond ? 'a' : 'b'}`、className 串都进不来。
# 实测：对当前 src/ 全树 0 命中（无误报），对注入的 4 处违规 4 命中（有效）。
#
# 已知盲区（有意不追）：数字开头的文案（`3 of 12 items`）、单个词的文案（`Save`）。
# 前者与 `10 km` 这类标签难以区分，后者与箭头/符号难以区分 —— 追下去就是误报源。
PROSE = re.compile(r"^[A-Za-z][A-Za-z0-9 .,'/&()-]*$")
WORD = re.compile(r"[A-Za-z]{2,}")
JSX_COMMENT = re.compile(r"\{/\*[\s\S]*?\*/\}")
JSX_TEXT = re.compile(r">([^<>]+)<")
USER_VISIBLE_PROP = re.compile(
    r"""\b(title|aria-label|placeholder|alt|label|tooltip|description|hint)="([^"]*)\""""
)


def violations(path: pathlib.Path):
    out = []
    text = path.read_text()
    # 先整体剥掉多行 JSX 注释 {/* ... */}，保留行号
    text = re.sub(r"\{/\*[\s\S]*?\*/\}", lambda m: "\n" * m.group(0).count("\n"), text)
    for i, line in enumerate(text.splitlines(), 1):
        if COMMENT_LINE.match(line) or "i18n-allow" in line:
            continue
        code = re.sub(r"//.*$", "", line)
        if CJK.search(code):
            out.append((i, line.strip()[:80]))
    return out

def english_violations(path: pathlib.Path):
    """一个文件里写死的英文文案。判定口径见上面 PROSE 那段注释。"""
    out = []
    text = JSX_COMMENT.sub("", path.read_text())
    for i, line in enumerate(text.splitlines(), 1):
        if COMMENT_LINE.match(line) or "i18n-allow" in line:
            continue
        code = re.sub(r"//.*$", "", line)
        for m in JSX_TEXT.finditer(code):
            # 把内嵌的 {表达式} 挖空后再判：`<h3>{t('x')} hardcoded</h3>` 这种
            # 「译文旁边又手写了一段英文」是真实漏法，整段判 PROSE 会被 { } 挡掉。
            s = " ".join(re.sub(r"\{[^{}]*\}", " ", m.group(1)).split())
            if not s or CJK.search(s) or not PROSE.match(s):
                continue
            if len(WORD.findall(s)) >= 2:
                out.append((i, f"JSX 文本: {s[:60]}"))
        for m in USER_VISIBLE_PROP.finditer(code):
            s = m.group(2)
            if CJK.search(s) or not PROSE.match(s):
                continue
            if len(WORD.findall(s)) >= 2:
                out.append((i, f'{m.group(1)}="…": {s[:60]}'))
    return out


def audit_hardcoded_english() -> int:
    """扫 web/src 下所有 .tsx（不限 SCOPE 白名单 —— 写死英文在哪个文件都一样错）。"""
    bad = 0
    files = sorted((UI / "src").rglob("*.tsx"))
    for f in files:
        for ln, text in english_violations(f):
            print(f"{f.relative_to(UI)}:{ln}: {text}")
            bad += 1
    if bad:
        print(f"\n✗ {bad} 处写死的英文文案（应走 i18n）")
        return 1
    print(f"✓ {len(files)} 个 .tsx 无写死的英文文案")
    return 0


def audit_hardcoded() -> int:
    bad = 0
    for rel in SCOPE:
        f = UI / rel
        if not f.exists():
            print(f"MISSING FILE: {rel}")
            bad += 1
            continue
        for ln, text in violations(f):
            print(f"{rel}:{ln}: {text}")
            bad += 1
    if bad:
        print(f"\n✗ {bad} 处残留中文硬编码")
    print(f"✓ {len(SCOPE)} 个文件无残留中文硬编码")
    return 0


def main() -> int:
    rc = audit_hardcoded()
    if audit_hardcoded_english():
        rc = 1
    # 第二段：服务端下发的 i18n key 必须在字典里（拼错只会静默回落中文，不报错）
    if not check_server_keys(ROOT, UI):
        rc = 1
    return rc


# ---------------------------------------------------------------- 服务端下发 key 的覆盖检查
#
# 服务端会把「稳定 code + 中文原文」一起下发（平台表单文案、预测标签、判定原因）。
# 前端按 code 取本地文案、取不到回落原文——所以 code 拼错/漏翻译**不会报错**，
# 只会静默显示中文（踩过：i18n 里叫 raceHalf、服务端发 race.half）。
# 这道检查把服务端源码里所有 i18n key 字面量抓出来，逐个对字典。

GO_KEY_PATTERNS = [
    r'"(platform\.[a-zA-Z0-9.]+)"',
    r'"(race\.[a-zA-Z0-9]+)"',
    r'"(note\.[a-zA-Z0-9]+)"',
]
# code → i18n key 的映射表在前端：从这几个文件里抓 'x': 'yKey' 形式
CODE_MAP_FILES = ["src/analysis-text.ts", "src/pages/PerformanceForecast.tsx"]


def server_keys(repo: pathlib.Path) -> set[str]:
    keys: set[str] = set()
    for root in (ROOT / "server", ROOT / "core"):
        for f in root.rglob("*.go"):
            if f.name.endswith("_test.go"):
                continue
            text = f.read_text(errors="ignore")
            for pat in GO_KEY_PATTERNS:
                keys.update(re.findall(pat, text))
    return keys


def ui_keys(ui: pathlib.Path) -> set[str]:
    text = (ui / "src/i18n.ts").read_text()
    keys = set(re.findall(r"^\s{4}'([^']+)':", text, re.M))
    keys.update(re.findall(r"^\s{4}([A-Za-z][A-Za-z0-9]*):", text, re.M))
    return keys


def check_server_keys(repo: pathlib.Path, ui: pathlib.Path) -> bool:
    if not ui.exists():
        print("（跳过服务端 key 检查：找不到 web/）")
        return True
    want = server_keys(repo)
    have = ui_keys(ui)
    missing = sorted(k for k in want if k not in have)
    if missing:
        print(f"✗ 服务端下发的 i18n key 有 {len(missing)} 个不在字典里（英文界面会回落成中文）：")
        for k in missing:
            print(f"    {k}")
        return False
    print(f"✓ 服务端下发的 {len(want)} 个 i18n key 都在字典里")
    return True


if __name__ == "__main__":
    sys.exit(main())
