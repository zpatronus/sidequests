const $ = id => document.getElementById(id);
const start = $('start');
const surrender = $('surrender');
const form = $('question-form');
const question = $('question');
const history = $('history');
const dialog = $('confirm');
const storageKey = 'sidequests-soup-game';
let game = null;
let busy = false;

function getSavedToken() {
  try { return sessionStorage.getItem(storageKey); } catch { return null; }
}

function saveToken(token) {
  try {
    if (token) sessionStorage.setItem(storageKey, token);
    else sessionStorage.removeItem(storageKey);
  } catch {}
}

async function request(action, fields = {}, token = game?.token) {
  const response = await fetch('api/' + action, {
    method: 'POST',
    headers: {'Content-Type': 'application/json'},
    body: JSON.stringify({...fields, token}),
    signal: AbortSignal.timeout(35000),
  });
  const data = await response.json();
  if (!response.ok) throw Object.assign(new Error(data.error || '暂时无法连接，请重试。'), {status: response.status});
  return data;
}

function render(next) {
  game = next;
  saveToken(next.token);
  $('surface').textContent = next.surface;
  $('counter').hidden = false;
  const messages = next.history || [];
  $('counter').textContent = messages.length / 2 + ' / ' + next.limit + ' 问';
  start.textContent = '换一碗汤';
  surrender.hidden = Boolean(next.outcome);
  form.hidden = Boolean(next.outcome);
  $('empty').hidden = Boolean(messages.length || next.outcome);
  history.replaceChildren(...messages.map(message => {
    const item = document.createElement('li');
    item.className = message.role;
    const author = document.createElement('b');
    author.textContent = message.role === 'user' ? '你' : '主持人';
    item.append(author, message.content);
    return item;
  }));
  history.scrollTop = history.scrollHeight;
  $('result').hidden = !next.outcome;
  $('result-title').textContent = {solved: '猜对了 · 汤底', revealed: '已揭晓 · 汤底', limit: '已用完提问次数 · 汤底'}[next.outcome] || '';
  $('answer').textContent = next.answer || '';
}

async function run(label, action) {
  if (busy) return;
  busy = true;
  $('status').textContent = label;
  $('error').hidden = true;
  start.disabled = surrender.disabled = $('send').disabled = true;
  try {
    return await action();
  } catch (error) {
    $('error').textContent = error.status ? error.message : '暂时无法连接，请重试。';
    $('error').hidden = false;
  } finally {
    busy = false;
    $('status').textContent = '';
    start.disabled = surrender.disabled = $('send').disabled = false;
  }
}

function confirm(title) {
  $('confirm-title').textContent = title;
  dialog.returnValue = 'cancel';
  dialog.showModal();
  return new Promise(resolve => dialog.addEventListener('close', () => resolve(dialog.returnValue === 'yes'), {once: true}));
}

start.onclick = async () => {
  if (game && !game.outcome && !await confirm('换一碗汤？当前推理进度会被替换。')) return;
  await run('正在准备新谜题…', async () => {
    render(await request('start', {}, null));
    question.value = '';
  });
};

surrender.onclick = async () => {
  if (!await confirm('揭晓汤底并结束这一局？')) return;
  await run('正在揭晓…', async () => render(await request('surrender')));
};

question.addEventListener('keydown', event => {
  if (event.key !== 'Enter' || event.shiftKey || event.isComposing || event.keyCode === 229) return;
  event.preventDefault();
  if (!event.repeat) void sendQuestion();
});

form.onsubmit = event => {
  event.preventDefault();
  void sendQuestion();
};

async function sendQuestion() {
  if (busy) return;
  const draft = question.value;
  const text = draft.trim();
  question.focus({preventScroll: true});
  if (!text) return;
  question.value = '';
  await run('主持人正在思考…', async () => {
    try {
      render(await request('chat', {question: text}));
      if (!form.hidden && document.activeElement === question) {
        question.scrollIntoView({block: 'nearest'});
      }
    } catch (error) {
      if (!question.value) question.value = draft;
      throw error;
    }
  });
}

const savedToken = getSavedToken();
if (savedToken) {
  void run('正在恢复这局游戏…', async () => {
    try {
      render(await request('game', {}, savedToken));
    } catch (error) {
      if (error.status === 404) saveToken(null);
      throw error;
    }
  });
}
