/** API Analytics config to define custom mapper functions that can overwrite
 * the default functionality when extracting data from the request. */
export class Config {
	constructor() {
		/**
		 * Controls client identification by IP address.
		 * - 0: Sends client IP to the server to be stored and client location is
		 * inferred.
		 * - 1: Sends the client IP to the server only for the location to be
		 * inferred and stored, with the IP discarded afterwards.
		 * - 2: Avoids sending the client IP address to the server. Providing a
		 * custom `getUserID` mapping function becomes the only method for client
		 * identification.
		 * Defaults to 0.
		 * @type {number}
		 * @public
		 */
		this.privacyLevel = 0;

		/**
		 * For self-hosting. Points to the public server url to post
		 * requests to.
		 * @type {string}
		 * @public
		 */
		this.serverUrl = "https://www.apianalytics-server.com/";

		/**
		 * A mapping function that takes a request and returns the path
		 * stored within the request.
		 * Assigning a value will overrides the default behaviour.
		 * @type {(req: Request) => string}
		 * @public
		 */
		this.getPath = Mappers.getPath;

		/**
		 * A mapping function that takes a request and returns the hostname
		 * stored within the request.
		 * Assigning a value will overrides the default behaviour.
		 * @type {(req: Request) => string}
		 * @public
		 */
		this.getHostname = Mappers.getHostname;

		/**
		 * A mapping function that takes a request and returns the IP address
		 * stored within the request.
		 * Assigning a value will overrides the default behaviour.
		 * @type {(req: Request) => string}
		 * @public
		 */
		this.getIPAddress = Mappers.getIPAddress;

		/**
		 * A mapping function that takes a request and returns the user agent
		 * stored within the request.
		 * Assigning a value will overrides the default behaviour.
		 * @type {(req: Request) => string}
		 * @public
		 */
		this.getUserAgent = Mappers.getUserAgent;

		/**
		 * A mapping function that takes a request and returns a user ID
		 * stored within the request. Always returns `null` by default.
		 * Assigning a value allows for tracking a custom user ID specific to your API
		 * such as an API key or client ID. If left as the default value, user
		 * identification may rely on client IP address only (depending on
		 * config `privacyLevel`).
		 * @type {(req: Request) => string}
		 * @public
		 */
		this.getUserID = Mappers.getUserID;
	}
}

/**
 * A request object, holding information related to a request, that will be sent
 * the server to be logged.
 * @typedef {{
 *   hostname: string;
 *   ip_address: string;
 *   user_agent: string;
 *   path: string;
 *   status: number;
 *   method: string;
 *   response_time: number;
 *   user_id: string;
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

class Analytics {
	/**
	 * @param {string} apiKey - API Key for API Analytics
	 * @param {string} framework - Web framework that is being used
	 * @param {Config} [config=new Config()] - Configuration for API Analytics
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
		if (!this.apiKey || this.requests.length === 0) {
			return;
		}
		if (this.flushPromise) {
			return this.flushPromise;
		}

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

	/**
	 * Logs a request to storage. If the flush interval has elapsed, posts all
	 * stored logs to the server.
	 * @param {RequestData} requestData - Request data to be logged
	 * @returns {Promise<void>}
	 */
	async logRequest(requestData) {
		if (!this.apiKey) {
			return;
		}

		if (this.requests.length < MAX_BUFFERED) {
			this.requests.push(requestData);
		}
		const now = new Date();
		if (now - this.lastPosted > 60000) {
			await this.flush();
		}
	}

	getServerEndpoint() {
		if (this.config.serverUrl.endsWith("/")) {
			return this.config.serverUrl + "api/log-request";
		}
		return this.config.serverUrl + "/api/log-request";
	}
}

/**
 * Express middleware for logging analytics data.
 *
 * @param {string} apiKey - API Key for API Analytics
 * @param {Config} [config=new Config()] - Configuration for API Analytics
 * @returns {(req: Request, res: Response, next: NextFunction) => void}
 * @typedef {import('express').Request} Request
 * @typedef {import('express').Response} Response
 * @typedef {import('express').NextFunction} NextFunction
 */
export function expressAnalytics(apiKey, config = new Config()) {
	const analytics = new Analytics(apiKey, "Express", config);
	return (req, res, next) => {
		const start = performance.now();
		
		res.on('finish', () => {
			const requestData = {
				hostname: config.getHostname(req),
				ip_address: getIPAddress(req, config),
				user_agent: config.getUserAgent(req),
				path: config.getPath(req),
				status: res.statusCode,
				method: req.method,
				response_time: Math.round(performance.now() - start),
				user_id: config.getUserID(req),
				created_at: new Date().toISOString(),
			};

			analytics.logRequest(requestData);
		});
		
		next();
	};
}

/**
 * NestJS middleware for logging analytics data.
 *
 * Apply globally in main.ts:
 *   app.use(nestjsAnalytics('your-api-key'));
 *
 * @param {string} apiKey - API Key for API Analytics
 * @param {Config} [config=new Config()] - Configuration for API Analytics
 * @returns {(req: Request, res: Response, next: NextFunction) => void}
 */
export function nestjsAnalytics(apiKey, config = new Config()) {
	const analytics = new Analytics(apiKey, "NestJS", config);
	return (req, res, next) => {
		const start = performance.now();

		res.on('finish', () => {
			const requestData = {
				hostname: config.getHostname(req),
				ip_address: getIPAddress(req, config),
				user_agent: config.getUserAgent(req),
				path: config.getPath(req),
				status: res.statusCode,
				method: req.method,
				response_time: Math.round(performance.now() - start),
				user_id: config.getUserID(req),
				created_at: new Date().toISOString(),
			};

			analytics.logRequest(requestData);
		});

		next();
	};
}

