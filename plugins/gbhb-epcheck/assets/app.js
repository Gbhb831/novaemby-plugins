// 缺集检查前端：读取上次报告、按海报卡片展示、筛选、手动触发扫描。
const state = { report: null, q: '', lib: '', onlyIssues: true }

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

function esc(s) {
  return String(s ?? '').replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]))
}

function fmtTime(unix, tz) {
  if (!unix) return '—'
  return new Date(unix * 1000).toLocaleString('zh-CN', { hour12: false, timeZone: tz || undefined })
}

function statCard(k, v, n) {
  return `<div class="stat"><div class="k">${esc(k)}</div><div class="v">${esc(v)}</div><div class="n">${esc(n || '')}</div></div>`
}

// [1,2,3,7,9,10] → "1–3、7、9–10"
function ranges(nums) {
  if (!nums || !nums.length) return ''
  const out = []
  let start = nums[0], prev = nums[0]
  for (let i = 1; i <= nums.length; i++) {
    const n = nums[i]
    if (n === prev + 1) { prev = n; continue }
    out.push(start === prev ? String(start) : `${start}–${prev}`)
    start = prev = n
  }
  return out.join('、')
}

function hasIssue(se) {
  return !!(se.missing.length || se.duplicates.length || se.noNumber || se.startOffset || se.pendingGap)
}

function seasonLabel(se) {
  return se.season < 0 ? '未知季' : 'S' + String(se.season).padStart(2, '0')
}

// 一季的缺失信息（显示在海报下方）
function seasonBlock(se, series) {
  const rows = []
  if (se.missing.length) rows.push(`<div class="row miss"><span class="k">缺集</span><span class="v">${esc(ranges(se.missing))}</span></div>`)
  if (se.duplicates.length) rows.push(`<div class="row dup"><span class="k">重复</span><span class="v">${esc(ranges(se.duplicates))}</span></div>`)
  if (se.noNumber) rows.push(`<div class="row"><span class="k">无集号</span><span class="v">${se.noNumber} 条</span></div>`)
  if (se.startOffset > 0) rows.push(`<div class="row pend"><span class="k">待确认</span><span class="v">从 E${se.min} 开始，前 ${se.startOffset} 集不在库内</span></div>`)
  if (se.pendingGap > 0) rows.push(`<div class="row pend"><span class="k">待确认</span><span class="v">与上一季之间缺 ${se.pendingGap} 集</span></div>`)
  if (!rows.length) rows.push('<div class="row ok"><span class="k">正常</span><span class="v">集号连续</span></div>')
  const abs = series.absoluteNumbering ? '<span class="chip">绝对集号</span>' : ''
  return `<div class="season">
    <div class="shead"><span class="slabel">${seasonLabel(se)}</span><span class="scount">库内 ${se.count} 集${se.present.length ? '（' + esc(ranges(se.present)) + '）' : ''}</span>${abs}</div>
    ${rows.join('')}
  </div>`
}

function card(s) {
  const seasons = s.seasons.filter((se) => (state.onlyIssues ? hasIssue(se) : true))
  if (!seasons.length) return ''
  const title = s.name || '（未命名）'
  const poster = `<img class="poster" loading="lazy" alt="" src="/emby/Items/${encodeURIComponent(s.seriesId)}/Images/Primary?maxHeight=420">`
  const fallback = `<div class="poster fallback" aria-hidden="true">${esc(title.slice(0, 2))}</div>`
  const href = `/item/${encodeURIComponent(s.seriesId)}`
  return `<article class="card" data-series="${esc(s.seriesId)}">
    <a class="thumb" href="${href}" target="_top" title="在媒体库中打开">${poster}${fallback}</a>
    <div class="meta">
      <h3 class="name"><a href="${href}" target="_top" title="在媒体库中打开">${esc(title)}</a></h3>
      <div class="sub">${s.year ? esc(s.year) + ' · ' : ''}${esc(s.library)} · ${s.episodeCount} 集</div>
    </div>
    <div class="issues">${seasons.map((se) => seasonBlock(se, s)).join('')}</div>
  </article>`
}

