import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";

const NAME_BEFORE_RENAME = "Orchestrator.inc";

export function profileKeyName(profileDir: string, currentName: string): string {
	const file = path.join(profileDir, "key-name");
	try {
		const saved = readFileSync(file, "utf8").trim();
		if (saved) return saved;
	} catch {}
	const name = existsSync(profileDir) ? NAME_BEFORE_RENAME : currentName;
	try {
		mkdirSync(profileDir, { recursive: true, mode: 0o700 });
		writeFileSync(file, name, { mode: 0o600 });
	} catch {}
	return name;
}
