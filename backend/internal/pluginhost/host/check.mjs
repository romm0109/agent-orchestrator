import { readFileSync } from "node:fs";
import { builtinModules, stripTypeScriptTypes } from "node:module";
import { join } from "node:path";
import vm from "node:vm";

const root = process.argv[2];
const files = JSON.parse(readFileSync(0, "utf8"));
const problems = [];
const builtin = (name) => name.startsWith("node:") || builtinModules.includes(name);

function parse(file, source) {
	try {
		return new vm.SourceTextModule(source, { identifier: file }).dependencySpecifiers;
	} catch (error) {
		if (!file.endsWith(".js")) throw error;
		new vm.Script(source, { filename: file });
		return [];
	}
}

for (const file of files) {
	let imports;
	try {
		const source = readFileSync(join(root, file), "utf8");
		imports = parse(file, /\.m?ts$/.test(file) ? stripTypeScriptTypes(source) : source);
	} catch (error) {
		const where = /^(.+):(\d+)\n/.exec(error.stack ?? "");
		problems.push({ file, message: (where ? `line ${where[2]}: ` : "") + error.message });
		continue;
	}
	for (const name of imports) {
		if (name.startsWith("./") || name.startsWith("../")) {
			const target = join(file, "..", name).replaceAll("\\", "/");
			if (target.startsWith("../")) problems.push({ file, message: `"${name}" is outside the plugin's folder` });
			else if (target.endsWith(".d.ts")) problems.push({ file, message: `import types from "${name}" with "import type"` });
			else if (!files.includes(target) && !target.endsWith(".json") && !target.endsWith(".cjs")) {
				problems.push({ file, message: `"${name}" is not in the plugin's folder. Write the file's full name, such as "./helper.ts"` });
			}
		} else if (!builtin(name)) {
			problems.push({ file, message: `"${name}" is an npm package. Bundle it into a .js file in the folder and import that` });
		}
	}
}
process.stdout.write(JSON.stringify(problems));
