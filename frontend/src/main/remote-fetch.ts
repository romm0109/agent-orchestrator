import { request } from "node:https";
import { Readable } from "node:stream";
import type { RemoteEntry } from "./remotes-store";

/** fetch, except for a host whose certificate the user chose not to check: fetch has no such option. */
export function fetchFor(entry: Pick<RemoteEntry, "url" | "skipCertificateCheck">): typeof fetch {
	return entry.skipCertificateCheck && entry.url.startsWith("https://") ? uncheckedFetch : fetch;
}

const uncheckedFetch: typeof fetch = (input, init = {}) => new Promise<Response>((resolve, reject) => {
	const outgoing = request(String(input), {
		method: init.method,
		headers: Object.fromEntries(new Headers(init.headers)),
		signal: init.signal ?? undefined,
		rejectUnauthorized: false,
	}, (incoming) => {
		const status = incoming.statusCode ?? 502;
		if (status >= 300 && status < 400 && init.redirect === "error") {
			incoming.destroy();
			reject(new TypeError("unexpected redirect"));
			return;
		}
		const headers = new Headers();
		for (let i = 0; i < incoming.rawHeaders.length; i += 2) headers.append(incoming.rawHeaders[i]!, incoming.rawHeaders[i + 1]!);
		const bodyless = [204, 205, 304].includes(status);
		if (bodyless) incoming.resume();
		resolve(new Response(bodyless ? null : Readable.toWeb(incoming) as ReadableStream, { status, headers }));
	});
	outgoing.on("error", reject);
	outgoing.end(typeof init.body === "string" ? init.body : undefined);
});
