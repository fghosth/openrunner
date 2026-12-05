/**
 * 手册截图（docs/manual/img/）—— 默认**不参与 CI**，只在 MANUAL_SHOTS=1 时跑。
 *
 * 为什么要有这个文件：手册的说服力来自"截图是真的"。手工截图会随时间漂移、
 * 无法复现，改一版界面就得重新点几十次。这里把每个镜头固化下来：
 * 对着**演示库**（server/cmd/openrunner-demo，结构真实、数值全假）跑一遍，
 * 37 张图全部重生成。
 *
 * 用法（另开终端先起演示实例）：
 *   make demo-db && make demo-run          # :18090 + /tmp/openrunner-demo
 *   cd web && MANUAL_SHOTS=1 npx playwright test manual-shots
 * 或一步： make manual-shots
 *
 * 注意：截图对着演示库，数值与真实用户不同是**预期**；手册正文里的数字
 * 必须和这里产出的图一致，改图后要回去核正文。
 */
import { expect, test } from '@playwright/test'
import fs from 'node:fs'
import path from 'node:path'

const ON = process.env.MANUAL_SHOTS === '1'
const BASE = process.env.DEMO_URL ?? 'http://127.0.0.1:18090'
const TOKEN = process.env.DEMO_TOKEN ?? ''
// 详情页样本：间歇课（有设备圈）+ 起伏路线（有爬升，喂 GAP）+ ≥60 分钟（喂单课分析）
const ACTIVITY = process.env.DEMO_ACTIVITY ?? '1686'
const IMG = path.join(import.meta.dirname, '..', '..', 'docs', 'manual', 'img')
const TXT = process.env.SHOT_TEXT_DIR ?? '/tmp/manual-shots'

test.describe.configure({ mode: 'serial' })
test.skip(!ON, 'MANUAL_SHOTS=1 才跑手册截图')

async function open(page: import('@playwright/test').Page, route: string, wait = 2600) {
  await page.addInitScript((t) => localStorage.setItem('openrunner.token', t), TOKEN)
  await page.goto(BASE + route, { waitUntil: 'domcontentloaded' })
  await page.waitForTimeout(wait)
}

/** 截某个标题所在的卡片：往上走 up 层，避免整页长图没法看 */
async function shotByHeading(
  page: import('@playwright/test').Page,
  heading: string,
  file: string,
  up = 2,
) {
  const h = page.locator(`h2:has-text("${heading}")`).first()
  if (!(await h.count())) {
    console.log(`MISS h2 ${heading}`)
    return
  }
  let el = h
  for (let i = 0; i < up; i++) el = el.locator('..')
  await el.scrollIntoViewIfNeeded()
  await page.waitForTimeout(500)
  await el.screenshot({ path: path.join(IMG, file) })
  console.log(`OK ${file}`)
}

/** 截某个文本锚点下方一块（没有卡片容器可定位时用） */
async function shotBelow(
  page: import('@playwright/test').Page,
  text: string,
  file: string,
  height: number,
  dy = 30,
) {
  const el = page.locator(`text=${text}`).first()
  if (!(await el.count())) {
    console.log(`MISS text ${text}`)
    return
  }
  await el.scrollIntoViewIfNeeded()
  await page.waitForTimeout(500)
  const b = await el.boundingBox()
  if (!b) return
  await page.screenshot({
    path: path.join(IMG, file),
    clip: { x: 240, y: Math.max(0, b.y - dy), width: 1200, height },
  })
  console.log(`OK ${file}`)
}

async function dumpText(page: import('@playwright/test').Page, name: string, sel = 'main') {
  fs.mkdirSync(TXT, { recursive: true })
  const root = page.locator(sel).first()
  if (await root.count()) fs.writeFileSync(path.join(TXT, `${name}.txt`), await root.innerText())
}

test.use({ viewport: { width: 1440, height: 900 } })

