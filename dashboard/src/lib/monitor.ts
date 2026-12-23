import { periodToMarkers, type MonitorPeriod } from './period.js';

const HOUR = 60 * 60 * 1000;
const DAY = 24 * HOUR;

export function monitorPeriodToMs(period: MonitorPeriod): number {
	switch (period) {
		case '24h':
			return DAY;
		case '7d':
			return 7 * DAY;
		case '30d':
			return 30 * DAY;
		case '60d':
			return 60 * DAY;
	}
}

function isSuccess(status: number) {
	return status >= 200 && status <= 299;
}

function toSample(ping: RawMonitorSample): Sample {
	return {
		label: isSuccess(ping.status) ? 'success' : 'error',
		status: ping.status,
		responseTime: ping.response_time,
		createdAt: ping.created_at === null ? null : new Date(ping.created_at)
	};
}

/**
 * Splits the period ending at `now` into one equal time slot per bar and picks
 * a representative ping for each. A slot shows its most recent ping, unless it
 * contains a failure, so short outages aren't hidden when several pings share
 * a bar. The final slot always shows the latest ping in the period, so the
 * current status stays accurate even with a long monitor interval. Slots without pings are 'no-request'.
 */
export function bucketPings(
	pings: RawMonitorSample[],
	period: MonitorPeriod,
	now: number = Date.now()
): Sample[] {
	const markers = periodToMarkers(period);
	if (!markers) {
		return [];
	}

	const span = monitorPeriodToMs(period);
	const start = now - span;
	const width = span / markers;

	const chosen: (RawMonitorSample | undefined)[] = Array.from({ length: markers });
	let latest: RawMonitorSample | undefined;
	let latestTime = -Infinity;
	for (const ping of pings) {
		if (ping.created_at === null) {
			continue;
		}
		const time = new Date(ping.created_at).getTime();
		if (time < start || time > now) {
			continue;
		}
		const i = Math.min(markers - 1, Math.floor((time - start) / width));
		const current = chosen[i];
		const currentFailed = current !== undefined && !isSuccess(current.status);
		const pingFailed = !isSuccess(ping.status);
		const currentTime = current?.created_at
			? new Date(current.created_at).getTime()
			: -Infinity;
		if (
			current === undefined ||
			(pingFailed && !currentFailed) ||
			(pingFailed === currentFailed && time > currentTime)
		) {
			chosen[i] = ping;
		}
		if (time >= latestTime) {
			latest = ping;
			latestTime = time;
		}
	}

	if (latest !== undefined) {
		chosen[markers - 1] = latest;
	}

	return chosen.map((ping) =>
		ping === undefined
			? { label: 'no-request', status: 0, responseTime: 0, createdAt: null }
			: toSample(ping)
	);
}

/** Whether the most recent ping within the period failed. */
export function isDown(pings: RawMonitorSample[], period: MonitorPeriod): boolean {
	return bucketPings(pings, period).at(-1)?.label === 'error';
}
