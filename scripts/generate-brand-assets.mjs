import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const { chromium } = createRequire(path.join(root, "frontend/package.json"))("@playwright/test");

const TILE = "#06363b";
const source = readFileSync(path.join(root, "assets/brand/pullcrew.svg"), "utf8");
const mark = source.slice(source.indexOf("<g "), source.search(/<metadata|<\/svg>/));
const oneColour = (colour) => mark.replace(/#[0-9a-f]{6}/gi, colour);
const cup = (x) =>
	`<g transform="translate(${x} 0)" fill="none" stroke="#000" stroke-width="7" stroke-linecap="round" stroke-linejoin="round"><path d="M14 44H62V68Q62 82 48 82H28Q14 82 14 68Z"/><path d="M62 50H70Q80 50 80 60T70 70H62"/><path d="M27 20V30M38 20V30M49 20V30"/></g>`;
const svg = (viewBox, body) => `<svg xmlns="http://www.w3.org/2000/svg" viewBox="${viewBox}">${body}</svg>`;
const place = (scale, body = mark) => `<g transform="translate(50 50) scale(${scale}) translate(-50 -50)">${body}</g>`;
const tile = (body, radius = 0) => `<rect width="100" height="100" rx="${radius}" fill="${TILE}"/>${body}`;

const appIcon = svg("0 0 100 100", tile(place(0.92), 24));
const macIcon = svg(
	"0 0 1024 1024",
	`<defs><filter id="shadow" x="-20%" y="-20%" width="140%" height="140%"><feDropShadow dx="0" dy="10" stdDeviation="10" flood-opacity=".3"/></filter></defs><g filter="url(#shadow)"><rect x="100" y="100" width="824" height="824" rx="186" fill="${TILE}"/></g><g transform="translate(100 100) scale(8.24)">${place(0.92)}</g>`,
);
const devIcon = macIcon.replace(
	"</svg>",
	`<rect x="292" y="800" width="440" height="180" rx="90" fill="#ff7657"/><text x="512" y="928" text-anchor="middle" font-family="sans-serif" font-weight="800" font-size="120" fill="#2a0b03">DEV</text></svg>`,
);

const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined });
const page = await browser.newPage();

async function render(markup, width, height = width) {
	await page.setViewportSize({ width, height });
	await page.setContent(`<style>*{margin:0}svg{display:block;width:${width}px;height:${height}px}</style>${markup}`);
	return page.screenshot({ omitBackground: true });
}

function write(file, data) {
	const target = path.join(root, file);
	mkdirSync(path.dirname(target), { recursive: true });
	writeFileSync(target, data);
	console.log(`wrote ${file}`);
}

const png = async (file, markup, width, height) => write(file, await render(markup, width, height));

async function argb(markup, size) {
	const image = (await render(markup, size)).toString("base64");
	const pixels = await page.evaluate(async ([data, side]) => {
		const picture = new Image();
		picture.src = `data:image/png;base64,${data}`;
		await picture.decode();
		const context = Object.assign(document.createElement("canvas"), { width: side, height: side }).getContext("2d");
		context.drawImage(picture, 0, 0);
		return [...context.getImageData(0, 0, side, side).data];
	}, [image, size]);
	const out = [...Buffer.from("ARGB")];
	for (const channel of [3, 0, 1, 2]) {
		const bytes = pixels.filter((_, index) => index % 4 === channel);
		for (let at = 0; at < bytes.length; at += 128) {
			const run = bytes.slice(at, at + 128);
			out.push(run.length - 1, ...run);
		}
	}
	return Buffer.from(out);
}

async function icns() {
	const chunks = [];
	for (const [type, size] of [["ic04", 16], ["ic05", 32], ["ic07", 128], ["ic08", 256], ["ic09", 512], ["ic10", 1024], ["ic11", 32], ["ic12", 64], ["ic13", 256], ["ic14", 512]]) {
		const image = type === "ic04" || type === "ic05" ? await argb(macIcon, size) : await render(macIcon, size);
		const header = Buffer.alloc(8);
		header.write(type, 0, "latin1");
		header.writeUInt32BE(image.length + 8, 4);
		chunks.push(header, image);
	}
	const body = Buffer.concat(chunks);
	const header = Buffer.alloc(8);
	header.write("icns", 0, "latin1");
	header.writeUInt32BE(body.length + 8, 4);
	return Buffer.concat([header, body]);
}

async function ico() {
	const sizes = [16, 20, 24, 32, 40, 48, 64, 128, 256];
	const images = [];
	for (const size of sizes) images.push(await render(appIcon, size));
	const header = Buffer.alloc(6 + 16 * sizes.length);
	header.writeUInt16LE(1, 2);
	header.writeUInt16LE(sizes.length, 4);
	let offset = header.length;
	images.forEach((image, index) => {
		const at = 6 + 16 * index;
		header[at] = header[at + 1] = sizes[index] % 256;
		header.writeUInt16LE(1, at + 4);
		header.writeUInt16LE(32, at + 6);
		header.writeUInt32LE(image.length, at + 8);
		header.writeUInt32LE(offset, at + 12);
		offset += image.length;
	});
	return Buffer.concat([header, ...images]);
}

const tray = svg("4 4 92 92", oneColour("#000"));
const trayAwake = svg("0 0 180 100", `<g transform="translate(-4 -4) scale(1.08)">${oneColour("#000")}</g>${cup(92)}`);

write("frontend/assets/icon.icns", await icns());
write("frontend/assets/icon.ico", await ico());
await png("frontend/assets/icon.png", appIcon, 1024);
await png("frontend/assets/icon-dev.png", devIcon, 1024);
write("frontend/assets/ao-mascot.svg", `${appIcon}\n`);
write("frontend/assets/ao-logo.svg", `${appIcon}\n`);
write("assets/ao-logo.svg", `${appIcon}\n`);
await png("frontend/assets/trayIconTemplate.png", tray, 20);
await png("frontend/assets/trayIconTemplate@2x.png", tray, 40);
await png("frontend/assets/trayAwakeIconTemplate.png", trayAwake, 36, 20);
await png("frontend/assets/trayAwakeIconTemplate@2x.png", trayAwake, 72, 40);
await png("frontend/src/renderer/assets/ao-logo.png", svg("0 0 100 100", tile(place(0.92))), 256);
await png("frontend/src/renderer/assets/ao-qr-logo.png", appIcon, 160);
await png("frontend/src/renderer/assets/app-icon.png", macIcon, 512);
for (const size of [16, 32, 48, 128]) await png(`frontend/src/browser-extension/icons/icon-${size}.png`, appIcon, size);
await png("docs/assets/readme/logo.png", appIcon, 192);
const mobile = "packages/mobile/assets";
await png(`${mobile}/icon.png`, svg("0 0 100 100", tile(place(0.86))), 1024);
await png(`${mobile}/android-icon-background.png`, svg("0 0 100 100", tile("")), 1024);
await png(`${mobile}/android-icon-foreground.png`, svg("0 0 100 100", place(0.62)), 1024);
await png(`${mobile}/android-icon-monochrome.png`, svg("0 0 100 100", place(0.62, oneColour("#fff"))), 1024);
await png(`${mobile}/notification-icon.png`, svg("8 8 84 84", oneColour("#fff")), 96);
await png(`${mobile}/splash-icon.png`, svg("0 0 100 100", place(0.7)), 1024);
await png(`${mobile}/favicon.png`, appIcon, 256);
await png(`${mobile}/mascot.png`, svg("-14 0 128 100", tile(place(0.92), 24)), 256, 200);
await browser.close();