test('01 首页：目标卡 / 热力图 / 足迹 / PB / 月历 / 列表', async ({ page }) => {
  await open(page, '/', 3200)
  await dumpText(page, '01-home')
  await page.screenshot({ path: path.join(IMG, '01-home.png'), fullPage: true })
  await page.screenshot({ path: path.join(IMG, '01a-goals.png'), clip: { x: 200, y: 40, width: 1240, height: 420 } })
  console.log('OK 01-home / 01a-goals')
  await shotByHeading(page, '训练日历', '01b-calendar.png')
  await shotByHeading(page, '足迹地图', '01c-footprint.png')
  await shotByHeading(page, '个人最佳', '01d-pb-card.png')
  await shotByHeading(page, '月历', '01e-month.png')

  const tbl = page.locator('table').last()
  await tbl.scrollIntoViewIfNeeded()
  await page.waitForTimeout(500)
  const b = await tbl.boundingBox()
  if (b) {
    await page.screenshot({
      path: path.join(IMG, '01f-list.png'),
      clip: { x: 200, y: Math.max(0, b.y - 70), width: 1240, height: 460 },
    })
    console.log('OK 01f-list')
  }
  await shotBelow(page, '下周计划校验', '01g-plan.png', 380)
})

test('04 趋势：PMC / 预测 / 全马多模型 / 赛季', async ({ page }) => {
  await open(page, '/trends', 3000)
  await dumpText(page, '02-trends')
  await page.screenshot({ path: path.join(IMG, '04a-pmc.png'), clip: { x: 240, y: 40, width: 1200, height: 620 } })
  console.log('OK 04a-pmc')
  await shotBelow(page, '如果今天比赛', '04b-forecast.png', 460)
  const mp = page.locator('text=/全马预测/').first()
  if (await mp.count()) {
    await mp.scrollIntoViewIfNeeded()
    await mp.click()
    await page.waitForTimeout(900)
    const b = await mp.boundingBox()
    if (b) {
      await page.screenshot({
        path: path.join(IMG, '04c-marathon.png'),
        clip: { x: 240, y: Math.max(0, b.y - 40), width: 1200, height: 520 },
      })
      console.log('OK 04c-marathon')
    }
  }
  await shotBelow(page, '赛季（给 PMC 设定起点）', '04d-season.png', 300)
})

test('05 轨迹墙 + 全屏', async ({ page }) => {
  await open(page, '/map', 3200)
  await dumpText(page, '03-map')
  await page.screenshot({ path: path.join(IMG, '03-map.png'), fullPage: true })
  console.log('OK 03-map')
  const btn = page.getByRole('button', { name: /全屏/ }).first()
  if (await btn.count()) {
    await btn.click()
    await page.waitForTimeout(2600)
  }
  await page.screenshot({ path: path.join(IMG, '15-tracks-fullscreen.png') })
  console.log('OK 15-tracks-fullscreen')
})

test('06 赛事日历：即将开赛 / 筛选 / 跑马地图 / 月份', async ({ page }) => {
  await open(page, '/races', 3000)
  await dumpText(page, '04-races', 'section')
  await page.screenshot({ path: path.join(IMG, '06a-soon.png'), clip: { x: 240, y: 40, width: 1200, height: 560 } })
  console.log('OK 06a-soon')
  await shotBelow(page, '筛选赛事', '06b-filter.png', 420)
  await page.getByText('跑马地图', { exact: true }).first().click()
  await page.waitForTimeout(1800)
  await shotBelow(page, '跑马地图', '06c-racemap.png', 620)
  await page.getByText('月份', { exact: true }).first().click()
  await page.waitForTimeout(1600)
  await shotBelow(page, '月份', '06d-month.png', 560)
})

