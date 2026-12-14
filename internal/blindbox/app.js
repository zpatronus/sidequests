'use strict'

const $ = id => document.getElementById(id)
const fields = $('create-fields')
const prizeList = $('prizes')
const boardElement = $('board')
const dialog = $('reveal')
const notice = $('room-notice')
let mode = 'join'
let room, events, pending = false, expired = false
let revealLocked = false, revealTimer
let pendingBox, ownUpdate, feedbackBubble
let displayedBalance, balanceReceivedAt
const boxes = new Map()
const opened = new Map()

function remember(key, value) {
  try { localStorage.setItem(key,value) } catch {}
}
function recall(key) {
  try { return localStorage.getItem(key) || '' } catch { return '' }
}

function inviteCode(input) {
  const raw = input.trim().replace(/^#/,'')
  if (/^[a-f0-9]{12}$/i.test(raw)) return raw.toUpperCase()
  try {
    const url = new URL(input,location.href)
    const code = url.hash.slice(1)
    if (url.pathname.replace(/\/$/,'') === '/blind-box' && /^[a-f0-9]{12}$/i.test(code)) return code.toUpperCase()
  } catch {}
  return ''
}

function width(value) {
  let units = 0
  for (const ch of value.trim()) {
    if (/^[A-Za-z0-9_-]$/.test(ch)) units++
    else if (/^\p{Script=Han}$/u.test(ch)) units += 2
    else return -1
  }
  return units
}

function updateName() {
  const units = width($('name').value)
  $('name-count').textContent = units < 0 ? '仅限英数、汉字、_ 或 -' : units + ' / 10'
}

function setMode(next) {
  mode = next
  $('join-tab').classList.toggle('primary',next === 'join')
  $('create-tab').classList.toggle('primary',next === 'create')
  $('join-tab').setAttribute('aria-pressed',String(next === 'join'))
  $('create-tab').setAttribute('aria-pressed',String(next === 'create'))
  $('code-field').hidden = next !== 'join'
  $('code').disabled = next !== 'join'
  fields.hidden = next !== 'create'
  for (const input of fields.querySelectorAll('input,select,button')) input.disabled = next !== 'create'
  $('entry-submit').textContent = next === 'create' ? '创建盲盒' : '进入盲盒'
  $('entry-notice').textContent = ''
  if (next === 'create') updateRule()
}

function addPrize(text = '', count = 1) {
  if (prizeList.children.length >= 100) return
  const row = document.createElement('div')
  row.className = 'prize-row'
  const item = document.createElement('input')
  item.maxLength = 120
  item.placeholder = '奖品名称'
  item.setAttribute('aria-label','奖品名称')
  item.required = true
  item.value = text
  const quantity = document.createElement('input')
  quantity.type = 'number'
  quantity.min = 1
  quantity.max = 1000
  quantity.required = true
  quantity.value = count
  quantity.setAttribute('aria-label','奖品数量')
  const remove = document.createElement('button')
  remove.type = 'button'
  remove.textContent = '移除'
  remove.onclick = () => { row.remove(); updateEmpty() }
  quantity.oninput = updateEmpty
  row.append(item,quantity,remove)
  prizeList.append(row)
  updateEmpty()
}

function prizes() {
  return [...prizeList.children].map(row => ({Text:row.children[0].value.trim(),Count:Number(row.children[1].value)}))
}

function updateEmpty() {
  const blanks = Number($('total').value) - prizes().reduce((sum,p) => sum+p.Count,0)
  $('empty-count').textContent = blanks < 0 ? '奖品数量超过盒子总数' : '空盒 ' + blanks + ' 个'
}

async function post(action, data) {
  const controller = new AbortController()
  const timeout = setTimeout(() => controller.abort(),10000)
  try {
    const response = await fetch('./api/' + action, {
      method:'POST', headers:{'Content-Type':'application/json'},
      body:JSON.stringify(data), signal:controller.signal
    })
    if (!response.headers.get('Content-Type')?.includes('application/json')) {
      throw new Error('服务器返回了意外响应（HTTP ' + response.status + '），请刷新后重试')
    }
    const result = await response.json()
    if (!response.ok) throw Object.assign(new Error(result.Message || '请求失败'),result)
    return result
  } catch (error) {
    if (controller.signal.aborted) throw new Error('请求超时，请重试')
    if (error instanceof TypeError) throw new Error('无法连接服务器，请检查网络后重试')
    throw error
  } finally { clearTimeout(timeout) }
}

const intervalUnits = {
  hour:{label:'小时',seconds:3600},
  minute:{label:'分钟',seconds:60},
  second:{label:'秒',seconds:1}
}

function updateRule() {
  const unit = intervalUnits[$('unit').value]
  $('interval-field').hidden = !unit
  $('interval').disabled = mode !== 'create' || !unit
  if (!unit) return
  $('interval-label').textContent = '间隔（' + unit.label + '）'
  const limit = 7*24*3600/unit.seconds
  $('interval').max = limit
  if (Number($('interval').value) > limit) $('interval').value = limit
}

$('code').value = inviteCode(location.hash)
$('name').value = recall('blindbox-name')
$('name').oninput = updateName
$('code').addEventListener('paste',event => {
  const code = inviteCode(event.clipboardData?.getData('text/plain') || '')
  if (code) { event.preventDefault(); $('code').value = code }
})
$('join-tab').onclick = () => setMode('join')
$('create-tab').onclick = () => setMode('create')
$('add-prize').onclick = () => { addPrize(); prizeList.lastElementChild?.firstElementChild.focus() }
$('total').oninput = updateEmpty
$('unit').onchange = updateRule
updateName()
updateEmpty()
setMode('join')
if ($('code').value && recall('blindbox-last-room') === $('code').value) {
  $('entry-submit').disabled = true
  post('join',{Code:$('code').value}).then(mount).catch(() => {}).finally(() => { $('entry-submit').disabled = false })
}

$('entry-form').onsubmit = async event => {
  event.preventDefault()
  const Name = $('name').value.trim()
  const units = width(Name)
  if (units < 1 || units > 10) {
    $('entry-notice').textContent = '请输入有效 ID，最多 10 格'
    return
  }
  const Code = inviteCode($('code').value)
  if (mode === 'join' && !Code) {
    $('entry-notice').textContent = '请输入有效的盲盒邀请码'
    return
  }
  const items = mode === 'create' ? prizes() : []
  if (mode === 'create' && items.length === 0) {
    $('entry-notice').textContent = '请至少添加一项奖品'
    $('add-prize').focus()
    return
  }
  const Unit = $('unit').value
  const data = mode === 'join' ? {Code,Name} : {
    Name, Title:$('title').value.trim(), Total:Number($('total').value),
    Prizes:items, Rule:{
      Unit, Capacity:Number($('capacity').value), GiftLimit:Number($('gift-limit').value),
      ...($('interval').disabled ? {Count:1} : {Every:Number($('interval').value)})
    }
  }
  const button = $('entry-submit')
  button.disabled = true
  $('entry-notice').textContent = ''
  try {
    mount(await post(mode,data))
  } catch (error) {
    $('entry-notice').textContent = error.message || '连接失败，请重试'
  } finally { button.disabled = false }
}

function layout(total) {
  const fragment = document.createDocumentFragment()
  for (let number=1; number<=total; number++) {
    const button = document.createElement('button')
    button.className = 'box'
    const id = document.createElement('span')
    id.className = 'identifier'
    id.textContent = String(number)
    const icon = document.createElement('i')
    icon.className = 'icon sealed'
    icon.setAttribute('aria-hidden','true')
    const opener = document.createElement('span')
    opener.className = 'opener'
    button.append(icon,id,opener)
    button.setAttribute('aria-label',number + ' 号盒子，未开启')
    button.onclick = event => {
      const box = opened.get(number)
      if (box?.Prize) reveal(box,false)
      else if (box) showFeedback(clickPoint(button,event),'空盒 · ' + box.By + ' 已开启')
      else claim(number,event)
    }
    fragment.append(button)
    boxes.set(number,{button,icon,opener})
  }
  boardElement.append(fragment)
}

function mount(next) {
  remember('blindbox-name',next.You)
  remember('blindbox-last-room',next.Code)
  history.replaceState(null,'','./#' + next.Code)
  $('entry').hidden = true
  $('room').hidden = false
  layout(next.Total)
  syncBoard(next)
  events = new EventSource('./api/events/' + next.Code)
  events.addEventListener('board',event => {
    syncBoard(JSON.parse(event.data))
    $('connection').textContent = '● 实时同步'
  })
  events.addEventListener('opened',event => {
    const update = JSON.parse(event.data)
    if (update.Box.Number === pendingBox && update.Box.By === room.You) ownUpdate = update
    else renderOpening(update)
  })
  events.addEventListener('expired',expire)
  events.onerror = () => {
    if (Date.now() >= Date.parse(room.Ends)) expire()
    else $('connection').textContent = '连接中断，正在重连'
  }
}

function syncBoard(next) {
  next.Closed ||= room?.Closed
  room = next
  updateBalance(next.Balance)
  $('room-code').textContent = '邀请码 ' + room.Code
  $('room-title').textContent = room.Title
  $('identity').textContent = '你 · ' + room.You
  for (const box of next.Boxes) mark(box,false)
  room.Opened = Math.max(room.Opened,opened.size)
  renderPrizeStatus()
  remaining()
  if (Date.now() >= Date.parse(room.Ends)) expire()
}

function remaining() {
  const count = room.Total - room.Opened
  $('remaining').textContent = room.Closed ? closedMessage() : '剩余 ' + count + ' / ' + room.Total
  if (room.Closed) {
    for (const [number,cell] of boxes) {
      if (!opened.has(number)) {
        cell.button.classList.add('is-closed')
        cell.button.setAttribute('aria-disabled','true')
        cell.button.setAttribute('aria-label',number + ' 号盒子，' + closedMessage())
      }
    }
  }
}

function closedMessage() {
  return room.Opened ? '奖品已全部开出' : '这场盲盒没有设置奖品'
}

function expire() {
  expired = true
  events?.close()
  $('connection').textContent = '已过期'
  $('remaining').textContent = '盲盒已过期'
  notice.textContent = '这场盲盒已到期'
  $('token-summary').hidden = true
  $('prize-summary').hidden = true
  boardElement.replaceChildren()
  boxes.clear()
  opened.clear()
  if (dialog.open) dialog.close()
}

function mark(box, animate) {
  const cell = boxes.get(box.Number)
  if (!cell || opened.has(box.Number)) return
  opened.set(box.Number,box)
  const kind = box.Prize ? 'gift' : 'empty'
  cell.button.classList.remove('claiming','is-closed')
  cell.button.removeAttribute('aria-disabled')
  cell.button.classList.add('is-' + kind)
  if (animate) cell.button.classList.add('pop')
  cell.icon.className = 'icon ' + kind
  cell.opener.textContent = box.By
  cell.button.setAttribute('aria-label',box.Number + ' 号盒子，' + (box.Prize ? '查看奖品' : '空盒') + '，由 ' + box.By + ' 开启')
}

function renderOpening(update) {
  updateBalance(update.Balance)
  mark(update.Box,true)
  room.Opened = Math.max(room.Opened,update.Opened)
  room.Closed ||= update.Closed
  if (update.Box.Prize) renderPrizeStatus()
  remaining()
}

function claimID() {
  return Array.from(crypto.getRandomValues(new Uint8Array(32)), n => n.toString(16).padStart(2,'0')).join('')
}

function clickPoint(button,event) {
  const rect = button.getBoundingClientRect()
  return event.detail ? {x:event.clientX,y:event.clientY} : {x:rect.left+rect.width/2,y:rect.top+rect.height/2}
}

function refillDuration(milliseconds) {
  const seconds = Math.ceil(milliseconds/1000)
  if (seconds < 60) return seconds + ' 秒'
  const minutes = Math.ceil(seconds/60)
  const hours = Math.floor(minutes/60)
  return hours ? hours + ' 小时' + (minutes%60 ? ' ' + minutes%60 + ' 分钟' : '') : minutes + ' 分钟'
}

function waitMessage(milliseconds) {
  return '还有 ' + refillDuration(milliseconds) + ' 补充'
}

function updateBalance(balance) {
  if (!balance) return
  if (displayedBalance && (balance.Opened < displayedBalance.Opened ||
      (balance.Opened === displayedBalance.Opened && balance.AsOfMS <= displayedBalance.AsOfMS))) return
  displayedBalance = balance
  balanceReceivedAt = performance.now()
  renderBalance()
}

function renderBalance() {
  if (!displayedBalance || expired) return
  const {Remaining, Capacity, AsOfMS, RefillEveryMS, NextRefillMS} = displayedBalance
  const elapsed = performance.now() - balanceReceivedAt
  let tokens = Remaining, next = NextRefillMS
  if (next && RefillEveryMS > 0 && AsOfMS + elapsed >= next) {
    const restored = Math.min(Capacity-tokens,1+Math.floor((AsOfMS+elapsed-next)/RefillEveryMS))
    tokens += restored
    next += restored*RefillEveryMS
  }
  $('token-count').textContent = '开盒次数 ' + tokens + ' / ' + Capacity
  const refill = RefillEveryMS ? '每 ' + refillDuration(RefillEveryMS) + ' 补 1 次' : '本场不补充'
  const status = !RefillEveryMS ? '' : tokens === Capacity ? ' · 次数已满' : ' · ' + waitMessage(next-AsOfMS-elapsed)
  $('token-refill').textContent = refill + status
}

function renderPrizeStatus() {
  const prizes = room.Prizes || []
  const counts = new Map()
  let personal = 0
  for (const box of opened.values()) {
    if (!box.Prize) continue
    counts.set(box.Prize,(counts.get(box.Prize) || 0) + 1)
    if (box.By === room.You) personal++
  }
  const rows = prizes.map(prize => {
    const row = document.createElement('li')
    const name = document.createElement('span')
    const count = document.createElement('strong')
    name.textContent = prize.Text
    count.textContent = '已开出 ' + (counts.get(prize.Text) || 0) + ' / ' + prize.Count
    row.append(name,count)
    return row
  })
  $('prize-progress').replaceChildren(...rows)
  $('personal-wins').textContent = '你已经开出 ' + personal + ' 件奖品'
  const limit = room.Rule.GiftLimit
  $('personal-limit').textContent = '单人开出上限 ' + (limit ? limit + ' 件' : '不限')
  const shared = (displayedBalance?.GiftsWon || 0) - personal
  $('shared-wins').hidden = !limit || shared <= 0
  if (limit && shared > 0) $('shared-wins').textContent = '同一 IP 另计 ' + shared + ' 件'
}

function balanceLabel(balance) {
  return balance ? ' · 剩余 ' + balance.Remaining + ' / ' + balance.Capacity + ' 次' : ''
}

function showFeedback(point,message) {
  $('opening-status').textContent = message
  feedbackBubble?.remove()
  floatBubble(point,message,'feedback-bubble')
}

async function claim(number,event) {
  if (expired) return
  const button = boxes.get(number).button
  const point = clickPoint(button,event)
  if (room.Closed) { showFeedback(point,closedMessage()); return }
  if (pending) { showFeedback(point,'正在开盒…'); return }

  pending = true
  pendingBox = number
  button.classList.add('claiming')
  button.setAttribute('aria-busy','true')
  const intro = matchMedia('(prefers-reduced-motion: reduce)').matches
    ? Promise.resolve() : new Promise(resolve => setTimeout(resolve,220))
  notice.textContent = ''
  try {
    const input = {Code:room.Code,Number:number,Request:claimID()}
    let result
    try { result = await post('open',input) }
    catch (error) {
      if (error.Code) throw error
      // Reuse the same request ID after a lost response.
      if (expired) return
      result = await post('open',input)
    }
    await intro
    if (expired) return
    renderOpening(result)
    const prize = Boolean(result.Box.Prize)
    const message = (prize ? '✦ 抢到奖品' : '空盒') + balanceLabel(result.Balance)
    $('opening-status').textContent = message
    const animation = floatBubble(point,message,prize ? 'prize-bubble' : '')
    if (prize) {
      await animation
      if (!expired) reveal(result.Box,true)
    }
  } catch (error) {
    await intro
    if (error.Code === 'expired') expire()
    else if (!expired) {
      if (error.Code === 'closed') {
        room.Closed = true
        remaining()
      }
      updateBalance(error.Balance)
      if (error.Balance) renderPrizeStatus()
      const retry = Math.max(0,error.RetryMS || 0)
      const sharedIP = error.Code === 'cooldown_ip'
      const message = retry > 0 ? waitMessage(retry) : error.message || '连接失败，请重试'
      showFeedback(point,(sharedIP ? '同一 IP · ' : '') + message + balanceLabel(error.Balance))
    }
  } finally {
    if (ownUpdate && !expired) renderOpening(ownUpdate)
    ownUpdate = undefined
    pendingBox = undefined
    pending = false
    button.classList.remove('claiming')
    button.removeAttribute('aria-busy')
  }
}

setInterval(() => {
  if (room && !expired && Date.now() >= Date.parse(room.Ends)) expire()
  renderBalance()
},250)

function floatBubble(point, message, kind) {
  const bubble = document.createElement('span')
  bubble.className = 'opening-bubble' + (kind ? ' ' + kind : '')
  bubble.textContent = message
  bubble.setAttribute('aria-hidden','true')
  document.body.append(bubble)
  const edge = bubble.offsetWidth/2 + 5
  bubble.style.left = Math.max(edge,Math.min(innerWidth-edge,point.x)) + 'px'
  bubble.style.top = Math.max(74,point.y-9) + 'px'
  if (kind === 'feedback-bubble') feedbackBubble = bubble
  const riseMS = 600
  const holdMS = 1400
  const fadeMS = 400
  const duration = riseMS + holdMS + fadeMS
  if (typeof bubble.animate !== 'function' || matchMedia('(prefers-reduced-motion: reduce)').matches) {
    setTimeout(() => bubble.remove(),riseMS + holdMS)
    return Promise.resolve()
  }
  const animation = bubble.animate([
    {transform:'translate(-50%, -35%)',opacity:.75,easing:'ease-out'},
    {transform:'translate(-50%, -130%)',opacity:1,offset:riseMS/duration},
    {transform:'translate(-50%, -130%)',opacity:1,offset:(riseMS+holdMS)/duration,easing:'ease-in'},
    {transform:'translate(-50%, -155%)',opacity:0}
  ],{duration})
  return animation.finished.catch(() => {}).finally(() => bubble.remove())
}

function reveal(box, won) {
  clearTimeout(revealTimer)
  revealLocked = won
  $('result-title').textContent = won ? '恭喜，你抢到了奖品！' : box.Number + ' 号盒子的奖品'
  $('result-item').textContent = box.Prize
  $('result-player').textContent = '开启者 ' + box.By + ' · 创建者 ' + room.Owner
  $('screenshot').hidden = box.By !== room.You
  $('reveal-wait').hidden = !won
  $('reveal-close').hidden = won
  if (!dialog.open) dialog.showModal()
  if (won) revealTimer = setTimeout(() => {
    revealLocked = false
    $('reveal-wait').hidden = true
    $('reveal-close').hidden = false
    $('reveal-close').focus()
  },3000)
}

dialog.addEventListener('cancel',event => { if (revealLocked) event.preventDefault() })
$('reveal-close').onclick = () => dialog.close()
$('invite').onclick = async () => {
  try {
    await navigator.clipboard.writeText(location.href)
    $('invite').textContent = '已复制'
    setTimeout(() => { $('invite').textContent = '复制邀请' },1500)
  } catch { notice.textContent = '请复制地址栏中的邀请链接' }
}
