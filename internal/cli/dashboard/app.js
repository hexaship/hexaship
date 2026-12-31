// The page asks this dashboard what there is, every 5 seconds, and sends what the person does with this run's token. The token
// is not in the page: the link hexaship printed carries a one-time key, which the page trades for it once.
// Text from the API only ever goes in with textContent.
"use strict";

const tokenStore = "hexaship-token";
// The browser may refuse storage; the token then lives only as long as this tab.
let storeOK = true; // whether stored tokens count; false after the browser refused to keep this tab's: then its own copy wins
let refusedOver = ""; // what storage held when it refused ours: older than ours, or the same
function storedToken() { try { return localStorage.getItem(tokenStore) || ""; } catch { return ""; } }
function storeToken(t) {
	try {
		if (t) localStorage.setItem(tokenStore, t); else localStorage.removeItem(tokenStore);
		storeOK = true;
	} catch { storeOK = false; refusedOver = storedToken(); }
}
let token = storedToken();
// current is the token to act with: the newest stored one, since another tab may have opened a newer run's link. After a
// refusal, storage counts again once anything changed it: a write since then is newer than this tab's token.
function current() {
	if (!storeOK) {
		let now = null; // a read that throws says nothing has changed
		try { now = localStorage.getItem(tokenStore) || ""; } catch { /* still refused */ }
		if (now !== null && now !== refusedOver) storeOK = true;
	}
	return (storeOK && storedToken()) || token;
}
const jobID = /^[a-hjkmnp-z2-9]{4}$/; // the same shape the server accepts
const drafts = {}; // what the person has typed or opened, by key, kept across redraws
let filter = "all";
let busy = false; // one action at a time: its buttons stay off until it is answered
let data = null; // what is on screen
let shownKey = "";
let generation = 0; // a read that comes back after the person moved on is dropped
let loads = 0; // of the reads on their way, only the newest one's answer is drawn

// ---- small builders

function el(tag, cls, ...kids) {
	const e = document.createElement(tag);
	if (cls) e.className = cls;
	for (const k of kids) if (k !== null && k !== undefined && k !== false) e.append(k);
	return e;
}

const paths = {
	check: ["M5 12.5l4.5 4.5L19 7.5"], cross: ["M6 6l12 12M18 6L6 18"], dash: ["M6 12h12"],
	warn: ["M12 4l9 16H3z", "M12 10v4M12 17h.01"], lock: ["M8 11V8a4 4 0 018 0v3", "M5 11h14v9H5z"],
	back: ["M19 12H5M11 6l-6 6 6 6"], out: ["M7 17L17 7M9 7h8v8"], chevron: ["M9 6l6 6-6 6"],
	ring: ["M20 12a8 8 0 11-16 0 8 8 0 0116 0z"], stop: ["M7 7h10v10H7z"],
};

function icon(name, size) {
	const ns = "http://www.w3.org/2000/svg";
	const svg = document.createElementNS(ns, "svg");
	const put = (tag, attrs) => {
		const node = document.createElementNS(ns, tag);
		for (const [k, v] of Object.entries(attrs)) node.setAttribute(k, v);
		svg.append(node);
	};
	const set = (attrs) => { for (const [k, v] of Object.entries(attrs)) svg.setAttribute(k, v); };
	set({ width: size || 15, height: size || 15, fill: "none", stroke: "currentColor", "stroke-linecap": "round", "stroke-linejoin": "round", "aria-hidden": "true" });
	if (name === "mark") {
		set({ viewBox: "0 0 400 400", "stroke-width": 36 });
		put("polygon", { points: "303.9,260 200,320 96.1,260 96.1,140 200,80 303.9,140" });
		put("path", { d: "M150 235 L200 160 L250 235" });
		return svg;
	}
	set({ viewBox: "0 0 24 24", "stroke-width": 2 });
	for (const d of paths[name]) put("path", { d });
	return svg;
}

const short = (sha) => (sha || "").slice(0, 7);
const repoName = (remote) => (remote || "").split("/").pop();
const plural = (n, one, many) => n + " " + (n === 1 ? one : many || one + "s");

function ago(at) {
	const s = (Date.now() - new Date(at).getTime()) / 1000;
	if (s < 60) return "just now";
	if (s < 3600) return Math.floor(s / 60) + "m ago";
	if (s < 86400) return Math.floor(s / 3600) + "h ago";
	return Math.floor(s / 86400) + "d ago";
}
const clock = (at) => new Date(at).toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" });
const day = (at) => new Date(at).toLocaleDateString("en-GB", { day: "numeric", month: "short" });
const when = (at) => day(at) + ", " + clock(at);

function card(title, right, ...body) {
	const s = el("section", "card");
	if (title) {
		const row = el("div", "title-row", el("h2", "", title));
		if (right) row.append(el("span", "right", right));
		s.append(row);
	}
	s.append(...body.filter(Boolean));
	return s;
}

function dot(tone) { return el("span", "dot " + (tone || "")); }

// ---- typed text and actions

function field(tag, key, placeholder) {
	const box = el(tag, tag === "input" ? "in" : "");
	box.placeholder = placeholder || "";
	box.dataset.key = key;
	box.value = drafts[key] || "";
	box.addEventListener("input", () => { drafts[key] = box.value; box.dispatchEvent(new CustomEvent("typed", { bubbles: true })); });
	if (tag === "textarea") box.maxLength = 8000;
	else box.maxLength = 2000;
	return box;
}

function button(label, cls, onclick) {
	const b = el("button", "btn " + (cls || ""), label);
	b.type = "button";
	b.disabled = busy;
	b.addEventListener("click", onclick);
	return b;
}

// needs keeps a button off until something is typed in box.
function needs(btn, box) {
	const set = () => { btn.disabled = busy || !box.value.trim(); };
	box.addEventListener("input", set);
	set();
	return btn;
}

// sure asks for a second press before something that cannot be taken back with one.
function sure(label, again, cls, key, action) {
	const b = button(drafts[key] ? again : label, cls, () => {
		if (!drafts[key]) {
			drafts[key] = true;
			b.textContent = again;
			setTimeout(() => { delete drafts[key]; b.textContent = label; }, 4000);
			return;
		}
		delete drafts[key];
		action();
	});
	b.dataset.key = key;
	return b;
}

function fold(key, summary, cls, ...body) {
	const d = el("details");
	const s = el("summary", cls, ...summary);
	s.dataset.key = key;
	d.append(s, ...body);
	d.open = !!drafts[key];
	d.addEventListener("toggle", () => { if (d.open) drafts[key] = true; else delete drafts[key]; });
	return d;
}

function say(kind, text) {
	const n = document.getElementById("notice");
	n.className = "banner " + kind;
	n.textContent = text;
	n.hidden = !text;
}

async function send(path, body) {
	let res, sent = "";
	try {
		sent = current();
		res = await fetch(path, { method: "POST", headers: { "Content-Type": "application/json", "X-Hexaship-Token": sent }, body: JSON.stringify(body) });
	} catch {
		throw new Error("The dashboard did not answer, so what happened is not known. Check that hexaship dashboard is running, then look at the job.");
	}
	const got = await res.json().catch(() => ({ error: (res.status === 403 ? "Refused. Reload the page." : "That did not work (" + res.status + ").") }));
	if (res.status === 403 && /was not opened with|earlier run/.test(got.error || "")) { // only the token's own refusals
		if (token === sent) token = "";
		if (storedToken() === sent) storeToken(""); // not a newer one another tab stored meanwhile
	}
	if (!res.ok || got.error) throw new Error(got.error || "That did not work (" + res.status + ").");
	return got;
}

async function act(path, body, forget) {
	if (busy) return;
	busy = true;
	say("", "Working...");
	draw(true);
	try {
		const got = await send(path, body);
		for (const key of forget || []) delete drafts[key];
		say("good", got.message || "Done.");
	} catch (e) {
		say("err", e.message);
	}
	busy = false;
	shownKey = "";
	draw(true);
	scrollTo(0, 0);
	load();
}

function localNote() {
	if (!current()) return el("p", "local", icon("warn", 13), "To act here, open the link hexaship dashboard printed in your terminal.");
	return el("p", "local", icon("lock", 13), "Sent from this computer only, with this session's token.");
}

function agentCommand(key, command) {
	const code = el("code", "cmd", command);
	return fold(key, [icon("chevron", 13), "For agents: copy the command"], "", code);
}

// ---- jobs

const groups = [["waiting", "Waiting for you"], ["running", "Running"], ["merged", "Merged"], ["stopped", "Stopped"]];

function groupOf(job) {
	if (job.interrupted) return "waiting";
	if (job.queued) return "running";
	if (job.state === "needs_you" || job.watch_attention) return "waiting"; // a merge whose watch found something stays here until dismissed
	if (job.state === "merged") return "merged";
	if (job.state === "stopped" || job.state === "failed") return "stopped";
	return "running";
}

const runningNames = { planning: "Planning", building: "Building", checking: "Checking", merging: "Merging" };

const ready = "Checked and ready for your yes."; // the engine's words when there is nothing more to say
const settingWaits = "Checked. Approve for me merges this"; // the engine's words while the setting waits for GitHub's checks
const settingStopped = /^Approve for me did not merge it: /;

// What a checked job still waits on from GitHub (job.checks). No yes is asked for meanwhile.
const waitsOn = { pending: "Waiting for GitHub checks", failed: "GitHub checks failed", unknown: "Waiting for GitHub checks", moved: "Changed since checked" };

// look is how one job reads in a list and in its heading.
function look(job) {
	const pr = job.pr ? "PR #" + job.pr : "";
	const out = { pill: job.state, tone: "", wait: false, sub: "", action: "" };
	const set = (pill, tone, sub, action) => Object.assign(out, { pill, tone, sub, action, wait: tone === "wait" });
	if (job.interrupted) set("Interrupted", "wait", "Its worker stopped; it can carry on", "Resume");
	else if (job.queued) set("Queued", "", "Waits for a free slot", "");
	else if (job.state === "needs_you" && job.need === "approval" && String(job.reason || "").startsWith(settingWaits)) set("Approve for me is waiting", "wait", "Waiting for GitHub's checks to pass, then it merges this by itself. If it still waits after about 15 minutes, approve it yourself.", "Review");
	else if (job.checks) set(waitsOn[job.checks] || "Waiting for GitHub", "wait", plainly(job.reason), job.checks === "pending" || job.checks === "unknown" ? "" : "Retry");
	else if (job.state === "needs_you" && job.need === "approval") set("Waiting for your yes", "wait", job.reason && job.reason !== ready ? plainly(job.reason) : job.risk === "high" ? "Checked, high risk: needs your own yes" : "Checked and ready for your yes", "Review");
	else if (job.state === "needs_you" && job.need === "push") set("Waiting for your yes to push", "wait", plainly(job.reason), "Review");
	else if (job.question) set("Has a question", "wait", plainly(job.question), "Answer");
	else if (job.state === "needs_you" && job.need === "connection") set("Needs a connection", "wait", plainly(job.reason), "Resume");
	else if (job.state === "needs_you") set("Needs your help", "wait", plainly(job.reason), "Retry");
	else if (runningNames[job.state]) set(runningNames[job.state], "run", job.reason, "");
	else if (job.state === "merged" && job.watch_attention) set("Merged, not all green", "wait", plainly(job.watch), "Look");
	else if (job.state === "merged") set("Merged", "ok", job.watch || (job.yes ? "Merged with your yes" : "Merged"), "");
	else if (job.state === "failed") set("Failed", "err", plainly(job.reason), "Retry");
	else if (job.rejected) set("Rejected", "", "You rejected it", "");
	else set("Stopped", "", "You stopped it; it can carry on where it was", "Resume");
	out.sub = [repoName(job.repo), pr, out.sub].filter(Boolean).join(" \u00b7 ");
	return out;
}

