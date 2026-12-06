// 播放统计看板前端：只读查询插件自己的接口；清空统计需要带宿主的 CSRF 头。
const state = { days: 30, tab: 'daily', offset: 0, limit: 50 }

const $ = (id) => document.getElementById(id)
const errBox = $('err')

function csrf() {
  const m = document.cookie.match(/(?:^|; )nova_csrf=([^;]*)/)
  return m ? decodeURIComponent(m[1]) : ''
}

function showErr(msg) {
  errBox.textContent = msg
  errBox.hidden = !msg
}

async function api(path) {
  const res = await fetch(`/playstats/api/${path}${path.includes('?') ? '&' : '?'}days=${state.days}`)
  if (!res.ok) throw new Error(`接口 ${path} 返回 ${res.status}`)
  return res.json()
}

function dur(sec) {
  sec = Math.max(0, Math.round(sec || 0))
  const h = Math.floor(sec / 3600), m = Math.floor((sec % 3600) / 60)
  if (h > 0) return `${h} 小时 ${m} 分`
  if (m > 0) return `${m} 分 ${sec % 60} 秒`
  return `${sec} 秒`
}

function fmtTime(unix, tz) {
  if (!unix) return '—'
  return new Date(unix * 1000).toLocaleString('zh-CN', { hour12: false, timeZone: tz || undefined })
}

function esc(s) {
  return String(s ?? '').replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]))
}

function statCard(k, v, n) {
  return `<div class="stat"><div class="k">${esc(k)}</div><div class="v">${esc(v)}</div><div class="n">${esc(n || '')}</div></div>`
}

async function loadSummary() {
  const s = await api('summary')
  $('stats').innerHTML = [
    statCard('观看时长', dur(s.watchedSeconds), `${s.sessions} 次播放`),
    statCard('活跃用户', s.users, `内容 ${s.items} 部`),
    statCard('看完率', `${s.completionRate.toFixed(0)}%`, `看完 ${s.completed} 次`),
    statCard('平均每次', dur(s.avgWatchedSeconds), '实际观看时长'),
    statCard('正在播放', s.activeNow, `共 ${s.totalRecords} 条记录`),
  ].join('')
  const range = s.days > 0 ? `最近 ${s.days} 天` : '全部记录'
  $('sub').textContent = `${range} · 时区 ${s.timeZone} · 更新于 ${fmtTime(s.generatedAt, s.timeZone)}`
  $('foot').textContent = s.firstAt ? `最早记录 ${fmtTime(s.firstAt, s.timeZone)} · 最近 ${fmtTime(s.lastAt, s.timeZone)}` : '还没有播放记录'
  $('export').href = `/playstats/api/export?days=${state.days}`
}

function table(cols, rows, empty) {
  if (!rows.length) return `<div class="empty">${esc(empty || '没有数据')}</div>`
  const head = cols.map((c) => `<th class="${c.num ? 'num' : ''}">${esc(c.label)}</th>`).join('')
  const body = rows.map((r) => `<tr>${cols.map((c) => `<td class="${c.num ? 'num' : ''} ${c.cls || ''}">${c.render(r)}</td>`).join('')}</tr>`).join('')
  return `<table><thead><tr>${head}</tr></thead><tbody>${body}</tbody></table>`
}

async function renderDaily() {
  const d = await api('daily')
  const items = d.items || []
  const max = Math.max(1, ...items.map((x) => x.watchedSeconds))
  const bars = items.map((x) => {
    const h = Math.max(2, Math.round((x.watchedSeconds / max) * 150))
    return `<div class="b" style="height:${h}px"><span>${esc(x.date)} · ${dur(x.watchedSeconds)} · ${x.sessions} 次 · ${x.users} 人</span></div>`
  }).join('')
  $('panel').innerHTML = `<h2>每日观看时长</h2>
    ${items.length ? `<div class="bars">${bars}</div>
    <div class="axis"><span>${esc(items[0].date)}</span><span>${esc(items[items.length - 1].date)}</span></div>` : '<div class="empty">这段时间没有播放记录</div>'}
    <p class="note">按会话开始日期归入当天；时长是实际观看时长（不含暂停和拖动）。</p>`
}

async function renderUsers() {
  const d = await api('users')
  $('panel').innerHTML = `<h2>按用户</h2>` + table([
    { label: '用户', render: (r) => esc(r.userName || r.userId || '（未知）'), cls: 'title' },
    { label: '观看时长', num: true, render: (r) => dur(r.watchedSeconds) },
    { label: '播放次数', num: true, render: (r) => r.sessions },
    { label: '内容数', num: true, render: (r) => r.items },
    { label: '看完', num: true, render: (r) => r.completed },
    { label: '最近播放', render: (r) => fmtTime(r.lastAt) },
  ], d.items || [], '这段时间没有播放记录')
}

