import assert from "node:assert/strict";
import test from "node:test";

import { Analytics, Mappers } from "./index.js";

const request = {
	hostname: "example.test",
	ip_address: null,
	user_agent: "test",
	path: "/",
	status: 200,
	method: "GET",
	response_time: 1,
	user_id: null,
	created_at: "2026-01-01T00:00:00.000Z",
};

test("flush retains a batch when the server rejects it", async (t) => {
	const originalFetch = globalThis.fetch;
	const originalError = console.error;
	t.after(() => {
		globalThis.fetch = originalFetch;
		console.error = originalError;
	});
	globalThis.fetch = async () => new Response("unavailable", { status: 503 });
	console.error = () => {};

	const client = new Analytics("key", "test");
	client.requests.push(request);
	await client.flush();

	assert.deepEqual(client.requests, [request]);
});

test("flush retains a batch after a network failure", async (t) => {
	const originalFetch = globalThis.fetch;
	const originalError = console.error;
	t.after(() => {
		globalThis.fetch = originalFetch;
		console.error = originalError;
	});
	globalThis.fetch = async () => {
		throw new Error("network unavailable");
	};
	console.error = () => {};

	const client = new Analytics("key", "test");
	client.requests.push(request);
	await client.flush();

	assert.deepEqual(client.requests, [request]);
});

function mockFetch(t, handler) {
	const originalFetch = globalThis.fetch;
	const originalError = console.error;
	t.after(() => {
		globalThis.fetch = originalFetch;
		console.error = originalError;
	});
	const sizes = [];
	globalThis.fetch = async (_url, options) => {
		sizes.push(JSON.parse(options.body).requests.length);
		return new Response("", { status: handler(sizes.length) });
	};
	console.error = () => {};
	return sizes;
}

test("a failing logger is not retried for every request", async (t) => {
	const sizes = mockFetch(t, () => 503);
	const client = new Analytics("key", "test");
	client.lastPosted = new Date(Date.now() - 61_000);
	for (let i = 0; i < 100; i++) await client.logRequest(request);

	assert.deepEqual(sizes, [1]);
	assert.equal(client.requests.length, 100);
});

test("flush drops a batch the logger will never accept", async (t) => {
	mockFetch(t, () => 401);
	const client = new Analytics("key", "test");
	client.requests.push(request);
	await client.flush();

	assert.deepEqual(client.requests, []);
});

test("flush splits large buffers and keeps what was not sent", async (t) => {
	const sizes = mockFetch(t, (post) => (post === 2 ? 429 : 201));
	const client = new Analytics("key", "test");
	client.requests = Array(4005).fill(request);
	await client.flush();
	assert.equal(client.requests.length, 2005);
	await client.flush();

	assert.equal(client.requests.length, 0);
	assert.deepEqual(sizes, [2000, 2000, 2000, 5]);
});

test("the buffer is bounded", async (t) => {
	mockFetch(t, () => 503);
	const client = new Analytics("key", "test");
	for (let i = 0; i < 10_100; i++) await client.logRequest(request);

	assert.equal(client.requests.length, 10_000);
});

test("the default path mapper drops the query string", () => {
	assert.equal(Mappers.getPath({ url: "/users?token=secret&x=?" }), "/users");
	assert.equal(Mappers.getPath({ url: "/users" }), "/users");
});
