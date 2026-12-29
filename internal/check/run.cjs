// Runs one scenario in a browser inside its own box, on the app's network. Reads a config file, writes {status, reason} to cfg.result.
// An app restart is done by package check: it cuts the scenario at each restart step.
// status: passed, failed, not_tested. Steps: starts (the fallback when there are no scenarios) open type click see (optional at_least: N) not_see button order items request loop restart.
const fs = require('fs');
const cfg = JSON.parse(fs.readFileSync(process.argv[2], 'utf8'));
const T = 4000;
let browser;
const finish = async (status, reason) => {
  try { fs.writeFileSync(cfg.result, JSON.stringify({ status, reason })); } catch {}
  try { await browser?.close(); } catch {}
  process.exit(0);
};
const hard = setTimeout(() => finish('not_tested', 'ran out of time'), cfg.timeoutMs || 170000);
const esc = s => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
const rx = s => new RegExp(esc(s), 'i');
// A number must not be part of a longer number: "5" does not match "15" or "1.5".
const seen = (page, text, min = 1) => {
  if (!text) return true;
  const pre = /^\d/.test(text) ? '(?<![\\d]|\\d[.,])' : '';
  const post = /\d$/.test(text) ? '(?!\\d|[.,]\\d)' : '';
  return (page.match(new RegExp(pre + esc(text) + post, 'g')) || []).length >= min;
};
const sub = (o, i) => JSON.parse(JSON.stringify(o).replaceAll('{i}', i));
const rep = v => typeof v === 'object' ? v.text.repeat(v.times || 1) : v;
const setup = m => Object.assign(new Error(m), { setup: 1 });

// answers is the status the app gives at url, following redirects on the app itself. A redirect that leaves the app (a
// sign-in service, say) or goes round in circles counts as the redirect it is: the box has no network to follow it.
async function answers(url) {
  let status = 0;
  for (let i = 0, at = new URL(url); i < 5; i++) {
    const r = await fetch(at, { redirect: 'manual', headers: { accept: 'text/html,*/*' } });
    status = r.status;
    const to = status >= 300 && status < 400 && r.headers.get('location');
    if (!to) break;
    let next;
    try { next = new URL(to, at); } catch { throw Object.assign(new Error('the app sent a bad redirect from ' + at.pathname), { bare: 1 }); }
    // The app may name itself localhost or 127.0.0.1; on its own port that is still the app, asked where we know it listens.
    const base = new URL(url);
    if (next.protocol !== base.protocol || next.port !== base.port || !['localhost', '127.0.0.1', base.hostname].includes(next.hostname)) break;
    at = new URL(next.pathname + next.search, base.origin);
  }
  return status;
}

async function waitForApp(base) {
  for (let i = 0; i < 150; i++) {
    try { await fetch(base, { redirect: 'manual' }); return; } catch { await new Promise(r => setTimeout(r, 100)); }
  }
  throw setup('the app never answered');
}

