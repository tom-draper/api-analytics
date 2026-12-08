import { getServerURL } from '#lib/url.js';

export type PageBody = {
	requests: any[];
	user_agents: Record<number, string>;
	has_more?: boolean;
};

/**
 * Reports whether another page follows this one. The server decides this (via
 * has_more) so the dashboard never hardcodes the page size, and so a page that
 * was full but had a row skipped is not mistaken for the last page. If an older
 * server omits has_more, fall back to paginating until an empty page.
 */
export function hasMorePages(body: PageBody): boolean {
	if (typeof body.has_more === 'boolean') {
		return body.has_more;
	}
	return body.requests.length > 0;
}

export type FetchResult =
	{ ok: true; body: PageBody } | { ok: false; status: number | null; message: string };

/**
 * Fetches a single page of requests from the API. Returns a discriminated
 * result: the parsed body on success, or the status/message on failure.
 */
export async function fetchPage(userID: string, page: number): Promise<FetchResult> {
	const url = getServerURL();
	try {
		const response = await fetch(`${url}/api/requests/${userID}/${page}`, {
			signal: AbortSignal.timeout(250000),
			keepalive: true
		});
		const body = await response.json();
		if (response.ok && response.status === 200) {
			return { ok: true, body };
		}
		return { ok: false, status: body?.status ?? null, message: body?.message ?? '' };
	} catch {
		return { ok: false, status: 500, message: 'Internal server error.' };
	}
}

export type PageOutcome =
	| { kind: 'page'; body: PageBody }
	| { kind: 'empty' }
	| { kind: 'failed'; status: number | null; message: string };

function isTransient(status: number | null) {
	return status === null || status >= 500 || status === 429;
}

/**
 * Fetches a follow-up page, retrying transient failures (network errors, 5xx,
 * 429) with a short backoff. Unlike a bare null, the outcome separates "no more
 * data" from "the request failed", so callers can tell a complete load from a
 * partial one.
 */
export async function fetchNextPage(
	userID: string,
	page: number,
	retries = 2,
	backoffMs = 1000
): Promise<PageOutcome> {
	for (let attempt = 0; ; attempt++) {
		const result = await fetchPage(userID, page);
		if (result.ok) {
			return result.body.requests.length > 0
				? { kind: 'page', body: result.body }
				: { kind: 'empty' };
		}
		if (attempt >= retries || !isTransient(result.status)) {
			return { kind: 'failed', status: result.status, message: result.message };
		}
		await new Promise((resolve) => setTimeout(resolve, backoffMs * 2 ** attempt));
	}
}
