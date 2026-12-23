import { Analytics, Config, getIPAddress } from "@api-analytics/core";

/**
 * Logs the request once its response is over. Koa only turns a thrown error into
 * a response after every middleware has returned, so the status is not known
 * before then.
 */
function logOnClose(analytics, res, requestData) {
	const log = () => {
		requestData.status = res.statusCode;
		analytics.logRequest(requestData);
	};
	// The client may already have disconnected.
	if (res.destroyed) log();
	else res.once("close", log);
}

/**
 * Koa middleware for logging analytics data.
 *
 * @param {string} apiKey - API Key for API Analytics
 * @param {Config} [config] - Configuration for API Analytics
 * @returns {(ctx: import('koa').Context, next: () => Promise<void>) => Promise<void>}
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
			logOnClose(analytics, ctx.res, requestData);
		}
	};
}