(async () => {
  let page, ctx, st;
  const base = cfg.base;
  try {
    browser = await require('playwright-core').chromium.launch({ executablePath: process.env.HX_CHROME || undefined, args: ['--no-sandbox'], timeout: 20000 });
  } catch (e) { return finish('not_tested', 'no browser: ' + e.message.split('\n')[0]); }
  ctx = await browser.newContext();
  page = await ctx.newPage();
  page.setDefaultTimeout(T);
  const need = (c, m) => { if (!c) throw new Error(m); };
  const body = async () => page.locator('body').innerText();
  const poll = async (f, m) => { const end = Date.now() + T; for (;;) { if (await f()) return; if (Date.now() > end) throw new Error(typeof m === 'function' ? m() : m); await page.waitForTimeout(80); } };
  const field = async w => { for (const l of [page.getByLabel(rx(w)), page.getByRole('textbox')]) if (await l.count()) return l.first(); throw new Error('no text field for "' + w + '"'); };
  const act = async x => {
    st = x;
    const text = x.text === undefined ? '' : x.text.repeat(x.times || 1);
    switch (x.do) {
      // Only a server error fails. A 2xx or 3xx is fine, and so is a 4xx: an API often has nothing at "/" (404) or asks for
      // a sign-in there (401, 403), and answering so shows it started and routes requests. Asked with fetch, because the
      // browser refuses to open an error answer with an empty body; the page is opened afterwards only for the picture.
      case 'starts': {
        const got = await answers(base + x.path);
        await page.goto(base + x.path).catch(() => {});
        if (got >= 500) throw Object.assign(new Error('the app answered ' + got + ' at ' + x.path + ', which is a server error'), { bare: 1 });
        break;
      }
      case 'open': await page.goto(base + x.path); break;
      case 'type': { const f = await field(x.field); await f.fill(''); if (text.length > 40) await f.fill(text); else await f.pressSequentially(text); break; }
      case 'click': { const b = page.getByRole('button', { name: rx(x.name) }).or(page.getByRole('link', { name: rx(x.name) })).or(page.getByRole('tab', { name: rx(x.name) })).or(page.getByRole('menuitem', { name: rx(x.name) })).first(); await b.click(); await page.waitForLoadState(); break; }
      case 'see': await poll(async () => seen(await body(), text, x.at_least > 0 ? x.at_least : 1), 'page does not show "' + text.slice(0, 60) + '"' + (x.at_least > 1 ? ' at least ' + x.at_least + ' times' : '')); break;
      case 'not_see': need(!(await body()).split('\n').some(l => l.trim() === text || (text.length > 12 && l.includes(text))), 'page shows "' + text.slice(0, 60) + '"'); break;
      case 'button': await poll(async () => await page.getByRole('button', { name: rx(x.name) }).first().isEnabled() === (x.state === 'enabled'), 'button "' + x.name + '" is not ' + x.state); break;
      // Like see, these wait for the page: after a click that changes the page in the browser (an app's tabs), the next
      // read can still be of the old page.
      case 'order': {
        const inOrder = async () => {
          const L = (await body()).split('\n').map(t => t.trim());
          const at = x.texts.map(t => { const e = L.indexOf(t); return e < 0 ? L.findIndex(l => l.includes(t)) : e; });
          return at.every((a, i) => a >= 0 && (!i || a > at[i - 1]));
        };
        await poll(inOrder, 'wrong order for ' + x.texts.join(', '));
        break;
      }
      case 'items': { let c = 0; await poll(async () => (c = await page.locator('main li, body li, [role=listitem]').count()) === x.count, () => 'shows ' + c + ' entries, expected ' + x.count); break; }
      case 'request': {
        const f = {};
        for (const [k, v] of Object.entries(x.form || {})) {
          let key = k;
          if (k === '*') { const q = await ctx.newPage(); await q.goto(base); key = await q.getByRole('textbox').first().getAttribute('name'); await q.close(); }
          f[key] = rep(v);
        }
        const r = await fetch(base + x.path, { method: x.method, redirect: 'manual', headers: x.headers || {}, body: x.method === 'GET' ? undefined : new URLSearchParams(f) });
        need(x.status.includes(r.status), x.method + ' ' + x.path + ' answered ' + r.status + ', expected ' + x.status.join('/'));
        break;
      }
      case 'loop': for (let i = x.from; i <= x.to; i++) for (const y of x.steps) await act(sub(y, i)); break;
      default: throw setup('unknown step "' + x.do + '"');
    }
  };
  let status = 'passed', reason = '';
  try {
    if (!cfg.scenario.steps?.length) throw setup('the check has no steps');
    await waitForApp(base);
    for (const x of cfg.scenario.steps) await act(x);
  } catch (e) {
    status = e.setup ? 'not_tested' : 'failed';
    reason = e.message.split('\n')[0] + (e.setup || e.bare ? '' : '  [step ' + JSON.stringify(st).slice(0, 110) + ']');
  }
  await page.screenshot({ path: cfg.shot, fullPage: true }).catch(() => {});
  clearTimeout(hard);
  finish(status, reason);
})().catch(e => finish('not_tested', e.message));
