// Renders public/favicon.svg to the PNG icons the manifest references. The SVG is the source of
// truth (a placeholder mark until real branding exists); the PNGs are committed output.
// Run: pnpm render:icons
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { Resvg } from "@resvg/resvg-js";

const source = new URL("../public/favicon.svg", import.meta.url);
const outDir = new URL("../public/icons/", import.meta.url);

const jobs = [
  ["icon-192.png", 192],
  ["icon-512.png", 512],
  ["apple-touch-icon.png", 180],
];

await mkdir(outDir, { recursive: true });
const svg = await readFile(source, "utf8");
for (const [name, size] of jobs) {
  const png = new Resvg(svg, { fitTo: { mode: "width", value: size } }).render().asPng();
  await writeFile(new URL(name, outDir), png);
  process.stdout.write(`icons/${name}  ${String(size)}px  ${String(png.byteLength)} bytes\n`);
}
