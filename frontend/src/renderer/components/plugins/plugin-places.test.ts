// @vitest-environment node
import { readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";
import en from "../../i18n/en.json";

const root = path.resolve(__dirname, "../../../../..");
const read = (file: string) => readFileSync(path.join(root, file), "utf8");
const renderer = path.join(root, "frontend/src/renderer");

const positionNames: Record<string, string> = { before: "before", insideStart: "inside-start", insideEnd: "inside-end", after: "after" };
const daemonPlaces = [...read("backend/internal/pluginhost/ui.go").matchAll(/\{Name: "([^"]+)", Positions: \[\]string\{([^}]*)\}/g)]
	.map(([, name, positions]) => ({ name: name!, positions: positions!.split(",").map((one) => one.trim()).filter(Boolean).map((one) => positionNames[one] ?? one) }));
const named = daemonPlaces.filter((place) => place.positions.length > 0);

const mounted = new Set<string>();
for (const file of readdirSync(renderer, { recursive: true, encoding: "utf8" })) {
	if (!file.endsWith(".tsx") || file.includes(".test.")) continue;
	for (const [tag] of readFileSync(path.join(renderer, file), "utf8").matchAll(/<PluginPlace\s[^\n]*?\/>/g)) {
		const name = /name="([^"]+)"/.exec(tag)?.[1];
		for (const [, position] of tag.slice(tag.indexOf("position=")).matchAll(/"(before|after|inside-start|inside-end)"/g)) mounted.add(`${name} ${position}`);
	}
}

describe("places plugins add to", () => {
	it("are all in the app, and only those", () => {
		expect([...mounted].sort()).toEqual(named.flatMap((place) => place.positions.map((position) => `${place.name} ${position}`)).sort());
	});

	it("match the types plugin authors get", () => {
		const types = read("backend/internal/skillassets/using-ao/plugin/ao-plugin.d.ts");
		const typed = [...types.matchAll(/^\t"([a-z]+\.[a-z]+)": \{ position: ([^;]+);/gm)]
			.map(([, name, positions]) => ({ name, positions: positions!.split("|").map((one) => one.trim().replaceAll('"', "")) }));
		expect(typed).toEqual(named);
	});

	it("each say what they are when the user turns a plugin on", () => {
		expect(daemonPlaces.filter((place) => !(`plugins.uses.${place.name}` in en)).map((place) => place.name)).toEqual([]);
	});
});
