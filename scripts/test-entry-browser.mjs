// Invoked by GATEWAY_BROWSER_CHECK=1 go test ./gateway -run TestEntryBrowserFlow -v.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import {spawn} from 'node:child_process';

const origin = process.argv[2];
if (!origin || new URL(origin).hostname !== '127.0.0.1') throw new Error('Local test fixture required');
const executable = process.env.CHROME_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/chromium', '/usr/bin/google-chrome'].find(file => fs.existsSync(file));
if (!executable) throw new Error('Set CHROME_BIN to a Chrome/Chromium executable');
const profile = fs.mkdtempSync(path.join(os.tmpdir(), 'leap-entry-browser-'));
const pause = ms => new Promise(resolve => setTimeout(resolve, ms));
async function until(check, message) {
    const deadline = Date.now() + 20000;
    while (Date.now() < deadline) { if (await check()) return; await pause(30); }
    throw new Error(message);
}
const state = () => fetch(origin + '/_test/state').then(response => response.json());
const configure = value => fetch(origin + '/_test/state', {method:'POST', body:JSON.stringify(value)});
let chrome, socket;
try {
    const initial = await (await fetch(origin + '/entry')).text();
    assert.ok(!initial.includes('/candidate/'), 'initial HTML disclosed candidates');
    chrome = spawn(executable, ['--headless=new', '--no-first-run', '--no-default-browser-check', '--disable-background-networking',
        '--disable-component-update', '--disable-sync', '--disable-extensions', '--metrics-recording-only', '--password-store=basic',
        '--use-mock-keychain', '--remote-debugging-port=0', `--user-data-dir=${profile}`, 'about:blank'], {stdio:'ignore'});
    await until(() => fs.existsSync(path.join(profile, 'DevToolsActivePort')), 'Chrome did not start');
    const port = fs.readFileSync(path.join(profile, 'DevToolsActivePort'), 'utf8').split('\n')[0];
    const targets = await (await fetch(`http://127.0.0.1:${port}/json/list`)).json();
    socket = new WebSocket(targets.find(target => target.type === 'page').webSocketDebuggerUrl);
    await new Promise((resolve, reject) => { socket.onopen = resolve; socket.onerror = reject; });
    let serial = 0;
    const pending = new Map(), errors = [];
    socket.onmessage = event => {
        const message = JSON.parse(event.data);
        if (message.method === 'Runtime.exceptionThrown') errors.push(message.params);
        const call = pending.get(message.id);
        if (!call) return;
        pending.delete(message.id); clearTimeout(call.timer);
        if (message.error) call.reject(new Error(JSON.stringify(message.error))); else call.resolve(message.result);
    };
    function send(method, params = {}) {
        return new Promise((resolve, reject) => {
            const id = ++serial;
            const timer = setTimeout(() => { pending.delete(id); reject(new Error(`CDP timeout: ${method}`)); }, 10000);
            pending.set(id, {resolve, reject, timer});socket.send(JSON.stringify({id, method, params}));
        });
    }
    async function evaluate(expression) {
        const value = await send('Runtime.evaluate', {expression, returnByValue:true, awaitPromise:true});
        if (value.exceptionDetails) throw new Error(JSON.stringify(value.exceptionDetails));
        return value.result.value;
    }
    await send('Page.enable'); await send('Runtime.enable');
    async function openEntry() {
        await send('Page.navigate', {url:origin + '/entry'});
        await until(() => evaluate("location.pathname === '/entry' && !!document.getElementById('enter') && !document.getElementById('enter').disabled"), 'Entry not ready');
    }
    async function click() {
        const point = await evaluate("(() => {const r=document.getElementById('enter').getBoundingClientRect();return {x:r.x+r.width/2,y:r.y+r.height/2}})()");
        await send('Input.dispatchMouseEvent', {type:'mousePressed', ...point, button:'left', clickCount:1});
        await send('Input.dispatchMouseEvent', {type:'mouseReleased', ...point, button:'left', clickCount:1});
    }
    await send('Emulation.setDeviceMetricsOverride', {width:390, height:844, deviceScaleFactor:1, mobile:true});
    await openEntry();await pause(200);
    assert.equal(await evaluate('document.body.innerText.trim()'), '点击进入');
    assert.equal(await evaluate('document.documentElement.scrollWidth <= innerWidth'), true);
    assert.equal((await state()).probes.length, 0);
    assert.equal((await state()).verified, 0);
    await evaluate("document.getElementById('enter').click();document.getElementById('enter').dispatchEvent(new MouseEvent('click',{bubbles:true}));");
    await pause(100);assert.equal((await state()).verified, 0);
    fs.writeFileSync(path.join(profile, 'mobile.png'), Buffer.from((await send('Page.captureScreenshot', {format:'png'})).data, 'base64'));
    await send('Emulation.setDeviceMetricsOverride', {width:1440, height:900, deviceScaleFactor:1, mobile:false});
    fs.writeFileSync(path.join(profile, 'desktop.png'), Buffer.from((await send('Page.captureScreenshot', {format:'png'})).data, 'base64'));
    await click();
    await until(() => evaluate("location.pathname === '/candidate/d'"), 'Verified batches did not navigate');
    assert.equal((await state()).verified, 2);
    assert.deepEqual((await state()).probes.slice(0,3).sort(), ['/candidate/a','/candidate/b','/candidate/c']);
    assert.equal((await state()).probes[3], '/candidate/d');
    const saved = await evaluate("JSON.parse(localStorage.getItem('gateway.emergency.v1'))");
    assert.equal(saved.url, origin + '/candidate/d');
    console.log('PASS: HTML contains no candidates; idle/synthetic clicks release none; real SHA-256 proofs unlock two ordered batches; one address cached');

    await configure({entryDown:true});await openEntry();
    assert.equal(await evaluate('document.body.innerText.trim()'), '点击进入');
    await click();await until(() => evaluate("location.pathname === '/candidate/d'"), 'First offline revisit did not recover');
    assert.equal((await state()).verified, 2);
    assert.equal((await state()).probes.length, 5);
    console.log('PASS: same-origin target navigation does not overwrite the cached entry shell');

    await configure({allFail:true});await openEntry();
    await evaluate("document.getElementById('enter').focus()");
    await send('Input.dispatchKeyEvent', {type:'keyDown', key:'Enter', code:'Enter', windowsVirtualKeyCode:13, nativeVirtualKeyCode:13, text:'\r', unmodifiedText:'\r'});
    await send('Input.dispatchKeyEvent', {type:'keyUp', key:'Enter', code:'Enter', windowsVirtualKeyCode:13, nativeVirtualKeyCode:13});
    await until(async () => (await state()).verified === 4 && await evaluate("location.pathname === '/entry' && !document.getElementById('enter').disabled"), 'All-failed retry did not finish');
    assert.equal(await evaluate('document.body.innerText.trim()'), '点击进入');
    assert.equal((await state()).probes.length, 9);
    console.log('PASS: keyboard activation completes server verification; all candidates failing stays on the single button');

    await configure({entryDown:true});
    await openEntry(); // Real network 503; Service Worker must supply cached HTML.
    assert.equal(await evaluate('document.body.innerText.trim()'), '点击进入');
    await click();await until(() => evaluate("location.pathname === '/candidate/d'"), 'Cached emergency address did not recover');
    assert.equal((await state()).verified, 4);
    assert.equal((await state()).probes.length, 10);
    assert.equal(await evaluate("JSON.parse(localStorage.getItem('gateway.emergency.v1')).expires"), saved.expires);
    assert.deepEqual(errors, []);
    console.log('PASS: unavailable entry boots cached shell; failed API uses only saved address without extending expiry; no JS exceptions');
    const prior=(await state()).probes.length;
    const verified=(await state()).verified;
    await configure({primaryFail:true,enableFallback:true});
    await openEntry();await click();
    const fallbackURL=process.argv[3];
    await until(()=>evaluate(`location.href===${JSON.stringify(fallbackURL)}`),'Fallback did not activate after all primary targets failed');
    assert.deepEqual((await state()).probes.slice(prior),['/candidate/a','/candidate/b','/candidate/c','/candidate/d','/fallback']);
    assert.equal((await state()).verified,verified+3);
    assert.deepEqual(errors,[]);
    console.log('PASS: all ordinary targets fail before the separately verified fallback batch is probed and selected');
    console.log(`Screenshots: ${profile}/mobile.png and ${profile}/desktop.png`);
} finally {
    if (socket) socket.close();
    if (chrome) {
        chrome.kill('SIGTERM');
        await new Promise(resolve => { if (chrome.exitCode !== null) resolve(); else {chrome.once('exit', resolve);setTimeout(resolve, 3000).unref()} });
    }
}
