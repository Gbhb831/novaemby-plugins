'use strict'

const $ = (id) => document.getElementById(id)
let tz = 'Asia/Shanghai'
let timer = null
let busy = false

function csrf() {
  const m = document.cookie.match(/(?:^|; )nova_csrf=([^;]*)/)
  return m ? decodeURIComponent(m[1]) : ''
}

function esc(s) {
  return String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]))
}

function fmtTime(unix) {
  if (!unix) return '—'
  try {
    return new Date(unix * 1000).toLocaleString('zh-CN', { timeZone: tz, month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
  } catch { return new Date(unix * 1000).toLocaleString('zh-CN') }
}

function showErr(msg) { const e = $('err'); e.textContent = msg; e.hidden = !msg }
function showOk(msg) { const e = $('ok'); e.textContent = msg; e.hidden = !msg; if (msg) setTimeout(() => { e.hidden = true }, 8000) }

async function api(path, body) {
  const opt = body === undefined ? {} : { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Nova-CSRF': csrf() }, body: JSON.stringify(body) }
  const res = await fetch(path, opt)
  const d = await res.json().catch(() => ({}))
  if (!res.ok || d.error) throw new Error(d.error || ('请求返回 ' + res.status))
  return d
}

function stat(k, v, n) {
  return `<div class="stat"><div class="k">${esc(k)}</div><div class="v">${esc(v)}</div>${n ? `<div class="n">${esc(n)}</div>` : ''}</div>`
}

function render(d) {
  const s = d.state || {}
  tz = d.timeZone || tz
  busy = !!d.syncing
  const cfg = d.configured || {}
  const missing = []
  if (!cfg.cookie) missing.push('豆瓣 Cookie')
  if (!cfg.apiKey) missing.push('管理员 API 密钥')
  if (!cfg.hostUrl) missing.push('宿主地址')
  let sub = `账号 ${d.embyUser || '—'} · 回写${d.reverseSync ? '开' : '关'} · 取消联动${d.unlinkWish ? '开' : '关'}`
  if (s.uid) sub += ` · 豆瓣 UID ${s.uid}`
  sub += ` · 上次同步 ${fmtTime(s.lastSyncAt)} · 全量 ${fmtTime(s.lastFullAt)}`
  if (busy) sub += ' · 同步中…'
  else if (!s.forwardComplete) sub += ' · 首次全量进行中（列表大时分多次跑完）'
  $('sub').textContent = sub

  let err = ''
  if (missing.length) err = '插件设置里还缺：' + missing.join('、') + '。填好后点「测试 Cookie」验证。'
  else if (s.bannedUntil && s.bannedUntil * 1000 > Date.now()) err = '豆瓣风控冷却中，' + fmtTime(s.bannedUntil) + ' 后自动恢复。'
  else if (s.lastError) err = s.lastError
  showErr(err)

  $('stats').innerHTML =
    stat('豆瓣想看', s.wish ?? 0, '→ 收藏') +
    stat('豆瓣已看', s.done ?? 0, '→ 标记已看') +
    stat('未匹配', s.unmatched ?? 0, '可人工指定') +
    stat('已回写豆瓣', s.reversePushed ?? 0, s.reverseBaselined ? '基线已建立' : '首次同步建立基线') +
    stat('取消收藏 / 取消想看', `${s.unfavOps ?? 0} / ${s.unwishOps ?? 0}`, d.unlinkWish ? (s.favBaseline ? '联动基线已建立' : '首次开启建基线') : '联动未开启') +
    stat('写收藏 / 标已看', `${s.favOps ?? 0} / ${s.playedOps ?? 0}`, '累计执行')

  for (const b of ['sync', 'full', 'test']) $(b).disabled = busy
  $('sync').textContent = busy ? '同步中…' : '立即同步'

  const un = d.unmatchedList || []
  $('unCount').textContent = un.length ? `(${un.length})` : ''
  $('unmatched').innerHTML = un.length ? un.map((u) => `
    <div class="urow" data-id="${esc(u.doubanId)}">
      <span class="utitle"><a href="https://movie.douban.com/subject/${esc(u.doubanId)}/" target="_blank" rel="noopener">${esc(u.title)}</a> <span class="count">${esc(u.year)}</span></span>
      <span class="chip ${u.status === 'done' ? 'done' : ''}">${u.status === 'done' ? '已看' : '想看'}</span>
      <input type="text" placeholder="条目 ID 或 tt…" aria-label="匹配 ${esc(u.title)}">
      <button class="btn small act-match">匹配</button>
      <button class="btn small act-ignore">忽略</button>
    </div>`).join('') : '<div class="empty">没有未匹配的条目 🎉</div>'

  const ig = d.ignoredList || []
  $('igWrap').hidden = !ig.length
  $('igCount').textContent = ig.length ? `(${ig.length})` : ''
  $('ignored').innerHTML = ig.map((u) => `
    <div class="urow" data-id="${esc(u.doubanId)}">
      <span class="utitle">${esc(u.title)} <span class="count">${esc(u.year)}</span></span>
      <button class="btn small act-restore">恢复</button>
    </div>`).join('')

  const logs = (d.log || []).slice().reverse()
  $('log').innerHTML = logs.length ? logs.map((l) => `
    <div class="logrow ${esc(l.level)}"><span class="t">${fmtTime(l.at)}</span><span class="m">${esc(l.msg)}</span></div>`).join('') : '<div class="empty">还没有同步记录</div>'

  clearTimeout(timer)
  timer = setTimeout(load, busy ? 3000 : 30000)
}

async function load() {
  try { render(await api('/doubansync/api/status')) }
  catch (e) { showErr('读取状态失败：' + e.message); clearTimeout(timer); timer = setTimeout(load, 10000) }
}

async function startSync(mode) {
  try {
    await api('/doubansync/api/sync', { mode })
    showOk(mode === 'full' ? '全量对账已开始，列表大时可能要几分钟' : '增量同步已开始')
    load()
  } catch (e) { showErr(e.message) }
}

$('sync').addEventListener('click', () => startSync('incremental'))
$('full').addEventListener('click', () => startSync('full'))
$('test').addEventListener('click', async () => {
  $('test').disabled = true
  try {
    const d = await api('/doubansync/api/test-cookie', {})
    showOk(`Cookie 有效：豆瓣 UID ${d.uid}，想看 ${d.wishTotal} 条 / 已看 ${d.doneTotal} 条`)
    load()
  } catch (e) { showErr(e.message) }
  finally { $('test').disabled = busy }
})

document.addEventListener('click', async (ev) => {
  const btn = ev.target.closest('button')
  if (!btn) return
  const row = btn.closest('.urow')
  if (!row) return
  const id = row.dataset.id
  try {
    if (btn.classList.contains('act-match')) {
      const q = row.querySelector('input').value.trim()
      if (!q) { showErr('先填 Emby 条目 ID 或 IMDb 号（tt…）'); return }
      btn.disabled = true
      const d = await api('/doubansync/api/match', { doubanId: id, query: q })
      showOk(`已匹配到《${d.item}》并同步状态`)
    } else if (btn.classList.contains('act-ignore')) {
      await api('/doubansync/api/ignore', { doubanId: id })
    } else if (btn.classList.contains('act-restore')) {
      await api('/doubansync/api/restore', { doubanId: id })
    } else { return }
    load()
  } catch (e) { showErr(e.message); btn.disabled = false }
})

load()
