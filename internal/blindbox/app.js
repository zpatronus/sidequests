'use strict'

const $ = id => document.getElementById(id)
const fields = $('create-fields')
const prizeList = $('prizes')
const boardElement = $('board')
const dialog = $('reveal')
const notice = $('room-notice')
let mode = 'join'
let room, events, pending = false, expired = false, spent = false
let nextRequestAt = 0, blockedUntil = 0, openingNotice = '', revealLocked = false, revealTimer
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
  quantity.max = 5000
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

function updateRule() {
  const limit = {hour:3600,minute:60}[$('unit').value]
  $('count-field').hidden = !limit
  $('count').disabled = mode !== 'create' || !limit
  $('count').max = limit || 1
  if (Number($('count').value) > limit) $('count').value = limit
}

async function post(action, data) {
  const response = await fetch('./api/' + action, {
    method:'POST', headers:{'Content-Type':'application/json'},
    body:JSON.stringify(data), signal:AbortSignal.timeout(10000)
  })
  const result = await response.json()
  if (!response.ok) throw Object.assign(new Error(result.Message || '请求失败'),result)
  return result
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
  const Unit = $('unit').value
  const data = mode === 'join' ? {Code,Name} : {
    Name, Title:$('title').value.trim(), Total:Number($('total').value),
    Prizes:prizes(), Rule:{Unit,Count:$('count').disabled ? 1 : Number($('count').value)}
  }
  const button = $('entry-submit')
  button.disabled = true
  $('entry-notice').textContent = ''
  try {
    mount(await post(mode,data))
  } catch (error) {
    $('entry-notice').textContent = error.Message || '连接失败，请重试'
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
      else if (!box) claim(number,event)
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
  events.addEventListener('opened',event => renderOpening(JSON.parse(event.data)))
  events.addEventListener('expired',expire)
  events.onerror = () => {
    if (Date.now() >= Date.parse(room.Ends)) expire()
    else $('connection').textContent = '连接中断，正在重连'
  }
}

function syncBoard(next) {
  room = next
  $('room-code').textContent = '邀请码 ' + room.Code
  $('room-title').textContent = room.Title
  $('identity').textContent = '你 · ' + room.You
  for (const box of next.Boxes) mark(box,false)
  room.Opened = Math.max(room.Opened,opened.size)
  remaining()
  if (Date.now() >= Date.parse(room.Ends)) expire()
}

function remaining() {
  const count = room.Total - room.Opened
  $('remaining').textContent = count ? '剩余 ' + count + ' / ' + room.Total : '全部盒子已开启'
}

function expire() {
  expired = true
  events?.close()
  $('connection').textContent = '已过期'
  $('remaining').textContent = '盲盒已过期'
  notice.textContent = '这场盲盒已到期'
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
  cell.button.classList.remove('claiming')
  cell.button.classList.add('is-' + kind)
  if (animate) cell.button.classList.add('pop')
  cell.icon.className = 'icon ' + kind
  cell.opener.textContent = box.By
  cell.button.disabled = !box.Prize
  cell.button.setAttribute('aria-label',box.Number + ' 号盒子，' + (box.Prize ? '查看奖品' : '空盒') + '，由 ' + box.By + ' 开启')
}

function renderOpening(update) {
  mark(update.Box,true)
  room.Opened = Math.max(room.Opened,update.Opened)
  remaining()
}

function claimID() {
  return Array.from(crypto.getRandomValues(new Uint8Array(32)), n => n.toString(16).padStart(2,'0')).join('')
}

async function claim(number,event) {
  if (pending || expired || spent || Date.now()<blockedUntil || performance.now()<nextRequestAt) return
  nextRequestAt = performance.now() + 1000
  pending = true
  const button = boxes.get(number).button
  const rect = button.getBoundingClientRect()
  const point = event.detail ? {x:event.clientX,y:event.clientY} : {x:rect.left+rect.width/2,y:rect.top+rect.height/2}
  button.classList.add('claiming')
  const input = {Code:room.Code,Number:number,Request:claimID()}
  notice.textContent = ''
  try {
    let result
    try { result = await post('open',input) }
    catch (error) {
      if (error.Code) throw error
      // Reuse the same request ID after a lost response.
      const delay = nextRequestAt - performance.now()
      if (delay > 0) await new Promise(resolve => setTimeout(resolve,delay))
      if (expired) return
      nextRequestAt = performance.now() + 1000
      result = await post('open',input)
    }
    if (expired) return
    renderOpening(result)
    blockedUntil = Date.now() + 1000
    openingNotice = '稍等即可再次开盒'
    if (room.Rule.Unit === 'once') {
      spent = true
      notice.textContent = '你已使用本场开盒机会'
    }
    const animation = openingBubble(point,Boolean(result.Box.Prize))
    if (result.Box.Prize) {
      await animation
      if (!expired) reveal(result.Box,true)
    }
  } catch (error) {
    if (error.Code === 'expired') expire()
    else if (!expired) {
      spent = error.Code === 'spent'
      blockedUntil = Date.now() + (error.RetryMS || 0)
      openingNotice = error.Message || '连接失败，请重试'
      notice.textContent = openingNotice
    }
  } finally {
    pending = false
    button.classList.remove('claiming')
  }
}

setInterval(() => {
  if (!room || expired) return
  if (Date.now() >= Date.parse(room.Ends)) { expire(); return }
  if (!blockedUntil || spent) return
  const seconds = Math.ceil((blockedUntil-Date.now())/1000)
  if (seconds > 0) {
    const message = openingNotice + ' · ' + seconds + ' 秒'
    if (notice.textContent !== message) notice.textContent = message
  }
  else { blockedUntil = 0; notice.textContent = '' }
},250)

function openingBubble(point, prize) {
  if (matchMedia('(prefers-reduced-motion: reduce)').matches) return Promise.resolve()
  const bubble = document.createElement('span')
  bubble.className = 'opening-bubble' + (prize ? ' prize-bubble' : '')
  bubble.textContent = prize ? '✦ 抢到奖品' : '空盒'
  bubble.setAttribute('aria-hidden','true')
  bubble.style.left = Math.max(58,Math.min(innerWidth-58,point.x)) + 'px'
  bubble.style.top = Math.max(74,point.y-9) + 'px'
  document.body.append(bubble)
  const animation = bubble.animate([
    {transform:'translate(-50%, -35%) scale(.8)',opacity:0},
    {transform:'translate(-50%, -70%) scale(1)',opacity:1,offset:.24},
    {transform:'translate(-50%, -130%) scale(1)',opacity:1,offset:.65},
    {transform:'translate(-50%, -200%) scale(.97)',opacity:0}
  ],{duration:740,easing:'cubic-bezier(.2,.6,.24,1)'})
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
