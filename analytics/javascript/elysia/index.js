import { Analytics, Config } from "@api-analytics/core";

function getIPAddress(request, config) {
	if (config.privacyLevel >= 2) return null;
	return (
		request.headers.get("cf-connecting-ip") ??
		request.headers.get("x-forwarded-for")?.split(",")[0].trim() ??
		request.headers.get("x-real-ip") ??
		null
	);
}

function getStatus(response, set) {
	// A returned Response carries its own status, which `set` does not reflect.
	if (response instanceof Response && response.status !== 200) return response.status;
	return typeof set.status === "number" ? set.status : 200;
}

/**
 * Elysia plugin for logging analytics data.
 *
 * @param {import('elysia').Elysia} app
 * @param {string} apiKey - API Key for API Analytics
 * @param {Config} [config] - Configuration for API Analytics
 */
export function elysiaAnalytics(app, apiKey, config = new Config()) {
	const analytics = new Analytics(apiKey, "Elysia", config);
	const startTimes = new WeakMap();

	const log = ({ request, response, set }) => {
		const url = new URL(request.url);
		const start = startTimes.get(request) ?? performance.now();
		analytics.logRequest({
			hostname: url.hostname,
			ip_address: getIPAddress(request, config),
			user_agent: request.headers.get("user-agent") ?? "",
			path: url.pathname,
			status: getStatus(response, set),
			method: request.method,
			response_time: Math.round(performance.now() - start),
			user_id: config.getUserID(request),
			created_at: new Date().toISOString(),
		});
	};

	app.onRequest(({ request }) => {
		startTimes.set(request, performance.now());
	});
	// Runs for errors and unmatched routes too, unlike onAfterHandle. It was named
	// onResponse before Elysia 1.1.
	return app.onAfterResponse ? app.onAfterResponse(log) : app.onResponse(log);
}