test('07 汇总 / 08 个人最佳', async ({ page }) => {
  await open(page, '/stats', 2600)
  await dumpText(page, '05-stats')
  await page.screenshot({ path: path.join(IMG, '05-stats.png'), fullPage: true })
  console.log('OK 05-stats')
  // 多年数据专属：按「年」粒度能看到全部年份
  await page.getByRole('button', { name: '年', exact: true }).first().click()
  await page.waitForTimeout(1600)
  await page.screenshot({ path: path.join(IMG, '05a-stats-by-year.png'), clip: { x: 240, y: 40, width: 1200, height: 860 } })
  console.log('OK 05a-stats-by-year')

  await open(page, '/best-efforts', 2600)
  await dumpText(page, '06-best-efforts')
  await page.screenshot({ path: path.join(IMG, '06-best-efforts.png'), fullPage: true })
  console.log('OK 06-best-efforts')
})

test('09 活动详情', async ({ page }) => {
  await open(page, `/activities/${ACTIVITY}`, 3000)
  await dumpText(page, '09-activity')
  await page.screenshot({ path: path.join(IMG, '09-activity.png'), fullPage: true })
  await page.screenshot({ path: path.join(IMG, '09a-head.png'), clip: { x: 240, y: 40, width: 1200, height: 620 } })
  console.log('OK 09-activity / 09a-head')
  await shotBelow(page, '心率区间分布', '09b-zones.png', 420)
  await shotBelow(page, '单课分析', '09g-single.png', 340)
  await shotBelow(page, "D'balance", '09c-dbala.png', 400)
  await shotBelow(page, '坡度修正配速', '09d-gap.png', 380)
  await shotBelow(page, '分段', '09e-splits.png', 460)
  await shotBelow(page, '同路线对比', '09f-match.png', 300)
})

test('10 设置', async ({ page }) => {
  await open(page, '/settings', 2800)
  await dumpText(page, '08-settings')
  await page.screenshot({ path: path.join(IMG, '08-settings.png'), fullPage: true })
  await page.screenshot({ path: path.join(IMG, '08d-profile.png'), clip: { x: 240, y: 40, width: 1200, height: 560 } })
  console.log('OK 08-settings / 08d-profile')
  await shotBelow(page, '心率区间', '08a-hrzone.png', 420)
  await shotBelow(page, '云平台同步', '08b-platform.png', 620)
  await shotBelow(page, '训练配速表', '08c-pace-table.png', 460)
})

test('11 AI 分析（生成提示词后）', async ({ page }) => {
  await open(page, '/ai-analysis', 2200)
  await page.getByRole('button', { name: '生成提示词' }).click()
  await page.waitForTimeout(2600)
  await dumpText(page, '11-ai')
  await page.screenshot({ path: path.join(IMG, '11a-ai.png'), fullPage: true })
  console.log('OK 11a-ai')
})

test('12 术语悬浮说明', async ({ page }) => {
  await open(page, '/trends', 2600)
  const term = page.locator('span.cursor-help').first()
  await expect(term).toBeVisible({ timeout: 6000 })
  await term.hover()
  await page.waitForTimeout(700)
  await expect(page.locator('div.fixed.z-\\[100\\]').first()).toBeVisible({ timeout: 4000 })
  await page.screenshot({ path: path.join(IMG, '12-glossary.png') })
  console.log('OK 12-glossary')
})

test('10 登录页（未认证）与手机端', async ({ page }) => {
  await page.goto(BASE + '/', { waitUntil: 'domcontentloaded' })
  await page.waitForTimeout(2000)
  fs.mkdirSync(TXT, { recursive: true })
  fs.writeFileSync(path.join(TXT, '10-login.txt'), await page.locator('body').innerText())
  await page.screenshot({ path: path.join(IMG, '10-login.png') })
  console.log('OK 10-login')

  await page.setViewportSize({ width: 390, height: 844 })
  await open(page, '/', 2800)
  await page.screenshot({ path: path.join(IMG, '11-mobile-home.png'), fullPage: true })
  console.log('OK 11-mobile-home')
})