async function renderDevices() {
  const d = await api('devices')
  $('panel').innerHTML = `<h2>按客户端与设备</h2>` + table([
    { label: '客户端', render: (r) => esc(r.client || '—') },
    { label: '设备', render: (r) => esc(r.deviceName || '—'), cls: 'title' },
    { label: '观看时长', num: true, render: (r) => dur(r.watchedSeconds) },
    { label: '播放次数', num: true, render: (r) => r.sessions },
    { label: '用户数', num: true, render: (r) => r.users },
    { label: '最近播放', render: (r) => fmtTime(r.lastAt) },
  ], d.items || [], '这段时间没有播放记录')
}

async function renderItems() {
  const d = await api('items')
  $('panel').innerHTML = `<h2>最常观看的内容</h2>` + table([
    { label: '内容', render: (r) => esc(r.title || '（未知）'), cls: 'title' },
    { label: '类型', render: (r) => esc(r.type || '—') },
    { label: '观看时长', num: true, render: (r) => dur(r.watchedSeconds) },
    { label: '播放次数', num: true, render: (r) => r.sessions },
    { label: '用户数', num: true, render: (r) => r.users },
    { label: '看完', num: true, render: (r) => r.completed },
    { label: '最近播放', render: (r) => fmtTime(r.lastAt) },
  ], d.items || [], '这段时间没有播放记录') + `<p class="note">剧集按剧名归并；最多显示前 20 项。</p>`
}

async function renderHeatmap() {
  const h = await api('heatmap')
  const max = Math.max(1, h.max || 0)
  const head = '<tr><th></th>' + Array.from({ length: 24 }, (_, i) => `<th>${i}</th>`).join('') + '</tr>'
  const rows = (h.weekdays || []).map((wd, i) => {
    const cells = (h.seconds[i] || []).map((v) => {
      const a = v > 0 ? Math.min(1, 0.12 + (v / max) * 0.88) : 0
      const bg = v > 0 ? `color-mix(in srgb, var(--accent) ${Math.round(a * 100)}%, transparent)` : 'transparent'
      return `<td style="background:${bg}" title="${wd} ${v ? dur(v) : '无'}"></td>`
    }).join('')
    return `<tr><th>${esc(wd)}</th>${cells}</tr>`
  }).join('')
  $('panel').innerHTML = `<h2>观看时段</h2><table class="hm"><thead>${head}</thead><tbody>${rows}</tbody></table>
    <p class="note">按会话开始时间所在的小时统计，颜色越深表示累计观看时长越长。</p>`
}

async function renderSessions() {
  const d = await api(`sessions?limit=${state.limit}&offset=${state.offset}`)
  const html = table([
    { label: '开始时间', render: (r) => fmtTime(r.startedAt) },
    { label: '内容', render: (r) => esc(r.title || '（未知）'), cls: 'title' },
    { label: '用户', render: (r) => esc(r.userName || '—') },
    { label: '设备', render: (r) => esc([r.client, r.deviceName].filter(Boolean).join(' · ') || '—') },
    { label: '观看时长', num: true, render: (r) => dur(r.watchedSeconds) },
    { label: '状态', render: (r) => (r.incomplete ? '未正常结束' : r.completed ? '看完' : '未看完') },
  ], d.items || [], '这段时间没有播放记录')
  const total = d.total || 0
  const from = total ? state.offset + 1 : 0
  const to = Math.min(total, state.offset + state.limit)
  $('panel').innerHTML = `<h2>播放明细</h2>${html}
    <div class="pager">
      <span class="note">${from}–${to} / ${total}</span>
      <button class="btn" id="prev" ${state.offset > 0 ? '' : 'disabled'}>上一页</button>
      <button class="btn" id="next" ${state.offset + state.limit < total ? '' : 'disabled'}>下一页</button>
    </div>`
  $('prev').onclick = () => { state.offset = Math.max(0, state.offset - state.limit); render() }
  $('next').onclick = () => { state.offset += state.limit; render() }
}

const renderers = { daily: renderDaily, users: renderUsers, devices: renderDevices, items: renderItems, heatmap: renderHeatmap, sessions: renderSessions }

async function render() {
  showErr('')
  try {
    await loadSummary()
    await renderers[state.tab]()
  } catch (e) {
    showErr('读取失败：' + e.message)
  }
}

$('days').addEventListener('click', (e) => {
  const b = e.target.closest('button')
  if (!b) return
  state.days = Number(b.dataset.days)
  state.offset = 0
  for (const x of $('days').querySelectorAll('button')) x.classList.toggle('on', x === b)
  render()
})

$('tabs').addEventListener('click', (e) => {
  const b = e.target.closest('button')
  if (!b) return
  state.tab = b.dataset.tab
  state.offset = 0
  for (const x of $('tabs').querySelectorAll('button')) x.classList.toggle('on', x === b)
  render()
})

$('refresh').onclick = render

$('clear').onclick = async () => {
  if (!confirm('清空全部播放统计记录？此操作不可恢复。')) return
  const res = await fetch('/playstats/api/clear', { method: 'POST', headers: { 'X-Nova-CSRF': csrf() } })
  if (!res.ok) { showErr('清空失败：' + res.status); return }
  state.offset = 0
  render()
}

render()
setInterval(render, 60000)