function render() {
  const rep = state.report
  if (!rep) {
    $('stats').innerHTML = ''
    $('sub').textContent = '还没有扫描过'
    $('panel').innerHTML = '<div class="empty">点右上角「重新扫描」开始第一次检查</div>'
    return
  }
  $('stats').innerHTML = [
    statCard('确认缺集', rep.missingEpisodes, `${rep.issueSeries} 部剧有问题`),
    statCard('待确认', rep.pendingEpisodes, `${rep.pendingSeasons} 个季`),
    statCard('重复 / 无集号', `${rep.duplicateEpisodes} / ${rep.unnumberedCount}`, rep.orphanEpisodes ? `孤儿集 ${rep.orphanEpisodes} 条` : '无孤儿集'),
    statCard('扫描到的单集', rep.enumeratedCount, rep.hostEpisodeCount ? `宿主合计 ${rep.hostEpisodeCount}` : ''),
  ].join('')
  const diff = rep.hostEpisodeCount && rep.hostEpisodeCount !== rep.enumeratedCount
    ? ` · 注意：与宿主合计相差 ${Math.abs(rep.hostEpisodeCount - rep.enumeratedCount)} 集`
    : ''
  $('sub').textContent = `${rep.libraries.length} 个剧集库 · 扫描于 ${fmtTime(rep.generatedAt, rep.timeZone)} · 宿主 ${rep.hostVersion}${diff}`

  const q = state.q.trim().toLowerCase()
  const cards = []
  for (const s of rep.series) {
    if (state.lib && s.library !== state.lib) continue
    if (q && !String(s.name || '').toLowerCase().includes(q)) continue
    const html = card(s)
    if (html) cards.push(html)
  }
  if (!cards.length) {
    $('panel').innerHTML = '<div class="empty">没有符合条件的剧集</div>'
    return
  }
  $('panel').innerHTML = `<div class="grid">${cards.join('')}</div>`
  // 海报加载失败时换成占位块
  for (const img of $('panel').querySelectorAll('img.poster')) {
    img.addEventListener('error', () => {
      const fb = img.parentElement.querySelector('.fallback')
      if (fb) fb.classList.add('show')
      img.remove()
    })
  }
}

function fillLibs() {
  const rep = state.report
  const sel = $('lib')
  const cur = sel.value
  const libs = rep ? rep.libraries : []
  sel.innerHTML = '<option value="">全部媒体库</option>' + libs.map((l) => `<option value="${esc(l)}">${esc(l)}</option>`).join('')
  sel.value = libs.includes(cur) ? cur : ''
}

async function load() {
  showErr('')
  try {
    const res = await fetch('/epcheck/api/report')
    if (!res.ok) throw new Error('读取报告返回 ' + res.status)
    const d = await res.json()
    state.report = d.report
    fillLibs()
    render()
  } catch (e) {
    showErr('读取失败：' + e.message)
  }
}

$('scan').onclick = async () => {
  const btn = $('scan')
  btn.disabled = true
  btn.textContent = '扫描中…'
  showErr('')
  try {
    const res = await fetch('/epcheck/api/scan', { method: 'POST', headers: { 'X-Nova-CSRF': csrf() } })
    const d = await res.json().catch(() => ({}))
    if (!res.ok || d.error) throw new Error(d.error || ('扫描返回 ' + res.status))
    state.report = d.report
    fillLibs()
    render()
  } catch (e) {
    showErr('扫描失败：' + e.message)
  } finally {
    btn.disabled = false
    btn.textContent = '重新扫描'
  }
}

$('q').oninput = (e) => { state.q = e.target.value; render() }
$('lib').onchange = (e) => { state.lib = e.target.value; render() }
$('onlyIssues').onchange = (e) => { state.onlyIssues = e.target.checked; render() }

load()