/**
 * Fastify middleware for logging analytics data.
 *
 * @param {FastifyInstance} fastify - The Fastify instance.
 * @param {string} apiKey - The API key for the analytics service.
 * @param {Config} [config=new Config()] - The configuration object (optional).
 * @returns {void}
 *
 * @typedef {import('fastify').FastifyInstance} FastifyInstance
 */
export function useFastifyAnalytics(fastify, apiKey, config = new Config()) {
	const analytics = new Analytics(apiKey, "Fastify", config);

	fastify.addHook("onResponse", (request, reply, done) => {
		const responseTime = Math.round(reply.elapsedTime);
		const requestData = {
			hostname: config.getHostname(request),
			ip_address: getIPAddress(request, config),
			user_agent: config.getUserAgent(request),
			path: config.getPath(request),
			status: reply.statusCode,
			method: request.method,
			response_time: responseTime,
			user_id: config.getUserID(request),
			created_at: new Date().toISOString(),
		};

		analytics.logRequest(requestData);
		done();
	});
}

/**
 * Koa middleware for logging analytics data.
 *
 * @param {string} apiKey - API Key for API Analytics
 * @param {Config} [config=new Config()] - Configuration for API Analytics
 * @returns {(ctx: Koa.Context, next: any) => Promise<void>}
 */
export function koaAnalytics(apiKey, config = new Config()) {
	const analytics = new Analytics(apiKey, "Koa", config);

	return async (ctx, next) => {
		const start = performance.now();
		try {
			await next();
		} finally {
			const requestData = {
				hostname: config.getHostname(ctx),
				ip_address: getIPAddress(ctx, config),
				user_agent: config.getUserAgent(ctx),
				path: config.getPath(ctx),
				status: ctx.status,
				method: ctx.method,
				response_time: Math.round(performance.now() - start),
				user_id: config.getUserID(ctx),
				created_at: new Date().toISOString(),
			};

			// Koa only turns a thrown error into a response after every middleware
			// has returned, so the status is not known before the response is over.
			const log = () => {
				requestData.status = ctx.res.statusCode;
				analytics.logRequest(requestData);
			};
			// The client may already have disconnected.
			if (ctx.res.destroyed) log();
			else ctx.res.once("close", log);
		}
	};
}

/**
 * Hono middleware for logging analytics data.
 *
 * @param {string} apiKey - The API key for the analytics service.
 * @param {Config} [config=new Config()] - The configuration object (optional).
 * @returns {(req: Hono.Request, res: Hono.Response, next: Function) => Promise<void>}
 */
export function honoAnalytics(apiKey, config = new Config()) {
	const analytics = new Analytics(apiKey, "Hono", config);

	return async (c, next) => {
		const start = performance.now();
		await next(); // Call next middleware/route handler
		const responseTime = Math.round(performance.now() - start);

		const requestData = {
			hostname: config.getHostname(c.req),
			ip_address: getIPAddress(c.req, config),
			user_agent: config.getUserAgent(c.req),
			path: config.getPath(c.req),
			status: c.res.status,
			method: c.req.method,
			response_time: responseTime,
			user_id: config.getUserID(c.req),
			created_at: new Date().toISOString(),
		};

		analytics.logRequest(requestData);
	};
}

/**
 * Gets the IP address from the request, using the custom mapping function if
 * provided, or the default behaviour if not.
 * @param {Request} req
 * @param {Config} config
 * @returns {string}
 */
function getIPAddress(req, config) {
	if (config.privacyLevel >= 2) {
		return null;
	}
	return config.getIPAddress(req);
}

/**
 * Reads a header from a Node.js-style request, or from a Hono request, which has
 * a `header()` method in place of a `headers` object.
 */
function getHeader(req, name) {
	return req.headers ? req.headers[name] : req.header(name);
}

class Mappers {
	/**
	 * Gets the hostname from the request, using the custom mapping function if
	 * provided, or the default behaviour if not.
	 * @param {Request} req
	 * @returns {string}
	 */
	static getHostname(req) {
		return getHeader(req, "host") ?? (req.headers ? "" : new URL(req.url).host);
	}

	/**
	 * Gets the IP address from the request, using the custom mapping function if
	 * provided, or the default behaviour if not.
	 * @param {Request} req
	 * @returns {string}
	 */
	static getIPAddress(req) {
		if (getHeader(req, "cf-connecting-ip")) {
			return getHeader(req, "cf-connecting-ip");
		}
		if (getHeader(req, "x-forwarded-for")) {
			return getHeader(req, "x-forwarded-for").split(",")[0].trim();
		}
		if (getHeader(req, "x-real-ip")) {
			return getHeader(req, "x-real-ip");
		}
		return req.socket?.remoteAddress ?? null;
	}

	/**
	 * Gets the user agent from the request, using the custom mapping function if
	 * provided, or the default behaviour if not.
	 * @param {Request} req
	 * @returns {string}
	 */
	static getUserAgent(req) {
		return getHeader(req, "user-agent") ?? "";
	}

	/**
	 * Gets the path from the request, using the custom mapping function if
	 * provided, or the default behaviour if not.
	 * @param {Request} req
	 * @returns {string}
	 */
	static getPath(req) {
		// Hono's request URL is absolute.
		if (!req.headers) return req.path;
		// Query strings are left out: they can carry secrets, and would make every
		// distinct query a separate endpoint on the dashboard.
		return req.url.split("?", 1)[0];
	}

	/**
	 * Gets the user agent from the request, using the custom mapping function if
	 * provided, or no user ID is used.
	 * @param {Request} req
	 * @returns {string}
	 */
	static getUserID(req) {
		return null;
	}
}
