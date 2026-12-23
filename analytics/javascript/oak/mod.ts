import type { Context, Next } from "@oak/oak";

export interface Config {
	/**
	 * Controls client identification by IP address.
	 * - 0: Sends client IP to the server to be stored and client location is inferred.
	 * - 1: Sends the client IP to the server only for location inference, then discarded.
	 * - 2: Avoids sending the client IP address to the server.
	 * Defaults to 0.
	 */
	privacyLevel?: number;
	/** Override for self-hosting. */
	serverUrl?: string;
	/** Custom user ID extractor. */
	getUserID?: (ctx: Context) => string | null;
}

interface RequestData {
	hostname: string;
	ip_address: string | null;
	user_agent: string;
	path: string;
	status: number;
	method: string;
	response_time: number;
	user_id: string | null;
	created_at: string;
}

// The logger stores at most this many requests from a single post and silently
// discards the rest.
const MAX_BATCH_SIZE = 2000;
// Bounds memory use during an outage. A full buffer takes five posts, which
// stays within the logger's limit of ten per minute for each API key.
const MAX_BUFFERED = 5 * MAX_BATCH_SIZE;
const POST_TIMEOUT_MS = 10000;

/**
 * Whether the logger will reject the same batch every time, as it does for an
 * invalid API key, so that retrying is pointless.
 */
function isPermanentFailure(status: number): boolean {
	return status >= 400 && status < 500 && status !== 408 && status !== 429;
}

class Analytics {
	private apiKey: string;
	private serverUrl: string;
	private privacyLevel: number;
	private requests: RequestData[] = [];
	private lastPosted: Date = new Date();
	private flushPromise: Promise<void> | null = null;

	constructor(apiKey: string, serverUrl: string, privacyLevel: number) {
		this.apiKey = apiKey;
		this.serverUrl = serverUrl;
		this.privacyLevel = privacyLevel;

		// Flush even when traffic goes idle. Without this timer, a service that
		// receives only one request after startup retains it until a later request
		// happens to arrive more than a minute later.
		if (this.apiKey) {
			setInterval(() => {
				void this.flush();
			}, 60_000);
		}
	}

	async logRequest(requestData: RequestData): Promise<void> {
		if (!this.apiKey) return;

		if (this.requests.length < MAX_BUFFERED) {
			this.requests.push(requestData);
		}
		const now = new Date();
		if (now.getTime() - this.lastPosted.getTime() > 60000 && this.requests.length > 0) {
			await this.flush();
		}
	}

	private async flush(): Promise<void> {
		if (!this.apiKey || this.requests.length === 0) return;
		if (this.flushPromise) return this.flushPromise;

		// Measured from the attempt, not from the last success. Otherwise every
		// request received while the logger is down triggers another upload.
		this.lastPosted = new Date();

		this.flushPromise = (async () => {
			const pending = this.requests;
			this.requests = [];
			let done = 0;
			try {
				while (done < pending.length) {
					const batch = pending.slice(done, done + MAX_BATCH_SIZE);
					const response = await fetch(this.getServerEndpoint(), {
						method: "POST",
						body: JSON.stringify({
							api_key: this.apiKey,
							requests: batch,
							framework: "Oak",
							privacy_level: this.privacyLevel,
						}),
						headers: { "Content-Type": "application/json" },
						signal: AbortSignal.timeout(POST_TIMEOUT_MS),
					});
					// Free the connection; the body is not needed.
					await response.body?.cancel();
					if (!response.ok && !isPermanentFailure(response.status)) break;
					done += batch.length;
				}
			} catch {
				// Analytics must not affect the application. Unsent requests are
				// restored below and retried on the next flush.
			} finally {
				// Keep unsent requests ahead of those recorded while the upload was in
				// flight, preserving request order for the next flush.
				this.requests = pending.slice(done).concat(this.requests).slice(0, MAX_BUFFERED);
				this.flushPromise = null;
			}
		})();
		return this.flushPromise;
	}

	private getServerEndpoint(): string {
		const base = this.serverUrl.endsWith("/") ? this.serverUrl : this.serverUrl + "/";
		return base + "api/log-request";
	}
}

function getIPAddress(ctx: Context, privacyLevel: number): string | null {
	if (privacyLevel >= 2) return null;
	return (
		ctx.request.headers.get("cf-connecting-ip") ??
		ctx.request.headers.get("x-forwarded-for")?.split(",")[0].trim() ??
		ctx.request.headers.get("x-real-ip") ??
		ctx.request.ip ??
		null
	);
}

/** The status Oak responds with for an error that no middleware handles. */
function getErrorStatus(error: unknown): number {
	const status = (error as { status?: unknown } | null)?.status;
	return typeof status === "number" ? status : 500;
}

/**
 * Oak middleware for logging analytics data.
 *
 * @example
 * ```ts
 * import { Application } from "@oak/oak";
 * import { oakAnalytics } from "@api-analytics/oak";
 *
 * const app = new Application();
 * app.use(oakAnalytics("your-api-key"));
 * ```
 */
export function oakAnalytics(apiKey: string, config: Config = {}): (ctx: Context, next: Next) => Promise<void> {
	const {
		privacyLevel = 0,
		serverUrl = "https://www.apianalytics-server.com/",
		getUserID = () => null,
	} = config;

	const analytics = new Analytics(apiKey, serverUrl, privacyLevel);

	return async (ctx: Context, next: Next): Promise<void> => {
		const start = performance.now();
		let errorStatus: number | null = null;
		try {
			await next();
		} catch (error) {
			errorStatus = getErrorStatus(error);
			throw error;
		} finally {
			analytics.logRequest({
				hostname: ctx.request.url.hostname,
				ip_address: getIPAddress(ctx, privacyLevel),
				user_agent: ctx.request.headers.get("user-agent") ?? "",
				path: ctx.request.url.pathname,
				status: errorStatus ?? ctx.response.status ?? 200,
				method: ctx.request.method,
				response_time: Math.round(performance.now() - start),
				user_id: getUserID(ctx),
				created_at: new Date().toISOString(),
			});
		}
	};
}
