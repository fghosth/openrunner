import { defineConfig } from 'vitest/config'

// 单元测试只跑 src/ 下的 *.test.ts（纯函数，无需 DOM/React 渲染）。
// 特意不继承 vite.config.ts 的 react/tailwindcss 插件：那些是构建期需要的，
// 对纯函数测试是负担。e2e/ 下的 playwright *.spec.ts 由 playwright 自己跑，
// 这里用 include 白名单把它们排除在外。
export default defineConfig({
  test: {
    environment: 'node',
    include: ['src/**/*.test.ts'],
  },
})
