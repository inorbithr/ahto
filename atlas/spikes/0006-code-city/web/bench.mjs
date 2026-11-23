// Headless Chrome benchmark of the code city page. Usage: node bench.mjs <base-url> [runs]
import puppeteer from 'puppeteer-core';

const base = process.argv[2] || 'http://127.0.0.1:8765/';
const runs = Number(process.argv[3] || 3);
const chrome = process.env.CHROME || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome';
const q = (a, p) => { const s = [...a].sort((x, y) => x - y); return s[Math.min(s.length - 1, Math.floor(p * s.length))]; };
const r1 = (x) => Math.round(x * 10) / 10;

const launch = () => puppeteer.launch({
  executablePath: chrome, headless: true,
  args: ['--use-angle=metal', '--enable-gpu', '--ignore-gpu-blocklist', '--window-size=1280,800'],
});
const results = [];
for (const file of (process.env.FILES || 'city.arrow,city4.arrow').split(',')) {
  for (let run = 0; run < runs; run++) {
    const browser = await launch(); // a fresh profile per run: cold shader and HTTP caches
    const page = await browser.newPage();
    await page.setCacheEnabled(false);
    await page.setViewport({ width: 1280, height: 800, deviceScaleFactor: Number(process.env.DPR || 1) });
    page.on('pageerror', (e) => console.error('pageerror', e.message));
    await page.goto(`${base}index.html?f=${file}`);
    await page.waitForFunction('window.city', { timeout: 60000 });
    const info = await page.evaluate(() => ({ n: city.n, marks: city.marks, bytes: city.bytes, gpu: city.gpu }));
    const orbit = await page.evaluate(() => city.orbit(5000));
    const picks = await page.evaluate(() => city.picks(200));
    const tput = await page.evaluate(() => city.throughput(300));
    if (run === 0) await page.screenshot({ path: `${process.env.SHOTS || '.'}/${file.replace('.arrow', '')}.png` });
    const m = info.marks;
    const row = {
      file, run, boxes: info.n, gpu: info.gpu,
      fetch_ms: r1(m.fetch), decode_ms: r1(m.decode - m.fetch), buffers_ms: r1(m.buffers - m.decode), bounds_ms: r1(m.bounds - m.buffers), context_ms: r1(m.mesh - m.bounds),
      render_ms: r1(m.render - m.mesh), first_frame_ms: r1(m.frame),
      frames: orbit.deltas.length, dt_p50: r1(q(orbit.deltas, 0.5)), dt_p95: r1(q(orbit.deltas, 0.95)),
      fps: r1(1000 / (orbit.deltas.reduce((a, b) => a + b, 0) / orbit.deltas.length)),
      render_p50: r1(q(orbit.costs, 0.5)), render_p95: r1(q(orbit.costs, 0.95)), unthrottled_ms_per_frame: Math.round(tput * 100) / 100,
      pick_p50: r1(q(picks.times, 0.5)), pick_p95: r1(q(picks.times, 0.95)), pick_hits: picks.hits,
    };
    console.log(JSON.stringify(row));
    results.push(row);
    await browser.close();
  }
}