function pill(job, long) {
	const l = look(job);
	const text = long && job.question ? "Has a question for you" : long && l.pill === "Stopped" ? "Stopped by you" : l.pill;
	return el("span", "pill " + (l.wait ? "wait" : ""), dot(l.tone), text);
}

// Receipt counts for the list come from each job's own page, read once per change of the job and kept here.
const counts = {};
const reading = new Set();

function countOf(d) {
	const v = verdicts(d.job);
	const missed = v.missed.length + (d.job.not_checked || []).filter((n) => n.startsWith("Left out: ")).length;
	const notes = (d.job.open_findings || []).filter((f) => f.step === "review").length;
	return { passed: v.passed.length, failed: v.failed.length, missed, notes };
}

// Counts are read for the rows shown (the current filter), not for running jobs, whose checks are not done yet.
// A failed read is kept under the same `updated`, so it is not asked again until the job changes. One redraw per batch.
function readCounts(jobs) {
	const due = jobs.filter((job) => jobID.test(job.id) && groupOf(job) !== "running" && !reading.has(job.id) &&
		!(counts[job.id] && counts[job.id].at === job.updated)).slice(0, 60);
	if (!due.length) return;
	for (const job of due) reading.add(job.id);
	Promise.all(due.map((job) => get("/api/job/" + job.id)
		.then((d) => { counts[job.id] = { at: job.updated, n: countOf(d) }; }, () => { counts[job.id] = { at: job.updated, n: null }; })
		.finally(() => reading.delete(job.id))))
		.then(() => { if (route().view === "jobs") draw(true); });
}

// GitHub's list colours: open green, merged purple, closed red; waiting for you amber, running blue.
function stateOf(job) {
	const g = groupOf(job);
	if (g === "waiting") return "attn";
	if (g === "merged") return "merged";
	if (g === "stopped") return job.state === "failed" || job.rejected ? "closed" : "draft";
	return "run";
}

function jobRow(job) {
	const l = look(job), state = stateOf(job);
	const row = el("a", "jrow " + state);
	if (jobID.test(job.id)) row.href = "#/job/" + job.id;
	const mark = { attn: "warn", merged: "check", closed: "cross", draft: "stop", run: "ring" }[state];
	const meta = el("div", "jmeta", el("span", "mono", job.id), " \u00b7 " + l.sub, " \u00b7 updated " + ago(job.updated));
	const title = el("div", "jt", el("span", "", job.title), el("span", "jpill " + state, l.pill));
	const c = groupOf(job) !== "running" && counts[job.id] && counts[job.id].at === job.updated && counts[job.id].n;
	const nums = el("div", "jnums");
	if (c) {
		if (c.passed) nums.append(el("span", "ok", icon("check", 12), String(c.passed)));
		if (c.failed) nums.append(el("span", "err", icon("cross", 12), String(c.failed)));
		if (c.missed || c.notes) nums.append(el("span", "wait", icon("warn", 12), String(c.missed + c.notes)));
		nums.title = c.passed + " passed, " + c.failed + " failed, " + c.missed + " not checked, " + plural(c.notes, "review note");
	}
	const action = el("div", "act");
	if (l.action) action.append(el("span", "btn sm " + (l.action === "Review" ? "primary" : ""), l.action));
	row.append(el("span", "ji", icon(mark, 14)), el("div", "jbody", title, meta), nums, action);
	return row;
}

function connectCard() {
	const block = (name, lines, hint) => el("div", "term", el("div", "termh", el("b", "", name)), el("code", "cmd", lines), el("p", "hint", hint));
	return el("section", "card connect",
		el("h2", "", "Connect your agent"),
		el("p", "muted", "Start a job from the coding agent you already use. It hands the job to Hexaship, and the job shows up here and asks when it needs you."),
		el("div", "two",
			block("Claude Code", "/plugin marketplace add hexaship/hexaship\n/plugin install hexaship\n/hexaship", "In a Claude Code session, in the repo you want changed."),
			block("Codex, over MCP", "codex mcp add hexaship -- hexaship mcp", "Then start Codex in your repo and ask it for a change.")),
		el("p", "or", "Or from your terminal: ", el("code", "", 'hexaship build "what you want"')),
		el("p", "small hint", "Not set up yet? ", el("span", "mono", "hexaship doctor"), " says what is missing."));
}

function jobsView(d) {
	const jobs = d.jobs.slice().sort((a, b) => new Date(b.updated) - new Date(a.updated));
	const by = Object.fromEntries(groups.map(([k]) => [k, jobs.filter((j) => groupOf(j) === k)]));
	const waiting = by.waiting.length, running = by.running.length;
	const summary = !jobs.length ? "No jobs yet." :
		(waiting ? plural(waiting, "is", "are") + " waiting for you. " : "Nothing is waiting for you. ") +
		(running ? plural(running, "is", "are") + " running." : "Nothing is running.");
	const head = el("div", "head", el("div", "", el("h1", "", "Jobs"), el("p", "sub", summary)));
	if (jobs.length && !d.halted) {
		const stop = sure("Stop all jobs", "Press again to stop everything", "", "stop-all", () => act("/api/stop-all", {}));
		stop.prepend(icon("stop", 14));
		head.append(el("div", "right", stop));
	}
	const page = el("div", jobs.length ? "" : "narrowed", head);
	if (d.halted) page.append(haltedCard());
	if (!jobs.length) {
		page.append(connectCard());
		return page;
	}
	// One box, as on GitHub: the filters are its header, the jobs its rows.
	const bar = el("div", "jbar");
	const icons = { all: "dash", waiting: "warn", running: "ring", merged: "check", stopped: "stop" };
	for (const [key, name] of [["all", "All"], ...groups]) {
		const n = key === "all" ? jobs.length : by[key].length;
		const t = el("button", (filter === key ? "on " : "") + key, icon(icons[key], 13), name + " ", el("b", "", String(n)));
		t.type = "button";
		t.dataset.key = "tab-" + key;
		t.addEventListener("click", () => { filter = key; draw(true); });
		bar.append(t);
	}
	const shown = groups.filter(([key]) => filter === "all" || filter === key).flatMap(([key]) => by[key]);
	readCounts(shown);
	const list = el("div", "jlist", bar, ...shown.map(jobRow));
	if (!shown.length) list.append(el("div", "none", "No jobs here."));
	page.append(list);
	return page;
}

function haltedCard() {
	const box = field("input", "resume-all", "For example: go on with the work");
	const go = needs(button("Let work go on", "primary", () => act("/api/resume-all", { text: box.value }, ["resume-all"])), box);
	return el("section", "card pad stack halted",
		el("h2", "", "Everything is stopped"),
		el("p", "muted", "Nothing runs, approves or merges until you lift the stop. Say it in your own words. Then resume the jobs you want."),
		box, el("div", "btns", go), localNote());
}

// ---- one job

function firstLine(text) { return String(text || "").split("\n")[0]; }
function clip(text, n) { return text.length > n ? text.slice(0, n).trimEnd() + "..." : text; }

// tell puts one stored moment into words; null leaves it out of the story.
function tell(m, job, last) {
	const t = m.text || "";
	const line = (tone, what, detail) => ({ at: m.at, tone, what, detail: detail ? clip(detail, 160) : "" });
	if (m.kind === "plan") return line("ok", "Planned", t);
	if (m.kind === "built") return line("ok", "Built");
	if (m.kind === "told") return line("wait", "You sent it back with a note", t);
	if (m.kind === "retry") return t.startsWith("The checks found") || t === "Try again." ? line("wait", "Sent back to the builder") : null;
	if (m.kind === "error") return line("err", "Hit an error", t);
	if (m.kind === "info") {
		if (t.startsWith("Approval cancelled: ")) return line("wait", "An earlier yes was cancelled", capital(t.slice(20)));
		if (t.startsWith("Waiting for a free slot")) return line("wait", "Waited for a free slot");
		if (t.startsWith("Wrote a short description")) return null;
		return line("", clip(t, 200));
	}
	if (m.kind === "decision") {
		if (t === "approve") return line("ok", m.relayed ? "Your yes, passed on by an agent or script" : "You said yes", m.why);
		if (t === "allow-push") return line("ok", "You allowed the push", m.why);
		if (t === "reject") return line("err", "You rejected it", m.why);
		if (t === "not-run") return line("wait", "Browser checks not run when the yes was given", String(m.why || "").replace(/^Browser checks not run when the yes was given: /, ""));
		if (settingStopped.test(m.why || "")) return line("wait", "Approve for me did not merge it", capital(String(m.why).replace(settingStopped, "")));
		return line("wait", "A yes was held back", m.why);
	}
	if (m.kind === "gate") {
		if (t === "Review passed") return line("ok", "Review passed");
		if (t === "The checks passed") return line("ok", "Checks passed");
		if (t === "The checks did not pass") return line("err", "Checks did not pass");
		if (t.startsWith("Review found")) return line("err", t);
		if (t.startsWith("Sending ")) return line("wait", t);
		if (t.startsWith("The change clashes")) return line("wait", "Clash with main", t);
		if (t === "Updated to the latest main branch") return line("ok", "Updated to the latest main");
		if (t.endsWith(" finished")) return null;
		return last && runningNames[job.state] ? line("run", t) : null;
	}
	if (m.kind === "state") {
		if (/^needs_you \(approval\): (Waiting for GitHub|GitHub checks failed|Could not read GitHub)/.test(t)) return line("wait", "Checked, waiting on GitHub checks");
		if (t.startsWith("needs_you (approval): The pull request has a newer version")) return line("wait", "Checked, then the pull request changed");
		if (t.startsWith("needs_you (approval): " + settingWaits)) return line("wait", "Checked, Approve for me is waiting for GitHub's checks");
		if (t.startsWith("needs_you (approval)")) return line("wait", "Checked, waiting for your yes");
		if (t.startsWith("needs_you (push)")) return line("wait", "Checked, waiting for your yes to push");
		if (t.startsWith("needs_you")) {
			const what = t.startsWith("needs_you (answer)") || t.includes("a question only you can answer") ? "Stopped to ask you" : "Stopped and needs your help";
			return line("wait", what, plainly(t.replace(/^needs_you \(\w+\): /, "")));
		}
		if (t.startsWith("merged")) return line("ok", "Merged");
		if (t.startsWith("failed")) return line("err", "Failed", plainly(t.slice(8)));
		if (t.startsWith("stopped: Stopped by you")) return line("err", "You stopped it");
		if (t.startsWith("checking: The main branch moved")) return line("wait", "Main moved, so it is checked again");
		return null;
	}
	if (m.kind === "watch") return line(/^Watched \d+ minutes, all green|^Dismissed/.test(t) ? "ok" : "err", t);
	return line("", t);
}

