'use strict';
const $ = id => document.getElementById(id);
const modes = ['tproxy', 'tun'];
const allowed = new Set(['status', 'files', 'import', 'start', 'stop', ...modes]);
const filename = /^(?:[A-Za-z0-9+/]{4}){0,85}(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/;
const validFile = value => !!value && filename.test(value);
let serial = 0;
let state;
let busy = false;

function exec(op, file) {
  if (!allowed.has(op) || (op === 'import' && !validFile(file))) throw new Error('无效操作');
  if (typeof window.ksu?.exec !== 'function') throw new Error('请从 KernelSU 模块列表打开');
  return new Promise((resolve, reject) => {
    const callback = `bettbox_${Date.now()}_${serial++}`;
    const finish = () => { clearTimeout(timer); delete window[callback]; };
    const timer = setTimeout(() => { finish(); reject(new Error('操作超时，请刷新状态')); }, 55000);
    window[callback] = (code, stdout) => {
      finish();
      if (Number(code) === 0) resolve(stdout);
      else reject(new Error('操作失败，请检查模块或配置状态'));
    };
    try {
      window.ksu.exec(`/system/bin/sh /data/adb/modules/bettbox/scripts/webui.sh ${op}${op === 'import' ? ` ${file}` : ''}`, '{}', callback);
    } catch (err) { finish(); reject(err); }
  });
}

function render() {
  const online = state?.controlAlive === true;
  const revision = state?.revision || 0;
  const running = state?.desiredRunning === true;
  const ready = state?.networkReady === true;
  $('control').textContent = online ? '在线' : '离线';
  $('revision').textContent = revision || '—';
  $('status').textContent = !online ? '控制服务未连接' : ready ? '代理运行中' :
    !revision ? '尚未导入配置' : running ? '接管未就绪' : '代理已停止';
  $('power').setAttribute('aria-label', running ? '停止代理' : '启动代理');
  $('power').setAttribute('aria-pressed', String(running));
  $('power').disabled = busy || !online || !revision;
  for (const mode of modes) {
    const selected = online && state.networkMode === mode;
    $(mode).setAttribute('aria-pressed', String(selected));
    $(mode).disabled = busy || !online || selected;
  }
  $('scan').disabled = $('refresh').disabled = busy;
  $('file').disabled = busy || !validFile($('file').value);
  $('import').disabled = busy || !online || $('file').disabled;
}

function notice(message, error = false) {
  $('notice').textContent = message;
  $('notice').dataset.error = error;
}

async function refresh() {
  try { state = JSON.parse(await exec('status')); }
  catch (err) { state = null; throw err; }
  finally { render(); }
}

async function scan() {
  const select = $('file');
  const previous = select.value;
  const files = (await exec('files')).split(/\r?\n/).filter(validFile);
  const decoder = new TextDecoder();
  select.replaceChildren(...files.map(token => new Option(
    decoder.decode(Uint8Array.from(atob(token), c => c.charCodeAt(0))), token)));
  if (!files.length) select.add(new Option('未找到 YAML', ''));
  if (files.includes(previous)) select.value = previous;
}

async function run(work) {
  if (busy) return;
  busy = true;
  notice('');
  render();
  try { await work(); }
  catch (err) { notice(err.message, true); }
  finally { busy = false; render(); }
}

async function mutate(op) {
  try { await exec(op); }
  finally { await refresh(); }
}

function navigate(target) {
  for (const page of ['dashboard', 'profiles']) {
    $(page).hidden = page !== target;
    if (page === target) $(`nav-${page}`).setAttribute('aria-current', 'page');
    else $(`nav-${page}`).removeAttribute('aria-current');
  }
  $('title').textContent = target === 'dashboard' ? '仪表盘' : '配置';
}

$('nav-dashboard').onclick = () => navigate('dashboard');
$('nav-profiles').onclick = () => { navigate('profiles'); void run(scan); };
$('refresh').onclick = () => run(refresh);
$('scan').onclick = () => run(scan);
$('file').onchange = render;
$('power').onclick = () => run(() => mutate(state.desiredRunning ? 'stop' : 'start'));
for (const mode of modes) $(mode).onclick = () => run(() => mutate(mode));
$('import').onclick = () => run(async () => {
  await refresh();
  const before = state;
  await exec('import', $('file').value);
  notice('正在校验并应用配置…');
  for (let i = 0; i < 48; i++) {
    await new Promise(resolve => setTimeout(resolve, 1000));
    await refresh();
    if (state.dropin?.at !== before.dropin?.at && state.dropin?.errorCode) {
      throw new Error(`配置未应用（${state.dropin.errorCode}）`);
    }
    if (state.revision > before.revision && state.dropin?.revision === state.revision) {
      notice(state.networkReady ? '配置已应用，代理已启动' : '配置已应用，代理未启动');
      return;
    }
  }
  notice('未检测到新修订；相同配置不会重复应用');
});
void run(refresh);
