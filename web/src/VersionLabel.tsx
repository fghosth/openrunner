import { useEffect, useState } from 'react'
import { health } from './api'
import { useLocale } from './i18n'

/**
 * 当前服务版本号（来自 /health，构建时由 -ldflags -X main.version 注入）。
 *
 * 为什么显示**服务端**版本而不是前端自己的：自托管场景里报障问的是
 * 「你跑的是哪个版本的服务」，而前端产物和二进制是同一个镜像里出来的，
 * 服务端版本就是整份部署的版本。拿不到时整块不渲染（宁缺毋假，
 * 不显示 "unknown" 之类的占位让人以为版本信息丢了）。
 */
export default function VersionLabel({ className = '' }: { className?: string }) {
  const { t } = useLocale()
  const [version, setVersion] = useState('')

  useEffect(() => {
    let alive = true
    health()
      .then((h) => {
        if (alive && h.version) setVersion(h.version)
      })
      .catch(() => {
        /* 拿不到就不显示：这只是一行展示信息，不该报错打扰用户 */
      })
    return () => {
      alive = false
    }
  }, [])

  if (!version) return null
  return (
    <span className={`font-mono text-[11px] text-muted-foreground ${className}`} title={t('versionTitle')}>
      {version}
    </span>
  )
}