// condense drops a line that only says again what its neighbour says.
function condense(lines) {
	const out = [];
	for (const l of lines) {
		const before = () => (out.length ? out[out.length - 1].what : "");
		const failed = before() === "Checks did not pass" || before().startsWith("Review found");
		if (l.what.startsWith("Sending ") && failed) {
			out[out.length - 1].detail = l.what.replace(/^Sending (.*) back to the builder$/, "$1 sent back to the builder");
			continue;
		}
		if ((l.what === "Checks did not pass" || l.what === "Checks passed") && before() === "Review passed") out.pop();
		if (l.what === "Checked, waiting for your yes" || l.what === "Checked, waiting on GitHub checks" || l.what.startsWith("Checked, Approve for me is waiting")) {
			while (before() === "Review passed" || before() === "Checks passed") out.pop();
		}
		if (l.what === "Main moved, so it is checked again" && before() === "An earlier yes was cancelled") continue;
		if (l.what === "Sent back to the builder" && before() === "You sent it back with a note") continue;
		out.push(l);
	}
	return out;
}

// The lines of a finished check run start with PASS, FAIL or NOT TESTED; other lines are progress, which the story tells.
function verdicts(job) {
	const out = { passed: [], failed: [], missed: [] };
	for (const line of job.checked || []) {
		if (line.startsWith("PASS  ")) out.passed.push(line.slice(6));
		else if (line.startsWith("FAIL  ")) out.failed.push(line.slice(6));
		else if (line.startsWith("NOT TESTED  ")) out.missed.push(line.slice(12));
	}
	return out;
}

