// Headless Chrome benchmark of the code city pages. Usage: node bench.mjs <base-url> [runs]
// v1 (default): PAGE=index.html FILES=city.arrow,city4.arrow, steps orbit,picks,throughput.
// v2: PAGE=city2.html STEPS=orbit,picks,throughput,play,shots,record; the time-lapse page reads
// its own files, so FILES is ignored. SHOTS is where screenshots and the clip go; MIME picks
// the recorder format (default WebM VP9; the page itself prefers MP4 when the browser has it).
import puppeteer from 'puppeteer-core';
import { writeFileSync } from 'node:fs';

const base = process.argv[2] || 'http://127.0.0.1:8765/';
const runs = Number(process.argv[3] || 3);
const chrome = process.env.CHROME || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome';
const PAGE = process.env.PAGE || 'index.html';
const v2 = PAGE !== 'index.html';
const STEPS = (process.env.STEPS || 'orbit,picks,throughput').split(',');
const SHOTS = process.env.SHOTS || '.';
const [VW, VH] = (process.env.VIEW || '1280x800').split('x').map(Number);
const q = (a, p) => { const s = [...a].sort((x, y) => x - y); return s[Math.min(s.length - 1, Math.floor(p * s.length))]; };
const r1 = (x) => Math.round(x * 10) / 10;
const fps = (d) => r1(1000 / (d.reduce((a, b) => a + b, 0) / d.length));

const launch = () => puppeteer.launch({
  executablePath: chrome, headless: true, protocolTimeout: 300000,
  args: ['--use-angle=metal', '--enable-gpu', '--ignore-gpu-blocklist', `--window-size=${VW},${VH}`, '--autoplay-policy=no-user-gesture-required'],
});

// Screenshots of the time-lapse: each is a state for city.set, plus an optional close-up.
const SCENES = [
  { name: 'city2-day', set: { week: 1e6, tod: 0.6, cam: [-160, 560, 1240], target: [500, 0, 470] } },
  { name: 'city2-night', set: { week: 1e6, tod: 0.93, cam: [-60, 330, 1020], target: [500, 0, 470] } },
  { name: 'city2-2014', set: { week: 334, tod: 0.7, cam: [-120, 470, 1100], target: [500, 0, 470] } },
  { name: 'city2-closeup', set: { tod: 0.75 }, play: { from: 900, weeks: 30 }, closeUp: true },
];

const results = [];
for (const file of v2 ? [''] : (process.env.FILES || 'city.arrow,city4.arrow').split(',')) {
  for (let run = 0; run < runs; run++) {
    const browser = await launch(); // a fresh profile per run: cold shader and HTTP caches
    const page = await browser.newPage();
    await page.setCacheEnabled(false);
    await page.setViewport({ width: VW, height: VH, deviceScaleFactor: Number(process.env.DPR || 1) });
    page.on('pageerror', (e) => console.error('pageerror', e.message));
    page.on('console', (m) => m.type() === 'error' && console.error('console', m.text()));
    await page.goto(`${base}${PAGE}?f=${file}${process.env.QUERY || ''}`);
    await page.waitForFunction('window.city', { timeout: 60000 });
    const info = await page.evaluate(() => ({ n: city.n, marks: city.marks, bytes: city.bytes, gpu: city.gpu, state: city.state?.() }));
    const m = info.marks;
    const row = { page: PAGE, file, run, boxes: info.n, gpu: info.gpu, fetch_ms: r1(m.fetch), decode_ms: r1(m.decode - m.fetch),
      buffers_ms: r1(m.buffers - m.decode), render_ms: r1(m.render - m.mesh), first_frame_ms: r1(m.frame) };
    if (!v2) Object.assign(row, { bounds_ms: r1(m.bounds - m.buffers), context_ms: r1(m.mesh - m.bounds) });
    else Object.assign(row, { mesh_ms: r1(m.mesh - m.buffers), standing: info.state.standing });
    if (STEPS.includes('orbit')) {
      const o = await page.evaluate(() => city.orbit(5000));
      Object.assign(row, { frames: o.deltas.length, dt_p50: r1(q(o.deltas, 0.5)), dt_p95: r1(q(o.deltas, 0.95)), fps: fps(o.deltas) });
      if (o.costs) Object.assign(row, { render_p50: r1(q(o.costs, 0.5)), render_p95: r1(q(o.costs, 0.95)) });
    }
    if (STEPS.includes('picks')) {
      const p = await page.evaluate(() => city.picks(200));
      Object.assign(row, { pick_p50: r1(q(p.times, 0.5)), pick_p95: r1(q(p.times, 0.95)), pick_hits: p.hits });
    }
    if (STEPS.includes('throughput')) row.unthrottled_ms_per_frame = Math.round((await page.evaluate(() => city.throughput(300))) * 100) / 100;
    if (STEPS.includes('play')) {
      // the whole history in 18 s at a year per second, camera flying
      const p = await page.evaluate(() => city.play(18000, { from: 0, speed: 52 }));
      Object.assign(row, { play_frames: p.deltas.length, play_fps: fps(p.deltas), play_dt_p95: r1(q(p.deltas, 0.95)), play_dt_max: r1(Math.max(...p.deltas)), play_week: p.week });
    }
    if (run === 0 && !v2) await page.screenshot({ path: `${SHOTS}/${file.replace('.arrow', '')}.png` });
    if (run === 0 && STEPS.includes('shots')) {
      for (const s of SCENES) {
        if (s.play) { await page.evaluate((p) => city.set({ week: p.from }), s.play); await page.evaluate((p) => city.play(p.weeks * 1000 / 13, { from: p.from, speed: 13, fly: false }), s.play); }
        const st = await page.evaluate((x) => city.set(x), s.set);
        if (s.closeUp) row.closeup = await page.evaluate(() => city.closeUp());
        await page.evaluate(() => new Promise((r) => setTimeout(r, 1200)));
        await page.screenshot({ path: `${SHOTS}/${s.name}.png` });
        row[`shot_${s.name}`] = `${st.date}, ${st.standing} buildings, ${st.cranes} cranes`;
      }
    }
    if (run === 0 && STEPS.includes('record')) {
      for (const [w, h] of (process.env.RECORD || '1920x1080').split(',').map((s) => s.split('x').map(Number))) {
        const r = await page.evaluate((w, h, s, mime) => city.record({ w, h, seconds: s, download: false, mime }), w, h, Number(process.env.SECONDS || 32), process.env.MIME || 'video/webm;codecs=vp9');
        const ext = r.mime.includes('mp4') ? 'mp4' : 'webm', size = 1 << 20, parts = [];
        for (let i = 0; i * size < r.bytes; i++) parts.push(Buffer.from(await page.evaluate((i, s) => city.chunk(i, s), i, size), 'base64'));
        const out = `${SHOTS}/go-timelapse${w < h ? '-vertical' : ''}.${ext}`;
        writeFileSync(out, Buffer.concat(parts));
        row[`record_${w}x${h}`] = { out, mime: r.mime, bytes: r.bytes, fps: r1(r.fps) };
      }
    }
    console.log(JSON.stringify(row));
    results.push(row);
    await browser.close();
  }
}
