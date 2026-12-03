import type { IBuffer, IBufferLine, IViewportRange } from "@xterm/xterm";

const MAX_LINK_CHARS = 16_384;
const MAX_WRAPPED_ROWS = 512;
const GOOGLE_AUTH = /https:\/\/accounts\.google\.com\/o\/oauth2\/(?:v2\/)?auth\?[a-z0-9._~%=&+:/?@-]+/gi;
type TerminalLine = Pick<IBufferLine, "isWrapped" | "translateToString" | "getCell" | "length">;
type TerminalBuffer = Pick<IBuffer, "getLine">;

export function isLocalAgyTerminal(hash: string): boolean {
	if (!hash.startsWith("#/coding-tools-terminal?")) return false;
	const query = new URLSearchParams(hash.slice("#/coding-tools-terminal?".length));
	const handle = query.get("handle") || "";
	return query.get("title") === "agy" && !query.has("remote") && !!handle && !handle.startsWith("ptyhost-v1:shellterm-ssh-");
}

export function isAgyGoogleSignInLink(text: string): boolean {
	try {
		const url = new URL(text);
		return url.origin === "https://accounts.google.com" && !url.username && !url.password
			&& (url.pathname === "/o/oauth2/auth" || url.pathname === "/o/oauth2/v2/auth") && !!url.search;
	} catch { return false; }
}

function cellColumn(line: TerminalLine, offset: number): number {
	for (let col = 0; col < line.length; col++) {
		const cell = line.getCell(col);
		if (cell?.getWidth() === 0) continue;
		const count = cell?.getChars().length || 1;
		if (offset < count) return col + 1;
		offset -= count;
	}
	return line.length;
}

/** Read only one complete soft-wrapped logical line. The generic xterm provider
 * stops expanding at 2048 characters; an OAuth URL can exceed that limit.
 * Never join hard breaks, or return a partial link if this budget is exceeded. */
export function agySignInLinks(buffer: TerminalBuffer, y: number): { text: string; range: IViewportRange }[] {
	const selected = y - 1;
	let start = selected;
	while (buffer.getLine(start)?.isWrapped) {
		if (--start < 0 || selected - start >= MAX_WRAPPED_ROWS) return [];
	}
	const rows: { line: TerminalLine; offset: number; length: number; row: number }[] = [];
	let value = "";
	for (let row = start; ; row++) {
		const line = buffer.getLine(row);
		if (!line || row > start && !line.isWrapped) break;
		const text = line.translateToString(true);
		if (rows.length >= MAX_WRAPPED_ROWS || value.length + text.length > MAX_LINK_CHARS) return [];
		rows.push({ line, offset: value.length, length: text.length, row });
		value += text;
	}
	const at = (index: number) => rows.find(r => index >= r.offset && index < r.offset + r.length);
	return Array.from(value.matchAll(GOOGLE_AUTH)).flatMap(match => {
		const text = match[0];
		if (!isAgyGoogleSignInLink(text)) return [];
		const index = match.index ?? -1;
		const first = at(index), last = at(index + text.length - 1);
		if (!first || !last || selected < first.row || selected > last.row) return [];
		return [{ text, range: {
			start: { x: cellColumn(first.line, index - first.offset), y: first.row + 1 },
			end: { x: cellColumn(last.line, index + text.length - 1 - last.offset), y: last.row + 1 },
		} }];
	});
}

/** Foreground editing still requires a fresh user gesture. No read, grant, or
 * asynchronous relay through the host is needed to copy the selected link. */
export function copyAgyLinkWithUserGesture(doc: Document, text: string, active: boolean): boolean {
	if (!active || !isAgyGoogleSignInLink(text) || text.length > MAX_LINK_CHARS || !doc.body) return false;
	const prior = doc.activeElement as HTMLElement | null;
	const input = doc.createElement("textarea");
	input.value = text;
	input.setAttribute("aria-hidden", "true");
	input.readOnly = true;
	input.style.cssText = "position:fixed;opacity:0;pointer-events:none";
	doc.body.appendChild(input);
	try {
		input.focus({ preventScroll: true });
		input.select();
		return doc.execCommand("copy");
	} catch { return false; }
	finally {
		input.remove();
		prior?.focus?.({ preventScroll: true });
	}
}