// The page has buttons for what a reason tells a terminal to type; the command itself is under "For agents".
const plainly = (s) => String(s || "")
	.replace(/run `hexaship retry [^`]*` to try again/g, "press Retry to try again")
	.replace(/details are in `hexaship show [^`]*`/g, "the story below has the details")
	.replace(/Fix it by hand or run `hexaship retry [^`]*`\.?/g, "Fix it by hand, or retry with a note.")
	.replace(/[Rr]un `hexaship resume[^`]*`( to continue)?/g, (m) => (m[0] === "R" ? "Press Resume" : "press Resume"))
	.replace(/[Rr]un `hexaship retry [^`]*`/g, (m) => (m[0] === "R" ? "Retry" : "retry"));
const capital = (s) => s.charAt(0).toUpperCase() + s.slice(1);

const sentenceCase = (s) => (s === "build" ? "The build" : s === "the repo's own tests" ? "The repo's own tests" : s);

// A check line may end with the step it was on, in the checker's own notation: that goes in small print.
function split(text) {
	const at = text.indexOf(" [step ");
	return at < 0 ? [text, ""] : [text.slice(0, at), text.slice(at + 1)];
}

function item(cls, mark, text, file) {
	const span = el("span", "", text);
	if (file) span.append(el("span", "file", file));
	return el("li", cls, icon(mark), span);
}

function checkedCard(d, x) {
	const v = verdicts(d.job);
	if (!v.passed.length && !v.failed.length) return null;
	const version = d.checks_head || x.checked_version || d.job.head;
	// What a failed browser check was doing is kept, in small print.
	const failed = v.failed.map((t) => {
		const [what, step] = split(t);
		return item("err", "cross", sentenceCase(what), step);
	});
	const list = el("ul", "checks", ...failed, ...v.passed.map((t) => item("ok", "check", sentenceCase(t))));
	return card(version ? "Checked on version " + short(version) : "Checked", v.passed.length + " passed, " + v.failed.length + " failed", list);
}

const rank = (f) => (f.step === "not tested" ? 0 : f.severity === "error" ? 1 : f.severity === "warning" ? 2 : 3);

// What the change did to the tests, from the receipt. Nothing is shown when the tests were left alone.
function testsCard(d) {
	const t = d.job.receipt && d.job.receipt.test_delta;
	if (!t) return null;
	const rows = [];
	if (t.unknown) rows.push(item("err", "warn", "Could not compare the tests: " + t.unknown));
	for (const [list, cls, mark, label] of [[t.deleted, "err", "cross", "Deleted test"], [t.hidden, "err", "cross", "Test no longer runs by default"],
		[t.skips, "err", "warn", "Added skip"], [t.weakened, "err", "warn", "Fewer assertions"], [t.script, "err", "warn", "Test script"],
		[t.removed, "wait", "warn", "Removed test file"], [t.unread, "err", "warn", "Changed test file Hexaship cannot read"], [t.changed, "off", "dash", "Changed test file"],
		[t.added, "off", "dash", "New test file"]]) {
		for (const s of (list || []).slice(0, 20)) rows.push(item(cls, mark, label + ": " + s));
		if ((list || []).length > 20) rows.push(item("off", "dash", label + ": and " + (list.length - 20) + " more"));
	}
	return rows.length ? card("Tests in this change", "", el("ul", "checks", ...rows)) : null;
}

// Warnings come first. "Nothing was reported as not tested" is said only when there is nothing else to list.
function uncheckedCard(d, always) {
	const found = (d.job.open_findings || []).slice().sort((a, b) => rank(a) - rank(b));
	const warnings = found.map((f) => {
		const [what, step] = split(f.text.replace(/^FAIL +/, ""));
		return item(f.severity === "error" ? "err" : "wait", f.severity === "error" ? "cross" : "warn", what, f.file || step);
	});
	const missed = [...verdicts(d.job).missed.map(sentenceCase), ...(d.job.not_checked || []).filter((n) => !n.startsWith("Wrote a short description")).map((n) => n.replace(/^Left out: /, ""))];
	const rows = [...warnings, ...missed.map((t) => item("off", "dash", t))];
	if (!rows.length) {
		if (!always) return null;
		rows.push(item("off", "dash", "Nothing was reported as not tested."));
	}
	const from = found.every((f) => f.step === "review") ? " from the review" : " from the checks";
	const notes = found.length ? plural(found.length, "note") + from : "";
	return card("Not checked, and worth knowing", notes, el("ul", "checks", ...rows));
}

function shotsCard(d, x) {
	// Only pictures of the version being decided on.
	if (!d.shots.length || d.checks_head !== x.checked_version) return null;
	const grid = el("div", "pad shots");
	for (const s of d.shots) {
		const url = "/api/job/" + d.job.id + "/shot/" + s.file;
		const img = el("img");
		img.src = url;
		img.alt = s.name;
		const full = el("a", "", img);
		full.href = url;
		full.target = "_blank";
		full.rel = "noreferrer";
		grid.append(el("figure", "", el("div", "frame", full), el("figcaption", "", s.name)));
	}
	return card("What it looks like", "from the browser checks", grid);
}

function decideCard(title, ...body) {
	const c = card(title, "", el("div", "pad stack", ...body));
	c.classList.add("decide");
	return c;
}

const post = (id, action) => "/api/job/" + id + "/" + action;

function stopButton(job, label) { return button(label || "Stop", "", () => act(post(job.id, "stop"), {})); }

function rejectFold(job, label, size) {
	const key = job.id + ":reject";
	const why = field("textarea", key, "Why? This is recorded.");
	const go = button("Reject for good", "danger", () => act(post(job.id, "reject"), { text: why.value }, [key, key + ":open"]));
	return fold(key + ":open", [label || "Reject"], "btn danger " + (size || ""), why, go);
}

function approvalCall(job, x) {
	const version = x.checked_version;
	const key = job.id + ":approve:" + version; // a yes typed for one version is never offered for another
	const parts = [];
	// What was not tested, or why an earlier yes did not merge, is said right where the yes is typed.
	if (job.reason && job.reason !== ready) parts.push(el("div", "version", icon("warn"), el("div", "", plainly(job.reason))));
	if (job.checks) {
		parts.push(el("p", "muted", "You will be asked for a yes once GitHub's checks pass."));
		if (job.checks === "moved") parts.push(button("Check it again", "primary big full", () => act(post(job.id, "retry"), {})));
	} else if (version) {
		const warn = el("div", "version", icon("warn"), el("div", "", "You are approving version ", el("span", "mono", short(version)), ".", el("br"), "A new commit cancels this."));
		const box = field("textarea", key, "For example: yes, merge it");
		const go = needs(button("Approve and merge", "primary big full", () => act(post(job.id, "approve"), { commit: version, text: box.value }, [key])), box);
		parts.push(warn, el("div", "", el("p", "label", "Your yes, in your own words"), box, el("p", "hint", "Recorded as you typed it, with the version.")), go, localNote());
	} else {
		parts.push(el("p", "muted", "The version here is not the one that was checked, so it cannot be approved. Retry it to check it again."),
			button("Check it again", "primary big full", () => act(post(job.id, "retry"), {})));
	}
	const noteKey = job.id + ":retry";
	const note = field("textarea", noteKey, "What should change?");
	const back = needs(button("Send back with this note", "", () => act(post(job.id, "retry"), { text: note.value }, [noteKey, noteKey + ":open"])), note);
	const rest = el("div", "sep stack", el("p", "label", "Not a yes?"),
		el("div", "btns", fold(noteKey + ":open", ["Retry with a note"], "btn", note, back), stopButton(job), rejectFold(job)),
		el("p", "hint", "Reject closes the pull request for good. Stop can be resumed."));
	// No command for agents on what only the person may approve: words passed on are refused there.
	if (version && !job.checks && !job.person_only) rest.append(agentCommand(job.id + ":cmd", "hexaship approve " + job.id + " " + short(version) + ' --said "your words"'));
	parts.push(rest);
	return decideCard("Your call", ...parts);
}

// pushCall asks for the yes to push a change to the pipeline. Nothing is on GitHub yet, and this merges nothing.
function pushCall(job) {
	const version = job.head;
	const key = job.id + ":push:" + version; // a yes typed for one version is never offered for another
	const box = field("textarea", key, "For example: yes, push it");
	const go = needs(button("Allow the push", "primary big full", () => act(post(job.id, "approve"), { commit: version, text: box.value }, [key])), box);
	return decideCard("Your call",
		el("div", "version", icon("warn"), el("div", "", "This allows the push of version ", el("span", "mono", short(version)), " only.", el("br"), "A new commit asks again. Merging is asked after.")),
		el("div", "", el("p", "label", "Your yes, in your own words"), box, el("p", "hint", "Recorded as you typed it, with the version.")), go, localNote(),
		el("div", "sep stack", el("p", "label", "Not a yes?"), el("div", "btns", stopButton(job), rejectFold(job))));
}

function answerCard(d, x) {
	const job = d.job;
	const planner = x.asker === "planner";
	const key = job.id + ":answer:" + x.question;
	const box = field("textarea", key, "Say what you want in plain words");
	const go = needs(button("Send answer", "primary big", () => act(post(job.id, planner ? "answer" : "retry"), { text: box.value }, [key])), box);
	const stop = stopButton(job);
	stop.classList.add("big");
	const asked = [...d.story].reverse().find((m) => m.kind === "state" && m.text.startsWith("needs_you"));
	const c = card(planner ? "The planner asks" : "The reviewer asks", asked ? when(asked.at) : "",
		el("div", "pad stack",
			el("p", "quote", plainly(x.question)),
			el("div", "", el("p", "label", "Your answer"), box, el("p", "hint", planner ? "Goes to the planner as written, then the job is planned and built." : "Goes to the builder and the reviewer as written, then the job is built and checked again.")),
			el("div", "btns", go, stop, rejectFold(job, "Reject job", "big")),
			localNote(),
			agentCommand(job.id + ":cmd", planner ? "hexaship answer " + job.id + ' "your answer"' : "hexaship retry " + job.id + ' --note "your answer"')));
	c.classList.add("decide");
	return c;
}

function helpCall(job) {
	const parts = [];
	const resume = (cls) => button("Resume", cls, () => act(post(job.id, "resume"), {}));
	if (job.interrupted) {
		parts.push(el("p", "muted", "Its worker stopped part way. The work is kept."), resume("primary big full"),
			el("div", "btns", stopButton(job), rejectFold(job)));
	} else if (job.need === "connection") {
		parts.push(el("p", "muted", "Fix the connection as said here, then resume."), resume("primary big full"),
			el("div", "btns", stopButton(job), rejectFold(job)));
	} else {
		const key = job.id + ":retry";
		const note = field("textarea", key, "What should change?");
		const retry = button(job.state === "failed" ? "Retry" : "Retry with this note", "primary big full", () => act(post(job.id, "retry"), { text: note.value }, [key]));
		if (job.state !== "failed") needs(retry, note);
		parts.push(el("div", "", el("p", "label", "Note for the builder"), note), retry);
		if (job.state !== "failed") {
			parts.push(el("p", "hint", "Or fix it by hand, then resume."), el("div", "btns", resume(""), stopButton(job), rejectFold(job)));
		} else {
			parts.push(el("div", "btns", rejectFold(job)));
		}
	}
	if (job.pr) parts.push(el("p", "hint", "Reject closes pull request #" + job.pr + " for good."));
	parts.push(localNote(), agentCommand(job.id + ":cmd", job.next || "hexaship show " + job.id));
	return decideCard("What now", ...parts);
}

function stoppedCall(job, x) {
	if (x.rejected) return decideCard("What now", el("p", "muted", "It was rejected. To try again, start a new job."), el("code", "cmd", 'hexaship build "what you want"'));
	return decideCard("What now", el("p", "muted", "The work is kept. Resume carries on from where it stopped."),
		button("Resume", "primary big full", () => act(post(job.id, "resume"), {})),
		el("div", "btns", rejectFold(job)), localNote(), agentCommand(job.id + ":cmd", "hexaship resume " + job.id));
}

function runningCall(job) {
	const what = job.queued ? plainly(job.reason) : job.state === "merging" ? "It is being merged." : "Nothing needs you. It will ask when it is checked.";
	const stop = stopButton(job, "Stop this job");
	stop.prepend(icon("stop", 14));
	return card("Your controls", "", el("div", "pad stack", el("p", "muted", what), el("div", "btns", stop),
		el("p", "hint", "Stop keeps the work, so you can resume."), localNote(), agentCommand(job.id + ":cmd", "hexaship stop " + job.id)));
}

function modeOf(job, x) {
	if (job.interrupted) return "help";
	if (job.state === "needs_you" && job.need === "approval") return "approve";
	if (job.state === "needs_you" && job.need === "push") return "push";
	if (x.question) return "answer";
	if (job.state === "needs_you" || job.state === "failed") return "help";
	if (job.state === "merged") return "done";
	if (job.state === "stopped") return "stopped";
	return "running";
}

// ---- the job page, laid out like a pull request: a header, tabs, the conversation and a merge box

// nameWhy splits "check name: why" into its two halves; a line with no reason keeps it all as the name.
function nameWhy(text) {
	const t = String(text || "").replace(/^Left out: /, "");
	const at = t.indexOf(": ");
	return at < 0 ? [capital(sentenceCase(t)), ""] : [capital(sentenceCase(t.slice(0, at))), capital(t.slice(at + 2))];
}

function tabOf(job) { return drafts[job.id + ":tab"] || "conversation"; }

function prTabs(d, x) {
	const job = d.job, v = verdicts(job), on = tabOf(job);
	const missed = v.missed.length + (job.not_checked || []).filter((n) => n.startsWith("Left out: ")).length;
	const shots = d.shots.length && d.checks_head === x.checked_version ? d.shots.length : 0;
	const nav = el("div", "prtabs");
	const tab = (key, label, count, tone) => {
		const b = el("button", key === on ? "on" : "", label, count ? el("i", tone || "", count) : null);
		b.type = "button";
		b.addEventListener("click", () => { drafts[job.id + ":tab"] = key; draw(true); });
		nav.append(b);
	};
	tab("conversation", "Conversation");
	const checks = v.passed.length + v.failed.length + missed;
	tab("checks", "Checks", checks ? String(checks) : "", v.failed.length ? "err" : missed ? "wait" : "");
	if (shots) tab("shots", "Screenshots", String(shots));
	if (job.pr && job.pr_url && job.pr_url.startsWith("https://")) {
		const a = el("a", "", "Files changed ", icon("out", 12));
		a.href = job.pr_url + "/files";
		a.target = "_blank";
		a.rel = "noreferrer";
		nav.append(a);
	}
	return nav;
}

function prHead(d, x, mode) {
	const job = d.job;
	const h1 = el("h1", "", (job.plan && job.plan.title) || job.title, el("span", "id", job.id));
	const verb = { approve: "Hexaship wants to merge", push: "Hexaship wants to push", done: "Hexaship merged", running: "Hexaship is working on", answer: "Hexaship is working on", help: "Hexaship stopped on", stopped: x.rejected ? "You rejected" : "Hexaship stopped on" }[mode];
	const line = el("span", "", verb + " ");
	const version = mode === "approve" && x.checked_version ? x.checked_version : job.head;
	if (version) line.append("version ", el("code", "", short(version)), " ");
	if (job.branch) line.append("from ", el("code", "", job.branch));
	// GitHub's state colours: open green, merged purple, closed red; a job that needs you is amber.
	const state = mode === "done" ? "merged" : job.state === "failed" || (mode === "stopped" && x.rejected) ? "closed" : mode === "stopped" ? "draft" : mode === "help" || mode === "answer" ? "attn" : "open";
	const p = pill(Object.assign({}, x, job), true);
	p.classList.add("s-" + state);
	const row = el("div", "prsub", p, line);
	if ((mode === "approve" || mode === "push") && job.risk === "high") {
		const what = (job.touches || []).map((t) => t.replace("-", " ")).join(", ");
		row.append(el("span", "risk", icon("warn", 12), "High risk" + (what ? ": " + what : "")));
	}
	if (job.pr && job.pr_url && job.pr_url.startsWith("https://")) {
		const a = el("a", "btn", "Pull request #" + job.pr + " ", icon("out", 13));
		a.href = job.pr_url;
		a.target = "_blank";
		a.rel = "noreferrer";
		row.append(a);
	}
	return el("div", "prhead", h1, row);
}

function comment(who, cls, what, at, ...body) {
	const box = el("div", "cm " + (cls || ""), el("header", "", el("b", "", who), " " + what, at ? el("span", "at", clock(at)) : null), el("div", "body", ...body));
	return el("li", "tc", el("span", "av " + (cls || ""), who === "Hexaship" ? icon("mark", 16) : who === "You" ? "You" : who.slice(0, 2)), box);
}

function event(l, job) {
	let what = l.what;
	if (what === "Built" && job.builder) what = "Built by " + job.builder + ", in a box";
	const text = el("span", "", el("b", "", what));
	if (l.detail) text.append(el("span", "d", l.detail));
	const mark = { ok: "check", err: "cross", wait: "warn", run: "ring" }[l.tone] || "dash";
	return el("li", "te " + (l.tone || ""), el("span", "ti", icon(mark, 12)), text, el("span", "at", clock(l.at)));
}

function elapsed(since) {
	const s = Math.max(0, Math.floor((Date.now() - new Date(since).getTime()) / 1000));
	return (s < 60 ? s + "s" : Math.floor(s / 60) + "m " + (s % 60) + "s") + " so far";
}

// runningStep is the step under way, at the foot of the timeline. Its text and start come from the job's history.
function runningStep(doing) {
	const took = el("span", "d", elapsed(doing.since));
	took.dataset.since = doing.since;
	return el("li", "te run", el("span", "ti", el("span", "spin")), el("span", "", el("b", "", doing.step), took), el("span", "at", clock(doing.since)));
}

function conversation(d, x, mode) {
	const job = d.job, list = el("ol", "tl");
	const first = d.story.length ? d.story[0].at : x.created;
	const asked = el("p", "pre", job.request);
	const answers = (job.answers || []).map((a) => el("p", "muted", "Your answer: " + a));
	list.append(comment("You", "", "asked", first, asked, ...answers));
	const notes = (job.open_findings || []).filter((f) => f.step === "review");
	const noteBoxes = notes.map((f) => comment(x.reviewer || "reviewer", "note", "left a review note", null, el("p", "", f.text), f.file ? el("code", "file", f.file) : null));
	let notesPut = false;
	// With a step under way at the foot, the newest gate message is not told as running too.
	const lines = condense(d.story.map((m, i) => tell(m, job, !x.doing && i === d.story.length - 1)).filter(Boolean));
	for (const l of lines) {
		if (!notesPut && notes.length && (l.what.startsWith("Checked") || l.what.startsWith("Checks"))) { list.append(...noteBoxes); notesPut = true; }
		if (l.what === "Planned" && job.plan && job.plan.summary) {
			const steps = (job.plan.steps || []).length ? fold(job.id + ":steps", [plural(job.plan.steps.length, "step")], "", el("ol", "steps", ...job.plan.steps.map((s) => el("li", "", s)))) : null;
			list.append(comment("Hexaship", "hx", "planned it", l.at, el("p", "", job.plan.summary), steps));
			continue;
		}
		list.append(event(l, job));
		if (!notesPut && notes.length && l.what.startsWith("Review")) { list.append(...noteBoxes); notesPut = true; }
	}
	if (!notesPut) list.append(...noteBoxes);
	if (x.doing) list.append(runningStep(x.doing));
	return el("div", "", list, mergeBox(d, x, mode));
}

// The rows over the merge box: what failed, what passed, what was not checked and why, the review notes, GitHub.
function summaryRows(d, x) {
	const job = d.job, v = verdicts(job), rows = [];
	const row = (tone, mark, title, ...body) => rows.push(el("div", "mrow " + tone, el("span", "mi", icon(mark, 14)), el("div", "", el("b", "", title), ...body)));
	// A failed check's own words come from its finding ("FAIL build: ..."); "NOT TESTED" findings are the not-checked rows below.
	const found = (job.open_findings || []).filter((f) => f.step !== "review");
	const used = new Set();
	for (const t of v.failed) {
		const [what, step] = split(t);
		let [name, why] = nameWhy(what);
		const f = found.find((f) => f.text.replace(/^FAIL +/, "").startsWith(what + ": "));
		if (f) { used.add(f); if (!why) why = capital(f.text.replace(/^FAIL +/, "").slice(what.length + 2)); }
		row("err", "cross", name + " failed", why ? el("p", "", why) : null, step ? el("code", "file", step) : null);
	}
	for (const f of found.filter((f) => !used.has(f) && f.severity === "error" && !/^NOT TESTED /.test(f.text))) {
		row("err", "cross", f.text.replace(/^FAIL +/, ""), f.file ? el("code", "file", f.file) : null);
	}
	if (v.passed.length) {
		const times = {};
		const bare = (n) => n.toLowerCase().replace(/^the /, "");
		for (const c of (job.receipt && job.receipt.checks) || []) times[bare(c.name)] = c.seconds;
		row("ok", "check", plural(v.passed.length, "check") + " passed", el("ul", "names", ...v.passed.map((n) => el("li", "", capital(sentenceCase(n)), times[bare(n)] ? el("span", "", times[bare(n)].toFixed(1) + " s") : null))));
	}
	const missed = [...v.missed, ...(job.not_checked || []).filter((n) => n.startsWith("Left out: "))].map(nameWhy);
	if (missed.length) {
		row("wait", "warn", missed.length + " not checked", el("ul", "why", ...missed.map(([n, w]) => el("li", "", el("b", "", n), w ? el("span", "", w) : null))));
	}
	// Everything else the engine flags: warnings (not tested, check settings that differ, a secret taken out of the
	// pull request's text) and notes such as a check dropped or changed on your retry note.
	const more = [
		// "Not tested: X" is said once: in the not-checked rows when X is already there.
		...found.filter((f) => !used.has(f) && f.severity !== "error" && !missed.some(([n]) => f.text.toLowerCase() === "not tested: " + n.toLowerCase())).map((f) => [f.text, f.file]),
		...(job.not_checked || []).filter((n) => !n.startsWith("Left out: ") && !n.startsWith("Wrote a short description")).map((n) => [n, ""]),
	];
	if (more.length) row("wait", "warn", plural(more.length, "more thing") + " to know", el("ul", "why", ...more.map(([t, file]) => el("li", "", el("span", "", plainly(t)), file ? el("code", "file", file) : null))));
	// What the change did to the tests: deleted, skipped, weakened or no longer run is said before the yes.
	const t = job.receipt && job.receipt.test_delta;
	if (t) {
		const bad = [];
		if (t.unknown) bad.push("Could not compare the tests: " + t.unknown);
		for (const [list, label] of [[t.deleted, "Deleted test"], [t.hidden, "Test no longer runs by default"], [t.skips, "Added skip"], [t.weakened, "Fewer assertions"],
			[t.script, "Test script changed"], [t.edited, "Existing tests or helpers edited"], [t.opaque, "Removed test file, contents unknown"],
			[(t.removed || []).filter((f) => !(t.opaque || []).includes(f)), "Removed test file"], [t.unread, "Changed test file Hexaship cannot read"]]) {
			for (const name of (list || []).slice(0, 20)) bad.push(label + ": " + name);
			if ((list || []).length > 20) bad.push(label + ": and " + (list.length - 20) + " more");
		}
		if (bad.length) row("err", "warn", plural(bad.length, "change") + " to the tests", el("ul", "why", ...bad.map((b) => el("li", "", el("span", "", b)))));
		const plain = (t.changed || []).length + (t.added || []).length;
		if (plain) row("", "dash", plural(plain, "test file") + " changed or added", el("p", "", [...(t.changed || []), ...(t.added || [])].slice(0, 5).join(", ") + (plain > 5 ? ", ..." : "")));
	}
	if (d.shots.length && d.checks_head === x.checked_version) {
		const see = el("button", "linkish", "See them");
		see.type = "button";
		see.addEventListener("click", () => { drafts[job.id + ":tab"] = "shots"; draw(true); scrollTo(0, 0); });
		row("", "check", plural(d.shots.length, "screenshot") + " of version " + short(x.checked_version), el("p", "", "From the browser checks. ", see));
	}
	const notes = (job.open_findings || []).filter((f) => f.step === "review").length;
	if (notes) row("wait", "warn", plural(notes, "review note"), el("p", "", "In the conversation above."));
	if (job.checks) row(job.checks === "failed" ? "err" : "wait", job.checks === "failed" ? "cross" : "warn", waitsOn[job.checks] || "GitHub checks");
	return rows;
}

function mergeBox(d, x, mode) {
	const job = d.job;
	const call = { approve: () => approvalCall(job, x), push: () => pushCall(job), answer: () => answerCard(d, x), help: () => helpCall(job), stopped: () => stoppedCall(job, x), running: () => runningCall(job) }[mode];
	const box = el("div", "mbox");
	if (mode === "help" || mode === "stopped") {
		const text = plainly(job.reason) || "It stopped.";
		const cut = text.indexOf(". ");
		box.append(el("div", "mhead", el("b", "", cut > 0 ? text.slice(0, cut + 1) : text), cut > 0 ? el("p", "pre", text.slice(cut + 2)) : null));
	}
	box.append(...summaryRows(d, x));
	if (mode === "push" && job.reason) box.append(el("div", "mhead", el("b", "", "Why it asks"), el("p", "pre", plainly(job.reason))));
	if (mode === "done") {
		if (job.watch) box.append(el("div", "mact", el("p", "label", "After the merge"), el("p", job.watch_attention ? "said err" : "said", plainly(job.watch)),
			job.watch_attention ? el("div", "btns", button("Dismiss", "primary", () => act(post(job.id, "dismiss"), {}, []))) : null));
		if (x.yes) box.append(el("div", "mact", el("p", "label", "Your yes"), el("p", "said", x.yes.words ? "\u201c" + x.yes.words + "\u201d" : "Said at your terminal."),
			x.yes.relayed ? el("p", "hint", "Relayed: an agent or script passed it on.") : null,
			el("p", "hint", "For version ", el("span", "mono", short(x.yes.version)), ", " + when(x.yes.at) + ".")));
	} else if (call) {
		const c = call();
		const head = c.querySelector(".title-row");
		// A question keeps who asks it and when; the other panels' titles are said by the box itself.
		if (head && mode === "answer") head.classList.add("mask");
		else if (head) head.remove();
		box.append(el("div", "mact", ...c.childNodes));
	}
	const bad = mode === "help" || job.state === "failed" || x.rejected;
	return el("div", "mwrap", el("span", "av " + (bad ? "err" : mode === "done" ? "done" : mode === "stopped" ? "" : "wait"), icon(mode === "done" ? "check" : bad ? "cross" : "warn", 15)), box);
}

function sidebar(d, x) {
	const job = d.job, r = job.receipt || {};
	const side = el("aside", "prside");
	const add = (label, ...value) => { if (value.some(Boolean)) side.append(el("section", "", el("h3", "", label), ...value.filter(Boolean))); };
	const model = (s) => { const m = /\(([^)]+)\)/.exec(s || ""); return m ? m[1] : ""; };
	add("Repo", x.repo ? el("p", "", x.repo) : null);
	add("Agents", job.builder ? el("p", "", job.builder, el("small", "", "built it")) : null, x.reviewer ? el("p", "", x.reviewer, el("small", "", "reviewed it")) : null);
	add("Model", r.builder ? el("p", "", el("span", "mono", model(r.builder) || r.builder)) : null);
	const s = d.settings && d.settings.numbers;
	if (s) add("Box", el("p", "", s["box.cpus"] + " CPUs \u00b7 " + Math.round(s["box.memory_mb"] / 1024 * 10) / 10 + " GB", el("small", "", s["box.timeout_minutes"] + " min a run, from Settings")));
	const first = d.story.length ? d.story[0].at : x.created;
	const opened = d.story.find((m) => m.kind === "gate" && m.text === "Opening the pull request");
	const end = opened ? opened.at : x.updated;
	const minutes = Math.round((new Date(end) - new Date(first)) / 60000);
	if (minutes >= 0 && minutes < 1440) add("Time taken", el("p", "", minutes < 1 ? "Under a minute" : plural(minutes, "minute"), el("small", "", opened ? "request to pull request" : "so far")));
	if (job.risk) add("Risk", el("p", "", capital(job.risk) + ((job.touches || []).length ? ": " + job.touches.map((t) => t.replace("-", " ")).join(", ") : "")));
	add("Linked issue", el("p", x.ticket ? "" : "muted", x.ticket ? "#" + x.ticket : "None"));
	const version = modeOf(job, x) === "approve" && x.checked_version ? x.checked_version : job.head;
	add("Job", el("p", "mono", job.id), version ? el("p", "mono", short(version)) : null);
	return side;
}

// hostsCard allows a host the build asked for, or takes one back. Pressing the button is the person's yes: what it means
// is written above it.
function hostsCard(d) {
	const h = d.hosts, id = d.job.id;
	if (!h) return null;
	const asked = h.asked.map((a) => el("div", "stack",
		el("p", "", "The build asked for ", el("span", "mono", a.host), ". ", a.means),
		el("div", "btns", sure("Allow " + a.host, "Press again to allow " + a.host, "", id + ":allow:" + a.host,
			() => act(post(id, "allow-host"), { text: a.host })))));
	const allowed = h.allowed.map((host) => el("div", "btns", el("span", "mono", host),
		button("Take back", "", () => act(post(id, "remove-host"), { text: host }))));
	return card("Downloads allowed for " + h.repo, "", el("div", "pad stack", ...asked, ...allowed));
}

function jobView(d) {
	const job = d.job, x = d.extra, mode = modeOf(job, x);
	const back = el("a", "back", icon("back", 13), "Jobs");
	back.href = "#jobs";
	const tab = tabOf(job);
	let body;
	if (tab === "checks") body = el("div", "", ...[checkedCard(d, x), testsCard(d), uncheckedCard(d, true)].filter(Boolean));
	else if (tab === "shots") body = el("div", "", shotsCard(d, x) || el("p", "muted", "No screenshots of this version."));
	else body = conversation(d, x, mode);
	const page = el("div", "prpage", back, prHead(d, x, mode), prTabs(d, x));
	if (d.halted) page.append(haltedCard());
	page.append(el("div", "prcols", el("div", "prmain", body, hostsCard(d)), sidebar(d, x)));
	return page;
}

// ---- settings

const settingText = {
	"jobs.max_running": ["Jobs at once", "How many jobs plan, build or check at the same time. Others wait for a free slot.", ""],
	"box.cpus": ["CPUs", "For each planner, builder and reviewer box.", ""],
	"box.memory_mb": ["Memory", "For each agent box.", "MB"],
	"box.timeout_minutes": ["Time limit", "The longest one run in an agent box may take.", "min"],
	"watch.minutes": ["Watch after a merge", "How long Hexaship watches main's CI runs, deploys and health URL after a merge it made, and tells you if something goes red. 0 switches the watch off.", "min"],
	"check.memory_mb": ["Build and test memory", "For the box that builds and tests a change. 0 works it out from each repository; hexaship doctor shows the number.", "MB"],
};

const guarantees = [
	["Not tested counts as failed"],
	["A yes is for one exact commit", "A new commit cancels it."],
	["Nothing merges without your yes, unless you turned on Approve for me at a terminal", "Hexaship cannot approve its own work."],
	["Payments, sign-in, customer data and pipeline changes", "Always go to a person."],
	["Agents, builds and tests run in rootless containers", "No access to your GitHub or SSH logins, git credentials or the Hexaship folder. One exception to know: code in a claude box can read the setup token you made for it."],
	["Limited internet", "A short list of package registries, and model calls through a relay. The app under test has none."],
	["Checks come from outside the change", "A change cannot loosen its own checks or these settings."],
	["A plan goes to GitHub only if you allow it"],
	["This page listens on this computer only"],
];

const logins = [
	["own", "Your own login", ["Your gh login on this computer, for any repo you can push to", "Not limited to one repo or to an hour",
		"Pull requests are yours, so GitHub takes no review from you: someone else approves, or you merge on GitHub if the repo asks for a review"]],
	["app", "Hexaship App", ["Its own GitHub App, installed on the repos you pick", "Each job gets a one-hour login for that one repo",
		"Pull requests are the App's; your yes is posted as a review"]],
];

// changes is what differs from the saved settings.
function changes(d) {
	const out = { numbers: {}, models: {}, login: "", health: {} };
	for (const l of d.limits) {
		const v = drafts["set:" + l.key];
		if (v !== undefined && v !== String(d.numbers[l.key])) out.numbers[l.key] = v;
	}
	for (const repo of Object.keys(d.health || {})) {
		const v = drafts["health:" + repo];
		if (v !== undefined && v.trim() !== d.health[repo]) out.health[repo] = v.trim();
	}
	const newRepo = (drafts["health-new:repo"] || "").trim(), newUrl = (drafts["health-new:url"] || "").trim();
	if (newRepo || newUrl) out.health[newRepo] = newUrl;
	for (const tool of ["claude", "codex"]) {
		const v = drafts["set:" + tool];
		if (v !== undefined && v.trim() !== d.models[tool]) out.models[tool] = v.trim();
	}
	if (drafts["set:login"] && drafts["set:login"] !== d.github.login) out.login = drafts["set:login"];
	if (d.roles) {
		const picked = rolesPicked(d);
		const soulTouched = Object.keys(drafts).some((key) => /^role:\w+:soul/.test(key));
		if (soulTouched || ["planner", "builder", "reviewer"].some((k) => picked[k].tool !== d.roles[k].tool || picked[k].model !== d.roles[k].model)) out.roles = picked;
	}
	return out;
}

// ---- who does the work: a tool and a model for each role (API: GET/POST /api/settings `roles`)

const roleNames = [["planner", "Plans", "Reads the repo and writes the plan."], ["builder", "Builds", "Writes the change in its box and fixes what the checks find."], ["reviewer", "Reviews", "A second look at the change before you see it."]];
const OTHER = "__other__";

// rolesPicked is the roles as the page shows them now: the saved ones with what the person changed on top.
function rolesPicked(d) {
	const out = {};
	for (const [k] of roleNames) {
		const saved = d.roles[k];
		const tool = drafts["role:" + k + ":tool"] ?? saved.tool;
		let model = drafts["role:" + k + ":model"] ?? (tool === saved.tool ? saved.model : (d.roles.models[tool] || [{ value: "" }])[0].value);
		if (model === OTHER) model = (drafts["role:" + k + ":other"] || "").trim();
		out[k] = tool === "none" ? { tool, model: "" } : { tool, model };
		const soul = soulPicked(d, k);
		if (tool !== "none" && soul) out[k].soul = soul;
	}
	return out;
}

// ---- each role's instructions ("soul"): a ready-made one or the person's own; sent only when picked, else the saved one

const OWN = "__own__";

// soulChoice is the name shown in the picker: the draft, else the role's own saved soul, else what it works by now.
function soulChoice(d, k) {
	const draft = drafts["role:" + k + ":soul"];
	if (draft !== undefined) return draft;
	const now = (d.roles[k] && d.roles[k].soul) || (d.roles.souls_now || {})[k];
	if (!now) return "";
	return (d.roles.souls[k] || []).some((p) => p.name === now.name && p.text === now.text) ? now.name : OWN;
}

function soulPicked(d, k) {
	const draft = drafts["role:" + k + ":soul"];
	if (draft === undefined) return d.roles[k] && d.roles[k].soul ? d.roles[k].soul : null; // keep what was saved; the default stays unsent
	if (draft === OWN) {
		const saved = (d.roles[k] && d.roles[k].soul) || {};
		return { name: (drafts["role:" + k + ":soulname"] ?? saved.name ?? "").trim(), text: (drafts["role:" + k + ":soultext"] ?? saved.text ?? "").trim() };
	}
	return (d.roles.souls[k] || []).find((p) => p.name === draft) || null;
}

// ---- model lists: the kept list comes with the settings; the live one is read once when the page opens, or on Refresh

let liveLists = null;
let listsReading = false;

async function readLists(refresh) {
	if (listsReading) return;
	listsReading = true;
	draw(true);
	try {
		liveLists = (await send("/api/models", { refresh })).lists;
	} catch (e) {
		liveLists = liveLists || { failed: e.message };
	}
	listsReading = false;
	draw(true);
}

function listOf(d, tool) {
	const live = liveLists && liveLists[tool];
	return live || (d.roles.lists || {})[tool] || { choices: d.roles.models[tool] || [] };
}

// The model a tool really runs: Claude with none set runs the pinned Sonnet (core.Role.model).
const runsOn = (r) => (r.tool === "claude" && !r.model ? "claude-sonnet-5-5" : r.model);

function select(key, options, value, label) {
	const s = el("select", "in");
	s.dataset.key = key;
	s.setAttribute("aria-label", label);
	for (const [v, text] of options) {
		const o = el("option", "", text);
		o.value = v;
		o.selected = v === value;
		s.append(o);
	}
	s.disabled = busy;
	s.addEventListener("change", () => { drafts[key] = s.value; draw(true); });
	return s;
}

const toolLabel = { claude: "Claude Code", codex: "Codex", none: "The builder reviews its own work" };

function rolesCard(d) {
	const picked = rolesPicked(d);
	const body = el("div", "pad stack");
	body.append(el("p", "quote small-quote", d.roles.says));
	if (!liveLists && !listsReading) setTimeout(() => readLists(false), 0);
	const lists = ["claude", "codex"].map((t) => [t, listOf(d, t)]);
	const why = lists.filter(([, l]) => l.why).map(([t, l]) => toolLabel[t] + ": " + l.why);
	const state = listsReading ? "Reading the model lists…" : lists.every(([, l]) => l.live) ? "Model lists read from your Claude Code and Codex." : "Showing the usual models." + (why.length ? " " + why.join(" ") : "");
	const refresh = button("Refresh list", "sm", () => readLists(true));
	if (listsReading) refresh.disabled = true;
	body.append(el("div", "liststate", el("span", "muted small", state), refresh));
	for (const [k, name, what] of roleNames) {
		const p = picked[k];
		const tool = select("role:" + k + ":tool", d.roles.tools[k].map((t) => [t, toolLabel[t] || t]), p.tool, name + " tool");
		tool.addEventListener("change", () => { delete drafts["role:" + k + ":model"]; delete drafts["role:" + k + ":other"]; draw(true); });
		const row = el("div", "role", el("div", "", el("b", "", name), el("p", "", what)), el("div", "pick", tool));
		if (p.tool !== "none") {
			const list = listOf(d, p.tool);
			const choices = (list.choices || []).map((c) => [c.value, c.label]);
			const known = choices.some(([v]) => v === p.model) && drafts["role:" + k + ":model"] !== OTHER;
			const model = select("role:" + k + ":model", [...choices, [OTHER, "Another model…"]], known ? p.model : OTHER, name + " model");
			row.lastChild.append(model);
			if (!known) {
				const other = field("input", "role:" + k + ":other", "Model name, for example claude-opus-5-5");
				if (drafts["role:" + k + ":other"] === undefined) other.value = p.model;
				other.addEventListener("input", () => draw(true));
				row.lastChild.append(other);
			}
		}
		if (p.tool !== "none") {
			const presets = d.roles.souls[k] || [];
			const chosen = soulChoice(d, k);
			const pick = select("role:" + k + ":soul", [...presets.map((x) => [x.name, x.name]), [OWN, "Write your own…"]], chosen, name + " instructions");
			const box = el("div", "soul", el("p", "label", "Works by"), pick);
			if (chosen === OWN) {
				const saved = (d.roles[k] && d.roles[k].soul) || {};
				const lim = d.roles.soul_limits || { name: 40, text: 600 };
				const nm = field("input", "role:" + k + ":soulname", "A short name, for example Strict about tests");
				nm.maxLength = lim.name;
				if (drafts["role:" + k + ":soulname"] === undefined) nm.value = saved.name || "";
				const tx = field("textarea", "role:" + k + ":soultext", "What this role should always do, in a few plain lines");
				tx.maxLength = lim.text;
				if (drafts["role:" + k + ":soultext"] === undefined) tx.value = saved.text || "";
				const left = el("p", "hint", (lim.text - tx.value.length) + " characters left");
				tx.addEventListener("input", () => { left.textContent = (lim.text - tx.value.length) + " characters left"; });
				box.append(nm, tx, left);
			} else {
				const preset = presets.find((x) => x.name === chosen);
				if (preset) box.append(el("p", "hint pre", preset.text));
			}
			row.lastChild.append(box);
		}
		body.append(row);
	}
	if (picked.reviewer.tool !== "none" && picked.reviewer.tool === picked.builder.tool && runsOn(picked.reviewer) === runsOn(picked.builder)) {
		body.append(el("div", "version", icon("warn"), el("div", "", el("b", "", "The reviewer is the builder checking its own work."), " Same tool, same model: Approve for me then never merges. Pick another model or tool for a real second look.")));
	} else if (picked.reviewer.tool === "none") {
		body.append(el("div", "version", icon("warn"), el("div", "", el("b", "", "The builder reviews its own work."), " Same tool and model as the builder, so Approve for me never merges. Pick another tool or model for a real second look.")));
	}
	if (!d.roles.saved) body.append(el("p", "hint", "Nobody chose yet, so the defaults are in use."));
	return card("Who does the work", "roles", body);
}

const count = (c) => Object.keys(c.numbers).length + Object.keys(c.models).length + Object.keys(c.health).length + (c.login ? 1 : 0) + (c.roles ? 1 : 0);

async function save(d) {
	const c = changes(d);
	const numbers = {};
	for (const l of d.limits) {
		if (!(l.key in c.numbers)) continue;
		const n = Number(c.numbers[l.key]);
		if (c.numbers[l.key] === "" || !Number.isInteger(n) || (n !== l.default && n < l.min) || n > l.max) {
			say("err", "Not saved: " + l.key + " must be a whole number from " + l.min + " to " + l.max + ".");
			scrollTo(0, 0);
			return;
		}
		numbers[l.key] = n;
	}
	for (const [repo, url] of Object.entries(c.health)) {
		if (!/^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/.test(repo)) {
			say("err", "Not saved: name the repo of the health URL as owner/repo.");
			scrollTo(0, 0);
			return;
		}
		if (url && !/^https?:\/\/[^\s@/]+(\/\S*)?$/.test(url)) {
			say("err", "Not saved: the health URL for " + repo + " must start with http:// or https:// and hold no user name or password.");
			scrollTo(0, 0);
			return;
		}
	}
	if (c.login && !(drafts["set:words"] || "").trim()) {
		say("err", "Not saved: changing the login is your call, so say it in your own words.");
		scrollTo(0, 0);
		return;
	}
	if (c.roles && ["planner", "builder", "reviewer"].some((k) => c.roles[k].soul && (!c.roles[k].soul.name || !c.roles[k].soul.text))) {
		say("err", "Not saved: your own instructions need a name and some text.");
		scrollTo(0, 0);
		return;
	}
	if (c.roles && ["planner", "builder", "reviewer"].some((k) => c.roles[k].tool !== "none" && drafts["role:" + k + ":model"] === OTHER && !c.roles[k].model)) {
		say("err", "Not saved: type the model's name, or pick one from the list.");
		scrollTo(0, 0);
		return;
	}
	if (busy) return;
	busy = true;
	say("", "Saving...");
	draw(true);
	try {
		let message = "";
		if (Object.keys(numbers).length || Object.keys(c.models).length || Object.keys(c.health).length || c.roles) {
			const body = { numbers, models: c.models, health: c.health };
			if (c.roles) body.roles = c.roles;
			message = (await send("/api/settings", body)).message;
			for (const key of [...Object.keys(numbers), ...Object.keys(c.models)]) delete drafts["set:" + key];
			for (const key of Object.keys(drafts)) if (key.startsWith("role:") || key.startsWith("health:") || key.startsWith("health-new:")) delete drafts[key];
		}
		if (c.login) {
			const got = await send("/api/login", { login: c.login, text: drafts["set:words"] });
			delete drafts["set:login"];
			delete drafts["set:words"];
			message = got.message + (got.install_url ? " Install the App on your repo: " + got.install_url : "");
		}
		say("good", message);
	} catch (e) {
		say("err", e.message);
	}
	busy = false;
	shownKey = "";
	await load();
	draw(true);
	scrollTo(0, 0);
}

// Approve for me is switched on only at a terminal: the page says how, and can only switch it off. The rule it states is
// approveForMeMeans (settings.go), kept short.
function approveForMeCard(a) {
	const body = el("div", "pad stack", el("div", "",
		el("p", "", "It merges a job without asking you only when every check passed, the review found nothing, and the change stays clear of payments, sign-in, customer data, the pipeline, the database and Hexaship's own files."),
		el("p", "", "It never merges a job you rejected.")));
	const off = () => el("div", "btns", sure("Switch it off", "Press again to switch it off", "", "approve-off", () => act("/api/approve-for-me-off", {})));
	if (a.on) {
		const since = new Date(a.date).toLocaleDateString("en-GB", { day: "numeric", month: "long", year: "numeric" }) + ", " + clock(a.date);
		body.append(el("div", "", el("dl", "kv", el("dt", "", "On since"), el("dd", "", since), el("dt", "", "What you typed"), el("dd", "", a.said))), off());
	} else {
		// Off is always allowed, and it takes the "on" out of the file, which clears the warning.
		if (a.unrecorded) body.append(el("div", "version", icon("warn"), el("div", "", "The settings file says on, but it does not match a record of you switching it on, so it is off.")), off());
		body.append(el("div", "", el("p", "label", "To switch it on, open a terminal on this computer, type this line, then type yes when it asks."),
			el("code", "cmd", "hexaship settings approve-for-me on")),
			el("p", "hint", a.unrecorded ? "This page cannot switch it on." : "This page cannot switch it on. Once it is on, you can switch it off here."));
	}
	return card("Approve for me", el("span", "pill", dot(a.on ? "ok" : ""), a.on ? "On" : "Off"), body);
}

// The watch after a merge: its length, and each repo's health URL. Hexaship asks the address with one plain GET every 30
// seconds, with no cookies or credentials, and keeps only the status (API: POST /api/settings `health`).
function watchCard(d, number, state) {
	const rows = Object.keys(d.health || {}).sort().map((repo) => {
		const box = field("input", "health:" + repo, "No health URL");
		box.setAttribute("aria-label", "Health URL of " + repo);
		if (drafts["health:" + repo] === undefined) box.value = d.health[repo];
		return el("div", "field", el("div", "", el("b", "", repo), el("p", "range", el("span", "mono", "watch.health"), " \u00b7 empty takes it away")), box);
	});
	const repo = field("input", "health-new:repo", "owner/repo"), url = field("input", "health-new:url", "https://your-app.example/health");
	repo.setAttribute("aria-label", "Repo for a new health URL");
	url.setAttribute("aria-label", "New health URL");
	return card("After a merge", state,
		...d.limits.filter((l) => l.key.startsWith("watch.")).map(number),
		el("div", "pad stack", el("h3", "", "Health URL"),
			el("p", "hint", "Per repo. Without one, only CI and deploys are watched. Two answers in a row that fail or are not 2xx or 3xx go to your inbox. A redirect counts as an answer and is not followed."),
			...rows, el("div", "field", el("div", "", el("b", "", "Add one"), el("p", "range", el("span", "mono", "watch.health"))), el("div", "stack", repo, url))));
}

function settingsView(d) {
	const sub = el("p", "sub", "For this computer, kept outside every repo in ", el("span", "mono", d.file), ".");
	const page = el("div", "", el("div", "head", el("div", "", el("h1", "", "Settings"), sub)));
	if (d.problem) page.append(el("p", "banner err", "Something in the file is wrong: " + d.problem + ". The default is in use for it."));
	const main = el("div"), side = el("div");
	const inUse = (prefix) => (d.set.some((k) => k.startsWith(prefix)) ? "" : "defaults in use");

	const saveButton = button("Save changes", "primary", () => save(d));
	const refresh = () => { saveButton.disabled = busy || !count(changes(d)); };

	const number = (l) => {
		const [name, what, unit] = settingText[l.key];
		const box = field("input", "set:" + l.key);
		box.type = "number";
		box.min = Math.min(l.min, l.default); // a default of 0 means "worked out", and may be typed
		box.max = l.max;
		box.setAttribute("aria-label", name);
		if (drafts["set:" + l.key] === undefined) box.value = d.numbers[l.key];
		const range = el("p", "range", el("span", "mono", l.key), " \u00b7 " + l.min.toLocaleString("en-GB") + " to " + l.max.toLocaleString("en-GB") + " \u00b7 default " + (l.default ? l.default.toLocaleString("en-GB") : "0, worked out"));
		return el("div", "field", el("div", "", el("b", "", name), el("p", "", what), range), el("div", "num", box, el("span", "", unit)));
	};
	main.append(approveForMeCard(d.approve_for_me));
	main.append(card("Jobs", inUse("jobs."), ...d.limits.filter((l) => l.key.startsWith("jobs.")).map(number)));
	main.append(card("Agent boxes", inUse("box."), ...d.limits.filter((l) => l.key.startsWith("box.")).map(number)));
	main.append(card("Check boxes", inUse("check."), ...d.limits.filter((l) => l.key.startsWith("check.")).map(number)));
	main.append(watchCard(d, number, inUse("watch.")));
	if (d.roles) main.append(rolesCard(d));
	if (!d.roles) main.append(card("Models", inUse("models."), ...["claude", "codex"].map((tool) => {
		const box = field("input", "set:" + tool, "The tool's own");
		box.setAttribute("aria-label", tool + " model");
		if (drafts["set:" + tool] === undefined) box.value = d.models[tool];
		return el("div", "field", el("div", "", el("b", "", tool + " model"), el("p", "", "The model " + tool + " is asked for. Empty means its own default."), el("p", "range", el("span", "mono", "models." + tool))), box);
	})));

	const gh = d.github;
	const chosen = drafts["set:login"] || gh.login;
	const body = el("div", "pad stack");
	if (gh.problem) body.append(el("div", "version", icon("warn"), el("div", "", gh.problem)));
	else if (!gh.login) body.append(el("div", "version", icon("warn"), el("div", "", el("b", "", "No login chosen yet."), " Jobs stop until you choose.")));
	const options = el("div", "choice");
	for (const [value, name, points] of logins) {
		const can = value === "own" || gh.app_saved;
		const radio = el("input", "radio");
		radio.type = "radio";
		radio.name = "login";
		radio.checked = chosen === value;
		radio.disabled = !can;
		radio.dataset.key = "login-" + value;
		radio.setAttribute("aria-label", name);
		const opt = el("div", "opt " + (chosen === value ? "on" : "") + (can ? "" : " off"), el("h3", "", radio, name), el("ul", "", ...points.map((p) => el("li", "", p))));
		if (value === "app" && gh.app_saved) opt.append(el("p", "small saved", dot("ok"), el("b", "", gh.app_name || "The App"), " is saved"));
		if (value === "app" && !gh.app_saved) opt.append(el("p", "small saved", "No App is saved yet. Create one by running this in your repo:"), el("code", "cmd", "hexaship init --github app"));
		if (can) {
			opt.addEventListener("click", () => {
				drafts["set:login"] = value;
				draw(true);
			});
		}
		options.append(opt);
	}
	body.append(options);
	if (!gh.app_saved) {
		body.append(el("div", "", el("h3", "", "What the command does"), el("ol", "steps",
			el("li", "", "GitHub opens in your browser with a private app filled in. You confirm it there."),
			el("li", "", "Hexaship saves the app key in its own folder, readable only by you."),
			el("li", "", "You install the app on the repos you want it to change.")),
			el("p", "hint", "The app asks for: contents, pull requests and issues (read and write), metadata (read).")));
	}
	if (gh.login && !d.set.includes("github.login")) {
		body.append(el("p", "hint", "In use: the App, because one is saved and ", el("span", "mono", "github.login"), " is not set."));
	}
	if (chosen !== gh.login) {
		body.append(el("div", "", el("p", "label", "Changing the login is your call. Say it in your own words."), field("input", "set:words", "For example: use my own login from now on")));
	}
	main.append(card("GitHub login", "github.login", body));
	main.append(memoryCard());
	main.append(el("div", "save", el("span", "muted small", "Missing or out-of-range values mean the default."), el("span", "right", saveButton)));

	side.append(card("Guarantees", "fixed, not settings", el("ul", "facts", ...guarantees.map(([what, more]) => {
		const text = el("div", "", el("b", "", what));
		if (more) text.append(el("span", "", more));
		return el("li", "", icon("lock", 14), text);
	}))), localNote());
	const cols = el("div", "cols settings", main, side);
	cols.addEventListener("typed", refresh);
	refresh();
	page.append(cols);
	return page;
}

// ---- project memory: notes Hexaship keeps and hands to the agents as data (API: /api/memory, /memory/settings, /memory/text)

const mem = { repos: null, repo: "", data: null, reading: false, error: "" };

async function readMemory(repo) {
	if (mem.reading) return;
	mem.reading = true;
	try {
		if (mem.repos === null) {
			const jobs = (await get("/api/jobs")).jobs || [];
			mem.repos = [...new Set(jobs.map((j) => j.repo).filter(Boolean))].sort();
			if (!mem.repo) mem.repo = mem.repos[0] || "";
		}
		if (repo !== undefined) mem.repo = repo;
		mem.data = await get("/api/memory" + (mem.repo ? "?repo=" + encodeURIComponent(mem.repo) : ""));
		mem.error = "";
	} catch (e) {
		mem.error = e.message;
	}
	mem.reading = false;
	draw(true);
}

async function memorySend(path, body, forget) {
	if (busy) return;
	busy = true;
	say("", "Saving...");
	draw(true);
	try {
		say("good", (await send(path, body)).message);
		for (const k of forget || []) delete drafts[k];
	} catch (e) {
		say("err", e.message);
	}
	busy = false;
	mem.data = null;
	await readMemory();
}

// seg is a row of buttons where one is on; pressing another sends it at once.
function seg(options, value, press) {
	const row = el("div", "seg");
	for (const [v, label] of options) {
		const b = button(label, v === value ? "on" : "", () => { if (v !== value) press(v); });
		b.setAttribute("aria-pressed", String(v === value));
		row.append(b);
	}
	return row;
}

function notesBox(key, title, what, view, save) {
	const box = el("div", "notes");
	box.append(el("div", "", el("b", "", title), el("p", "", what), view.path ? el("p", "range", el("span", "mono", view.path)) : null));
	if (view.problem) box.append(el("div", "version", icon("warn"), el("div", "", capital(view.problem) + ".")));
	if (!view.path) return box;
	const area = field("textarea", key, "");
	if (drafts[key] === undefined) area.value = view.text || "";
	area.maxLength = view.cap || 57344;
	area.classList.add("mono", "tall");
	const size = el("p", "hint", "");
	const count = () => {
		const n = new TextEncoder().encode(area.value).length;
		size.textContent = (n / 1024).toFixed(1) + " KB of " + Math.round((view.cap || 57344) / 1024) + " KB";
	};
	count();
	const go = button("Save notes", "primary", () => save(area.value));
	const changed = () => { go.disabled = busy || area.value === (view.text || ""); };
	area.addEventListener("input", () => { count(); changed(); });
	changed();
	box.append(area, el("div", "btns", go, size), el("p", "hint", "Never put a password, token or key here: notes with one are not given to any agent."));
	return box;
}

function memoryCard() {
	if (!mem.data && !mem.reading && !mem.error) setTimeout(() => readMemory(), 0);
	const body = el("div", "pad stack");
	body.append(el("p", "muted", "Hexaship keeps plain notes from each job (what you rejected, notes you sent back, what the review found) and hands them to the planner and builder as background. The reviewer gets only what you wrote yourself. No rule that decides what merges reads them."));
	if (mem.error) body.append(el("p", "banner err", "Could not read the notes: " + mem.error));
	const m = mem.data;
	if (!m) {
		body.append(el("p", "muted", "Reading…"));
		return card("Project memory", "memory", body);
	}
	const g = m.global || {};
	body.append(el("div", "field mem", el("div", "", el("b", "", "Every repo"), el("p", "", "Unless a repo has its own setting.")),
		el("div", "pick", seg([[true, "On"], [false, "Off"]], g.on, (v) => memorySend("/api/memory/settings", { on: v })),
			seg([["home", "Kept on this computer"], ["repo", "Kept in the repo"]], g.where, (v) => memorySend("/api/memory/settings", { where: v })))));
	if (mem.repos && mem.repos.length) {
		const pick = el("select", "in");
		pick.setAttribute("aria-label", "Repo");
		for (const r of mem.repos) {
			const o = el("option", "", r);
			o.value = r;
			o.selected = r === mem.repo;
			pick.append(o);
		}
		pick.addEventListener("change", () => { mem.data = null; readMemory(pick.value); });
		body.append(el("div", "field mem", el("div", "", el("b", "", "This repo"), pick,
			el("p", "", m.where === "repo" ? "In the repo: .hexaship/memory/notes.md, ignored by git until you delete its .gitignore to share the notes." : "On this computer, in Hexaship's own folder.")),
			el("div", "pick", seg([[true, "On"], [false, "Off"]], m.on, (v) => memorySend("/api/memory/settings", { repo: mem.repo, on: v })),
				seg([["home", "Kept on this computer"], ["repo", "Kept in the repo"]], m.where, (v) => memorySend("/api/memory/settings", { repo: mem.repo, where: v })))));
	} else {
		body.append(el("p", "hint", "No repo has run a job yet, so there are no project notes to show."));
	}
	if (m.project) {
		body.append(notesBox("mem:project:" + mem.repo, "Notes for " + mem.repo, "Your own lines go under “Your notes”; Hexaship adds dated lines under “Learned”.", m.project,
			(text) => memorySend("/api/memory/text", { repo: mem.repo, text }, ["mem:project:" + mem.repo])));
	}
	if (m.person) {
		body.append(notesBox("mem:person", "About you", "Kept on this computer only, never in a repo. Your own notes sent back with a retry land here too.", m.person,
			(text) => memorySend("/api/memory/text", { person: true, text }, ["mem:person"])));
	}
	return card("Project memory", m.on ? "on" : "off", body);
}

// ---- reading and drawing

function route() {
	const hash = location.hash;
	if (hash === "#settings") return { view: "settings", path: "/api/settings" };
	if (hash.startsWith("#/job/")) {
		const id = hash.slice(6);
		return jobID.test(id) ? { view: "job", path: "/api/job/" + id } : { view: "none" };
	}
	return { view: "jobs", path: "/api/jobs" };
}

async function get(path) {
	let res;
	try {
		res = await fetch(path, { cache: "no-store" });
	} catch {
		throw new Error("Check that hexaship dashboard is still running");
	}
	const body = await res.json().catch(() => ({ error: "the read failed (" + res.status + ")" }));
	if (!res.ok || body.error) throw new Error(body.error || "the read failed (" + res.status + ")");
	return body;
}

// draw replaces the view when its data changed, or a minute passed (ages), and keeps the cursor where it was.
function draw(force) {
	if (!data) return;
	const now = JSON.stringify(data) + Math.floor(Date.now() / 60000);
	if (!force && shownKey === now) return;
	shownKey = now;
	const view = document.getElementById("view");
	const at = document.activeElement;
	const key = at && view.contains(at) ? at.dataset.key : "";
	const from = key && at.selectionStart, to = key && at.selectionEnd;
	const r = route();
	document.body.classList.add("gh");
	view.replaceChildren(r.view === "settings" ? settingsView(data) : r.view === "job" ? jobView(data) : jobsView(data));
	if (key) {
		const again = view.querySelector('[data-key="' + CSS.escape(key) + '"]');
		if (again) {
			again.focus({ preventScroll: true });
			if (typeof from === "number") again.setSelectionRange(from, to);
		}
	}
	document.title = r.view === "job" ? data.job.title + " | Hexaship" : (r.view === "settings" ? "Settings" : "Jobs") + " | Hexaship";
}

function report(e) {
	const error = document.getElementById("error");
	error.textContent = e ? "Could not refresh: " + e.message.replace(/[. ]+$/, "") + ". What you see may be old." : "";
	error.hidden = !e;
}

function badge(jobs) {
	const n = jobs.filter((j) => groupOf(j) === "waiting").length;
	const count = document.getElementById("count");
	count.textContent = String(n);
	count.hidden = !n;
}

async function load() {
	const r = route(), mine = generation;
	if (!r.path) return;
	const turn = ++loads;
	try {
		const [got, list, settings] = await Promise.all([get(r.path), r.view === "jobs" ? null : get("/api/jobs"), r.view === "job" ? get("/api/settings").catch(() => null) : null]);
		if (settings) got.settings = settings;
		if (mine !== generation || turn !== loads) return; // the person has moved on, or a newer read was sent
		badge((list || got).jobs);
		data = got;
		draw(false);
		report(null);
	} catch (e) {
		if (mine !== generation || turn !== loads) return;
		if (!data) document.getElementById("view").replaceChildren(el("p", "none", "This could not be read."));
		report(e);
	}
}

function move() {
	generation++;
	data = null;
	shownKey = "";
	const r = route();
	document.getElementById("view").replaceChildren(el("p", r.path ? "loading" : "none", r.path ? "Reading..." : "That is not a job id."));
	for (const [id, on] of [["tab-jobs", r.view !== "settings"], ["tab-settings", r.view === "settings"]]) {
		const tab = document.getElementById(id);
		tab.classList.toggle("on", on);
		if (on) tab.setAttribute("aria-current", "page");
		else tab.removeAttribute("aria-current");
	}
	say("", "");
	report(null);
	scrollTo(0, 0);
	load();
}

async function again() {
	// A job page is read during an action too: the merge a press started shows its steps.
	if ((!busy || route().view === "job") && !document.hidden) await load();
	setTimeout(again, 5000);
}

// open trades the printed link's one-time key for this run's token, and takes the key out of the address bar and history.
let openFailed = "";

async function open() {
	if (!location.hash.startsWith("#key=")) return;
	openFailed = ""; // an earlier link's failure is not this one's
	const m = /^#key=([0-9a-f]{64})$/.exec(location.hash);
	history.replaceState(null, "", location.pathname + location.search + "#jobs");
	if (!m) {
		openFailed = "This link is not complete. Copy the whole link hexaship dashboard printed.";
		return;
	}
	try {
		const res = await fetch("/api/open", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ key: m[1] }) });
		const got = await res.json().catch(() => ({}));
		if (!res.ok || !got.token) throw new Error(got.error || "");
		token = got.token;
		storeToken(token);
	} catch (e) {
		openFailed = e.message || "This link did not open the dashboard. Stop hexaship dashboard and start it again for a new link.";
	}
}

setInterval(() => { // the time on a running step moves between reads
	for (const n of document.querySelectorAll("[data-since]")) n.textContent = elapsed(n.dataset.since);
}, 1000);

document.getElementById("addr").textContent = location.host;
open().then(() => {
	addEventListener("hashchange", () => { // a new link pasted into this tab
		if (location.hash.startsWith("#key=")) open().then(() => { move(); if (openFailed) say("err", openFailed); openFailed = ""; });
		else move();
	});
	move();
	if (openFailed) say("err", openFailed);
	setTimeout(again, 5000);
});
