import assert from "node:assert/strict";
import { test } from "node:test";
import { agySignInLinks, copyAgyLinkWithUserGesture, isAgyGoogleSignInLink, isLocalAgyTerminal } from "../src/renderer/lib/agy-terminal-clipboard.ts";

const prefix = "https://accounts.google.com/o/oauth2/v2/auth?client_id=fixture&state=";
const link = prefix + "abc%2Fxyz_".repeat(410) + "&code_challenge=fixture&response_type=code";
function fixture(rows) {
	return {
		getLine(row) {
			const rec = rows[row];
			if (!rec) return;
			return { isWrapped: rec.wrapped, length: rec.text.length, translateToString: () => rec.text,
				getCell: col => ({ getChars: () => rec.text[col] || "", getWidth: () => 1 }) };
		},
	};
}

test("copy the full OAuth link from the first, middle and final soft-wrapped rows", () => {
	const text = "Open " + link + " and continue";
	const rows = text.match(/.{1,66}/g).map((text, row) => ({ text, wrapped: row > 0 }));
	const buf = fixture(rows);
	for (const y of [1, 25, Math.ceil((5 + link.length) / 66)]) {
		const [result] = agySignInLinks(buf, y);
		assert.equal(result?.text, link);
		assert.deepEqual(result.range.start, { x: 6, y: 1 });
		assert.deepEqual(result.range.end, { x: (5 + link.length - 1) % 66 + 1, y: Math.ceil((5 + link.length) / 66) });
	}
});

test("do not join hard breaks, accept untrusted origins, or return a capped fragment", () => {
	assert.equal(agySignInLinks(fixture([{ text: "unrelated", wrapped: false }, { text: link, wrapped: false }]), 1).length, 0);
	const huge = [{ text: prefix + "x".repeat(16_384), wrapped: false }];
	assert.equal(agySignInLinks(fixture(huge), 1).length, 0);
	assert.equal(isAgyGoogleSignInLink(link.replace("accounts.google.com", "accounts.google.com.example.invalid")), false);
	assert.equal(isAgyGoogleSignInLink(link.replace("https://", "http://")), false);
	assert.equal(isAgyGoogleSignInLink("https://accounts.google.com/about"), false);
});

test("remote and other pages do not use the Agy-specific path", () => {
	const route = "#/coding-tools-terminal?title=agy&handle=fixture";
	assert.equal(isLocalAgyTerminal(route), true);
	assert.equal(isLocalAgyTerminal(route + "&remote=1"), false);
	assert.equal(isLocalAgyTerminal(route.replace("fixture", "ptyhost-v1:shellterm-ssh-7")), false);
	assert.equal(isLocalAgyTerminal(route.replace("title=agy", "title=shell")), false);
	assert.equal(isLocalAgyTerminal(route.replace("coding-tools-terminal", "coding-tools-board")), false);
});

test("explicit copy keeps every character and restores focus even if the browser rejects it", () => {
	const actions = [];
	const input = { style: {}, setAttribute() {}, focus: () => actions.push("focus"), select: () => actions.push("select"), remove: () => actions.push("remove") };
	const doc = { activeElement: { focus: () => actions.push("restore") }, createElement: () => input, body: { appendChild: () => actions.push("insert") },
		execCommand: action => { assert.equal(input.value, link); actions.push(action); return true; } };
	assert.equal(copyAgyLinkWithUserGesture(doc, link, false), false);
	assert.deepEqual(actions, []);
	assert.equal(copyAgyLinkWithUserGesture(doc, link, true), true);
	assert.deepEqual(actions, ["insert", "focus", "select", "copy", "remove", "restore"]);
	doc.execCommand = () => { throw new Error("not available"); };
	assert.equal(copyAgyLinkWithUserGesture(doc, link, true), false);
	assert.deepEqual(actions.slice(-2), ["remove", "restore"]);
});
