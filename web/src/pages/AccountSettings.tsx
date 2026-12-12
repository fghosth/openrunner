import { useState } from 'react'
import { auth, setToken } from '../api'
import { useLocale } from '../i18n'

/**
 * 账号安全卡：修改管理员登录密码。
 *
 * 为什么必须换 token：服务端改密后会吊销此前签发的**所有** token（含当前这枚），
 * 所以拿到响应里的新 token 必须立刻覆盖 localStorage —— 否则下一次请求就 401，
 * 用户会被自己的成功操作踢回登录页。
 *
 * 单独成文件而不是塞进 Settings.tsx：那张页面已经 500+ 行，且本卡自带完整状态。
 */
export default function AccountSettings({ onError }: { onError: (msg: string | null) => void }) {
  const { t } = useLocale()
  const [oldPw, setOldPw] = useState('')
  const [newPw, setNewPw] = useState('')
  const [confirmPw, setConfirmPw] = useState('')
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null)

  const canSubmit = oldPw !== '' && newPw !== '' && confirmPw !== '' && !busy

  async function submit() {
    if (!canSubmit) return
    onError(null)
    if (newPw !== confirmPw) {
      setMsg({ ok: false, text: t('settingsPwMismatch') })
      return
    }
    setBusy(true)
    setMsg(null)
    try {
      const res = await auth.changePassword(oldPw, newPw)
      // 先换凭证再提示：顺序反了的话，中间的报错展示可能触发一次 401。
      setToken(res.token)
      setOldPw('')
      setNewPw('')
      setConfirmPw('')
      setMsg({ ok: true, text: t('settingsPwDone') })
    } catch (err) {
      setMsg({ ok: false, text: err instanceof Error ? err.message : t('settingsPwFailed') })
    } finally {
      setBusy(false)
    }
  }

  const inputCls =
    'w-full rounded border border-border bg-muted px-2 py-1.5 text-sm focus-visible:outline-2 focus-visible:outline-ring'

  return (
    <section aria-label={t('settingsAccountTitle')} className="rounded-lg border border-border bg-card p-4">
      <h3 className="mb-1 text-sm font-medium">{t('settingsAccountTitle')}</h3>
      <p className="mb-3 text-xs text-muted-foreground">{t('settingsAccountDesc')}</p>
      <form
        className="space-y-2"
        onSubmit={(e) => {
          e.preventDefault()
          void submit()
        }}
      >
        <input
          type="password"
          autoComplete="current-password"
          value={oldPw}
          onChange={(e) => setOldPw(e.target.value)}
          placeholder={t('settingsPwOldPh')}
          className={inputCls}
        />
        <input
          type="password"
          autoComplete="new-password"
          value={newPw}
          onChange={(e) => setNewPw(e.target.value)}
          placeholder={t('settingsPwNewPh')}
          className={inputCls}
        />
        <input
          type="password"
          autoComplete="new-password"
          value={confirmPw}
          onChange={(e) => setConfirmPw(e.target.value)}
          placeholder={t('settingsPwConfirmPh')}
          className={inputCls}
        />
        <div className="flex items-center gap-2">
          <button
            type="submit"
            disabled={!canSubmit}
            className="cursor-pointer rounded bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-50"
          >
            {busy ? t('settingsPwSaving') : t('settingsPwBtn')}
          </button>
          {msg && (
            <span
              role="status"
              className={`text-xs ${msg.ok ? 'text-secondary' : 'text-destructive'}`}
            >
              {msg.text}
            </span>
          )}
        </div>
      </form>
    </section>
  )
}
