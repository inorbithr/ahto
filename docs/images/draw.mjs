// Draws the pictures at the top of the README: each one for light and dark, wide and narrow.
//   node docs/images/draw.mjs           writes the .svg files beside this one
//   node docs/images/draw.mjs --check   says whether they are up to date
import { box, cards, line, mark, mono, save, svg, text, tree } from "./picture.mjs";

// The banner: the mark, what ahto is, and three tables of the lake with the question each one answers.
const lake = {
  head: "your repository, as tables",
  rows: [
    ["commits", "who changed it, and why"],
    ["symbols", "what it is"],
    ["calls", "who needs it"],
  ],
};
const headline = (x, y, c) => [
  text(x, y, "Code and history,", { size: 32, fill: c.ink, weight: 700, space: -0.9 }),
  text(x, y + 40, "one call away", { size: 32, fill: c.ink, weight: 700, space: -0.9 }),
];
const banner = {
  wide: (c) => svg(960, 210, "ahto: code and history, one call away", [
    mark(-8, 44, 104, c), headline(112, 96, c), line("M438 34V176", c.line), tree(500, 44, c, { ...lake, gap: 40, size: 17, column: 160 }),
  ]),
  narrow: (c) => svg(480, 340, "ahto: code and history, one call away", [
    mark(24, 20, 100, c), headline(142, 70, c), tree(20, 170, c, { ...lake, gap: 44, size: 19, column: 172 }),
  ]),
};

// The scene: one question about a function of a public repository, github.com/golang/example. Every word in it is
// from the answers of the release named in atlas/studies/0020, shortened, never made up.
const quote = ["We want to revive", "golang.org/x/example as a", "test case for an", "experiment with a 'gonew'", "command."];
const about =
  "One question about the function String of github.com/golang/example. The agent calls explain_symbol once. The answer: " +
  "main calls it in hello/hello.go, line 68, and two tests use it. Russ Cox changed it last, on 2023-07-28, and that commit says why. " +
  "A second call, relevant_tests, gives the command that tests it.";
const scene = cards([
  ["The agent asks once", (x, y, c) => [
    text(x, y, "explain_symbol", { fill: c.ink, family: mono }),
    text(x, y + 20, "  name: String", { fill: c.ink, family: mono }),
    text(x, y + 56, "What is it, who needs it", { fill: c.faint }),
    text(x, y + 74, "and why is it there?", { fill: c.faint }),
    text(x, y + 92, "One answer, 16 rows.", { fill: c.faint }),
  ]],
  ["Who needs it", (x, y, c) => [
    text(x, y, "caller", { fill: c.faint, family: mono }),
    text(x + 60, y, "main", { fill: c.ink, family: mono }),
    text(x, y + 20, "hello/hello.go:68", { fill: c.ink, family: mono }),
    text(x, y + 56, "test", { fill: c.faint, family: mono }),
    text(x + 60, y + 56, "ExampleString", { fill: c.ink, family: mono }),
    text(x, y + 76, "test", { fill: c.faint, family: mono }),
    text(x + 60, y + 76, "TestString", { fill: c.ink, family: mono }),
  ]],
  ["Why it is there", (x, y, c) => [
    text(x, y - 6, "Russ Cox, 2023-07-28", { fill: c.faint }),
    box(x - 4, y + 6, 3, 88, { fill: c.amber, r: 1.5 }),
    quote.map((s, i) => text(x + 8, y + 17 + i * 18, s, { fill: c.ink })),
  ]],
  ["What to test", (x, y, c) => [
    text(x, y, "go test ./hello/reverse", { fill: c.ink, family: mono }),
    text(x, y + 20, "  -run '^TestString$'", { fill: c.ink, family: mono }),
    text(x, y + 56, "A second call,", { fill: c.faint }),
    text(x, y + 74, "relevant_tests, gives the", { fill: c.faint }),
    text(x, y + 92, "command for each test.", { fill: c.faint }),
  ]],
], about);

save({ banner, scene });
