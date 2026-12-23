import { ColumnIndex } from './consts';

export type Filter = {
	timespan: [number, number];
	status: {
		success: boolean;
		redirect: boolean;
		client: boolean;
		server: boolean;
	};
	methods: {
		[method: string]: boolean;
	};
	hostnames: {
		[hostname: string]: boolean;
	};
	responseTime: [number, number];
	paths: Set<string>;
};

export function defaultFilter(data: RequestsData) {
	const filter: Filter = {
		timespan: data.length
			? [
					data[0][ColumnIndex.CreatedAt].getTime(),
					data[data.length - 1][ColumnIndex.CreatedAt].getTime()
				]
			: [0, 0],
		status: {
			success: true,
			redirect: true,
			client: true,
			server: true
		},
		responseTime: [0, Infinity],
		methods: getMethods(data),
		hostnames: getHostnames(data),
		paths: new Set()
	};

	return filter;
}

/**
 * Widens a filter to cover data that has grown from `previous` to `current`,
 * keeping whatever the user has changed. Newly seen methods and hostnames are
 * shown, and an end of the timespan moves only if it was at the edge of the data.
 */
export function extendFilter(
	filter: Filter,
	previous: RequestsData,
	current: RequestsData
): Filter {
	const before = defaultFilter(previous);
	const after = defaultFilter(current);
	const [start, end] = filter.timespan;

	return {
		...filter,
		timespan: [
			start === before.timespan[0] ? after.timespan[0] : start,
			end === before.timespan[1] ? after.timespan[1] : end
		],
		methods: { ...after.methods, ...filter.methods },
		hostnames: { ...after.hostnames, ...filter.hostnames }
	};
}

function getMethods(data: RequestsData) {
	const methods: { [method: string]: boolean } = {};
	for (const row of data) {
		methods[row[ColumnIndex.Method]] = true;
	}

	return methods;
}

function getHostnames(data: RequestsData) {
	const hostnames: { [hostname: string]: boolean } = {};
	for (const row of data) {
		hostnames[row[ColumnIndex.Hostname]] = true;
	}

	return hostnames;
}
