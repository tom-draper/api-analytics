<script lang="ts">
	import { page } from '$app/state';
	import { onMount } from 'svelte';
	import formatUUID from '#lib/uuid.js';
	import { ColumnIndex } from '#lib/consts.js';
	import { getServerURL } from '#lib/url.js';
	import { fetchNextPage, hasMorePages } from '#lib/fetchRequests.js';
	import { dataStore } from '#lib/dataStore.js';
	import Navigation from '#components/explorer/navigation/Navigation.svelte';
	import Viewer from '#components/explorer/Viewer.svelte';
	import { statusBad, statusError, statusRedirect, statusSuccess } from '#lib/status.js';
	import { defaultFilter, type Filter } from '#lib/filter.js';
	import { nextDay, toDay } from '#lib/date.js';

	const userID = formatUUID(page.params.uuid ?? '');

	// Set from the first page's server-reported page_size so pagination never
	// depends on a value hardcoded in the dashboard.
	let firstPageHasMore = false;

	async function fetchData() {
		const url = getServerURL();

		let data: DashboardData = { requests: [], userAgents: {} };
		try {
			const response = await fetch(`${url}/api/requests/${userID}/1`, {
				signal: AbortSignal.timeout(250000),
				keepalive: true
			});

			const body = await response.json();
			if (response.ok && response.status === 200) {
				data = { requests: body.requests, userAgents: body.user_agents };
				firstPageHasMore = hasMorePages(body);
				dataStore.set(data);
			}
		} catch (e) {
			console.log(e);
		}

		return data;
	}

	async function fetchAdditionalPages() {
		let page = 2;
		let outcome: 'more' | 'done' | 'failed';
		do {
			outcome = await fetchAdditionalPage(page);
			page++;
		} while (outcome === 'more');

		if (outcome === 'failed') {
			// Partial data: keep showing it, but don't cache it as complete.
			dataStore.set(null);
			console.error(`Failed to load request page ${page - 1}; showing partial data.`);
		}
	}

	async function fetchAdditionalPage(page: number): Promise<'more' | 'done' | 'failed'> {
		const result = await fetchNextPage(userID, page);
		if (result.kind === 'failed') return 'failed';
		if (result.kind === 'empty') return 'done';
		const body = result.body;

		data.userAgents = { ...data.userAgents, ...body.user_agents };
		parseDates(body.requests);
		sortByTime(body.requests);
		data.requests = data.requests.concat(body.requests);
		dataStore.set(data);
		return hasMorePages(body) ? 'more' : 'done';
	}

	function isDemo() {
		return page.params.uuid === 'demo';
	}

	async function getDashboardData() {
		if (isDemo()) {
			return await getDemoData();
		}

		return await fetchData();
	}

	// async function getDemoData() {
	// 	return new Promise<DashboardData>((resolve) => {
	// 		const data = generateDemoData();
	// 		setTimeout(() => {
	// 			resolve(data);
	// 		});
	// 	});
	// }
	async function getDemoData() {
		return new Promise<DashboardData>((resolve) => {
			const worker = new Worker(new URL('../../../lib/worker.ts', import.meta.url), {
				type: 'module'
			});

			worker.onmessage = (event) => {
				resolve(event.data);
				worker.terminate(); // Cleanup worker after use
			};

			worker.postMessage(null);
		});
	}

	function parseDates(data: RequestsData) {
		for (let i = 0; i < data.length; i++) {
			data[i][ColumnIndex.CreatedAt] = new Date(data[i][ColumnIndex.CreatedAt]);
		}
	}

	function sortByTime(data: RequestsData) {
		data.sort((a, b) => {
			return a[ColumnIndex.CreatedAt].getTime() - b[ColumnIndex.CreatedAt].getTime();
		});
	}

	function applyFilter(data: RequestsData, filter: Filter) {
		const filteredData: RequestsData = [];
		const startDate = toDay(new Date(filter.timespan[0]));
		const endDate = toDay(nextDay(new Date(filter.timespan[1])));
		for (const row of data) {
			const status = row[ColumnIndex.Status];
			if (
				((filter.status.success && statusSuccess(status)) ||
					(filter.status.redirect && statusRedirect(status)) ||
					(filter.status.client && statusBad(status)) ||
					(filter.status.server && statusError(status))) &&
				row[ColumnIndex.CreatedAt] >= startDate &&
				row[ColumnIndex.CreatedAt] <= endDate &&
				filter.methods[row[ColumnIndex.Method]] &&
				filter.hostnames[row[ColumnIndex.Hostname]]
			) {
				filteredData.push(row);
			}
		}

		return filteredData;
	}

	function resetFilter() {
		filter = defaultFilter(data.requests);
	}

	let data = $state.raw<DashboardData>({ requests: [], userAgents: {} });
	let filteredRequests = $state.raw<RequestsData>([]);
	let filter = $state<Filter>(defaultFilter([]));

	$effect(() => {
		if (data && filter) {
			filteredRequests = applyFilter(data.requests, filter);
		}
	});

	onMount(async () => {
		dataStore.subscribe((value) => {
			if (value) {
				data = value;
			}
		});

		if (data.requests.length === 0) {
			data = await getDashboardData();

			if (firstPageHasMore) {
				// Fetch page 2 and onwards if initial fetch didn't get all data
				fetchAdditionalPages();
			}

			parseDates(data.requests);
			sortByTime(data.requests);

			resetFilter();
		}
	});
</script>

<main>
	<div class="flex">
		<Navigation bind:data bind:filteredRequests bind:filter />
		<Viewer {data} filteredData={filteredRequests} />
	</div>
</main>
