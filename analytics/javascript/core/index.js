/** API Analytics config to define custom mapper functions that can overwrite
 * the default functionality when extracting data from the request. */
export class Config {
	constructor() {
		/**
		 * Controls client identification by IP address.
		 * - 0: Sends client IP to the server to be stored and client location is inferred.
		 * - 1: Sends the client IP to the server only for the location to be inferred
		 *      and stored, with the IP discarded afterwards.
		 * - 2: Avoids sending the client IP address to the server.
		 * Defaults to 0.
		 * @type {number}
		 */
		this.privacyLevel = 0;

		/**
		 * For self-hosting. Points to the server URL to post requests to.
		 * @type {string}
		 */
		this.serverUrl = "https://www.apianalytics-server.com/";

		/** @type {(req: any) => string} */
		this.getPath = Mappers.getPath;

		/** @type {(req: any) => string} */
		this.getHostname = Mappers.getHostname;

		/** @type {(req: any) => string|null} */
		this.getIPAddress = Mappers.getIPAddress;

		/** @type {(req: any) => string} */
		this.getUserAgent = Mappers.getUserAgent;

		/** @type {(req: any) => string|null} */
		this.getUserID = Mappers.getUserID;
	}
}

export class Mappers {
	static getHostname(req) {
		return req.headers.host ?? "";
	}

	static getIPAddress(req) {
		if (req.headers["cf-connecting-ip"]) {
			return req.headers["cf-connecting-ip"];
		}
		if (req.headers["x-forwarded-for"]) {
			return req.headers["x-forwarded-for"].split(",")[0].trim();
		}
		if (req.headers["x-real-ip"]) {
			return req.headers["x-real-ip"];
		}
		return req.socket?.remoteAddress ?? null;
	}

	static getUserAgent(req) {
		return req.headers["user-agent"] ?? "";
	}

	static getPath(req) {
		// Query strings are left out: they can carry secrets, and would make every
		// distinct query a separate endpoint on the dashboard.
		return req.url.split("?", 1)[0];
	}

	static getUserID(_req) {
		return null;
	}
}

/**
 * @typedef {{
 *   hostname: string;
 *   ip_address: string|null;
 *   user_agent: string;
 *   path: string;
 *   status: number;
 *   method: string;
 *   response_time: number;
 *   user_id: string|null;
 *   created_at: string;
 * }} RequestData
 */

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
function isPermanentFailure(status) {
	return status >= 400 && status < 500 && status !== 408 && status !== 429;
}

export class Analytics {
	/**
	 * @param {string} apiKey
	 * @param {string} framework
	 * @param {Config} config
	 */
	constructor(apiKey, framework, config = new Config()) {
		this.apiKey = apiKey;
		this.framework = framework;
		this.config = config;
		this.requests = [];
		this.lastPosted = new Date();
		this.flushPromise = null;

		// Periodically flush buffered requests so a partial batch is not held
		// indefinitely when traffic goes idle (logRequest only flushes when a
		// new request arrives). unref() so this timer never keeps the process
		// alive by itself.
		if (this.apiKey) {
			const timer = setInterval(() => this.flush(), 60000);
			if (typeof timer.unref === "function") {
				timer.unref();
			}
		}
	}

	/**
	 * Posts any buffered requests to the server. A no-op when the buffer is
	 * empty. Exposed so an application can drain the buffer on shutdown.
	 * @returns {Promise<void>}
	 */
	async flush() {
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
							framework: this.framework,
							privacy_level: this.config.privacyLevel,
						}),
						headers: { "Content-Type": "application/json" },
						signal: AbortSignal.timeout(POST_TIMEOUT_MS),
					});
					if (!response.ok) {
						console.error(`Analytics server responded with status: ${response.status}`);
						if (!isPermanentFailure(response.status)) break;
					}
					done += batch.length;
				}
			} catch (error) {
				console.error("Failed to send analytics data:", error);
			} finally {
				// Keep unsent requests ahead of those recorded while the upload was in
				// flight, preserving request order for the next flush.
				this.requests = pending.slice(done).concat(this.requests).slice(0, MAX_BUFFERED);
				this.flushPromise = null;
			}
		})();
		return this.flushPromise;
	}

	/** @param {RequestData} requestData */
	async logRequest(requestData) {
		if (!this.apiKey) return;

		if (this.requests.length < MAX_BUFFERED) {
			this.requests.push(requestData);
		}
		const now = new Date();
		if (now - this.lastPosted > 60000) {
			await this.flush();
		}
	}

	getServerEndpoint() {
		const base = this.config.serverUrl.endsWith("/")
			? this.config.serverUrl
			: this.config.serverUrl + "/";
		return base + "api/log-request";
	}
}

/**
 * Returns the IP address from a Node.js-style request, respecting privacy level.
 * @param {any} req
 * @param {Config} config
 * @returns {string|null}
 */
export function getIPAddress(req, config) {
	if (config.privacyLevel >= 2) return null;
	return config.getIPAddress(req);
}
